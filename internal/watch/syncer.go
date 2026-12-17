// Package watch syncs followed hashtags and searches into the database, on a
// schedule or on demand.
package watch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
	"github.com/taoskydrunk/4pmsave/internal/sources"
)

// Enqueuer starts a save job; the download manager implements it.
type Enqueuer interface{ Enqueue(saveID int64) }

// Syncer runs one sync at a time: platforms rate-limit and a Chrome profile
// can only be used by one browser, so parallel syncs would only get blocked.
type Syncer struct {
	DB        *db.DB
	Sources   map[string]sources.Source
	Downloads Enqueuer
	ThumbDir  string
	FFmpeg    string // grabs a frame as the cover of videos that come without one (Instagram); "" = off
	HTTP      *http.Client
	Tick      time.Duration        // how often to look for due watches
	Gap       func() time.Duration // pause between two syncs

	mu     sync.Mutex
	queued map[int64]bool
	queue  chan int64
}

func New(d *db.DB, srcs map[string]sources.Source, dl Enqueuer, thumbDir string) *Syncer {
	return &Syncer{
		DB: d, Sources: srcs, Downloads: dl, ThumbDir: thumbDir,
		HTTP:   &http.Client{Timeout: 30 * time.Second},
		Tick:   time.Minute,
		Gap:    func() time.Duration { return time.Duration(5+rand.IntN(25)) * time.Second },
		queued: map[int64]bool{},
		queue:  make(chan int64, 1024),
	}
}

// Start recovers from a crash, then syncs due watches (including those missed
// while the app was closed) and anything requested with SyncNow.
func (s *Syncer) Start(ctx context.Context, schedule bool) error {
	if err := s.DB.ResetRunning(ctx); err != nil {
		return err
	}
	go s.worker(ctx)
	if schedule {
		go s.scheduler(ctx)
	}
	return nil
}

// SyncNow queues a watch; it reports false if it is already queued.
func (s *Syncer) SyncNow(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.queued[id] {
		return false
	}
	s.queued[id] = true
	select {
	case s.queue <- id:
		return true
	default:
		delete(s.queued, id)
		return false
	}
}

// Queued reports whether a watch is waiting for its turn.
func (s *Syncer) Queued(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queued[id]
}

func (s *Syncer) scheduler(ctx context.Context) {
	t := time.NewTicker(s.Tick)
	defer t.Stop()
	for {
		// watches on a switched-off platform wait, untouched, until it is back
		ids, err := s.DB.DueWatches(ctx, time.Now(), slices.Collect(maps.Keys(s.Sources)))
		if err != nil && ctx.Err() == nil {
			log.Printf("scheduler: %v", err)
		}
		for _, id := range ids {
			s.SyncNow(id)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Syncer) worker(ctx context.Context) {
	if err := s.Dedupe(ctx); err != nil && ctx.Err() == nil {
		log.Printf("dedupe: %v", err)
	}
	var lastPlatform string
	var lastEnd time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-s.queue:
			// back-to-back runs on the same platform look like a bot; other
			// platforms do not see each other, so they need no pause
			platform := ""
			if w, err := s.DB.GetWatch(ctx, id); err == nil {
				platform = w.Platform
			}
			if platform == lastPlatform {
				if wait := s.Gap() - time.Since(lastEnd); wait > 0 {
					select {
					case <-time.After(wait):
					case <-ctx.Done():
						return
					}
				}
			}
			res, err := s.Run(ctx, id)
			lastPlatform, lastEnd = platform, time.Now()
			s.mu.Lock()
			delete(s.queued, id)
			s.mu.Unlock()
			if err != nil {
				log.Printf("sync watch %d: %v", id, err)
			} else {
				log.Printf("sync watch %d: found %d, new %d, auto-download %d", id, res.Found, res.New, res.AutoQueued)
			}
		}
	}
}

type Result struct{ Found, New, AutoQueued int }

// Run syncs one watch now and records the run.
func (s *Syncer) Run(ctx context.Context, id int64) (Result, error) {
	w, err := s.DB.GetWatch(ctx, id)
	if err != nil {
		return Result{}, err
	}
	src, ok := s.Sources[w.Platform]
	if !ok {
		return Result{}, fmt.Errorf("no source for %s", w.Platform)
	}
	runID, err := s.DB.StartRun(ctx, id)
	if errors.Is(err, db.ErrDuplicate) {
		return Result{}, nil // already running
	}
	if err != nil {
		return Result{}, err
	}
	found, searchErr := src.Search(ctx, w.Query, w.MaxItems)
	var ids []int64
	var inserted []bool
	if len(found) > 0 {
		ids, inserted, err = s.DB.UpsertItems(ctx, found)
		if err != nil {
			searchErr = errors.Join(searchErr, err)
		}
	}
	// a context cancelled by shutdown must still close the run
	newCount, err := s.DB.FinishRun(context.WithoutCancel(ctx), runID, id, ids, searchErr)
	if err != nil {
		return Result{}, err
	}
	// downloads go first: Instagram media links expire within days, covers can wait
	queued := s.autoDownload(ctx, w, ids, found)
	if queued > 0 {
		if err := s.DB.SetRunAutoQueued(context.WithoutCancel(ctx), runID, queued); err != nil {
			log.Printf("sync watch %d: %v", id, err)
		}
	}
	var noThumb map[int64]bool
	if s.FFmpeg != "" && s.ThumbDir != "" && len(ids) > 0 {
		if noThumb, err = s.DB.MissingThumbs(ctx, ids); err != nil {
			log.Printf("thumbs: %v", err)
		}
	}
	for i, itemID := range ids {
		switch it := found[i]; {
		case inserted[i] && it.ThumbURL != "":
			s.saveThumb(ctx, itemID, it)
		case it.ThumbURL == "" && it.MediaType == "video" && len(it.MediaURLs) > 0 && noThumb[itemID]:
			// also covers items synced before this existed, while the video link still works
			s.saveVideoFrame(ctx, itemID, it)
		}
	}
	if err := s.Dedupe(ctx); err != nil {
		log.Printf("dedupe: %v", err)
	}
	return Result{Found: len(ids), New: newCount, AutoQueued: queued}, searchErr
}

// autoDownload queues the found items that match the watch's rules and returns
// how many jobs it started. Saves that are done or in progress are left alone;
// failed ones are retried, since a sync brings fresh media links.
func (s *Syncer) autoDownload(ctx context.Context, w db.Watch, ids []int64, found []db.Item) int {
	if !w.AutoDownload || s.Downloads == nil {
		return 0
	}
	now := time.Now()
	n := 0
	for i, itemID := range ids {
		if !w.WantsAuto(found[i], now) {
			continue
		}
		sv, queued, err := s.DB.QueueSave(ctx, itemID)
		if err != nil {
			log.Printf("auto download item %d: %v", itemID, err)
			continue
		}
		if queued {
			s.Downloads.Enqueue(sv.ID)
			n++
		}
	}
	return n
}

// saveThumb keeps a local copy of the cover, because platform links expire.
func (s *Syncer) saveThumb(ctx context.Context, itemID int64, it db.Item) {
	if s.ThumbDir == "" {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, it.ThumbURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36")
	if u, err := url.Parse(it.URL); err == nil && u.Host != "" {
		req.Header.Set("Referer", u.Scheme+"://"+u.Host+"/")
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "image/") {
		return
	}
	dir := filepath.Join(s.ThumbDir, it.Platform)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	path := filepath.Join(dir, safeName(it.ExternalID)+".img")
	f, err := os.Create(path)
	if err != nil {
		return
	}
	_, err = io.Copy(f, io.LimitReader(resp.Body, 5<<20))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		return
	}
	if err := s.DB.SetThumbPath(ctx, itemID, path); err != nil {
		log.Printf("thumb %d: %v", itemID, err)
	}
}

// saveVideoFrame makes a cover from a frame of the video, for sources that give
// only the video file (Instagram hashtag search has no thumbnail_url).
func (s *Syncer) saveVideoFrame(ctx context.Context, itemID int64, it db.Item) {
	dir := filepath.Join(s.ThumbDir, it.Platform)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	path := filepath.Join(dir, safeName(it.ExternalID)+".jpg")
	// 1s in skips black fade-ins; very short clips fall back to the first frame
	for _, at := range []string{"1", "0"} {
		c, cancel := context.WithTimeout(ctx, 45*time.Second)
		err := exec.CommandContext(c, s.FFmpeg, "-hide_banner", "-loglevel", "error", "-nostdin",
			"-ss", at, "-i", it.MediaURLs[0], "-frames:v", "1", "-vf", "scale=480:-2", "-q:v", "4",
			"-f", "image2", "-y", path).Run()
		cancel()
		if fi, serr := os.Stat(path); err == nil && serr == nil && fi.Size() > 0 {
			if err := s.DB.SetThumbPath(ctx, itemID, path); err != nil {
				log.Printf("thumb %d: %v", itemID, err)
			}
			return
		}
	}
	os.Remove(path)
	log.Printf("thumb %d: ffmpeg could not grab a frame from the video", itemID)
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' || r == '.' || r < 32 {
			return '_'
		}
		return r
	}, s)
}
