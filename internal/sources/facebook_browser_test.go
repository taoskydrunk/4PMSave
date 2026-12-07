package sources

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// fbVideoStory is shaped like a story in Facebook's search GraphQL response.
func fbVideoStory(postID, videoID string, ts int64) string {
	return fmt.Sprintf(`{"node":{"role":"TOP_PUBLIC_POSTS"},"relay_rendering_strategy":{"view_model":{"click_model":{"story":{
	"__typename":"Story","id":"UzpfS%[1]s","post_id":"%[1]s","url":"https://www.facebook.com/catpage/posts/pfbid0%[1]s",
	"actors":[{"__typename":"User","name":"เพจแมว","url":"https://www.facebook.com/catpage"}],
	"comet_sections":{
		"content":{"story":{"message":{"text":"แมวส้ม #แมว #Cat"},
			"attachments":[{"styles":{"attachment":{"media":{"__typename":"Video","id":"%[2]s",
				"preferred_thumbnail":{"image":{"uri":"https://scontent.fbcdn.net/v/%[2]s.jpg"}}}}}}]}},
		"context_layout":{"story":{"comet_sections":{"metadata":[{"story":{"creation_time":%[3]d}}]}}}}}}}}}`, postID, videoID, ts)
}

const fbPhotoPart = `{"label":"SearchCometResultsPaginatedResultsQuery$defer$1","path":["data"],"data":{"story":{
	"__typename":"Story","post_id":"2","url":"https://www.facebook.com/permalink.php?story_fbid=2&id=9",
	"actors":[{"name":"คนรักแมว"}],"message":{"text":"two photos"},"creation_time":1764800000,
	"attachments":[{"styles":{"attachment":{"all_subattachments":{"nodes":[
		{"media":{"__typename":"Photo","id":"p1","image":{"uri":"https://scontent.fbcdn.net/p1.jpg"}}},
		{"media":{"__typename":"Photo","id":"p2","image":{"uri":"https://scontent.fbcdn.net/p2.jpg"}}}]}}}}]}}}`

const fbTextAndShare = `{"data":{"nodes":[
	{"__typename":"Story","post_id":"3","url":"https://www.facebook.com/x/posts/3","message":{"text":"text only"},"creation_time":1764700000},
	{"__typename":"Story","post_id":"4","url":"https://www.facebook.com/y/posts/4","message":{"text":"look #share"},"creation_time":1764600000,
	 "attached_story":{"__typename":"Story","post_id":"5","message":{"text":"inner"},
	   "attachments":[{"media":{"__typename":"Photo","photo_image":{"uri":"https://scontent.fbcdn.net/s.jpg"}}}]}}]}}`

func TestParseFacebookWeb(t *testing.T) {
	body := `for (;;);{"data":{"serpResponse":{"results":{"edges":[` + fbVideoStory("1", "999", 1764900000) + `]}}}}` + "\r\n" + fbPhotoPart + "\n" + fbTextAndShare
	seen := map[string]bool{}
	items := parseFacebookWeb([]byte(body), seen)
	if len(items) != 3 {
		t.Fatalf("want video, photos and shared post (text-only skipped), got %d: %+v", len(items), items)
	}
	v := items[0]
	if v.ExternalID != "1" || v.MediaType != "video" || v.URL != "https://www.facebook.com/watch/?v=999" ||
		v.Author != "เพจแมว" || v.Caption != "แมวส้ม #แมว #Cat" || v.PostedAt.Unix() != 1764900000 ||
		v.ThumbURL != "https://scontent.fbcdn.net/v/999.jpg" || strings.Join(v.Hashtags, ",") != "แมว,Cat" {
		t.Errorf("video: %+v", v)
	}
	p := items[1]
	if p.ExternalID != "2" || p.MediaType != "image" || len(p.MediaURLs) != 2 || p.ThumbURL != p.MediaURLs[0] ||
		!strings.Contains(p.URL, "story_fbid=2") || p.PostedAt.Unix() != 1764800000 {
		t.Errorf("photos: %+v", p)
	}
	s := items[2]
	if s.ExternalID != "4" || s.Caption != "look #share" || s.MediaType != "image" {
		t.Errorf("shared post takes the outer story's text and the inner media: %+v", s)
	}
	if again := parseFacebookWeb([]byte(body), seen); len(again) != 0 {
		t.Errorf("seen posts must not repeat: %d", len(again))
	}
	if got := parseFacebookWeb([]byte("<html>not json"), map[string]bool{}); len(got) != 0 {
		t.Errorf("garbage: %v", got)
	}
}

// fakeFacebook embeds one story in the page and loads more from /api/graphql/
// while scrolling, like facebook.com. Without the "login" cookie it shows a
// login form that "logs in" by itself after 2s.
func fakeFacebook() *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/search/posts/", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.UserAgent(), "Headless") {
			http.Error(w, "Access Denied", http.StatusForbidden)
			return
		}
		if c, _ := r.Cookie("login"); c == nil {
			fmt.Fprint(w, `<!doctype html><form id="login_form" action="/login/"><input name="pass"></form>
<script>setTimeout(() => { document.cookie = "login=1; path=/"; document.getElementById("login_form").remove(); }, 2000)</script>`)
			return
		}
		fmt.Fprintf(w, `<!doctype html><html><body style="height:20000px">
<script type="application/json" data-sjs>{"require":[["ScheduledServerJS","handle",null,[{"__bbox":{"result":{"data":{"serpResponse":{"results":{"edges":[%s]}}}}}}]]]}</script>
<script>
let cursor = 0, busy = false;
window.addEventListener("scroll", async () => {
  if (busy || cursor >= 2) return;
  busy = true;
  await fetch("/api/graphql/", {method: "POST", body: "cursor=" + cursor}).then(r => r.text());
  cursor++; busy = false;
});
</script></body></html>`, fbVideoStory("100", "1000", 1764000000))
	})
	n := 0
	mux.HandleFunc("/api/graphql/", func(w http.ResponseWriter, r *http.Request) {
		n++
		fmt.Fprintf(w, `{"data":{"serpResponse":{"results":{"edges":[%s,%s]}}}}`+"\r\n"+`{"label":"x","data":{}}`,
			fbVideoStory(fmt.Sprint(n*10+1), fmt.Sprint(n*10+1), 1764000000+int64(n)), fbVideoStory(fmt.Sprint(n*10+2), fmt.Sprint(n*10+2), 1764000000+int64(n)))
	})
	return httptest.NewServer(mux)
}

func TestFacebookBrowserAgainstFakeSite(t *testing.T) {
	if testing.Short() {
		t.Skip("starts Chrome")
	}
	chrome := chromeForTest(t)
	ts := fakeFacebook()
	defer ts.Close()

	debug := t.TempDir()
	b := NewBrowser(chrome, t.TempDir(), true)
	b.Timeout, b.Idle, b.DebugDir = 60*time.Second, 4*time.Second, debug
	f := NewFacebookBrowser(b)
	f.BaseURL = ts.URL

	// not logged in and nobody at the window: fail at once with what to do
	if _, err := f.Search(context.Background(), "#แมว", 5); err == nil || !strings.Contains(err.Error(), "log in") {
		t.Fatalf("want login error, got %v", err)
	}
	// someone logs in within the wait: the search goes on
	b.WaitForHuman = 20 * time.Second
	items, err := f.Search(context.Background(), "#แมว", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 5 || items[0].ExternalID != "100" || items[0].MediaType != "video" {
		t.Fatalf("want 5 posts, embedded first: %+v", items)
	}
	if entries, _ := os.ReadDir(debug); len(entries) != 0 {
		t.Errorf("nothing to debug when posts were found: %v", entries)
	}
}
