package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
