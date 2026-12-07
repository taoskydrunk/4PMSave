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
	"github.com/taoskydrunk/4pmsave/internal/downloader"
	"github.com/taoskydrunk/4pmsave/internal/sources"
)

type fakeSource struct{ calls int }

func (f *fakeSource) Platform() string { return "tiktok" }
func (f *fakeSource) Search(ctx context.Context, q string, limit int) ([]db.Item, error) {
	f.calls++
	return []db.Item{{Platform: "tiktok", ExternalID: "1", URL: "https://x/1", MediaType: "video", Hashtags: []string{"cat"}, PostedAt: time.Now()}}, nil
}

func TestSearchUsesCacheAndSaveQueues(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	src := &fakeSource{}
	dl := downloader.New(d, t.TempDir(), "yt-dlp", "gallery-dl")
	s := &Server{DB: d, Sources: map[string]sources.Source{"tiktok": src}, Downloads: dl, CacheTTL: time.Hour, SearchLimit: 10}
	h := s.Handler()

	var res struct {
		Items  []db.Item `json:"items"`
		Cached bool      `json:"cached"`
	}
	for i, wantCached := range []bool{false, true} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", "/api/search?q=%23Cat", nil))
		if rr.Code != 200 {
			t.Fatalf("search %d: %d %s", i, rr.Code, rr.Body)
		}
		json.Unmarshal(rr.Body.Bytes(), &res)
		if res.Cached != wantCached || len(res.Items) != 1 {
			t.Fatalf("search %d: %+v", i, res)
		}
	}
	if src.calls != 1 {
		t.Fatalf("source called %d times, want 1", src.calls)
	}

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("POST", "/api/items/1/save", nil))
	if rr.Code != http.StatusAccepted {
		t.Fatalf("save: %d %s", rr.Code, rr.Body)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/", nil))
	if rr.Code != 200 {
		t.Fatalf("index: %d", rr.Code)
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
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	items, _ := d.StoreSearch(ctx, "tiktok", "#a", []db.Item{{Platform: "tiktok", ExternalID: "1", URL: "u", MediaType: "video"}})
	sv, _, _ := d.QueueSave(ctx, items[0].ID)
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
