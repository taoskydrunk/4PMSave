package downloader

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
	"github.com/taoskydrunk/4pmsave/internal/db/dbtest"
)

func setup(t *testing.T) (*db.DB, int64) {
	t.Helper()
	d := dbtest.New(t)
	ids, _, err := d.UpsertItems(context.Background(), []db.Item{{Platform: "tiktok", ExternalID: "1", URL: "https://x/1", MediaType: "video", Author: "a", PostedAt: time.Now()}})
	if err != nil {
		t.Fatal(err)
	}
	return d, ids[0]
}

func TestProcessSuccessAndFailure(t *testing.T) {
	ctx := context.Background()
	d, itemID := setup(t)
	m := New(d, t.TempDir(), "yt-dlp", "gallery-dl")

	m.Run = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		return nil, []byte("ERROR: [TikTok] 1: blocked"), errors.New("exit status 1")
	}
	s, queued, err := d.QueueSave(ctx, itemID)
	if err != nil || !queued {
		t.Fatalf("queue: %v %v", queued, err)
	}
	if err := m.process(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	s, _ = d.GetSave(ctx, s.ID)
	if s.Status != db.StatusFailed || s.Error == "" {
		t.Fatalf("want failed with error, got %+v", s)
	}
	if lib, _ := d.Items(ctx, db.ItemFilter{Status: "saved"}); len(lib) != 0 {
		t.Fatalf("failed save must not appear in library, got %d", len(lib))
	}

	// queuing again while done/queued must not create a new job; failed may be retried
	m.Run = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		return []byte("/tmp/out/a_1.mp4\n"), nil, nil
	}
	s, queued, _ = d.QueueSave(ctx, itemID)
	if !queued {
		t.Fatal("failed save should be re-queued")
	}
	if err := m.process(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	s, _ = d.GetSave(ctx, s.ID)
	if s.Status != db.StatusDone || s.FilePath != "/tmp/out/a_1.mp4" {
		t.Fatalf("want done, got %+v", s)
	}
	if _, queued, _ = d.QueueSave(ctx, itemID); queued {
		t.Fatal("done save must not be re-queued")
	}

	lib, _ := d.Items(ctx, db.ItemFilter{Status: "saved"})
	if len(lib) != 1 || lib[0].Save == nil || lib[0].Save.Status != db.StatusDone {
		t.Fatalf("library saved filter: %+v", lib)
	}
}

func TestMissingTool(t *testing.T) {
	ctx := context.Background()
	d, itemID := setup(t)
	m := New(d, t.TempDir(), "definitely-not-installed-ytdlp", "gallery-dl")
	s, _, _ := d.QueueSave(ctx, itemID)
	m.process(ctx, s.ID)
	s, _ = d.GetSave(ctx, s.ID)
	if s.Status != db.StatusFailed || s.Error == "" {
		t.Fatalf("got %+v", s)
	}
	t.Log(s.Error)
}

func TestDirectImages(t *testing.T) {
	ctx := context.Background()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gone.jpg" {
			http.Error(w, "expired", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte("png:" + r.URL.Path))
	}))
	defer ts.Close()

	d := dbtest.New(t)
	ids, _, _ := d.UpsertItems(ctx, []db.Item{
		{Platform: "facebook", ExternalID: "1", URL: "https://fb/1", MediaType: "image", Author: "Page A", MediaURLs: []string{ts.URL + "/a.jpg", ts.URL + "/b.jpg"}},
		{Platform: "facebook", ExternalID: "2", URL: "https://fb/2", MediaType: "image", Author: "Page B", MediaURLs: []string{ts.URL + "/gone.jpg"}},
	})
	dir := t.TempDir()
	m := New(d, dir, "yt-dlp", "gallery-dl")
	m.Run = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		t.Fatalf("external tool must not run when direct links exist: %s", name)
		return nil, nil, nil
	}
	for _, id := range ids {
		s, _, _ := d.QueueSave(ctx, id)
		if err := m.process(ctx, s.ID); err != nil {
			t.Fatal(err)
		}
	}
	byID := map[string]db.Item{}
	lib, _ := d.Items(ctx, db.ItemFilter{})
	for _, it := range lib {
		byID[it.ExternalID] = it
	}
	ok := byID["1"].Save
	if ok == nil || ok.Status != db.StatusDone {
		t.Fatalf("item 1: %+v", ok)
	}
	b, err := os.ReadFile(filepath.Join(ok.FilePath, "02.png"))
	if err != nil || string(b) != "png:/b.jpg" {
		t.Fatalf("second image: %q %v", b, err)
	}
	if bad := byID["2"].Save; bad == nil || bad.Status != db.StatusFailed || !strings.Contains(bad.Error, "403") {
		t.Fatalf("item 2 should fail with 403: %+v", bad)
	}
}

func TestDirectVideo(t *testing.T) {
	ctx := context.Background()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.Write([]byte("mp4"))
	}))
	defer ts.Close()
	d := dbtest.New(t)
	ids, _, _ := d.UpsertItems(ctx, []db.Item{{Platform: "instagram", ExternalID: "9", URL: "https://www.instagram.com/reel/X/", MediaType: "video", MediaURLs: []string{ts.URL + "/v.mp4"}}})
	m := New(d, t.TempDir(), "yt-dlp", "gallery-dl")
	m.Run = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		t.Fatalf("yt-dlp must not run for a direct video link")
		return nil, nil, nil
	}
	s, _, _ := d.QueueSave(ctx, ids[0])
	if err := m.process(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := d.GetSave(ctx, s.ID)
	if b, err := os.ReadFile(filepath.Join(got.FilePath, "01.mp4")); err != nil || string(b) != "mp4" {
		t.Fatalf("video file: %q %v (%+v)", b, err, got)
	}
}
