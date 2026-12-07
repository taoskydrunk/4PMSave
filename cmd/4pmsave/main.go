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
	"github.com/taoskydrunk/4pmsave/internal/server"
	"github.com/taoskydrunk/4pmsave/internal/sources"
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
	if cfg.ApifyToken == "" {
		log.Printf("WARNING: APIFY_TOKEN is empty; Facebook search (and TikTok when TIKTOK_SOURCE=apify) will fail")
	}
	for _, dir := range []string{cfg.DataDir, cfg.DownloadDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Fatal(err)
		}
	}
	store, err := db.Open(filepath.Join(cfg.DataDir, "4pmsave.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dl := downloader.New(store, cfg.DownloadDir, cfg.YtDlpPath, cfg.GalleryDlPath)
	if err := dl.Start(ctx, cfg.Workers); err != nil {
		log.Fatal(err)
	}
	tiktokApify := sources.NewTikTokApify(cfg.ApifyToken, cfg.TikTokActor)
	tiktokApify.BaseURL = cfg.ApifyBaseURL
	var tiktok sources.Source = tiktokApify
	if cfg.TikTokSource == "browser" {
		browser := sources.NewTikTokBrowser(cfg.ChromePath, filepath.Join(cfg.DataDir, "chrome-profile"), cfg.BrowserHeadless)
		tiktok = browser
		if cfg.TikTokFallback && cfg.ApifyToken != "" {
			tiktok = sources.Fallback{Primary: browser, Secondary: tiktokApify}
		}
	}
	log.Printf("TikTok search: %s (Apify fallback: %v)", cfg.TikTokSource, cfg.TikTokSource == "browser" && cfg.TikTokFallback && cfg.ApifyToken != "")
	facebook := sources.NewFacebookApify(cfg.ApifyToken, cfg.FacebookActor, cfg.FacebookInput)
	facebook.BaseURL = cfg.ApifyBaseURL
	srv := &server.Server{
		DB:          store,
		Sources:     map[string]sources.Source{tiktok.Platform(): tiktok, facebook.Platform(): facebook},
		Downloads:   dl,
		CacheTTL:    cfg.SearchCacheTTL,
		SearchLimit: cfg.SearchLimit,
		DownloadDir: cfg.DownloadDir,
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
