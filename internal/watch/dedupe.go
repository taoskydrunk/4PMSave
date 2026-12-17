package watch

import (
	"context"
	"log"
	"os"

	"github.com/taoskydrunk/4pmsave/internal/db"
	"github.com/taoskydrunk/4pmsave/internal/dedupe"
)

// Dedupe compares every item not yet checked with posts on other platforms and
// puts the same clip into one group. It runs after each sync and once at
// start, which also covers items synced before this existed.
func (s *Syncer) Dedupe(ctx context.Context) error {
	for {
		batch, err := s.DB.UncheckedDups(ctx, 200)
		if err != nil || len(batch) == 0 {
			return err
		}
		// hash the whole batch first: two new posts of one clip can arrive together
		for i := range batch {
			s.hashCover(ctx, &batch[i])
		}
		for _, p := range batch {
			root, err := s.matchDup(ctx, p)
			if err != nil {
				return err
			}
			if err := s.DB.MarkDupChecked(ctx, p.ID, root); err != nil {
				return err
			}
		}
	}
}

func (s *Syncer) hashCover(ctx context.Context, p *db.DupPost) {
	if p.Hash != nil || p.ThumbPath == "" {
		return
	}
	f, err := os.Open(p.ThumbPath)
	if err != nil {
		return
	}
	defer f.Close()
	h, err := dedupe.DHash(f)
	if err != nil {
		return // a format Go cannot read (HEIC): captions still match
	}
	v := int64(h)
	if err := s.DB.SetThumbHash(ctx, p.ID, v); err != nil {
		log.Printf("dedupe: hash %d: %v", p.ID, err)
		return
	}
	p.Hash = &v
}

// matchDup returns the group p belongs to, or 0. Candidates come in post-time
// order, so among several matches the earliest post's group wins.
func (s *Syncer) matchDup(ctx context.Context, p db.DupPost) (int64, error) {
	cands, err := s.DB.DupCandidates(ctx, p, dedupe.Window)
	if err != nil {
		return 0, err
	}
	a := toPost(p)
	for _, c := range cands {
		if c.Root() == p.ID {
			continue // already joined p from the other side
		}
		if ok, why := dedupe.Same(a, toPost(c)); ok {
			log.Printf("dedupe: %s item %d = %s item %d (%s)", p.Platform, p.ID, c.Platform, c.ID, why)
			return c.Root(), nil
		}
	}
	return 0, nil
}

func toPost(p db.DupPost) dedupe.Post {
	out := dedupe.Post{Platform: p.Platform, MediaType: p.MediaType, Caption: p.Caption, Author: p.Author, PostedAt: p.PostedAt}
	if p.Hash != nil {
		out.Hash, out.HasHash = uint64(*p.Hash), true
	}
	return out
}
