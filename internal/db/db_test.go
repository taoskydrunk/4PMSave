package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
	"github.com/taoskydrunk/4pmsave/internal/db/dbtest"
)

func TestItemsSearchAndSort(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	nw := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	ids, inserted, err := d.UpsertItems(ctx, []db.Item{
		{Platform: "tiktok", ExternalID: "old", URL: "u1", MediaType: "video", Caption: "Orange CAT nap", Author: "alice", Hashtags: []string{"#Cat", "cat", "แมว"}, PostedAt: old},
		{Platform: "facebook", ExternalID: "new", URL: "u2", MediaType: "image", Caption: "dog", Hashtags: []string{"dog"}, PostedAt: nw, MediaURLs: []string{"https://x/a.jpg"}},
	})
	if err != nil || len(ids) != 2 || !inserted[0] || !inserted[1] {
		t.Fatalf("insert: %v %v %v", ids, inserted, err)
	}
	if _, again, _ := d.UpsertItems(ctx, []db.Item{{Platform: "tiktok", ExternalID: "old", URL: "u1b", MediaType: "video"}}); again[0] {
		t.Fatal("second upsert must not count as inserted")
	}

	all, _ := d.Items(ctx, db.ItemFilter{})
	if len(all) != 2 || all[0].ExternalID != "new" || !all[0].IsNew || len(all[0].MediaURLs) != 1 {
		t.Fatalf("newest first: %+v", all)
	}
	if got, _ := d.Items(ctx, db.ItemFilter{Sort: "oldest"}); got[0].ExternalID != "old" {
		t.Fatal("oldest sort")
	}
	if got, _ := d.Items(ctx, db.ItemFilter{Query: "#CAT"}); len(got) != 1 || got[0].ExternalID != "old" {
		t.Fatalf("hashtag query (case-insensitive): %+v", got)
	}
	if got, _ := d.Items(ctx, db.ItemFilter{Query: "#แมว"}); len(got) != 1 {
		t.Fatal("thai hashtag")
	}
	if got, _ := d.Items(ctx, db.ItemFilter{Query: "orange nap"}); len(got) != 1 {
		t.Fatal("keyword query, all words")
	}
	if got, _ := d.Items(ctx, db.ItemFilter{Query: "alice"}); len(got) != 1 {
		t.Fatal("author match")
	}
	if got, _ := d.Items(ctx, db.ItemFilter{Platform: "facebook"}); len(got) != 1 || got[0].ExternalID != "new" {
		t.Fatal("platform filter")
	}
	if got, _ := d.Items(ctx, db.ItemFilter{Status: "saved"}); len(got) != 0 {
		t.Fatal("nothing downloaded yet")
	}
	if all[1].Hashtags[0] != "cat" || len(all[1].Hashtags) != 2 {
		t.Fatalf("tags normalised and deduped: %v", all[1].Hashtags)
	}
}

func TestSaves(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	ids, _, _ := d.UpsertItems(ctx, []db.Item{{Platform: "tiktok", ExternalID: "1", URL: "u", MediaType: "video"}})
	s, queued, err := d.QueueSave(ctx, ids[0])
	if err != nil || !queued || s.Status != db.StatusQueued {
		t.Fatalf("queue: %+v %v %v", s, queued, err)
	}
	if _, queued, _ := d.QueueSave(ctx, ids[0]); queued {
		t.Fatal("queued save must not be queued twice")
	}
	d.UpdateSave(ctx, s.ID, db.StatusFailed, "", "boom")
	if _, queued, _ := d.QueueSave(ctx, ids[0]); !queued {
		t.Fatal("failed save can be retried")
	}
	d.UpdateSave(ctx, s.ID, db.StatusDownloading, "", "")
	pending, _ := d.PendingSaves(ctx)
	if len(pending) != 1 {
		t.Fatalf("interrupted download is pending again: %v", pending)
	}
	d.UpdateSave(ctx, s.ID, db.StatusDone, "/x.mp4", "")
	if got, _ := d.Items(ctx, db.ItemFilter{Status: "saved"}); len(got) != 1 || got[0].Save.FilePath != "/x.mp4" {
		t.Fatalf("saved filter: %+v", got)
	}
	if _, _, err := d.QueueSave(ctx, 999); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("unknown item: %v", err)
	}
}

func TestWatchLifecycle(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	w, err := d.CreateWatch(ctx, db.Watch{Platform: "tiktok", Query: " #Cat ", IntervalMinutes: 60, MaxItems: 20, Enabled: true})
	if err != nil || w.Query != "#Cat" || w.LastStatus != "never" {
		t.Fatalf("create: %+v %v", w, err)
	}
	if _, err := d.CreateWatch(ctx, db.Watch{Platform: "tiktok", Query: "#cat", IntervalMinutes: 60, MaxItems: 20}); !errors.Is(err, db.ErrDuplicate) {
		t.Fatalf("duplicate (case-insensitive): %v", err)
	}
	if _, err := d.FindWatch(ctx, "tiktok", "#CAT"); err != nil {
		t.Fatal("find")
	}
	due, _ := d.DueWatches(ctx, time.Now(), []string{"tiktok", "facebook"})
	if len(due) != 1 {
		t.Fatalf("new watch is due now: %v", due)
	}
	if off, _ := d.DueWatches(ctx, time.Now(), []string{"facebook"}); len(off) != 0 {
		t.Fatalf("switched-off platform must not be due: %v", off)
	}

	run, err := d.StartRun(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.StartRun(ctx, w.ID); !errors.Is(err, db.ErrDuplicate) {
		t.Fatalf("second start while running: %v", err)
	}
	if due, _ := d.DueWatches(ctx, time.Now(), []string{"tiktok", "facebook"}); len(due) != 0 {
		t.Fatal("running watch is not due")
	}
	ids, _, _ := d.UpsertItems(ctx, []db.Item{{Platform: "tiktok", ExternalID: "1", URL: "u", MediaType: "video"}, {Platform: "tiktok", ExternalID: "2", URL: "u", MediaType: "video"}})
	n, err := d.FinishRun(ctx, run, w.ID, ids, nil)
	if err != nil || n != 2 {
		t.Fatalf("finish: %d %v", n, err)
	}
	w, _ = d.GetWatch(ctx, w.ID)
	if w.LastStatus != "ok" || w.ItemCount != 2 || w.NewCount != 2 || w.NextRunAt.Before(time.Now().Add(50*time.Minute)) {
		t.Fatalf("after run: %+v", w)
	}
	if got, _ := d.Items(ctx, db.ItemFilter{WatchID: w.ID}); len(got) != 2 {
		t.Fatal("items by watch")
	}

	// a failing run keeps old items, records the error, retries within the hour
	run2, _ := d.StartRun(ctx, w.ID)
	n, _ = d.FinishRun(ctx, run2, w.ID, ids[:1], errors.New("captcha"))
	w, _ = d.GetWatch(ctx, w.ID)
	if n != 0 || w.LastStatus != "failed" || w.LastError != "captcha" {
		t.Fatalf("failed run: %d %+v", n, w)
	}
	runs, _ := d.ListRuns(ctx, w.ID, 10)
	if len(runs) != 2 || runs[0].Status != "failed" || runs[1].Found != 2 {
		t.Fatalf("runs: %+v", runs)
	}

	disabled := false
	if w, _ = d.UpdateWatch(ctx, w.ID, db.WatchUpdate{Enabled: &disabled}); w.Enabled {
		t.Fatal("disable")
	}
	if due, _ := d.DueWatches(ctx, time.Now().Add(48*time.Hour), []string{"tiktok", "facebook"}); len(due) != 0 {
		t.Fatal("disabled watch is never due")
	}

	// crash recovery
	enabled := true
	d.UpdateWatch(ctx, w.ID, db.WatchUpdate{Enabled: &enabled})
	d.StartRun(ctx, w.ID)
	if err := d.ResetRunning(ctx); err != nil {
		t.Fatal(err)
	}
	if w, _ = d.GetWatch(ctx, w.ID); w.LastStatus != "failed" {
		t.Fatalf("reset: %+v", w)
	}
	if err := d.DeleteWatch(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.Items(ctx, db.ItemFilter{}); len(got) != 2 {
		t.Fatal("deleting a watch keeps its items")
	}
}
