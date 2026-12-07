package sources

import (
	"context"
	"strconv"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

type stubSource struct {
	items int
	err   error
}

func (s *stubSource) Platform() string { return "tiktok" }
func (s *stubSource) Search(ctx context.Context, q string, limit int) ([]db.Item, error) {
	if s.err != nil {
		return nil, s.err
	}
	out := make([]db.Item, s.items)
	for i := range out {
		out[i] = db.Item{ExternalID: strconv.Itoa(i)}
	}
	return out, nil
}
