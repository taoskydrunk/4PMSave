package db

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// DupPost is what duplicate matching needs to know about an item.
type DupPost struct {
	ID        int64
	Platform  string
	MediaType string
	Caption   string
	Author    string
	PostedAt  time.Time
	ThumbPath string
	Hash      *int64 // nil until the cover is hashed
	DupOf     int64  // 0 = first of its group (or alone)
}

// Root is the id that names the item's group.
func (p DupPost) Root() int64 {
	if p.DupOf != 0 {
		return p.DupOf
	}
	return p.ID
}

const dupCols = `id, platform, media_type, caption, author, posted_at, thumb_path, thumb_hash, COALESCE(dup_of, 0)`

func scanDupPosts(rows pgx.Rows) ([]DupPost, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (DupPost, error) {
		var p DupPost
		var posted *time.Time
		err := r.Scan(&p.ID, &p.Platform, &p.MediaType, &p.Caption, &p.Author, &posted, &p.ThumbPath, &p.Hash, &p.DupOf)
		if posted != nil {
			p.PostedAt = *posted
		}
		return p, err
	})
}

// UncheckedDups returns items not yet compared with the rest, oldest first.
func (d *DB) UncheckedDups(ctx context.Context, limit int) ([]DupPost, error) {
	rows, err := d.pool.Query(ctx, `SELECT `+dupCols+` FROM media_items WHERE NOT dup_checked ORDER BY id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return scanDupPosts(rows)
}

// DupCandidates returns items on other platforms posted within window of p.
// Items the user split off are left out.
func (d *DB) DupCandidates(ctx context.Context, p DupPost, window time.Duration) ([]DupPost, error) {
	if p.PostedAt.IsZero() {
		return nil, nil
	}
	rows, err := d.pool.Query(ctx, `SELECT `+dupCols+` FROM media_items
		WHERE platform <> $1 AND media_type = $2 AND id <> $3 AND NOT dup_locked
		  AND posted_at BETWEEN $4 AND $5
		ORDER BY posted_at, id LIMIT 2000`,
		p.Platform, p.MediaType, p.ID, p.PostedAt.Add(-window), p.PostedAt.Add(window))
	if err != nil {
		return nil, err
	}
	return scanDupPosts(rows)
}

func (d *DB) SetThumbHash(ctx context.Context, id int64, hash int64) error {
	_, err := d.pool.Exec(ctx, `UPDATE media_items SET thumb_hash=$2 WHERE id=$1`, id, hash)
	return err
}

// MarkDupChecked records the result of matching: root is the group the item
// joins, or 0 when it stands alone. A root that is itself in a group is
// followed to that group's first item, so groups stay one level deep.
func (d *DB) MarkDupChecked(ctx context.Context, id, root int64) error {
	if root == 0 || root == id {
		_, err := d.pool.Exec(ctx, `UPDATE media_items SET dup_checked=true WHERE id=$1`, id)
		return err
	}
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		var top int64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(dup_of, id) FROM media_items WHERE id=$1`, root).Scan(&top); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				_, err = tx.Exec(ctx, `UPDATE media_items SET dup_checked=true WHERE id=$1`, id)
			}
			return err
		}
		if top == id {
			_, err := tx.Exec(ctx, `UPDATE media_items SET dup_checked=true WHERE id=$1`, id)
			return err
		}
		// the item may already lead a group of its own: move its members along
		if _, err := tx.Exec(ctx, `UPDATE media_items SET dup_of=$2 WHERE dup_of=$1`, id, top); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE media_items SET dup_of=$2, dup_checked=true WHERE id=$1`, id, top)
		return err
	})
}

// SplitDup takes an item out of its group for good: the user says it is a
// different clip. If it led the group, the next item leads instead.
func (d *DB) SplitDup(ctx context.Context, id int64) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE media_items SET dup_of=NULL, dup_locked=true, dup_checked=true WHERE id=$1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		rows, err := tx.Query(ctx, `SELECT id FROM media_items WHERE dup_of=$1 ORDER BY id`, id)
		if err != nil {
			return err
		}
		members, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil || len(members) == 0 {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE media_items SET dup_of=NULL WHERE id=$1`, members[0]); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE media_items SET dup_of=$2 WHERE dup_of=$1`, id, members[0])
		return err
	})
}

// Alt is another post of the same clip, shown on the merged card.
type Alt struct {
	ID       int64  `json:"id"`
	Platform string `json:"platform"`
	URL      string `json:"url"`
	Saved    bool   `json:"saved"`
}

// mergeDups folds items of one group into the first of them in result order,
// which keeps the sort, and lists the group's other posts on it, including
// ones the filter left out.
func (d *DB) mergeDups(ctx context.Context, items []Item) ([]Item, error) {
	var roots []int64
	pos := map[int64]int{} // root -> index in out
	out := items[:0:0]
	for _, it := range items {
		r := it.root()
		if _, ok := pos[r]; ok {
			continue
		}
		pos[r] = len(out)
		out = append(out, it)
		roots = append(roots, r)
	}
	rows, err := d.pool.Query(ctx, `SELECT m.id, m.platform, m.url, COALESCE(m.dup_of, m.id),
		EXISTS (SELECT 1 FROM saves s WHERE s.item_id = m.id AND s.status = 'done')
		FROM media_items m WHERE m.dup_of = ANY($1) OR (m.id = ANY($1) AND EXISTS (SELECT 1 FROM media_items c WHERE c.dup_of = m.id))
		ORDER BY m.id`, roots)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a Alt
		var root int64
		if err := rows.Scan(&a.ID, &a.Platform, &a.URL, &root, &a.Saved); err != nil {
			return nil, err
		}
		i, ok := pos[root]
		if !ok || out[i].ID == a.ID {
			continue
		}
		out[i].AlsoOn = append(out[i].AlsoOn, a)
	}
	return out, rows.Err()
}
