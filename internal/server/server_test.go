package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
	"github.com/taoskydrunk/4pmsave/internal/db/dbtest"
	"github.com/taoskydrunk/4pmsave/internal/sources"
)

type fakeSyncer struct{ synced []int64 }

func (f *fakeSyncer) SyncNow(id int64) bool { f.synced = append(f.synced, id); return true }
func (f *fakeSyncer) Queued(id int64) bool  { return false }

type nopEnqueuer struct{}

func (nopEnqueuer) Enqueue(int64) {}

func call(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rr
}

func TestWatchesAPIAndSearchFromDB(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	sy := &fakeSyncer{}
	s := &Server{DB: d, Platforms: []string{"tiktok", "facebook"}, Syncer: sy, Downloads: nopEnqueuer{}}
	h := s.Handler()

	rr := call(t, h, "POST", "/api/watches", `{"platform":"tiktok","query":"#cat","sync_now":true}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rr.Code, rr.Body)
	}
	var wt db.Watch
	json.Unmarshal(rr.Body.Bytes(), &wt)
	if wt.IntervalMinutes != 360 || wt.MaxItems != 30 || !wt.Enabled || len(sy.synced) != 1 {
		t.Fatalf("defaults / sync now: %+v %v", wt, sy.synced)
	}
	if rr := call(t, h, "POST", "/api/watches", `{"platform":"tiktok","query":"#CAT"}`); rr.Code != http.StatusConflict {
		t.Fatalf("duplicate: %d", rr.Code)
	}
	for _, bad := range []string{`{"platform":"x","query":"a"}`, `{"platform":"tiktok","query":" "}`, `{"platform":"tiktok","query":"a","interval_minutes":5}`,
		`{"platform":"tiktok","query":"a","auto_media":"gif"}`, `{"platform":"tiktok","query":"a","auto_max_age_days":-1}`} {
		if rr := call(t, h, "POST", "/api/watches", bad); rr.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, rr.Code)
		}
	}
	id := strconv.FormatInt(wt.ID, 10)
	if rr := call(t, h, "PATCH", "/api/watches/"+id, `{"enabled":false,"interval_minutes":120}`); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"enabled":false`) {
		t.Fatalf("patch: %d %s", rr.Code, rr.Body)
	}
	rr = call(t, h, "PATCH", "/api/watches/"+id, `{"auto_download":true,"auto_media":"video","auto_max_age_days":3}`)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"auto_media":"video","auto_max_age_days":3`) {
		t.Fatalf("patch auto rules: %d %s", rr.Code, rr.Body)
	}
	if rr := call(t, h, "PATCH", "/api/watches/"+id, `{"auto_media":"gif"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad auto_media: %d", rr.Code)
	}
	if wt.AutoMedia != db.AutoMediaAll || wt.AutoMaxAgeDays != 0 {
		t.Fatalf("auto rule defaults: %+v", wt)
	}
	if rr := call(t, h, "POST", "/api/watches/"+id+"/sync", ""); rr.Code != http.StatusAccepted || len(sy.synced) != 2 {
		t.Fatalf("sync: %d", rr.Code)
	}

	// search reads only the database
	d.UpsertItems(ctx, []db.Item{{Platform: "tiktok", ExternalID: "1", URL: "u", MediaType: "video", Hashtags: []string{"cat"}, PostedAt: time.Now()}})
	rr = call(t, h, "GET", "/api/items?q=%23cat&platform=tiktok", "")
	var res struct {
		Items []db.Item `json:"items"`
		Watch *db.Watch `json:"watch"`
	}
	json.Unmarshal(rr.Body.Bytes(), &res)
	if len(res.Items) != 1 || res.Watch == nil || res.Watch.ID != wt.ID {
		t.Fatalf("items: %s", rr.Body)
	}
	rr = call(t, h, "GET", "/api/items?q=%23dog&platform=tiktok", "")
	res.Watch = nil
	json.Unmarshal(rr.Body.Bytes(), &res)
	if len(res.Items) != 0 || res.Watch != nil {
		t.Fatalf("unknown query: %s", rr.Body)
	}

	if rr := call(t, h, "GET", "/api/watches", ""); !strings.Contains(rr.Body.String(), `"query":"#cat"`) {
		t.Fatalf("list: %s", rr.Body)
	}
	if rr := call(t, h, "GET", "/api/watches/"+id+"/runs", ""); rr.Code != 200 {
		t.Fatalf("runs: %d", rr.Code)
	}
	if rr := call(t, h, "POST", "/api/items/1/save", ""); rr.Code != http.StatusAccepted {
		t.Fatalf("save: %d %s", rr.Code, rr.Body)
	}
	if rr := call(t, h, "POST", "/api/items/999/save", ""); rr.Code != http.StatusNotFound {
		t.Fatalf("save unknown: %d", rr.Code)
	}
	if rr := call(t, h, "DELETE", "/api/watches/"+id, ""); rr.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rr.Code)
	}
	if rr := call(t, h, "GET", "/", ""); rr.Code != 200 {
		t.Fatalf("index: %d", rr.Code)
	}
}

func TestWatchAllPlatforms(t *testing.T) {
	d := dbtest.New(t)
	sy := &fakeSyncer{}
	s := &Server{DB: d, Platforms: []string{"tiktok", "facebook"}, Syncer: sy, Downloads: nopEnqueuer{}}
	h := s.Handler()

	// facebook already followed: only tiktok is added, facebook keeps its settings
	if rr := call(t, h, "POST", "/api/watches", `{"platform":"facebook","query":"#cat","interval_minutes":720}`); rr.Code != http.StatusCreated {
		t.Fatalf("single: %d %s", rr.Code, rr.Body)
	}
	rr := call(t, h, "POST", "/api/watches", `{"query":"#Cat","sync_now":true}`)
	var res struct{ Watches []db.Watch }
	json.Unmarshal(rr.Body.Bytes(), &res)
	if rr.Code != http.StatusCreated || len(res.Watches) != 1 || res.Watches[0].Platform != "tiktok" || len(sy.synced) != 1 {
		t.Fatalf("all: %d %s", rr.Code, rr.Body)
	}
	if rr := call(t, h, "POST", "/api/watches", `{"platforms":["tiktok","facebook"],"query":"#cat"}`); rr.Code != http.StatusConflict {
		t.Fatalf("all followed already: %d", rr.Code)
	}
	if rr := call(t, h, "POST", "/api/watches", `{"platforms":["tiktok","x"],"query":"#dog"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("unknown platform: %d", rr.Code)
	}

	// searching all platforms lists the watches of the query
	rr = call(t, h, "GET", "/api/items?q=%23CAT", "")
	res.Watches = nil
	json.Unmarshal(rr.Body.Bytes(), &res)
	if len(res.Watches) != 2 || res.Watches[0].Platform != "facebook" || res.Watches[0].IntervalMinutes != 720 {
		t.Fatalf("items watches: %s", rr.Body)
	}
}

func TestHashtagOnlyPlatform(t *testing.T) {
	d := dbtest.New(t)
	s := &Server{DB: d, Platforms: []string{"tiktok", "instagram"}, HashtagOnly: []string{"instagram"}, Syncer: &fakeSyncer{}, Downloads: nopEnqueuer{}}
	h := s.Handler()
	if rr := call(t, h, "POST", "/api/watches", `{"platform":"instagram","query":"cute cats"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("words on instagram: %d", rr.Code)
	}
	// following words on all platforms skips instagram
	rr := call(t, h, "POST", "/api/watches", `{"query":"cute cats"}`)
	if rr.Code != http.StatusCreated || strings.Contains(rr.Body.String(), "instagram") {
		t.Fatalf("all, words: %d %s", rr.Code, rr.Body)
	}
	rr = call(t, h, "POST", "/api/watches", `{"query":"#cat"}`)
	if rr.Code != http.StatusCreated || !strings.Contains(rr.Body.String(), `"platform":"instagram"`) {
		t.Fatalf("all, hashtag: %d %s", rr.Code, rr.Body)
	}
}

func TestSyncPlatformSwitchedOff(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	sy := &fakeSyncer{}
	s := &Server{DB: d, Platforms: []string{"tiktok", "facebook"}, SyncPlatforms: []string{"tiktok"}, Syncer: sy, Downloads: nopEnqueuer{}}
	h := s.Handler()
	if rr := call(t, h, "GET", "/api/config", ""); !strings.Contains(rr.Body.String(), `"sync_platforms":["tiktok"]`) {
		t.Fatalf("config: %s", rr.Body)
	}
	if rr := call(t, h, "POST", "/api/watches", `{"platform":"facebook","query":"cat"}`); rr.Code != http.StatusConflict {
		t.Fatalf("create on off platform: %d", rr.Code)
	}
	// a watch made while Apify was on stays, but cannot sync
	wt, _ := d.CreateWatch(ctx, db.Watch{Platform: "facebook", Query: "cat", IntervalMinutes: 60, MaxItems: 5, Enabled: true})
	if rr := call(t, h, "POST", "/api/watches/"+strconv.FormatInt(wt.ID, 10)+"/sync", ""); rr.Code != http.StatusConflict || len(sy.synced) != 0 {
		t.Fatalf("sync on off platform: %d %v", rr.Code, sy.synced)
	}
	// stored Facebook items are still searchable
	if rr := call(t, h, "GET", "/api/items?platform=facebook", ""); rr.Code != 200 {
		t.Fatalf("search: %d", rr.Code)
	}
}

func TestThumb(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	dir := t.TempDir()
	s := &Server{DB: d, ThumbDir: dir}
	h := s.Handler()
	ids, _, _ := d.UpsertItems(ctx, []db.Item{
		{Platform: "tiktok", ExternalID: "1", URL: "u", MediaType: "video", ThumbURL: "https://cdn/1.jpg"},
		{Platform: "tiktok", ExternalID: "2", URL: "u", MediaType: "video"},
	})
	if rr := call(t, h, "GET", "/api/items/"+strconv.FormatInt(ids[0], 10)+"/thumb", ""); rr.Code != http.StatusFound || rr.Header().Get("Location") != "https://cdn/1.jpg" {
		t.Fatalf("redirect to remote cover: %d", rr.Code)
	}
	local := filepath.Join(dir, "tiktok", "1.img")
	os.MkdirAll(filepath.Dir(local), 0o755)
	os.WriteFile(local, []byte("jpeg"), 0o644)
	d.SetThumbPath(ctx, ids[0], local)
	if rr := call(t, h, "GET", "/api/items/"+strconv.FormatInt(ids[0], 10)+"/thumb", ""); rr.Code != 200 || rr.Body.String() != "jpeg" {
		t.Fatalf("local cover: %d", rr.Code)
	}
	if rr := call(t, h, "GET", "/api/items/"+strconv.FormatInt(ids[1], 10)+"/thumb", ""); rr.Code != http.StatusNotFound {
		t.Fatalf("no cover: %d", rr.Code)
	}
}

func TestWithin(t *testing.T) {
	for _, c := range []struct {
		path string
		want bool
	}{
		{"/dl/tiktok/a.mp4", true},
		{"/dl", true},
		{"/dl/../etc/passwd", false},
		{"/dlx/a.mp4", false},
		{"/etc/passwd", false},
	} {
		if got := within("/dl", c.path); got != c.want {
			t.Errorf("within(/dl, %s) = %v", c.path, got)
		}
	}
}

func TestServeSavedFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	d := dbtest.New(t)
	ids, _, _ := d.UpsertItems(ctx, []db.Item{{Platform: "tiktok", ExternalID: "1", URL: "u", MediaType: "video"}})
	sv, _, _ := d.QueueSave(ctx, ids[0])
	s := &Server{DB: d, DownloadDir: dir}
	h := s.Handler()

	get := func(path string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", path, nil))
		return rr
	}
	base := "/api/saves/" + strconv.FormatInt(sv.ID, 10) + "/files"
	if rr := get(base); rr.Code != http.StatusNotFound {
		t.Fatalf("queued save must have no files, got %d", rr.Code)
	}

	// a file outside the download dir must never be served
	outside := filepath.Join(t.TempDir(), "secret.mp4")
	os.WriteFile(outside, []byte("secret"), 0o644)
	d.UpdateSave(ctx, sv.ID, db.StatusDone, outside, "")
	if rr := get(base + "/0"); rr.Code != http.StatusForbidden {
		t.Fatalf("outside file: got %d", rr.Code)
	}

	video := filepath.Join(dir, "tiktok", "a_1.mp4")
	os.MkdirAll(filepath.Dir(video), 0o755)
	os.WriteFile(video, []byte("fake-mp4"), 0o644)
	d.UpdateSave(ctx, sv.ID, db.StatusDone, video, "")
	rr := get(base)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"kind":"video"`) {
		t.Fatalf("list: %d %s", rr.Code, rr.Body)
	}
	if rr := get(base + "/0"); rr.Code != 200 || rr.Body.String() != "fake-mp4" {
		t.Fatalf("serve: %d %q", rr.Code, rr.Body)
	}
	if rr := get(base + "/1"); rr.Code != http.StatusNotFound {
		t.Fatalf("out of range: %d", rr.Code)
	}

	// image post saved as a folder of files
	folder := filepath.Join(dir, "tiktok", "b_2")
	os.MkdirAll(folder, 0o755)
	os.WriteFile(filepath.Join(folder, "2.jpg"), []byte("img2"), 0o644)
	os.WriteFile(filepath.Join(folder, "1.jpg"), []byte("img1"), 0o644)
	d.UpdateSave(ctx, sv.ID, db.StatusDone, folder, "")
	if rr := get(base + "/0"); rr.Body.String() != "img1" {
		t.Fatalf("folder first file: %q", rr.Body)
	}
}

func TestSplitDupAPI(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	h := (&Server{DB: d, Platforms: []string{"tiktok", "instagram"}, Syncer: &fakeSyncer{}, Downloads: nopEnqueuer{}}).Handler()
	now := time.Now()
	ids, _, err := d.UpsertItems(ctx, []db.Item{
		{Platform: "tiktok", ExternalID: "1", URL: "https://t/1", MediaType: "video", PostedAt: now},
		{Platform: "instagram", ExternalID: "2", URL: "https://i/2", MediaType: "video", PostedAt: now},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.MarkDupChecked(ctx, ids[1], ids[0]); err != nil {
		t.Fatal(err)
	}
	var res struct{ Items []db.Item }
	json.Unmarshal(call(t, h, "GET", "/api/items", "").Body.Bytes(), &res)
	if len(res.Items) != 1 || len(res.Items[0].AlsoOn) != 1 {
		t.Fatalf("merged: %+v", res.Items)
	}
	json.Unmarshal(call(t, h, "GET", "/api/items?dups=split", "").Body.Bytes(), &res)
	if len(res.Items) != 2 {
		t.Fatalf("split view: %+v", res.Items)
	}
	if rr := call(t, h, "POST", "/api/items/"+strconv.FormatInt(ids[1], 10)+"/split", ""); rr.Code != http.StatusNoContent {
		t.Fatalf("split: %d %s", rr.Code, rr.Body)
	}
	if rr := call(t, h, "POST", "/api/items/999999/split", ""); rr.Code != http.StatusNotFound {
		t.Fatalf("missing: %d", rr.Code)
	}
	json.Unmarshal(call(t, h, "GET", "/api/items", "").Body.Bytes(), &res)
	if len(res.Items) != 2 {
		t.Fatalf("after split: %+v", res.Items)
	}
}

type fakeToken struct{ st sources.TokenStatus }

func (f fakeToken) Status() sources.TokenStatus { return f.st }

func TestConfigInstagramToken(t *testing.T) {
	s := &Server{Platforms: []string{"instagram"}}
	if rr := call(t, s.Handler(), "GET", "/api/config", ""); strings.Contains(rr.Body.String(), "instagram_token") {
		t.Fatalf("no token status when Instagram is off: %s", rr.Body)
	}
	s.InstagramToken = fakeToken{sources.TokenStatus{State: sources.TokenWarn, Message: "หมดใน 5 วัน"}}
	if rr := call(t, s.Handler(), "GET", "/api/config", ""); !strings.Contains(rr.Body.String(), `"instagram_token":{"state":"warn"`) {
		t.Fatalf("config: %s", rr.Body)
	}
}
