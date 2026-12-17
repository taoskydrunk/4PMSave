package sources

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func fakeGraph(t *testing.T, lookups *int) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/v22.0/ig_hashtag_search", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || r.URL.Query().Get("access_token") != "" {
			t.Errorf("token must go in the header only")
		}
		if r.URL.Query().Get("user_id") != "42" {
			t.Errorf("user_id: %s", r.URL.RawQuery)
		}
		*lookups++
		if r.URL.Query().Get("q") == "nothing" {
			fmt.Fprint(w, `{"data":[]}`)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"17841"}]}`)
	})
	mux.HandleFunc("/v22.0/17841/recent_media", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("fields"), "children{") {
			t.Errorf("fields: %s", r.URL.Query().Get("fields"))
		}
		if r.URL.Query().Get("after") == "" {
			fmt.Fprintf(w, `{"data":[
				{"id":"1","media_type":"IMAGE","media_url":"https://cdn/1.jpg","permalink":"https://www.instagram.com/p/A/","timestamp":"2026-12-07T10:00:00+0000","caption":"แมว #Cat #แมวส้ม"},
				{"id":"2","media_type":"VIDEO","media_url":"https://cdn/2.mp4","permalink":"https://www.instagram.com/reel/B/","timestamp":"2026-12-07T09:00:00+0000"},
				{"id":"3","media_type":"VIDEO","permalink":"https://www.instagram.com/reel/C/","timestamp":"2026-12-07T08:00:00+0000"}
			],"paging":{"next":"http://%s/v22.0/17841/recent_media?after=x&fields=id,children{media_url}"}}`, r.Host)
			return
		}
		fmt.Fprint(w, `{"data":[
			{"id":"4","media_type":"CAROUSEL_ALBUM","permalink":"https://www.instagram.com/p/D/","timestamp":"2026-12-07T07:00:00+0000",
			 "children":{"data":[{"media_type":"VIDEO","media_url":"https://cdn/4a.mp4"},{"media_type":"IMAGE","media_url":"https://cdn/4b.jpg"}]}},
			{"id":"5","media_type":"IMAGE","media_url":"https://cdn/5.jpg","permalink":"https://www.instagram.com/p/E/","timestamp":"2026-12-07T06:00:00+0000"}
		]}`)
	})
	mux.HandleFunc("/v22.0/17841/top_media", func(w http.ResponseWriter, r *http.Request) {
		// post 1 is also in recent_media: it must be kept once
		fmt.Fprint(w, `{"data":[
			{"id":"1","media_type":"IMAGE","media_url":"https://cdn/1.jpg","permalink":"https://www.instagram.com/p/A/","timestamp":"2026-12-07T10:00:00+0000"},
			{"id":"9","media_type":"IMAGE","media_url":"https://cdn/9.jpg","permalink":"https://www.instagram.com/p/Z/","timestamp":"2025-01-01T00:00:00+0000"}
		]}`)
	})
	return httptest.NewServer(mux)
}

func TestInstagramGraph(t *testing.T) {
	lookups := 0
	ts := fakeGraph(t, &lookups)
	defer ts.Close()
	g := NewInstagramGraph("tok", "42", "v22.0")
	g.BaseURL = ts.URL + "/v22.0"

	items, err := g.Search(context.Background(), "#Cat", 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 {
		t.Fatalf("want 4 (two pages, capped), got %d", len(items))
	}
	img, vid, noURL, album := items[0], items[1], items[2], items[3]
	if img.MediaType != "image" || img.ThumbURL != "https://cdn/1.jpg" || img.PostedAt.Hour() != 10 || strings.Join(img.Hashtags, ",") != "Cat,แมวส้ม" {
		t.Errorf("image: %+v", img)
	}
	if vid.MediaType != "video" || len(vid.MediaURLs) != 1 || vid.URL != "https://www.instagram.com/reel/B/" {
		t.Errorf("video: %+v", vid)
	}
	if noURL.MediaType != "video" || len(noURL.MediaURLs) != 0 {
		t.Errorf("video without media_url keeps the permalink for yt-dlp: %+v", noURL)
	}
	if album.MediaType != "image" || len(album.MediaURLs) != 2 || album.ThumbURL != "https://cdn/4b.jpg" {
		t.Errorf("album: %+v", album)
	}

	// the hashtag id is looked up once: each lookup counts against Meta's 30-per-week quota
	if _, err := g.Search(context.Background(), "cat", 1); err != nil || lookups != 1 {
		t.Fatalf("lookups: %d %v", lookups, err)
	}
	for _, q := range []string{"two words", "#", "#a#b"} {
		if _, err := g.Search(context.Background(), q, 5); !errors.Is(err, ErrHashtagOnly) {
			t.Errorf("%q: %v", q, err)
		}
	}
	if _, err := g.Search(context.Background(), "#nothing", 5); err == nil {
		t.Error("unknown hashtag")
	}
	if _, err := NewInstagramGraph("", "", "v22.0").Search(context.Background(), "#cat", 5); err == nil || !strings.Contains(err.Error(), "INSTAGRAM_TOKEN") {
		t.Errorf("no token: %v", err)
	}
}

func TestInstagramGraphErrors(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"message":"Error validating access token","code":190}}`)
	}))
	defer ts.Close()
	g := NewInstagramGraph("tok", "42", "v22.0")
	g.BaseURL = ts.URL
	_, err := g.Search(context.Background(), "#cat", 5)
	if err == nil || !strings.Contains(err.Error(), "make a new INSTAGRAM_TOKEN") {
		t.Fatalf("expired token: %v", err)
	}
}

func TestInstagramGraphEdgesAndPages(t *testing.T) {
	lookups := 0
	ts := fakeGraph(t, &lookups)
	defer ts.Close()
	g := NewInstagramGraph("tok", "42", "v22.0")
	g.BaseURL = ts.URL + "/v22.0"

	g.MaxPages = 1 // the first page has 3 posts: the second page must not be fetched
	if items, err := g.Search(context.Background(), "#cat", 100); err != nil || len(items) != 3 {
		t.Fatalf("max pages: %d %v", len(items), err)
	}

	g.MaxPages = 10
	g.Edges, _ = InstagramEdges("top")
	if items, err := g.Search(context.Background(), "#cat", 100); err != nil || len(items) != 2 || items[1].ExternalID != "9" {
		t.Fatalf("top: %+v %v", items, err)
	}

	g.Edges, _ = InstagramEdges("both")
	items, err := g.Search(context.Background(), "#cat", 100)
	if err != nil || len(items) != 6 { // 5 recent + 1 new top post
		t.Fatalf("both: %d %v", len(items), err)
	}
	if _, err := InstagramEdges("popular"); err == nil {
		t.Error("bad mode")
	}
}
