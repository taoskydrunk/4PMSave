// Package config loads settings from the environment and an optional .env file.
package config

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	Addr             string
	DataDir          string
	DownloadDir      string
	ApifyEnabled     bool // master switch for every Apify call
	ApifyToken       string
	TikTokActor      string
	ApifyBaseURL     string
	FacebookActor    string
	TikTokSource     string // browser or apify
	TikTokFallback   bool   // use Apify when the browser finds nothing
	FacebookSource   string // browser or apify
	FacebookFallback bool   // use Apify when the browser fails
	ChromePath       string
	BrowserHeadless  bool
	FacebookInput    string
	DatabaseURL      string
	Scheduler        bool // sync due watches automatically
	Workers          int
	YtDlpPath        string
	GalleryDlPath    string
}

// LoadDotEnv sets variables from path that are not already set in the environment.
func LoadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if _, exists := os.LookupEnv(k); !exists {
			os.Setenv(k, v)
		}
	}
	return sc.Err()
}

func Load() (Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Config{}, err
	}
	c := Config{
		Addr:          env("ADDR", "127.0.0.1:8080"),
		DatabaseURL:   env("DATABASE_URL", "postgres://fourpm:fourpm@127.0.0.1:5432/fourpm?sslmode=disable"),
		DataDir:       env("DATA_DIR", filepath.Join(home, ".4pmsave")),
		DownloadDir:   env("DOWNLOAD_DIR", filepath.Join(home, "Downloads", "4PMSave")),
		ApifyToken:    os.Getenv("APIFY_TOKEN"),
		TikTokActor:   env("APIFY_TIKTOK_ACTOR", "clockworks~tiktok-scraper"),
		ApifyBaseURL:  env("APIFY_BASE_URL", "https://api.apify.com/v2"),
		FacebookActor: env("APIFY_FACEBOOK_ACTOR", "scraper_one~facebook-posts-search"),
		FacebookInput: os.Getenv("APIFY_FACEBOOK_INPUT"),
		TikTokSource:  env("TIKTOK_SOURCE", "browser"),
		ChromePath:    os.Getenv("CHROME_PATH"),
		YtDlpPath:     env("YTDLP_PATH", "yt-dlp"),
		GalleryDlPath: env("GALLERYDL_PATH", "gallery-dl"),
	}
	c.FacebookSource = env("FACEBOOK_SOURCE", "browser")
	for k, v := range map[string]string{"TIKTOK_SOURCE": c.TikTokSource, "FACEBOOK_SOURCE": c.FacebookSource} {
		if v != "browser" && v != "apify" {
			return c, fmt.Errorf("%s must be browser or apify", k)
		}
	}
	if c.ApifyEnabled, err = strconv.ParseBool(env("APIFY_ENABLED", "true")); err != nil {
		return c, fmt.Errorf("APIFY_ENABLED: %w", err)
	}
	if !c.ApifyEnabled && c.TikTokSource == "apify" {
		return c, fmt.Errorf("TIKTOK_SOURCE=apify needs APIFY_ENABLED=true")
	}
	if !c.ApifyEnabled && c.FacebookSource == "apify" {
		return c, fmt.Errorf("FACEBOOK_SOURCE=apify needs APIFY_ENABLED=true")
	}
	if c.FacebookFallback, err = strconv.ParseBool(env("FACEBOOK_FALLBACK_APIFY", "true")); err != nil {
		return c, fmt.Errorf("FACEBOOK_FALLBACK_APIFY: %w", err)
	}
	if c.TikTokFallback, err = strconv.ParseBool(env("TIKTOK_FALLBACK_APIFY", "true")); err != nil {
		return c, fmt.Errorf("TIKTOK_FALLBACK_APIFY: %w", err)
	}
	// BROWSER_HEADLESS covers every site; TIKTOK_BROWSER_HEADLESS is its old name
	if c.BrowserHeadless, err = strconv.ParseBool(env("BROWSER_HEADLESS", env("TIKTOK_BROWSER_HEADLESS", "true"))); err != nil {
		return c, fmt.Errorf("BROWSER_HEADLESS: %w", err)
	}
	if c.Scheduler, err = strconv.ParseBool(env("SCHEDULER", "true")); err != nil {
		return c, fmt.Errorf("SCHEDULER: %w", err)
	}
	if c.Workers, err = strconv.Atoi(env("WORKERS", "2")); err != nil || c.Workers < 1 {
		return c, fmt.Errorf("WORKERS must be a positive integer")
	}
	return c, nil
}

// IsLoopback reports whether addr only listens on this machine.
func IsLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}
