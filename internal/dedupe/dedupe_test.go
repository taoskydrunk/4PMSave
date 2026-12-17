package dedupe

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
	"time"
)

// scene draws a picture with structure, so its hash is not flat.
func scene(w, h int, shift uint8) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8((x*200/w+y*120/h)%200) + shift
			if (x/(w/5)+y/(h/7))%2 == 0 {
				v = 255 - v
			}
			img.Set(x, y, color.RGBA{v, v / 2, 255 - v, 255})
		}
	}
	return img
}

func hashOf(t *testing.T, img image.Image, asJPEG bool) uint64 {
	t.Helper()
	var buf bytes.Buffer
	if asJPEG {
		jpeg.Encode(&buf, img, &jpeg.Options{Quality: 40})
	} else {
		png.Encode(&buf, img)
	}
	h, err := DHash(&buf)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestDHashSurvivesResizeAndReencode(t *testing.T) {
	a := hashOf(t, scene(720, 1280, 0), false)
	b := hashOf(t, scene(480, 854, 0), true) // the IG frame is scaled to 480 wide
	if d := Distance(a, b); d > 6 {
		t.Fatalf("same picture: distance %d", d)
	}
	other := hashOf(t, blank(300, 500), false)
	if !flat(other) {
		t.Fatalf("blank picture should hash flat: %064b", other)
	}
	if _, err := DHash(bytes.NewReader([]byte("not an image"))); err == nil {
		t.Fatal("want error")
	}
}

func TestCaptionSimilarity(t *testing.T) {
	th := "แมวส้มตัวนี้ชอบนอนในกล่องลังมากกว่าที่นอนราคาแพง"
	if s := CaptionSimilarity(th+" #แมว #fyp https://x.co/a", "📦 "+th+" #cat @friend"); s < 0.99 {
		t.Errorf("same Thai caption, other tags: %.2f", s)
	}
	if s := CaptionSimilarity(th, "วันนี้ไปเที่ยวทะเลกับครอบครัวสนุกมาก"); s > 0.3 {
		t.Errorf("different captions: %.2f", s)
	}
	if s := CaptionSimilarity("#cat #fyp #viral", "#cat #fyp #viral"); s != 0 {
		t.Errorf("tags only must not count: %.2f", s)
	}
	if NormAuthor("@Cat.Lover_99") != NormAuthor("catlover99") {
		t.Error("author fold")
	}
}

func TestSame(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	cap := "my orange cat sleeps in the cardboard box every single night"
	base := Post{Platform: "tiktok", MediaType: "video", Caption: cap, Author: "catlover", PostedAt: now}
	hash := uint64(0x0f0f0f0f0f0f0f0f)
	cases := []struct {
		name string
		b    Post
		want bool
	}{
		{"same caption on IG", Post{Platform: "instagram", MediaType: "video", Caption: cap + " 🐱", PostedAt: now.Add(2 * time.Hour)}, true},
		{"same platform never", Post{Platform: "tiktok", MediaType: "video", Caption: cap, PostedAt: now}, false},
		{"too far apart", Post{Platform: "instagram", MediaType: "video", Caption: cap, PostedAt: now.Add(8 * 24 * time.Hour)}, false},
		{"image vs video", Post{Platform: "instagram", MediaType: "image", Caption: cap, PostedAt: now}, false},
		{"no post time", Post{Platform: "instagram", MediaType: "video", Caption: cap}, false},
		{"other caption, other author", Post{Platform: "instagram", MediaType: "video", Caption: "a completely different video about dogs at the beach", Author: "dogs", PostedAt: now}, false},
		{"same author, close caption", Post{Platform: "instagram", MediaType: "video", Caption: "my orange cat sleeps in a box every night lol", Author: "cat.lover", PostedAt: now}, true},
	}
	for _, c := range cases {
		if got, _ := Same(base, c.b); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
	a := Post{Platform: "tiktok", MediaType: "video", PostedAt: now, Hash: hash, HasHash: true}
	b := Post{Platform: "instagram", MediaType: "video", PostedAt: now, Hash: hash ^ 0b111, HasHash: true}
	if ok, why := Same(a, b); !ok || why != "cover" {
		t.Errorf("close covers: %v %s", ok, why)
	}
	b.Hash = hash ^ 0xffff // 16 bits off
	if ok, _ := Same(a, b); ok {
		t.Error("far covers, no caption")
	}
	a.Hash, b.Hash = 0, 0 // blank covers prove nothing
	if ok, _ := Same(a, b); ok {
		t.Error("flat covers")
	}
}

func blank(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	return img
}
