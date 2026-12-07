package sources

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

const sample = `[
 {"id":"1","text":"hello #cat","createTimeISO":"2026-12-01T10:00:00.000Z","webVideoUrl":"https://www.tiktok.com/@a/video/1",
  "authorMeta":{"name":"a"},"videoMeta":{"coverUrl":"https://img/1.jpg"},"hashtags":[{"name":"cat"},{"name":""}]},
 {"id":"2","createTime":1764500000,"webVideoUrl":"https://www.tiktok.com/@b/photo/2","isSlideshow":true,"authorMeta":{"name":"b"}},
 {"url":"x","error":"not found"}
]`

func TestParseTikTokItems(t *testing.T) {
	items, err := parseTikTokItems([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("want 2 items (error row skipped), got %d", len(items))
	}
	if items[0].PostedAt.IsZero() || items[0].ThumbURL != "https://img/1.jpg" || len(items[0].Hashtags) != 1 {
		t.Errorf("bad first item: %+v", items[0])
	}
	if items[1].MediaType != "image" || items[1].PostedAt.Unix() != 1764500000 {
		t.Errorf("bad slideshow item: %+v", items[1])
	}
}

func TestSearchBuildsInput(t *testing.T) {
	var got map[string]any
	var auth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &got)
		w.Write([]byte(sample))
	}))
	defer ts.Close()
	src := NewTikTokApify("tok", "clockworks~tiktok-scraper")
	src.BaseURL = ts.URL

	if _, err := src.Search(context.Background(), "#cat", 5); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer tok" {
		t.Errorf("auth header = %q", auth)
	}
	if tags, _ := got["hashtags"].([]any); len(tags) != 1 || tags[0] != "cat" {
		t.Errorf("hashtag input = %v", got)
	}
	if _, err := src.Search(context.Background(), "funny cats", 5); err != nil {
		t.Fatal(err)
	}
	if q, _ := got["searchQueries"].([]any); len(q) != 1 || q[0] != "funny cats" {
		t.Errorf("keyword input = %v", got)
	}
}

func TestSearchNoToken(t *testing.T) {
	if _, err := NewTikTokApify("", "x").Search(context.Background(), "#a", 1); err != ErrNoToken {
		t.Fatalf("want ErrNoToken, got %v", err)
	}
}
