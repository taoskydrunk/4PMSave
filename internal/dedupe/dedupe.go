// Package dedupe decides whether two posts on different platforms are the same
// clip (a creator cross-posting to TikTok and Instagram, say). Platforms share
// no ids, so it compares what they do share: the cover picture, the caption,
// the author name and the post time.
package dedupe

import (
	"image"
	_ "image/gif" // register decoders for image.Decode
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math/bits"
	"regexp"
	"strings"
	"time"
	"unicode"

	_ "golang.org/x/image/webp" // TikTok covers are often WebP
)

// Window is how far apart two posts may be and still count as one clip.
const Window = 7 * 24 * time.Hour

// Post is what matching looks at.
type Post struct {
	Platform  string
	MediaType string
	Caption   string
	Author    string
	PostedAt  time.Time
	Hash      uint64 // DHash of the cover; HasHash says whether it was computed
	HasHash   bool
}

// DHash is a 64-bit difference hash of an image: covers of the same clip land
// a few bits apart even after re-encoding or resizing.
func DHash(r io.Reader) (uint64, error) {
	img, _, err := image.Decode(r)
	if err != nil {
		return 0, err
	}
	return dhash(img), nil
}

func dhash(img image.Image) uint64 {
	const w, h = 9, 8
	b := img.Bounds()
	var cell [h][w]uint64
	var count [h][w]uint64
	// box-average every pixel into a 9x8 grid; a stride keeps big covers cheap
	step := max(1, min(b.Dx(), b.Dy())/256)
	for y := b.Min.Y; y < b.Max.Y; y += step {
		cy := (y - b.Min.Y) * h / b.Dy()
		for x := b.Min.X; x < b.Max.X; x += step {
			cx := (x - b.Min.X) * w / b.Dx()
			r, g, bl, _ := img.At(x, y).RGBA()
			cell[cy][cx] += (299*uint64(r) + 587*uint64(g) + 114*uint64(bl)) / 1000
			count[cy][cx]++
		}
	}
	var hash uint64
	for y := 0; y < h; y++ {
		for x := 0; x < w-1; x++ {
			// compare averages exactly (a/ca > b/cb), so a blank picture is all zeros
			if cell[y][x]*max(count[y][x+1], 1) > cell[y][x+1]*max(count[y][x], 1) {
				hash |= 1 << (y*(w-1) + x)
			}
		}
	}
	return hash
}

// Distance is the number of differing bits between two hashes.
func Distance(a, b uint64) int { return bits.OnesCount64(a ^ b) }

// flat hashes come from blank or one-colour covers (black first frames, text
// cards), which look alike whatever the clip, so they prove nothing.
func flat(h uint64) bool {
	n := bits.OnesCount64(h)
	return n < 6 || n > 58
}

var (
	urlRe     = regexp.MustCompile(`https?://\S+`)
	tagRe     = regexp.MustCompile(`[#@][\p{L}\p{M}\p{N}_.]+`)
	nonWordRe = regexp.MustCompile(`[^\p{L}\p{M}\p{N}]+`)
)

// NormCaption keeps only the words of a caption: no links, hashtags, mentions,
// emoji or punctuation, which differ between platforms for the same post.
func NormCaption(s string) string {
	s = urlRe.ReplaceAllString(s, " ")
	s = tagRe.ReplaceAllString(s, " ")
	s = nonWordRe.ReplaceAllString(strings.ToLower(s), " ")
	return strings.Join(strings.Fields(s), " ")
}

// NormAuthor folds handles like "Cat.Lover_99" and "catlover99" together.
func NormAuthor(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// minCaption is the shortest normalised caption worth comparing: short ones
// ("so cute", "part 2") repeat across unrelated posts.
const minCaption = 15

// CaptionSimilarity is the Dice coefficient of character trigrams, which works
// for Thai (no spaces between words) as well as for English. It is 0 when
// either caption is too short to mean anything.
func CaptionSimilarity(a, b string) float64 {
	a, b = NormCaption(a), NormCaption(b)
	if len([]rune(a)) < minCaption || len([]rune(b)) < minCaption {
		return 0
	}
	ta, tb := trigrams(a), trigrams(b)
	common := 0
	for g := range ta {
		if tb[g] {
			common++
		}
	}
	return 2 * float64(common) / float64(len(ta)+len(tb))
}

func trigrams(s string) map[string]bool {
	r := []rune(s)
	out := make(map[string]bool, len(r))
	for i := 0; i+3 <= len(r); i++ {
		out[string(r[i:i+3])] = true
	}
	return out
}

// Same reports whether a and b look like one clip posted on two platforms,
// and why. Posts on the same platform are never merged: they have their own ids.
func Same(a, b Post) (bool, string) {
	if a.Platform == b.Platform || a.MediaType != b.MediaType {
		return false, ""
	}
	if a.PostedAt.IsZero() || b.PostedAt.IsZero() {
		return false, ""
	}
	if d := a.PostedAt.Sub(b.PostedAt); d > Window || d < -Window {
		return false, ""
	}
	dist := 64
	if a.HasHash && b.HasHash && !flat(a.Hash) && !flat(b.Hash) {
		dist = Distance(a.Hash, b.Hash)
	}
	text := CaptionSimilarity(a.Caption, b.Caption)
	author := NormAuthor(a.Author)
	sameAuthor := author != "" && author == NormAuthor(b.Author)
	switch {
	case dist <= 6:
		return true, "cover"
	case text >= 0.8:
		return true, "caption"
	case sameAuthor && (text >= 0.5 || dist <= 12):
		return true, "author"
	case dist <= 12 && text >= 0.4:
		return true, "cover+caption"
	}
	return false, ""
}
