package sources

import (
	"context"
	"errors"
	"log"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

// Fallback tries Primary and, when it fails or finds nothing, Secondary.
type Fallback struct {
	Primary, Secondary Source
}

func (f Fallback) Platform() string { return f.Primary.Platform() }

func (f Fallback) Search(ctx context.Context, q string, limit int) ([]db.Item, error) {
	items, err := f.Primary.Search(ctx, q, limit)
	if err == nil && len(items) > 0 {
		return items, nil
	}
	if err != nil {
		log.Printf("%s: primary source failed, trying fallback: %v", f.Platform(), err)
	}
	more, err2 := f.Secondary.Search(ctx, q, limit)
	if err2 != nil {
		if err != nil {
			return nil, errors.Join(err, err2)
		}
		return items, nil // primary found nothing, fallback unavailable (e.g. no Apify token)
	}
	return more, nil
}
