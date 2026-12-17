package watch

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
	"github.com/taoskydrunk/4pmsave/internal/db/dbtest"
)

func writeCover(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8((x*180/w + y*70/h) % 251)
			if (x/(w/4)+y/(h/6))%2 == 0 {
				v = 255 - v
			}
			img.Set(x, y, color.RGBA{v, 255 - v, v / 3, 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	png.Encode(f, img)
}

func TestDedupeMergesCrossPostsAndSplit(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	dir := t.TempDir()
	now := time.Now().Add(-time.Hour).Truncate(time.Second)
	cap := "แมวส้มตัวนี้ชอบนอนในกล่องลังมากกว่าที่นอนราคาแพง"
	ids, _, err := d.UpsertItems(ctx, []db.Item{
		{Platform: "tiktok", ExternalID: "t1", URL: "https://tiktok/t1", MediaType: "video", Caption: cap + " #แมว", Author: "somcat", PostedAt: now},
		{Platform: "instagram", ExternalID: "i1", URL: "https://ig/i1", MediaType: "video", Caption: "🐱 " + cap, PostedAt: now.Add(3 * time.Hour)},
		// same cover, no caption: matched by picture
		{Platform: "tiktok", ExternalID: "t2", URL: "https://tiktok/t2", MediaType: "video", PostedAt: now.Add(-48 * time.Hour)},
		{Platform: "facebook", ExternalID: "f2", URL: "https://fb/f2", MediaType: "video", PostedAt: now.Add(-47 * time.Hour)},
		// unrelated
		{Platform: "instagram", ExternalID: "i3", URL: "https://ig/i3", MediaType: "video", Caption: "วันนี้ไปเที่ยวทะเลกับครอบครัวสนุกมากเลย", PostedAt: now},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeCover(t, filepath.Join(dir, "t2.png"), 720, 1280)
	writeCover(t, filepath.Join(dir, "f2.png"), 480, 854)
	d.SetThumbPath(ctx, ids[2], filepath.Join(dir, "t2.png"))
	d.SetThumbPath(ctx, ids[3], filepath.Join(dir, "f2.png"))

	s := New(d, nil, nil, dir)
	if err := s.Dedupe(ctx); err != nil {
		t.Fatal(err)
	}
	items, err := d.Items(ctx, db.ItemFilter{Sort: "oldest"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("want 3 cards, got %d: %+v", len(items), items)
	}
	if it := items[0]; it.ID != ids[2] || len(it.AlsoOn) != 1 || it.AlsoOn[0].Platform != "facebook" {
		t.Errorf("cover match: %+v", it)
	}
	if it := items[1]; it.ID != ids[0] || len(it.AlsoOn) != 1 || it.AlsoOn[0].ID != ids[1] {
		t.Errorf("caption match: %+v", it)
	}
	// filtering by platform shows the IG post, still pointing at TikTok
	ig, _ := d.Items(ctx, db.ItemFilter{Platform: "instagram", Query: "กล่อง"})
	if len(ig) != 1 || ig[0].ID != ids[1] || len(ig[0].AlsoOn) != 1 || ig[0].AlsoOn[0].Platform != "tiktok" {
		t.Errorf("filtered: %+v", ig)
	}
	if all, _ := d.Items(ctx, db.ItemFilter{SplitDups: true}); len(all) != 5 {
		t.Errorf("split view: %d", len(all))
	}

	// the user says the IG post is another clip: it stays apart after a re-check
	if err := d.SplitDup(ctx, ids[1]); err != nil {
		t.Fatal(err)
	}
	if err := s.Dedupe(ctx); err != nil {
		t.Fatal(err)
	}
	if items, _ := d.Items(ctx, db.ItemFilter{}); len(items) != 4 {
		t.Errorf("after split: %d cards", len(items))
	}
	// splitting the first post of a group hands the group to the next one
	if err := d.SplitDup(ctx, ids[2]); err != nil {
		t.Fatal(err)
	}
	if f, _ := d.GetItem(ctx, ids[3]); f.DupOf != 0 {
		t.Errorf("new leader still points away: %+v", f)
	}
}
