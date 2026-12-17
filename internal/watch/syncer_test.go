package watch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
	"github.com/taoskydrunk/4pmsave/internal/db/dbtest"
	"github.com/taoskydrunk/4pmsave/internal/sources"
)

type fakeSource struct {
	mu    sync.Mutex
	items []db.Item
	err   error
	calls []string
}

func (f *fakeSource) Platform() string { return "tiktok" }
func (f *fakeSource) Search(ctx context.Context, q string, limit int) ([]db.Item, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, q)
	if len(f.items) > limit {
		return f.items[:limit], f.err
	}
	return f.items, f.err
}

type recorder struct {
	mu  sync.Mutex
	ids []int64
}

func (r *recorder) Enqueue(id int64) { r.mu.Lock(); r.ids = append(r.ids, id); r.mu.Unlock() }

func TestRunStoresItemsThumbsAndAutoDownloads(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	img := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write([]byte("jpg"))
	}))
	defer img.Close()

	src := &fakeSource{items: []db.Item{
		{Platform: "tiktok", ExternalID: "1", URL: "https://www.tiktok.com/@a/video/1", MediaType: "video", ThumbURL: img.URL + "/1.jpg", PostedAt: time.Now()},
		{Platform: "tiktok", ExternalID: "2", URL: "https://www.tiktok.com/@a/video/2", MediaType: "video", PostedAt: time.Now()},
	}}
	rec := &recorder{}
	s := New(d, map[string]sources.Source{"tiktok": src}, rec, t.TempDir())
	w, _ := d.CreateWatch(ctx, db.Watch{Platform: "tiktok", Query: "#cat", IntervalMinutes: 60, MaxItems: 10, Enabled: true, AutoDownload: true})

	res, err := s.Run(ctx, w.ID)
	if err != nil || res.Found != 2 || res.New != 2 {
		t.Fatalf("run: %+v %v", res, err)
	}
	items, _ := d.Items(ctx, db.ItemFilter{WatchID: w.ID})
	if len(items) != 2 {
		t.Fatalf("items: %d", len(items))
	}
	var withThumb int
	for _, it := range items {
		if it.HasThumb {
			withThumb++
			if b, _ := os.ReadFile(it.ThumbPath); string(b) != "jpg" {
				t.Errorf("thumb content %q", b)
			}
		}
	}
	if withThumb != 1 {
		t.Errorf("one item has a cover, got %d local thumbs", withThumb)
	}
	if len(rec.ids) != 2 {
		t.Errorf("auto download queued %d", len(rec.ids))
	}

	// second run: nothing new, and saves are not queued twice
	res, _ = s.Run(ctx, w.ID)
	if res.Found != 2 || res.New != 0 || len(rec.ids) != 2 {
		t.Fatalf("second run: %+v queued=%d", res, len(rec.ids))
	}

	// a failing source is recorded on the watch
	src.err = errors.New("captcha")
	src.items = nil
	if _, err := s.Run(ctx, w.ID); err == nil {
		t.Fatal("want error")
	}
	w, _ = d.GetWatch(ctx, w.ID)
	if w.LastStatus != "failed" || w.LastError != "captcha" || w.ItemCount != 2 {
		t.Fatalf("after failure: %+v", w)
	}
}

func TestSchedulerRunsDueWatchesOneAtATime(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := dbtest.New(t)
	src := &fakeSource{items: []db.Item{{Platform: "tiktok", ExternalID: "1", URL: "u", MediaType: "video"}}}
	s := New(d, map[string]sources.Source{"tiktok": src}, nil, "")
	s.Tick = 50 * time.Millisecond
	s.Gap = func() time.Duration { return 10 * time.Millisecond }
	a, _ := d.CreateWatch(ctx, db.Watch{Platform: "tiktok", Query: "#a", IntervalMinutes: 60, MaxItems: 5, Enabled: true})
	d.CreateWatch(ctx, db.Watch{Platform: "tiktok", Query: "#b", IntervalMinutes: 60, MaxItems: 5, Enabled: false})
	c, _ := d.CreateWatch(ctx, db.Watch{Platform: "tiktok", Query: "#c", IntervalMinutes: 60, MaxItems: 5, Enabled: true})

	if err := s.Start(ctx, true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		wa, _ := d.GetWatch(ctx, a.ID)
		wc, _ := d.GetWatch(ctx, c.ID)
		if wa.LastStatus == "ok" && wc.LastStatus == "ok" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond) // more ticks must not re-run them: next run is ~1h away
	src.mu.Lock()
	calls := append([]string(nil), src.calls...)
	src.mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("want #a and #c synced once each (disabled #b skipped), got %v", calls)
	}
	if !s.SyncNow(a.ID) || s.SyncNow(a.ID) {
		t.Fatal("SyncNow queues once until the run starts")
	}
}

// Instagram hashtag search gives videos without a cover: grab a frame with ffmpeg,
// also for items synced before (re-sync fills the missing cover).
func TestRunMakesVideoCoverWithFFmpeg(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	ctx := context.Background()
	d := dbtest.New(t)
	mp4 := filepath.Join(t.TempDir(), "v.mp4")
	if out, err := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=320x568:rate=10:duration=2",
		"-pix_fmt", "yuv420p", mp4).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot make a test video: %v %s", err, out)
	}
	video := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, mp4) }))
	defer video.Close()

	src := &fakeSource{items: []db.Item{
		{Platform: "instagram", ExternalID: "9", URL: "https://www.instagram.com/p/x/", MediaType: "video", MediaURLs: []string{video.URL + "/v.mp4"}, PostedAt: time.Now()},
	}}
	s := New(d, map[string]sources.Source{"instagram": src}, nil, t.TempDir())
	w, _ := d.CreateWatch(ctx, db.Watch{Platform: "instagram", Query: "#cat", IntervalMinutes: 60, MaxItems: 10, Enabled: true})

	// first sync without ffmpeg: no cover, like items synced before this fix
	if _, err := s.Run(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	if items, _ := d.Items(ctx, db.ItemFilter{WatchID: w.ID}); len(items) != 1 || items[0].HasThumb {
		t.Fatalf("items before: %+v", items)
	}
	s.FFmpeg = ff
	if _, err := s.Run(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	items, _ := d.Items(ctx, db.ItemFilter{WatchID: w.ID})
	if len(items) != 1 || !items[0].HasThumb {
		t.Fatalf("no cover after re-sync: %+v", items)
	}
	b, _ := os.ReadFile(items[0].ThumbPath)
	if len(b) < 3 || b[0] != 0xFF || b[1] != 0xD8 {
		t.Errorf("cover is not a JPEG (%d bytes)", len(b))
	}
}

func TestAutoDownloadRules(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	now := time.Now()
	src := &fakeSource{items: []db.Item{
		{Platform: "tiktok", ExternalID: "new-video", URL: "u1", MediaType: "video", PostedAt: now.Add(-time.Hour)},
		{Platform: "tiktok", ExternalID: "old-video", URL: "u2", MediaType: "video", PostedAt: now.AddDate(0, 0, -30)},
		{Platform: "tiktok", ExternalID: "new-image", URL: "u3", MediaType: "image", PostedAt: now.Add(-time.Hour)},
		{Platform: "tiktok", ExternalID: "undated-video", URL: "u4", MediaType: "video"},
	}}
	rec := &recorder{}
	s := New(d, map[string]sources.Source{"tiktok": src}, rec, "")
	w, err := d.CreateWatch(ctx, db.Watch{Platform: "tiktok", Query: "#cat", IntervalMinutes: 60, MaxItems: 10, Enabled: true,
		AutoDownload: true, AutoMedia: db.AutoMediaVideo, AutoMaxAgeDays: 7})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Run(ctx, w.ID)
	if err != nil || res.Found != 4 || res.AutoQueued != 2 || len(rec.ids) != 2 {
		t.Fatalf("want new + undated videos only: %+v queued=%d %v", res, len(rec.ids), err)
	}
	if runs, _ := d.ListRuns(ctx, w.ID, 1); len(runs) != 1 || runs[0].AutoQueued != 2 {
		t.Fatalf("run should record 2 auto downloads: %+v", runs)
	}

	// widening the rules picks up the rest on the next sync, without queueing twice
	all, anyAge := db.AutoMediaAll, 0
	if _, err := d.UpdateWatch(ctx, w.ID, db.WatchUpdate{AutoMedia: &all, AutoMaxAgeDays: &anyAge}); err != nil {
		t.Fatal(err)
	}
	if res, _ = s.Run(ctx, w.ID); res.AutoQueued != 2 || len(rec.ids) != 4 {
		t.Fatalf("after widening: %+v queued=%d", res, len(rec.ids))
	}

	// switched off: nothing is queued
	off := false
	d.UpdateWatch(ctx, w.ID, db.WatchUpdate{AutoDownload: &off})
	src.items = append(src.items, db.Item{Platform: "tiktok", ExternalID: "later", URL: "u5", MediaType: "video", PostedAt: now})
	if res, _ = s.Run(ctx, w.ID); res.AutoQueued != 0 || len(rec.ids) != 4 {
		t.Fatalf("auto download off: %+v queued=%d", res, len(rec.ids))
	}
}
