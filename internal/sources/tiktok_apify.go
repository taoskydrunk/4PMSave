package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

const apifyBase = "https://api.apify.com/v2"

// ErrNoToken means APIFY_TOKEN is not configured.
var ErrNoToken = errors.New("APIFY_TOKEN is not set: add it to .env")

// TikTokApify searches TikTok through an Apify actor (default clockworks~tiktok-scraper).
type TikTokApify struct {
	Token   string
	Actor   string
	BaseURL string
	Client  *http.Client
}

func NewTikTokApify(token, actor string) *TikTokApify {
	return &TikTokApify{Token: token, Actor: actor, BaseURL: apifyBase, Client: &http.Client{Timeout: 5 * time.Minute}}
}

func (t *TikTokApify) Platform() string { return "tiktok" }

func (t *TikTokApify) Search(ctx context.Context, query string, limit int) ([]db.Item, error) {
	if t.Token == "" {
		return nil, ErrNoToken
	}
	query = strings.TrimSpace(query)
	input := map[string]any{
		"resultsPerPage":                limit,
		"shouldDownloadVideos":          false,
		"shouldDownloadCovers":          false,
		"shouldDownloadSubtitles":       false,
		"shouldDownloadSlideshowImages": false,
	}
	if strings.HasPrefix(query, "#") {
		input["hashtags"] = []string{strings.TrimPrefix(query, "#")}
	} else {
		input["searchQueries"] = []string{query}
	}
	body, _ := json.Marshal(input)
	endpoint := fmt.Sprintf("%s/acts/%s/run-sync-get-dataset-items?format=json&limit=%d", t.BaseURL, url.PathEscape(t.Actor), limit)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+t.Token)
	resp, err := t.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("apify: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 50<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("apify: HTTP %d: %s", resp.StatusCode, truncate(string(raw), 300))
	}
	return parseTikTokItems(raw)
}

type tiktokRaw struct {
	ID            string `json:"id"`
	Text          string `json:"text"`
	CreateTimeISO string `json:"createTimeISO"`
	CreateTime    int64  `json:"createTime"`
	WebVideoURL   string `json:"webVideoUrl"`
	IsSlideshow   bool   `json:"isSlideshow"`
	Error         string `json:"error"`
	AuthorMeta    struct {
		Name string `json:"name"`
	} `json:"authorMeta"`
	VideoMeta struct {
		CoverURL string `json:"coverUrl"`
	} `json:"videoMeta"`
	Hashtags []struct {
		Name string `json:"name"`
	} `json:"hashtags"`
}

func parseTikTokItems(raw []byte) ([]db.Item, error) {
	var rs []tiktokRaw
	if err := json.Unmarshal(raw, &rs); err != nil {
		return nil, fmt.Errorf("apify: decode: %w", err)
	}
	items := make([]db.Item, 0, len(rs))
	for _, r := range rs {
		if r.Error != "" || r.ID == "" || r.WebVideoURL == "" {
			continue // error rows from the actor
		}
		it := db.Item{
			Platform:   "tiktok",
			ExternalID: r.ID,
			URL:        r.WebVideoURL,
			MediaType:  "video",
			Caption:    r.Text,
			Author:     r.AuthorMeta.Name,
			ThumbURL:   r.VideoMeta.CoverURL,
			Hashtags:   []string{},
		}
		if r.IsSlideshow {
			it.MediaType = "image"
		}
		if ts, err := time.Parse(time.RFC3339, r.CreateTimeISO); err == nil {
			it.PostedAt = ts
		} else if r.CreateTime > 0 {
			it.PostedAt = time.Unix(r.CreateTime, 0).UTC()
		}
		for _, h := range r.Hashtags {
			if h.Name != "" {
				it.Hashtags = append(it.Hashtags, h.Name)
			}
		}
		items = append(items, it)
	}
	return items, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
