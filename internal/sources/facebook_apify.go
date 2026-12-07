package sources

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

// FacebookApify searches public Facebook posts through an Apify actor and keeps
// only posts that carry a video or photo. Facebook actors on Apify differ in
// input and output shape, so input is built per known actor (or from a
// template) and output fields are read leniently.
type FacebookApify struct {
	Apify
	Actor string
	// InputTemplate is JSON with {{query}} and {{limit}} placeholders, used for
	// actors this adapter does not know. Empty means use the built-in shape.
	InputTemplate string
}

func NewFacebookApify(token, actor, inputTemplate string) *FacebookApify {
	return &FacebookApify{Apify: NewApify(token), Actor: actor, InputTemplate: inputTemplate}
}

func (f *FacebookApify) Platform() string { return "facebook" }

func (f *FacebookApify) Search(ctx context.Context, query string, limit int) ([]db.Item, error) {
	input, err := f.input(strings.TrimSpace(query), limit)
	if err != nil {
		return nil, err
	}
	raw, err := f.Run(ctx, f.Actor, input, limit)
	if err != nil {
		return nil, err
	}
	return parseFacebookItems(raw)
}

func (f *FacebookApify) input(query string, limit int) (any, error) {
	if f.InputTemplate != "" {
		q, _ := json.Marshal(query)
		s := strings.ReplaceAll(f.InputTemplate, `"{{query}}"`, string(q))
		s = strings.ReplaceAll(s, "{{limit}}", strconv.Itoa(limit))
		var v any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			return nil, fmt.Errorf("APIFY_FACEBOOK_INPUT is not valid JSON: %w", err)
		}
		return v, nil
	}
	switch strings.ReplaceAll(f.Actor, "/", "~") {
	case "dami_studio~facebook-search-scraper":
		return map[string]any{"searchTerms": []string{query}, "maxPostsPerSearch": limit, "onlyPostsWithEveryWord": false}, nil
	default: // scraper_one~facebook-posts-search
		return map[string]any{"query": query, "resultsCount": limit, "searchType": "latest"}, nil
	}
}

var (
	hashtagRe  = regexp.MustCompile(`#([\p{L}\p{M}\p{N}_]+)`)
	imageExtRe = regexp.MustCompile(`(?i)\.(jpe?g|png|webp)(\?|$)`)
)

func parseFacebookItems(raw []byte) ([]db.Item, error) {
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("apify: decode: %w", err)
	}
	items := make([]db.Item, 0, len(rows))
	seen := map[string]bool{}
	for _, r := range rows {
		if str(r, "error") != "" {
			continue
		}
		postURL := str(r, "url", "postUrl", "link", "topLevelUrl")
		id := str(r, "postId", "id", "post_id")
		if postURL == "" || id == "" || seen[id] {
			continue
		}
		seen[id] = true
		it := db.Item{
			Platform:   "facebook",
			ExternalID: id,
			URL:        postURL,
			Caption:    str(r, "postText", "text", "message", "caption"),
			Author:     firstNonEmpty(str(r, "authorName", "pageName"), strIn(r, "author", "name"), strIn(r, "user", "name")),
			PostedAt:   postedAt(r),
			Hashtags:   []string{},
		}
		mediaType, thumb, images := media(r)
		if mediaType == "" {
			continue // text-only post: nothing to save
		}
		it.MediaType, it.ThumbURL, it.MediaURLs = mediaType, thumb, images
		if v := str(r, "videoUrl"); v != "" && strings.Contains(v, "facebook.com") {
			it.URL = v // reel/video page downloads more reliably than the post page
		}
		for _, m := range hashtagRe.FindAllStringSubmatch(it.Caption, -1) {
			it.Hashtags = append(it.Hashtags, m[1])
		}
		items = append(items, it)
	}
	return items, nil
}

// media returns "video", "image" or "" plus a thumbnail and direct image URLs.
func media(r map[string]any) (kind, thumb string, images []string) {
	if b, _ := r["isReel"].(bool); b || str(r, "videoUrl") != "" || strings.Contains(strings.ToLower(str(r, "mediaType")), "video") {
		kind = "video"
	}
	images = strs(r["imageUrls"])
	if kind == "" && (len(images) > 0 || strings.Contains(strings.ToLower(str(r, "mediaType")), "photo")) {
		kind = "image"
	}
	thumb = str(r, "videoThumbnailUrl", "thumbnailUrl", "thumbnail", "image")
	if atts, ok := r["attachments"].([]any); ok {
		for _, a := range atts {
			m, ok := a.(map[string]any)
			if !ok {
				continue
			}
			t := strings.ToLower(str(m, "type", "__typename", "mediaType"))
			u := str(m, "url", "image", "thumbnail", "photo_image")
			switch {
			case strings.Contains(t, "video") || strings.Contains(t, "reel"):
				kind = "video"
				if isImageURL(u) && thumb == "" {
					thumb = u
				}
				if th := str(m, "thumbnail", "thumbnailUrl"); th != "" && thumb == "" {
					thumb = th
				}
			case strings.Contains(t, "photo") || strings.Contains(t, "image"):
				if kind == "" {
					kind = "image"
				}
				if isImageURL(u) {
					images = append(images, u)
				}
			}
		}
	}
	if kind != "image" {
		images = nil
	}
	if thumb == "" && len(images) > 0 {
		thumb = images[0]
	}
	return kind, thumb, images
}

func isImageURL(u string) bool {
	return strings.HasPrefix(u, "http") && (strings.Contains(u, "fbcdn.net") || strings.Contains(u, "scontent") || imageExtRe.MatchString(u))
}

func postedAt(r map[string]any) time.Time {
	for _, k := range []string{"time", "date", "createdAt", "publishTime", "creation_time"} {
		if s, ok := r[k].(string); ok {
			if t, err := time.Parse(time.RFC3339, s); err == nil {
				return t.UTC()
			}
		}
	}
	for _, k := range []string{"timestamp", "creation_time", "publishTime"} {
		if n, ok := r[k].(float64); ok && n > 0 {
			if n > 1e12 { // milliseconds
				return time.UnixMilli(int64(n)).UTC()
			}
			return time.Unix(int64(n), 0).UTC()
		}
	}
	return time.Time{}
}

func str(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if v != "" {
				return v
			}
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
	}
	return ""
}

func strIn(m map[string]any, obj, key string) string {
	if o, ok := m[obj].(map[string]any); ok {
		return str(o, key)
	}
	return ""
}

func strs(v any) []string {
	arr, _ := v.([]any)
	var out []string
	for _, x := range arr {
		if s, ok := x.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
