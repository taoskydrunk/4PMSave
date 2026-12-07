package sources

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

// FacebookBrowser searches Facebook posts in a local Chrome (see Browser) and
// reads the GraphQL responses that facebook.com loads while you scroll.
// Facebook only shows search to logged-in users, so log in once in the
// window (BROWSER_HEADLESS=false); the profile keeps the session.
// Use a spare account: Facebook can lock accounts it takes for bots.
type FacebookBrowser struct {
	*Browser
	BaseURL string // https://www.facebook.com (tests point it elsewhere)
}

func NewFacebookBrowser(b *Browser) *FacebookBrowser {
	return &FacebookBrowser{Browser: b, BaseURL: "https://www.facebook.com"}
}

func (f *FacebookBrowser) Platform() string { return "facebook" }

// recentFilter asks Facebook search for the newest posts first.
var recentFilter = base64.StdEncoding.EncodeToString([]byte(`{"recent_posts:0":"{\"name\":\"recent_posts\",\"args\":\"\"}"}`))

func (f *FacebookBrowser) searchURL(query string) string {
	return f.BaseURL + "/search/posts/?q=" + url.QueryEscape(query) + "&filters=" + url.QueryEscape(recentFilter)
}

func (f *FacebookBrowser) Search(ctx context.Context, query string, limit int) ([]db.Item, error) {
	return f.scrape(ctx, page{
		name:   "facebook",
		url:    f.searchURL(strings.TrimSpace(query)),
		isFeed: func(u string) bool { return strings.Contains(u, "/api/graphql") },
		parse:  parseFacebookWeb,
		embeddedJS: `[...document.querySelectorAll('script[type="application/json"]')]
			.map(s => s.textContent).filter(t => t.includes('"post_id"'))`,
		blockedJS: `location.pathname.startsWith('/login') || location.pathname.startsWith('/checkpoint') ||
			!!document.querySelector('#login_form, form[action*="/login"], input[name="pass"]')`,
		blockedFix: "log in to Facebook once: set BROWSER_HEADLESS=false, restart, press Sync and log in in the Chrome window; the profile remembers it",
	}, limit)
}

// parseFacebookWeb reads posts with a video or photos from a GraphQL response
// or an embedded JSON blob. Facebook nests the same story in different shapes
// per surface, so stories are found by their type and read leniently.
func parseFacebookWeb(raw []byte, seen map[string]bool) []db.Item {
	raw = bytes.TrimPrefix(bytes.TrimSpace(raw), []byte("for (;;);"))
	var items []db.Item
	// a response can be several JSON documents in a row (streamed @defer parts)
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		var doc any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) || err != nil {
			break
		}
		walkStories(doc, func(s map[string]any) {
			if it, ok := facebookStory(s); ok && !seen[it.ExternalID] {
				seen[it.ExternalID] = true
				items = append(items, it)
			}
		})
	}
	return items
}

// walkStories calls fn for each Story with a post id, without looking inside
// it: a shared post's inner story belongs to the outer one.
func walkStories(v any, fn func(map[string]any)) {
	switch t := v.(type) {
	case map[string]any:
		if t["__typename"] == "Story" && str(t, "post_id") != "" {
			fn(t)
			return
		}
		for _, c := range t {
			walkStories(c, fn)
		}
	case []any:
		for _, c := range t {
			walkStories(c, fn)
		}
	}
}

func facebookStory(s map[string]any) (db.Item, bool) {
	it := db.Item{Platform: "facebook", ExternalID: str(s, "post_id"), Hashtags: []string{}}
	it.URL = str(s, "url", "wwwURL", "permalink_url")
	if !isPostURL(it.URL) {
		it.URL = ""
		find(s, func(m map[string]any) bool {
			for _, k := range []string{"url", "wwwURL", "permalink_url"} {
				if u := str(m, k); isPostURL(u) {
					it.URL = u
					return true
				}
			}
			return false
		})
	}
	find(s, func(m map[string]any) bool {
		if msg, ok := m["message"].(map[string]any); ok && str(msg, "text") != "" {
			it.Caption = str(msg, "text")
			return true
		}
		return false
	})
	find(s, func(m map[string]any) bool {
		if actors, ok := m["actors"].([]any); ok && len(actors) > 0 {
			if a, ok := actors[0].(map[string]any); ok && str(a, "name") != "" {
				it.Author = str(a, "name")
				return true
			}
		}
		return false
	})
	find(s, func(m map[string]any) bool {
		if n, ok := m["creation_time"].(float64); ok && n > 0 {
			it.PostedAt = time.Unix(int64(n), 0).UTC()
			return true
		}
		return false
	})
	var videoID string
	var images []string
	find(s, func(m map[string]any) bool {
		switch m["__typename"] {
		case "Video":
			if videoID == "" {
				videoID = str(m, "id", "videoId")
			}
			if it.ThumbURL == "" {
				it.ThumbURL = firstNonEmpty(uriIn(m, "preferred_thumbnail", "image"), uriIn(m, "thumbnailImage"), uriIn(m, "image"))
			}
		case "Photo":
			if u := firstNonEmpty(uriIn(m, "photo_image"), uriIn(m, "image"), uriIn(m, "viewer_image")); u != "" && !slices.Contains(images, u) {
				images = append(images, u)
			}
		}
		return false // look at every attachment
	})
	switch {
	case videoID != "":
		it.MediaType = "video"
		it.URL = "https://www.facebook.com/watch/?v=" + videoID // what yt-dlp downloads best
	case len(images) > 0:
		it.MediaType, it.MediaURLs = "image", images
		if it.ThumbURL == "" {
			it.ThumbURL = images[0]
		}
	default:
		return it, false // text-only or link post: nothing to save
	}
	if it.URL == "" {
		it.URL = "https://www.facebook.com/" + it.ExternalID
	}
	for _, m := range hashtagRe.FindAllStringSubmatch(it.Caption, -1) {
		it.Hashtags = append(it.Hashtags, m[1])
	}
	return it, true
}

// find visits maps breadth first, so a story's own fields win over those of
// what it shares, until fn returns true.
func find(root any, fn func(map[string]any) bool) {
	queue := []any{root}
	for len(queue) > 0 {
		v := queue[0]
		queue = queue[1:]
		switch t := v.(type) {
		case map[string]any:
			if fn(t) {
				return
			}
			for _, c := range t {
				queue = append(queue, c)
			}
		case []any:
			queue = append(queue, t...)
		}
	}
}

func isPostURL(u string) bool {
	if !strings.Contains(u, "facebook.com/") {
		return false
	}
	for _, p := range []string{"/posts/", "/videos/", "/reel/", "/photo", "permalink.php", "story.php", "/watch", "/share/"} {
		if strings.Contains(u, p) {
			return true
		}
	}
	return false
}

// uriIn reads m[path...]["uri"].
func uriIn(m map[string]any, path ...string) string {
	cur := m
	for _, k := range path {
		next, ok := cur[k].(map[string]any)
		if !ok {
			return ""
		}
		cur = next
	}
	return str(cur, "uri")
}
