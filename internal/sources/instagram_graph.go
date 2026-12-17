package sources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

// InstagramGraph searches Instagram hashtags through Meta's official Graph API
// (Hashtag Search). It needs an Instagram Business or Creator account and a
// token from a Meta app. Limits set by Meta: hashtags only, at most 30
// different hashtags per 7 days, and recent_media only returns posts from the
// last 24 hours, so sync a watch at least twice a day.
type InstagramGraph struct {
	Token   string // access token with instagram_basic + public content access
	UserID  string // the Business/Creator account's Instagram user id
	BaseURL string // https://graph.facebook.com/v22.0
	Client  *http.Client
	// Edges are the hashtag feeds to read: recent_media (posts from the last
	// 24 hours, newest first) and/or top_media (the most popular posts, any age).
	// Each edge returns up to limit posts.
	Edges []string
	// MaxPages caps API calls per edge per sync (each page is one call, up to
	// 50 posts) to stay well under Meta's ~200 calls/hour limit.
	MaxPages int
	// Tokens, when set, supplies the token (auto-refreshed) instead of Token
	// and hears when Meta rejects it.
	Tokens *InstagramTokens

	mu   sync.Mutex
	tags map[string]string // hashtag -> id: a lookup counts against the 30-per-week quota
}

func NewInstagramGraph(token, userID, version string) *InstagramGraph {
	return &InstagramGraph{Token: token, UserID: userID, BaseURL: "https://graph.facebook.com/" + version,
		Client: &http.Client{Timeout: time.Minute}, tags: map[string]string{},
		Edges: []string{"recent_media"}, MaxPages: 10}
}

// InstagramEdges turns INSTAGRAM_MEDIA (recent, top or both) into Graph API edges.
func InstagramEdges(mode string) ([]string, error) {
	switch mode {
	case "", "recent":
		return []string{"recent_media"}, nil
	case "top":
		return []string{"top_media"}, nil
	case "both":
		return []string{"recent_media", "top_media"}, nil
	}
	return nil, fmt.Errorf("INSTAGRAM_MEDIA must be recent, top or both")
}

func (g *InstagramGraph) Platform() string { return "instagram" }

// ErrHashtagOnly means the query is not a single hashtag.
var ErrHashtagOnly = errors.New("instagram: the official API only searches #hashtags (one word, no spaces or emoji)")

func (g *InstagramGraph) Search(ctx context.Context, query string, limit int) ([]db.Item, error) {
	if g.token() == "" || g.UserID == "" {
		return nil, errors.New("instagram: set INSTAGRAM_TOKEN and INSTAGRAM_USER_ID in .env")
	}
	tag := strings.TrimPrefix(strings.TrimSpace(query), "#")
	if tag == "" || strings.ContainsAny(tag, " #") {
		return nil, ErrHashtagOnly
	}
	id, err := g.hashtagID(ctx, strings.ToLower(tag))
	if err != nil {
		return nil, err
	}
	var items []db.Item
	seen := map[string]bool{}
	for _, edge := range g.Edges {
		got, err := g.edge(ctx, id, edge, limit, seen)
		if err != nil {
			return nil, err
		}
		items = append(items, got...)
	}
	return items, nil
}

// edge reads one hashtag feed page by page until it has limit posts, the feed
// ends or MaxPages calls were made. seen drops posts already in another feed.
func (g *InstagramGraph) edge(ctx context.Context, id, edge string, limit int, seen map[string]bool) ([]db.Item, error) {
	q := url.Values{
		"user_id": {g.UserID},
		"fields":  {"id,media_type,media_url,permalink,timestamp,caption,children{media_type,media_url}"},
		"limit":   {strconv.Itoa(min(limit, 50))},
	}
	next := g.BaseURL + "/" + url.PathEscape(id) + "/" + edge + "?" + q.Encode()
	var items []db.Item
	for pages := 0; next != "" && len(items) < limit && (g.MaxPages <= 0 || pages < g.MaxPages); pages++ {
		var page struct {
			Data   []igMedia `json:"data"`
			Paging struct {
				Next string `json:"next"`
			} `json:"paging"`
		}
		if err := g.get(ctx, next, &page); err != nil {
			return nil, err
		}
		for _, m := range page.Data {
			if it, ok := m.item(); ok && !seen[it.ExternalID] && len(items) < limit {
				seen[it.ExternalID] = true
				items = append(items, it)
			}
		}
		next = page.Paging.Next
	}
	return items, nil
}

func (g *InstagramGraph) hashtagID(ctx context.Context, tag string) (string, error) {
	g.mu.Lock()
	id, ok := g.tags[tag]
	g.mu.Unlock()
	if ok {
		return id, nil
	}
	var res struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	q := url.Values{"user_id": {g.UserID}, "q": {tag}}
	if err := g.get(ctx, g.BaseURL+"/ig_hashtag_search?"+q.Encode(), &res); err != nil {
		return "", err
	}
	if len(res.Data) == 0 {
		return "", fmt.Errorf("instagram: no hashtag #%s", tag)
	}
	g.mu.Lock()
	g.tags[tag] = res.Data[0].ID
	g.mu.Unlock()
	return res.Data[0].ID, nil
}

func (g *InstagramGraph) token() string {
	if g.Tokens != nil {
		return g.Tokens.Token()
	}
	return g.Token
}

// get calls the API with the token in a header, so it never lands in logs.
func (g *InstagramGraph) get(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+g.token())
	resp, err := g.Client.Do(req)
	if err != nil {
		return fmt.Errorf("instagram: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return fmt.Errorf("instagram: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Message string `json:"message"`
				Code    int    `json:"code"`
			} `json:"error"`
		}
		json.Unmarshal(body, &e)
		msg := e.Error.Message
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		switch e.Error.Code {
		case 190:
			if g.Tokens != nil {
				g.Tokens.MarkExpired(msg)
			}
			msg += " (token expired or invalid: make a new INSTAGRAM_TOKEN)"
		case 10, 200:
			msg += " (the Meta app lacks permission: Instagram Public Content Access may need App Review)"
		}
		return fmt.Errorf("instagram: HTTP %d: %s", resp.StatusCode, msg)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("instagram: decode: %w", err)
	}
	return nil
}

type igMedia struct {
	ID        string `json:"id"`
	MediaType string `json:"media_type"` // IMAGE, VIDEO, CAROUSEL_ALBUM
	MediaURL  string `json:"media_url"`
	Permalink string `json:"permalink"`
	Timestamp string `json:"timestamp"`
	Caption   string `json:"caption"`
	Children  struct {
		Data []igMedia `json:"data"`
	} `json:"children"`
}

func (m igMedia) item() (db.Item, bool) {
	if m.ID == "" || m.Permalink == "" {
		return db.Item{}, false
	}
	it := db.Item{Platform: "instagram", ExternalID: m.ID, URL: m.Permalink, Caption: m.Caption, Hashtags: []string{}}
	// Graph API timestamps look like 2026-12-07T10:00:00+0000
	for _, layout := range []string{"2006-01-02T15:04:05-0700", time.RFC3339} {
		if t, err := time.Parse(layout, m.Timestamp); err == nil {
			it.PostedAt = t.UTC()
			break
		}
	}
	switch m.MediaType {
	case "IMAGE":
		it.MediaType = "image"
		if m.MediaURL != "" {
			it.MediaURLs = []string{m.MediaURL}
			it.ThumbURL = m.MediaURL
		}
	case "VIDEO":
		// media_url is missing for videos with licensed audio or reels with
		// downloads turned off; the downloader then falls back to the permalink
		it.MediaType = "video"
		if m.MediaURL != "" {
			it.MediaURLs = []string{m.MediaURL}
		}
	case "CAROUSEL_ALBUM":
		it.MediaType = "image" // saved as a folder, videos included
		for _, c := range m.Children.Data {
			if c.MediaURL == "" {
				continue
			}
			it.MediaURLs = append(it.MediaURLs, c.MediaURL)
			if it.ThumbURL == "" && c.MediaType == "IMAGE" {
				it.ThumbURL = c.MediaURL
			}
		}
	default:
		return db.Item{}, false
	}
	for _, h := range hashtagRe.FindAllStringSubmatch(it.Caption, -1) {
		it.Hashtags = append(it.Hashtags, h[1])
	}
	return it, true
}
