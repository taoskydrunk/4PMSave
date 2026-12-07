package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestSearchCacheAndLibrary(t *testing.T) {
	ctx := context.Background()
	d, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	nw := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	items, err := d.StoreSearch(ctx, "tiktok", "#cat", []Item{
		{Platform: "tiktok", ExternalID: "old", URL: "u1", MediaType: "video", Hashtags: []string{"Cat"}, PostedAt: old},
		{Platform: "tiktok", ExternalID: "new", URL: "u2", MediaType: "video", Hashtags: []string{"dog"}, PostedAt: nw},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ExternalID != "new" {
		t.Fatalf("want newest first, got %+v", items)
	}
	if _, ok, _ := d.RecentSearch(ctx, "tiktok", "#cat", time.Now().Add(-time.Hour)); !ok {
		t.Fatal("expected cache hit")
	}
	if _, ok, _ := d.RecentSearch(ctx, "tiktok", "#cat", time.Now().Add(time.Hour)); ok {
		t.Fatal("expected cache miss for stale search")
	}
	if lib, _ := d.Library(ctx, LibraryFilter{}); len(lib) != 0 {
		t.Fatalf("default library must only show downloaded items, got %d", len(lib))
	}
	lib, _ := d.Library(ctx, LibraryFilter{Hashtag: "#cat", Status: "all"})
	if len(lib) != 1 || lib[0].ExternalID != "old" {
		t.Fatalf("hashtag filter (case-insensitive): %+v", lib)
	}
	lib, _ = d.Library(ctx, LibraryFilter{Sort: "oldest", Status: "unsaved"})
	if len(lib) != 2 || lib[0].ExternalID != "old" {
		t.Fatalf("oldest sort: %+v", lib)
	}
}

func TestMigratesOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	// media_items as created by the first version, without media_urls
	if _, err := old.Exec(`CREATE TABLE media_items (id INTEGER PRIMARY KEY, platform TEXT NOT NULL, external_id TEXT NOT NULL,
		url TEXT NOT NULL, media_type TEXT NOT NULL DEFAULT 'video', caption TEXT NOT NULL DEFAULT '', author TEXT NOT NULL DEFAULT '',
		hashtags TEXT NOT NULL DEFAULT '[]', posted_at TIMESTAMP, thumb_url TEXT NOT NULL DEFAULT '', fetched_at TIMESTAMP NOT NULL,
		UNIQUE (platform, external_id))`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	items, err := d.StoreSearch(context.Background(), "facebook", "q", []Item{{Platform: "facebook", ExternalID: "1", URL: "u", MediaType: "image", MediaURLs: []string{"https://x/a.jpg"}}})
	if err != nil || len(items) != 1 || len(items[0].MediaURLs) != 1 {
		t.Fatalf("after migration: %+v %v", items, err)
	}
	lib, _ := d.Library(context.Background(), LibraryFilter{Platform: "tiktok", Status: "all"})
	if len(lib) != 0 {
		t.Fatalf("platform filter: %+v", lib)
	}
}
