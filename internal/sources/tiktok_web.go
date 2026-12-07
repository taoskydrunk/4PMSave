package sources

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

// parseTikTokWeb extracts video and photo posts from any JSON that TikTok's own
// web app loads (hashtag item_list, search results, rehydration data). Instead
// of depending on one response shape, it walks the whole document and takes
// every object that looks like a post: it has an id, a createTime and an author
// with a uniqueId. TikTok renames wrappers often; the post object changes less.
func parseTikTokWeb(raw []byte, seen map[string]bool) ([]db.Item, error) {
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("tiktok: decode: %w", err)
	}
	var items []db.Item
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			if it, ok := tiktokWebItem(x); ok {
				if !seen[it.ExternalID] {
					seen[it.ExternalID] = true
					items = append(items, it)
				}
				return
			}
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(doc)
	return items, nil
}

func tiktokWebItem(m map[string]any) (db.Item, bool) {
	id := str(m, "id")
	author, _ := m["author"].(map[string]any)
	_, hasCreate := m["createTime"]
	if id == "" || author == nil || !hasCreate {
		return db.Item{}, false
	}
	user := str(author, "uniqueId")
	if user == "" {
		return db.Item{}, false
	}
	_, hasVideo := m["video"].(map[string]any)
	imagePost, isPhoto := m["imagePost"].(map[string]any)
	if !hasVideo && !isPhoto {
		return db.Item{}, false
	}
	it := db.Item{
		Platform:   "tiktok",
		ExternalID: id,
		URL:        "https://www.tiktok.com/@" + user + "/video/" + id,
		MediaType:  "video",
		Caption:    str(m, "desc"),
		Author:     user,
		Hashtags:   []string{},
	}
	if ts := unixField(m["createTime"]); ts > 0 {
		it.PostedAt = time.Unix(ts, 0).UTC()
	}
	if v, ok := m["video"].(map[string]any); ok {
		it.ThumbURL = str(v, "cover", "originCover", "dynamicCover")
	}
	if isPhoto {
		it.MediaType = "image"
		it.URL = "https://www.tiktok.com/@" + user + "/photo/" + id
		images, _ := imagePost["images"].([]any)
		for _, im := range images {
			if u := firstURL(im, "imageURL"); u != "" {
				it.MediaURLs = append(it.MediaURLs, u)
			}
		}
		if it.ThumbURL == "" {
			it.ThumbURL = firstURL(imagePost["cover"], "imageURL")
		}
		if it.ThumbURL == "" && len(it.MediaURLs) > 0 {
			it.ThumbURL = it.MediaURLs[0]
		}
	}
	tags := map[string]bool{}
	add := func(t string) {
		if t != "" && !tags[t] {
			tags[t] = true
			it.Hashtags = append(it.Hashtags, t)
		}
	}
	if extras, ok := m["textExtra"].([]any); ok {
		for _, e := range extras {
			if em, ok := e.(map[string]any); ok {
				add(str(em, "hashtagName"))
			}
		}
	}
	if chs, ok := m["challenges"].([]any); ok {
		for _, c := range chs {
			if cm, ok := c.(map[string]any); ok {
				add(str(cm, "title"))
			}
		}
	}
	if len(it.Hashtags) == 0 {
		for _, mm := range hashtagRe.FindAllStringSubmatch(it.Caption, -1) {
			add(mm[1])
		}
	}
	return it, true
}

// firstURL reads v[key].urlList[0].
func firstURL(v any, key string) string {
	m, _ := v.(map[string]any)
	inner, _ := m[key].(map[string]any)
	if list := strs(inner["urlList"]); len(list) > 0 {
		return list[0]
	}
	return ""
}

func unixField(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}
