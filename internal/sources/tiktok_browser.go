package sources

import (
	"context"
	"net/url"
	"strings"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

// TikTokBrowser searches TikTok in a local Chrome and reads the JSON that
// tiktok.com itself loads (see Browser).
type TikTokBrowser struct {
	*Browser
	BaseURL string // https://www.tiktok.com (tests point it elsewhere)
}

func NewTikTokBrowser(b *Browser) *TikTokBrowser {
	return &TikTokBrowser{Browser: b, BaseURL: "https://www.tiktok.com"}
}

func (t *TikTokBrowser) Platform() string { return "tiktok" }

func (t *TikTokBrowser) searchURL(query string) string {
	if tag, ok := strings.CutPrefix(query, "#"); ok {
		return t.BaseURL + "/tag/" + url.PathEscape(tag)
	}
	return t.BaseURL + "/search/video?q=" + url.QueryEscape(query)
}

// isFeedResponse reports whether a response from the page carries posts.
func isFeedResponse(u string) bool {
	for _, p := range []string{"/api/challenge/item_list", "/api/search/item", "/api/search/general", "/api/search/video", "/api/recommend/item_list"} {
		if strings.Contains(u, p) {
			return true
		}
	}
	return false
}

func (t *TikTokBrowser) Search(ctx context.Context, query string, limit int) ([]db.Item, error) {
	return t.scrape(ctx, page{
		name:   "tiktok",
		url:    t.searchURL(strings.TrimSpace(query)),
		isFeed: isFeedResponse,
		parse: func(body []byte, seen map[string]bool) []db.Item {
			items, _ := parseTikTokWeb(body, seen)
			return items
		},
		// posts embedded in the first HTML (rehydration data)
		embeddedJS: `(() => {
			const el = document.getElementById("__UNIVERSAL_DATA_FOR_REHYDRATION__") || document.getElementById("SIGI_STATE");
			return el ? [el.textContent] : [];
		})()`,
		blockedJS:  `!!document.querySelector('[id*="captcha"], [class*="captcha"], [class*="LoginContainer"]')`,
		blockedFix: "set BROWSER_HEADLESS=false, press Sync, then solve it (or log in) in the Chrome window; the profile remembers it",
	}, limit)
}
