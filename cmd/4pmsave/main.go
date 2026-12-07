// Command 4pmsave runs the local search-and-save web app.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/config"
	"github.com/taoskydrunk/4pmsave/internal/db"
	"github.com/taoskydrunk/4pmsave/internal/downloader"
	"github.com/taoskydrunk/4pmsave/internal/legacy"
	"github.com/taoskydrunk/4pmsave/internal/server"
	"github.com/taoskydrunk/4pmsave/internal/sources"
	"github.com/taoskydrunk/4pmsave/internal/watch"
)

func main() {
	if err := config.LoadDotEnv(".env"); err != nil {
		log.Fatalf(".env: %v", err)
	}
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	if !config.IsLoopback(cfg.Addr) {
		log.Printf("WARNING: ADDR=%s is reachable from other devices and there is no login yet", cfg.Addr)
	}
	if !cfg.ApifyEnabled {
		log.Printf("Apify: off (APIFY_ENABLED=false); searches use local Chrome only")
	} else if cfg.ApifyToken == "" && (cfg.TikTokSource == "apify" || cfg.FacebookSource == "apify") {
		log.Printf("WARNING: APIFY_TOKEN is empty; searches set to apify will fail")
	}
	for _, dir := range []string{cfg.DataDir, cfg.DownloadDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Fatal(err)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()

	// one-off: 4pmsave import-sqlite [path]  (data from v0.0.2 and earlier)
	if len(os.Args) > 1 && os.Args[1] == "import-sqlite" {
		path := filepath.Join(cfg.DataDir, "4pmsave.db")
		if len(os.Args) > 2 {
			path = os.Args[2]
		}
		st, err := legacy.ImportSQLite(ctx, path, store)
		if err != nil {
			log.Fatalf("import %s: %v", path, err)
		}
		log.Printf("imported %d items and %d saves from %s", st.Items, st.Saves, path)
		return
	}

	dl := downloader.New(store, cfg.DownloadDir, cfg.YtDlpPath, cfg.GalleryDlPath)
	if err := dl.Start(ctx, cfg.Workers); err != nil {
		log.Fatal(err)
	}
	// one Chrome profile for every site: logins live there, and the browser
	// serialises searches so two never use the profile at once
	browser := sources.NewBrowser(cfg.ChromePath, filepath.Join(cfg.DataDir, "chrome-profile"), cfg.BrowserHeadless)
	browser.DebugDir = filepath.Join(cfg.DataDir, "debug")
	apifyOK := cfg.ApifyEnabled && cfg.ApifyToken != ""

	tiktokApify := sources.NewTikTokApify(cfg.ApifyToken, cfg.TikTokActor)
	tiktokApify.BaseURL = cfg.ApifyBaseURL
	tiktok := pick(cfg.TikTokSource, sources.NewTikTokBrowser(browser), tiktokApify, cfg.TikTokFallback && apifyOK)

	facebookApify := sources.NewFacebookApify(cfg.ApifyToken, cfg.FacebookActor, cfg.FacebookInput)
	facebookApify.BaseURL = cfg.ApifyBaseURL
	facebook := pick(cfg.FacebookSource, sources.NewFacebookBrowser(browser), facebookApify, cfg.FacebookFallback && apifyOK)

	srcs := map[string]sources.Source{"tiktok": tiktok, "facebook": facebook}
	syncPlatforms := []string{"tiktok", "facebook"}
	for _, k := range syncPlatforms {
		log.Printf("%s search: %s", k, describe(srcs[k]))
	}
	thumbDir := filepath.Join(cfg.DataDir, "thumbs")
	syncer := watch.New(store, srcs, dl, thumbDir)
	if err := syncer.Start(ctx, cfg.Scheduler); err != nil {
		log.Fatal(err)
	}
	log.Printf("scheduler: %v", cfg.Scheduler)
	srv := &server.Server{
		DB:            store,
		Platforms:     []string{"tiktok", "facebook"},
		SyncPlatforms: syncPlatforms,
		Syncer:        syncer,
		Downloads:     dl,
		DownloadDir:   cfg.DownloadDir,
		ThumbDir:      thumbDir,
	}
	httpSrv := &http.Server{Addr: cfg.Addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		httpSrv.Shutdown(shutdown)
	}()
	log.Printf("4PMSave running at http://%s (files saved to %s)", cfg.Addr, cfg.DownloadDir)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

// pick returns the browser or Apify source, with Apify as a fallback for the
// browser when allowed.
func pick(kind string, browser, apify sources.Source, fallback bool) sources.Source {
	if kind == "apify" {
		return apify
	}
	if fallback {
		return sources.Fallback{Primary: browser, Secondary: apify}
	}
	return browser
}

func describe(s sources.Source) string {
	switch s := s.(type) {
	case sources.Fallback:
		return describe(s.Primary) + " (Apify fallback)"
	case *sources.TikTokBrowser, *sources.FacebookBrowser:
		return "local Chrome"
	default:
		return "Apify"
	}
}
