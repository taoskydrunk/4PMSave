// Package sources fetches public media from social platforms.
package sources

import (
	"context"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

// Source searches one platform by keyword or #hashtag.
type Source interface {
	Platform() string
	Search(ctx context.Context, query string, limit int) ([]db.Item, error)
}
