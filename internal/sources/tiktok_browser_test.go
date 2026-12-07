package sources

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func webPost(id string, ts int64, photo bool) string {
	media := `"video":{"cover":"https://p16/cover` + id + `.jpg"}`
	if photo {
		media = `"imagePost":{"images":[{"imageURL":{"urlList":["https://p16/img` + id + `a.jpg"]}},{"imageURL":{"urlList":["https://p16/img` + id + `b.jpg"]}}]}`
	}
	return fmt.Sprintf(`{"id":"%s","desc":"post %s #cat","createTime":%d,"author":{"uniqueId":"user%s","nickname":"U"},%s,
		"textExtra":[{"hashtagName":"cat"},{"hashtagName":""}],"challenges":[{"title":"cat"},{"title":"funny"}],"stats":{"playCount":1}}`, id, id, ts, id, media)
}

func TestParseTikTokWebShapes(t *testing.T) {
	seen := map[string]bool{}
	// hashtag page API
	items, err := parseTikTokWeb([]byte(`{"itemList":[`+webPost("1", 1764000000, false)+`,`+webPost("2", 1764100000, true)+`],"hasMore":true}`), seen)
	if err != nil || len(items) != 2 {
		t.Fatalf("item_list: %v %d", err, len(items))
	}
	v, p := items[0], items[1]
	if v.URL != "https://www.tiktok.com/@user1/video/1" || v.MediaType != "video" || v.ThumbURL != "https://p16/cover1.jpg" || v.PostedAt.Unix() != 1764000000 {
		t.Errorf("video: %+v", v)
	}
	if strings.Join(v.Hashtags, ",") != "cat,funny" {
		t.Errorf("hashtags: %v", v.Hashtags)
	}
	if p.MediaType != "image" || p.URL != "https://www.tiktok.com/@user2/photo/2" || len(p.MediaURLs) != 2 || p.ThumbURL == "" {
		t.Errorf("photo: %+v", p)
	}
	// search API wraps posts as data[].item; already-seen posts are skipped
	items, _ = parseTikTokWeb([]byte(`{"data":[{"type":1,"item":`+webPost("1", 1, false)+`},{"type":1,"item":`+webPost("3", 1764200000, false)+`},{"type":4,"user_list":[]}]}`), seen)
	if len(items) != 1 || items[0].ExternalID != "3" {
		t.Fatalf("search shape / dedupe: %+v", items)
	}
	// createTime as string, nested rehydration data
	items, _ = parseTikTokWeb([]byte(`{"__DEFAULT_SCOPE__":{"webapp.x":{"items":[`+strings.Replace(webPost("4", 0, false), `"createTime":0`, `"createTime":"1764300000"`, 1)+`]}}}`), seen)
	if len(items) != 1 || items[0].PostedAt.Unix() != 1764300000 {
		t.Fatalf("rehydration: %+v", items)
	}
	// objects that only look similar (users, music) are ignored
	items, _ = parseTikTokWeb([]byte(`{"userInfo":{"user":{"id":"9","uniqueId":"x"}},"music":{"id":"8","createTime":1,"author":"name"}}`), seen)
	if len(items) != 0 {
		t.Fatalf("false positives: %+v", items)
	}
}

func chromeForTest(t *testing.T) string {
	if p := os.Getenv("CHROME_PATH"); p != "" {
		return p
	}
	for _, p := range []string{"/opt/pw-browsers/chromium-1243/chrome-linux64/chrome", "/usr/bin/chromium", "/usr/bin/google-chrome"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	t.Skip("no Chrome found; set CHROME_PATH to run the browser test")
	return ""
}

// fakeTikTok serves a page that, like tiktok.com, embeds a first batch of posts
// and loads more from an API while the user scrolls.
func fakeTikTok(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/tag/cat", func(w http.ResponseWriter, r *http.Request) {
		// like TikTok's bot protection
		if strings.Contains(r.UserAgent(), "Headless") || strings.Contains(r.Header.Get("Sec-CH-UA"), "Headless") {
			http.Error(w, "Access Denied", http.StatusForbidden)
			return
		}
		fmt.Fprintf(w, `<!doctype html><html><body style="height:20000px">
<script id="__UNIVERSAL_DATA_FOR_REHYDRATION__" type="application/json">{"__DEFAULT_SCOPE__":{"items":[%s]}}</script>
<script>
let cursor = 0, busy = false;
window.addEventListener("scroll", async () => {
  if (busy || cursor >= 3) return;
  busy = true;
  await fetch("/api/challenge/item_list/?cursor=" + cursor).then(r => r.json());
  cursor++; busy = false;
});
</script></body></html>`, webPost("100", 1764000000, false))
	})
	mux.HandleFunc("/api/challenge/item_list/", func(w http.ResponseWriter, r *http.Request) {
		c, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
		var posts []string
		for i := 0; i < 3; i++ {
			posts = append(posts, webPost(strconv.Itoa(c*10+i+1), int64(1764000000+c*10+i), i == 2))
		}
		fmt.Fprintf(w, `{"itemList":[%s],"hasMore":true}`, strings.Join(posts, ","))
	})
	mux.HandleFunc("/tag/blocked", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<!doctype html><div id="captcha-verify-container">verify</div>`)
	})
	// a captcha that "someone" solves after 2s; the solved session then gets posts
	mux.HandleFunc("/tag/solve", func(w http.ResponseWriter, r *http.Request) {
		if c, _ := r.Cookie("solved"); c != nil {
			fmt.Fprintf(w, `<!doctype html><script id="__UNIVERSAL_DATA_FOR_REHYDRATION__" type="application/json">{"__DEFAULT_SCOPE__":{"items":[%s]}}</script>`, webPost("200", 1764000000, false))
			return
		}
		fmt.Fprint(w, `<!doctype html><div id="captcha-verify-container">verify</div>
<script>setTimeout(() => { document.cookie = "solved=1; path=/"; document.getElementById("captcha-verify-container").remove(); }, 2000)</script>`)
	})
	return httptest.NewServer(mux)
}

func TestTikTokBrowserAgainstFakeSite(t *testing.T) {
	if testing.Short() {
		t.Skip("starts Chrome")
	}
	chrome := chromeForTest(t)
	ts := fakeTikTok(t)
	defer ts.Close()

	b := NewTikTokBrowser(NewBrowser(chrome, t.TempDir(), true))
	b.BaseURL = ts.URL
	b.Timeout = 60 * time.Second
	b.Idle = 4 * time.Second

	items, err := b.Search(context.Background(), "#cat", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 7 {
		t.Fatalf("want 7 posts (1 embedded + scrolled batches, capped), got %d", len(items))
	}
	if items[0].ExternalID != "100" {
		t.Errorf("embedded post should come first, got %s", items[0].ExternalID)
	}

	_, err = b.Search(context.Background(), "#blocked", 5)
	if err == nil || !strings.Contains(err.Error(), "captcha") {
		t.Fatalf("want captcha error, got %v", err)
	}

	// with someone at the window, the search waits for the captcha and retries
	b.WaitForHuman = 20 * time.Second
	items, err = b.Search(context.Background(), "#solve", 5)
	if err != nil || len(items) != 1 || items[0].ExternalID != "200" {
		t.Fatalf("after solving: %v %v", items, err)
	}
	b.WaitForHuman = 3 * time.Second
	if _, err = b.Search(context.Background(), "#blocked", 5); err == nil || !strings.Contains(err.Error(), "not solved") {
		t.Fatalf("want not-solved error, got %v", err)
	}
}

func TestFallback(t *testing.T) {
	ok := &stubSource{items: 2}
	bad := &stubSource{err: fmt.Errorf("boom")}
	empty := &stubSource{}
	ctx := context.Background()
	if got, _ := (Fallback{bad, ok}).Search(ctx, "q", 5); len(got) != 2 {
		t.Error("should fall back on error")
	}
	if got, _ := (Fallback{empty, ok}).Search(ctx, "q", 5); len(got) != 2 {
		t.Error("should fall back on empty result")
	}
	if _, err := (Fallback{bad, bad}).Search(ctx, "q", 5); err == nil {
		t.Error("both failing must error")
	}
	if got, err := (Fallback{empty, bad}).Search(ctx, "q", 5); err != nil || len(got) != 0 {
		t.Error("empty primary + failing fallback returns empty, no error")
	}
}
