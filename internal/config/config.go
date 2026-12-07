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
	"time"
)

type Config struct {
	Addr           string
	DataDir        string
	DownloadDir    string
	ApifyToken     string
	TikTokActor    string
	ApifyBaseURL   string
	FacebookActor  string
	FacebookInput  string
	SearchCacheTTL time.Duration
	SearchLimit    int
	Workers        int
	YtDlpPath      string
	GalleryDlPath  string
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
		DataDir:       env("DATA_DIR", filepath.Join(home, ".4pmsave")),
		DownloadDir:   env("DOWNLOAD_DIR", filepath.Join(home, "Downloads", "4PMSave")),
		ApifyToken:    os.Getenv("APIFY_TOKEN"),
		TikTokActor:   env("APIFY_TIKTOK_ACTOR", "clockworks~tiktok-scraper"),
		ApifyBaseURL:  env("APIFY_BASE_URL", "https://api.apify.com/v2"),
		FacebookActor: env("APIFY_FACEBOOK_ACTOR", "scraper_one~facebook-posts-search"),
		FacebookInput: os.Getenv("APIFY_FACEBOOK_INPUT"),
		YtDlpPath:     env("YTDLP_PATH", "yt-dlp"),
		GalleryDlPath: env("GALLERYDL_PATH", "gallery-dl"),
	}
	if c.SearchCacheTTL, err = time.ParseDuration(env("SEARCH_CACHE_TTL", "6h")); err != nil {
		return c, fmt.Errorf("SEARCH_CACHE_TTL: %w", err)
	}
	if c.SearchLimit, err = strconv.Atoi(env("SEARCH_LIMIT", "30")); err != nil {
		return c, fmt.Errorf("SEARCH_LIMIT: %w", err)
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
