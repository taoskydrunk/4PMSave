// Command 4pmsave runs the local search-and-save web app.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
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
		log.Printf("Apify: off (APIFY_ENABLED=false); no Facebook sync and no TikTok fallback")
	} else if cfg.ApifyToken == "" && (cfg.FacebookEnabled || cfg.TikTokSource == "apify") {
		log.Printf("WARNING: APIFY_TOKEN is empty; Facebook search (and TikTok when TIKTOK_SOURCE=apify) will fail")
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
	tiktokApify := sources.NewTikTokApify(cfg.ApifyToken, cfg.TikTokActor)
	tiktokApify.BaseURL = cfg.ApifyBaseURL
	var tiktok sources.Source = tiktokApify
	useFallback := cfg.ApifyEnabled && cfg.TikTokFallback && cfg.ApifyToken != ""
	if cfg.TikTokSource == "browser" {
		browser := sources.NewTikTokBrowser(cfg.ChromePath, filepath.Join(cfg.DataDir, "chrome-profile"), cfg.BrowserHeadless)
		tiktok = browser
		if useFallback {
			tiktok = sources.Fallback{Primary: browser, Secondary: tiktokApify}
		}
	}
	// a switched-off platform keeps its watches and posts; it just never syncs
	srcs := map[string]sources.Source{}
	syncPlatforms := []string{}
	if cfg.TikTokEnabled {
		srcs["tiktok"] = tiktok
		syncPlatforms = append(syncPlatforms, "tiktok")
		log.Printf("TikTok sync: on, %s (Apify fallback: %v)", cfg.TikTokSource, cfg.TikTokSource == "browser" && useFallback)
	} else {
		log.Printf("TikTok sync: off (TIKTOK_ENABLED=false)")
	}
	switch {
	case !cfg.FacebookEnabled:
		log.Printf("Facebook sync: off (FACEBOOK_ENABLED=false)")
	case !cfg.ApifyEnabled:
		log.Printf("Facebook sync: off (it needs Apify, and APIFY_ENABLED=false)")
	default:
		facebook := sources.NewFacebookApify(cfg.ApifyToken, cfg.FacebookActor, cfg.FacebookInput)
		facebook.BaseURL = cfg.ApifyBaseURL
		srcs["facebook"] = facebook
		syncPlatforms = append(syncPlatforms, "facebook")
		log.Printf("Facebook sync: on, Apify")
	}
	var igTokens *sources.InstagramTokens
	switch {
	case !cfg.InstagramEnabled:
		log.Printf("Instagram sync: off (INSTAGRAM_ENABLED=false)")
	case cfg.InstagramToken == "" || cfg.InstagramUserID == "":
		log.Printf("Instagram sync: off (set INSTAGRAM_TOKEN and INSTAGRAM_USER_ID)")
	default:
		ig := sources.NewInstagramGraph(cfg.InstagramToken, cfg.InstagramUserID, cfg.InstagramVersion)
		edges, err := sources.InstagramEdges(cfg.InstagramMedia)
		if err != nil {
			log.Fatal(err)
		}
		ig.Edges, ig.MaxPages = edges, cfg.InstagramMaxPages
		igTokens = sources.NewInstagramTokens(cfg.InstagramToken, cfg.InstagramVersion, cfg.InstagramAppID,
			cfg.InstagramAppSecret, filepath.Join(cfg.DataDir, "instagram-token.json"), cfg.InstagramWarnDays)
		ig.Tokens = igTokens
		go igTokens.Run(ctx, 6*time.Hour)
		if igTokens.AppID == "" || igTokens.AppSecret == "" {
			log.Printf("Instagram token: auto refresh off (set INSTAGRAM_APP_ID and INSTAGRAM_APP_SECRET); the app still warns %d days before it expires", cfg.InstagramWarnDays)
		}
		srcs["instagram"] = ig
		syncPlatforms = append(syncPlatforms, "instagram")
		log.Printf("Instagram sync: on, Graph API %s (hashtags only, %s, up to %d pages each)", cfg.InstagramVersion, strings.Join(edges, "+"), cfg.InstagramMaxPages)
	}
	if len(syncPlatforms) == 0 {
		log.Printf("WARNING: no platform syncs; set TIKTOK_ENABLED, FACEBOOK_ENABLED or INSTAGRAM_ENABLED to true in .env")
	}
	thumbDir := filepath.Join(cfg.DataDir, "thumbs")
	syncer := watch.New(store, srcs, dl, thumbDir)
	if ff, err := exec.LookPath(cfg.FFmpegPath); err == nil {
		syncer.FFmpeg = ff
	} else {
		log.Printf("ffmpeg not found (%s): Instagram videos get no cover; brew install ffmpeg", cfg.FFmpegPath)
	}
	if err := syncer.Start(ctx, cfg.Scheduler); err != nil {
		log.Fatal(err)
	}
	log.Printf("scheduler: %v", cfg.Scheduler)
	srv := &server.Server{
		DB:            store,
		Platforms:     []string{"tiktok", "facebook", "instagram"},
		HashtagOnly:   []string{"instagram"},
		SyncPlatforms: syncPlatforms,
		Syncer:        syncer,
		Downloads:     dl,
		DownloadDir:   cfg.DownloadDir,
		ThumbDir:      thumbDir,
	}
	if igTokens != nil {
		srv.InstagramToken = igTokens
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
