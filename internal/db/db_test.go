package db

import (
	"context"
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
