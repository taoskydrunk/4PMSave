package sources

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// shape of scraper_one~facebook-posts-search
const fbScraperOne = `[
 {"url":"https://www.facebook.com/p/posts/1","postId":"1","postText":"แมวส้ม #แมว #cat","timestamp":1743735597000,
  "author":{"name":"Page A"},"attachments":[{"type":"Photo","url":"https://scontent.fbcdn.net/a.jpg"},{"type":"Photo","url":"https://scontent.fbcdn.net/b.jpg"}]},
 {"url":"https://www.facebook.com/p/videos/2","postId":"2","postText":"clip","timestamp":1743735000000,
  "author":{"name":"Page B"},"attachments":[{"type":"Video","url":"https://www.facebook.com/p/videos/2","thumbnail":"https://scontent.fbcdn.net/t.jpg"}]},
 {"url":"https://www.facebook.com/p/posts/3","postId":"3","postText":"text only","timestamp":1743730000000,"author":{"name":"C"}},
 {"url":"https://www.facebook.com/p/posts/1","postId":"1","postText":"duplicate","attachments":[{"type":"Photo","url":"https://scontent.fbcdn.net/a.jpg"}]}
]`

// shape of dami_studio~facebook-search-scraper
const fbDami = `[
 {"postId":"9","url":"https://www.facebook.com/x/posts/9","time":"2026-10-01T14:29:12.000Z","text":"reel #coffee","authorName":"Cafe",
  "mediaType":"video","isReel":true,"videoUrl":"https://www.facebook.com/reel/9/","videoThumbnailUrl":"https://scontent.fbcdn.net/v.jpg"},
 {"postId":"8","url":"https://www.facebook.com/x/posts/8","timestamp":1790864952,"text":"pic","authorName":"Cafe","mediaType":"photo","imageUrls":["https://scontent.fbcdn.net/p.jpg"]}
]`

func TestParseFacebookScraperOne(t *testing.T) {
	items, err := parseFacebookItems([]byte(fbScraperOne))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("want 2 media posts (text-only and duplicate dropped), got %d: %+v", len(items), items)
	}
	img, vid := items[0], items[1]
	if img.MediaType != "image" || len(img.MediaURLs) != 2 || img.ThumbURL != "https://scontent.fbcdn.net/a.jpg" || img.Author != "Page A" {
		t.Errorf("image post: %+v", img)
	}
	if img.PostedAt.UnixMilli() != 1743735597000 {
		t.Errorf("ms timestamp: %v", img.PostedAt)
	}
	if len(img.Hashtags) != 2 || img.Hashtags[0] != "แมว" || img.Hashtags[1] != "cat" {
		t.Errorf("thai hashtags: %v", img.Hashtags)
	}
	if vid.MediaType != "video" || vid.ThumbURL != "https://scontent.fbcdn.net/t.jpg" || len(vid.MediaURLs) != 0 {
		t.Errorf("video post: %+v", vid)
	}
}

func TestParseFacebookDami(t *testing.T) {
	items, err := parseFacebookItems([]byte(fbDami))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d", len(items))
	}
	if items[0].MediaType != "video" || items[0].URL != "https://www.facebook.com/reel/9/" || items[0].PostedAt.Year() != 2026 {
		t.Errorf("reel: %+v", items[0])
	}
	if items[1].MediaType != "image" || items[1].PostedAt.Unix() != 1790864952 || items[1].ThumbURL == "" {
		t.Errorf("photo: %+v", items[1])
	}
}

func TestFacebookInput(t *testing.T) {
	var got map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &got)
		w.Write([]byte("[]"))
	}))
	defer ts.Close()

	f := NewFacebookApify("tok", "scraper_one~facebook-posts-search", "")
	f.BaseURL = ts.URL
	f.Search(context.Background(), "#cat", 7)
	if got["query"] != "#cat" || got["resultsCount"] != float64(7) || got["searchType"] != "latest" {
		t.Errorf("scraper_one input: %v", got)
	}

	f = NewFacebookApify("tok", "someone~other-actor", `{"searchQuery":"{{query}}","maxItems":{{limit}}}`)
	f.BaseURL = ts.URL
	if _, err := f.Search(context.Background(), `say "hi"`, 3); err != nil {
		t.Fatal(err)
	}
	if got["searchQuery"] != `say "hi"` || got["maxItems"] != float64(3) {
		t.Errorf("template input: %v", got)
	}

	f = NewFacebookApify("tok", "x", `{bad json`)
	if _, err := f.Search(context.Background(), "a", 1); err == nil {
		t.Error("want error for invalid template")
	}
}
