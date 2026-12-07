// Package downloader runs save jobs: it fetches media with yt-dlp (video)
// or gallery-dl (image posts) into the local download folder.
package downloader

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

type Runner func(ctx context.Context, name string, args ...string) (stdout, stderr []byte, err error)

func execRunner(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	return out.Bytes(), errb.Bytes(), err
}

type Manager struct {
	DB        *db.DB
	Dir       string
	YtDlp     string
	GalleryDl string
	Timeout   time.Duration
	Run       Runner
	jobs      chan int64
}

func New(d *db.DB, dir, ytdlp, gallerydl string) *Manager {
	return &Manager{DB: d, Dir: dir, YtDlp: ytdlp, GalleryDl: gallerydl, Timeout: 15 * time.Minute, Run: execRunner, jobs: make(chan int64, 1024)}
}

// Start launches n workers and re-queues jobs left over from a previous run.
func (m *Manager) Start(ctx context.Context, n int) error {
	for i := 0; i < n; i++ {
		go m.worker(ctx)
	}
	ids, err := m.DB.PendingSaves(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		m.Enqueue(id)
	}
	return nil
}

func (m *Manager) Enqueue(saveID int64) {
	go func() { m.jobs <- saveID }()
}

func (m *Manager) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-m.jobs:
			if err := m.process(ctx, id); err != nil {
				log.Printf("save %d: %v", id, err)
			}
		}
	}
}

func (m *Manager) process(ctx context.Context, saveID int64) error {
	s, err := m.DB.GetSave(ctx, saveID)
	if err != nil {
		return err
	}
	if s.Status != db.StatusQueued {
		return nil
	}
	item, err := m.DB.GetItem(ctx, s.ItemID)
	if err != nil {
		return err
	}
	if err := m.DB.UpdateSave(ctx, saveID, db.StatusDownloading, "", ""); err != nil {
		return err
	}
	path, derr := m.download(ctx, item)
	if derr != nil {
		return m.DB.UpdateSave(ctx, saveID, db.StatusFailed, "", derr.Error())
	}
	return m.DB.UpdateSave(ctx, saveID, db.StatusDone, path, "")
}

func (m *Manager) download(ctx context.Context, it db.Item) (string, error) {
	dir := filepath.Join(m.Dir, it.Platform)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, m.Timeout)
	defer cancel()

	if it.MediaType == "image" {
		out, errb, err := m.Run(ctx, m.GalleryDl, "-D", filepath.Join(dir, safe(it.Author)+"_"+it.ExternalID), it.URL)
		if err != nil {
			return "", toolErr("gallery-dl", err, errb)
		}
		_ = out
		return filepath.Join(dir, safe(it.Author)+"_"+it.ExternalID), nil // folder: an image post can hold several files
	}

	tmpl := filepath.Join(dir, "%(uploader|unknown)s_%(id)s.%(ext)s")
	out, errb, err := m.Run(ctx, m.YtDlp, "--no-progress", "--no-simulate", "--restrict-filenames",
		"-o", tmpl, "--print", "after_move:filepath", it.URL)
	if err != nil {
		return "", toolErr("yt-dlp", err, errb)
	}
	return lastPath(out, dir), nil
}

func toolErr(tool string, err error, stderr []byte) error {
	if ee, ok := err.(*exec.Error); ok && ee.Err == exec.ErrNotFound {
		return fmt.Errorf("%s not found: install it first (see README)", tool)
	}
	msg := strings.TrimSpace(string(stderr))
	if i := strings.LastIndex(msg, "ERROR:"); i >= 0 {
		msg = msg[i:]
	}
	if len(msg) > 400 {
		msg = msg[len(msg)-400:]
	}
	if msg == "" {
		return fmt.Errorf("%s: %v", tool, err)
	}
	return fmt.Errorf("%s: %v: %s", tool, err, msg)
}

// lastPath returns the last non-empty output line that looks like a path, or fallback.
func lastPath(out []byte, fallback string) string {
	path := ""
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "# "))
		if filepath.IsAbs(line) {
			path = line
		}
	}
	if path == "" {
		return fallback
	}
	return path
}

func safe(s string) string {
	if s == "" {
		return "unknown"
	}
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' || r < 32 {
			return '_'
		}
		return r
	}, s)
}
