package db

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Label groups saved items, like a folder; an item can have several.
type Label struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count,omitempty"` // items with the label (ListLabels only)
}

// ErrBadLabel is returned for an empty or too long label name.
var ErrBadLabel = errors.New("ชื่อป้ายต้องยาว 1–60 ตัวอักษร")

func cleanLabel(name string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" || len([]rune(name)) > 60 {
		return "", ErrBadLabel
	}
	return name, nil
}

func (d *DB) ListLabels(ctx context.Context) ([]Label, error) {
	rows, err := d.pool.Query(ctx, `SELECT l.id, l.name, count(il.item_id)::int FROM labels l
		LEFT JOIN item_labels il ON il.label_id = l.id
		WHERE l.user_id = $1 GROUP BY l.id ORDER BY lower(l.name)`, DefaultUserID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Label, error) {
		var l Label
		return l, r.Scan(&l.ID, &l.Name, &l.Count)
	})
}

// EnsureLabel returns the label with this name (case-insensitive), creating it if needed.
func (d *DB) EnsureLabel(ctx context.Context, name string) (Label, error) {
	name, err := cleanLabel(name)
	if err != nil {
		return Label{}, err
	}
	var l Label
	err = d.pool.QueryRow(ctx, `WITH ins AS (
			INSERT INTO labels (user_id, name) VALUES ($1, $2) ON CONFLICT DO NOTHING RETURNING id, name)
		SELECT id, name FROM ins
		UNION ALL SELECT id, name FROM labels WHERE user_id = $1 AND lower(name) = lower($2)
		LIMIT 1`, DefaultUserID, name).Scan(&l.ID, &l.Name)
	return l, err
}

func (d *DB) RenameLabel(ctx context.Context, id int64, name string) (Label, error) {
	name, err := cleanLabel(name)
	if err != nil {
		return Label{}, err
	}
	l := Label{ID: id, Name: name}
	tag, err := d.pool.Exec(ctx, `UPDATE labels SET name=$3 WHERE id=$1 AND user_id=$2`, id, DefaultUserID, name)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return l, ErrDuplicate
	}
	if err == nil && tag.RowsAffected() == 0 {
		err = ErrNotFound
	}
	return l, err
}

// DeleteLabel removes the label from every item; the items stay.
func (d *DB) DeleteLabel(ctx context.Context, id int64) error {
	tag, err := d.pool.Exec(ctx, `DELETE FROM labels WHERE id=$1 AND user_id=$2`, id, DefaultUserID)
	if err == nil && tag.RowsAffected() == 0 {
		err = ErrNotFound
	}
	return err
}

func (d *DB) AddItemLabel(ctx context.Context, itemID, labelID int64) error {
	_, err := d.pool.Exec(ctx, `INSERT INTO item_labels (item_id, label_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, itemID, labelID)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23503" {
		return ErrNotFound
	}
	return err
}

func (d *DB) RemoveItemLabel(ctx context.Context, itemID, labelID int64) error {
	_, err := d.pool.Exec(ctx, `DELETE FROM item_labels WHERE item_id=$1 AND label_id=$2`, itemID, labelID)
	return err
}

// Authors lists who posted the stored items, most items first, for filter suggestions.
func (d *DB) Authors(ctx context.Context, platform string, savedOnly bool, limit int) ([]string, error) {
	q := `SELECT m.author FROM media_items m WHERE m.author <> '' AND ($1 = '' OR m.platform = $1)`
	if savedOnly {
		q += ` AND EXISTS (SELECT 1 FROM saves s WHERE s.item_id = m.id AND s.status = 'done')`
	}
	q += ` GROUP BY m.author ORDER BY count(*) DESC, lower(m.author) LIMIT $2`
	rows, err := d.pool.Query(ctx, q, platform, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
