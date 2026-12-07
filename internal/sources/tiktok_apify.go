package sources

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

// TikTokApify searches TikTok through an Apify actor (default clockworks~tiktok-scraper).
type TikTokApify struct {
	Apify
	Actor string
}

func NewTikTokApify(token, actor string) *TikTokApify {
	return &TikTokApify{Apify: NewApify(token), Actor: actor}
}

func (t *TikTokApify) Platform() string { return "tiktok" }

func (t *TikTokApify) Search(ctx context.Context, query string, limit int) ([]db.Item, error) {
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
	raw, err := t.Run(ctx, t.Actor, input, limit)
	if err != nil {
		return nil, err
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
