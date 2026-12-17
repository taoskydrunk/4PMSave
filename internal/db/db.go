// Package db stores media items, watches (followed tags or searches), sync
// runs and save jobs in PostgreSQL.
package db

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DefaultUserID is used until login exists. Keeping user_id in the schema
// lets auth be added later without migrating existing rows.
const DefaultUserID = 1

const (
	StatusQueued      = "queued"
	StatusDownloading = "downloading"
	StatusDone        = "done"
	StatusFailed      = "failed"

	TargetLocal = "local"
)

// NewWindow is how long an item counts as new after it was first seen.
const NewWindow = 24 * time.Hour

var (
	ErrNotFound  = errors.New("not found")
	ErrDuplicate = errors.New("already exists")
)

type Item struct {
	ID          int64     `json:"id"`
	Platform    string    `json:"platform"`
	ExternalID  string    `json:"external_id"`
	URL         string    `json:"url"`
	MediaType   string    `json:"media_type"`
	Caption     string    `json:"caption"`
	Author      string    `json:"author"`
	Hashtags    []string  `json:"hashtags"`
	PostedAt    time.Time `json:"posted_at"`
	ThumbURL    string    `json:"thumb_url"`
	ThumbPath   string    `json:"-"`
	HasThumb    bool      `json:"has_thumb"` // a local copy of the cover exists
	MediaURLs   []string  `json:"-"`         // direct image links, when the source gives them
	FirstSeenAt time.Time `json:"first_seen_at"`
	IsNew       bool      `json:"is_new"`
	Labels      []Label   `json:"labels"`
	Save        *Save     `json:"save,omitempty"`
	DupOf       int64     `json:"dup_of,omitempty"`  // first post of the same clip on another platform
	AlsoOn      []Alt     `json:"also_on,omitempty"` // other posts of the same clip, on merged cards
}

func (it Item) root() int64 {
	if it.DupOf != 0 {
		return it.DupOf
	}
	return it.ID
}

type Save struct {
	ID        int64     `json:"id"`
	ItemID    int64     `json:"item_id"`
	Target    string    `json:"target"`
	Status    string    `json:"status"`
	FilePath  string    `json:"file_path,omitempty"`
	Error     string    `json:"error,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type DB struct{ pool *pgxpool.Pool }

//go:embed migrations/*.sql
var migrations embed.FS

func Open(ctx context.Context, url string) (*DB, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect %s: %w (is the database running? docker compose up -d)", redact(url), err)
	}
	d := &DB{pool: pool}
	if err := d.migrate(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return d, nil
}

func (d *DB) Close() { d.pool.Close() }

// migrate applies embedded migrations in name order, once each.
func (d *DB) migrate(ctx context.Context) error {
	if _, err := d.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (name TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		var done bool
		if err := d.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE name=$1)`, name).Scan(&done); err != nil {
			return err
		}
		if done {
			continue
		}
		sql, _ := migrations.ReadFile(name)
		err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			_, err := tx.Exec(ctx, `INSERT INTO schema_migrations (name) VALUES ($1)`, name)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func redact(url string) string {
	if i := strings.Index(url, "@"); i > 0 {
		if j := strings.Index(url, "://"); j > 0 && j < i {
			return url[:j+3] + "***" + url[i:]
		}
	}
	return url
}

// UpsertItems inserts new items and refreshes known ones; a field the new
// data leaves empty keeps its stored value, since sources differ in detail. It returns the ids
// in input order and which of them were inserted for the first time.
func (d *DB) UpsertItems(ctx context.Context, items []Item) (ids []int64, inserted []bool, err error) {
	err = pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		for _, it := range items {
			var id int64
			var isNew bool
			tags := normalizeTags(it.Hashtags)
			media := it.MediaURLs
			if media == nil {
				media = []string{}
			}
			err := tx.QueryRow(ctx, `INSERT INTO media_items
				(platform, external_id, url, media_type, caption, author, hashtags, posted_at, thumb_url, media_urls)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
				ON CONFLICT (platform, external_id) DO UPDATE SET
				  url=EXCLUDED.url, media_type=EXCLUDED.media_type,
				  caption=COALESCE(NULLIF(EXCLUDED.caption, ''), media_items.caption),
				  author=COALESCE(NULLIF(EXCLUDED.author, ''), media_items.author),
				  hashtags=CASE WHEN cardinality(EXCLUDED.hashtags) > 0 THEN EXCLUDED.hashtags ELSE media_items.hashtags END,
				  posted_at=COALESCE(EXCLUDED.posted_at, media_items.posted_at),
				  thumb_url=COALESCE(NULLIF(EXCLUDED.thumb_url, ''), media_items.thumb_url),
				  media_urls=CASE WHEN cardinality(EXCLUDED.media_urls) > 0 THEN EXCLUDED.media_urls ELSE media_items.media_urls END,
				  fetched_at=now()
				RETURNING id, (xmax = 0)`,
				it.Platform, it.ExternalID, it.URL, it.MediaType, it.Caption, it.Author, tags, nullTime(it.PostedAt), it.ThumbURL, media).Scan(&id, &isNew)
			if err != nil {
				return fmt.Errorf("upsert %s/%s: %w", it.Platform, it.ExternalID, err)
			}
			ids = append(ids, id)
			inserted = append(inserted, isNew)
		}
		return nil
	})
	return ids, inserted, err
}

func normalizeTags(tags []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, t := range tags {
		t = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(t), "#"))
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

func (d *DB) SetThumbPath(ctx context.Context, itemID int64, path string) error {
	_, err := d.pool.Exec(ctx, `UPDATE media_items SET thumb_path=$2 WHERE id=$1`, itemID, path)
	return err
}

// MissingThumbs returns the ids, out of ids, that have no local cover yet.
func (d *DB) MissingThumbs(ctx context.Context, ids []int64) (map[int64]bool, error) {
	rows, err := d.pool.Query(ctx, `SELECT id FROM media_items WHERE id = ANY($1) AND thumb_path = ''`, ids)
	if err != nil {
		return nil, err
	}
	missing, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(missing))
	for _, id := range missing {
		out[id] = true
	}
	return out, nil
}

// ItemFilter selects items for search and the library.
type ItemFilter struct {
	Query    string // "#tag" matches a hashtag; words match caption, author or hashtag
	Platform string
	WatchID  int64
	Status   string // "" any, "saved" (downloaded), "unsaved", or a save status
	OnlyNew  bool
	Author   string    // exact poster name, case-insensitive; a leading @ is ignored
	From, To time.Time // posted in [From, To); zero means open-ended
	LabelID  int64     // items with this label; NoLabel picks items with none
	NoLabel  bool
	Sort     string // "newest" (default) or "oldest", by post date
	Limit    int    // default 200
	// SplitDups lists every post on its own; by default the same clip posted
	// on several platforms is one item, with the others in AlsoOn
	SplitDups bool
}

func (d *DB) Items(ctx context.Context, f ItemFilter) ([]Item, error) {
	var where []string
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if f.Platform != "" {
		where = append(where, "m.platform = "+arg(f.Platform))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		if tag, ok := strings.CutPrefix(q, "#"); ok {
			where = append(where, arg(strings.ToLower(tag))+" = ANY(m.hashtags)")
		} else {
			for _, w := range strings.Fields(q) {
				p := arg("%" + strings.ToLower(w) + "%")
				where = append(where, "(lower(m.caption) LIKE "+p+" OR lower(m.author) LIKE "+p+" OR EXISTS (SELECT 1 FROM unnest(m.hashtags) h WHERE h LIKE "+p+"))")
			}
		}
	}
	if f.WatchID != 0 {
		where = append(where, "EXISTS (SELECT 1 FROM watch_items wi WHERE wi.item_id = m.id AND wi.watch_id = "+arg(f.WatchID)+")")
	}
	switch f.Status {
	case "":
	case "saved":
		where = append(where, "s.status = 'done'")
	case "unsaved":
		where = append(where, "s.id IS NULL")
	default:
		where = append(where, "s.status = "+arg(f.Status))
	}
	if a := strings.TrimPrefix(strings.TrimSpace(f.Author), "@"); a != "" {
		where = append(where, "lower(m.author) = lower("+arg(a)+")")
	}
	if !f.From.IsZero() {
		where = append(where, "m.posted_at >= "+arg(f.From))
	}
	if !f.To.IsZero() {
		where = append(where, "m.posted_at < "+arg(f.To))
	}
	if f.LabelID != 0 {
		where = append(where, "EXISTS (SELECT 1 FROM item_labels il WHERE il.item_id = m.id AND il.label_id = "+arg(f.LabelID)+")")
	} else if f.NoLabel {
		where = append(where, "NOT EXISTS (SELECT 1 FROM item_labels il WHERE il.item_id = m.id)")
	}
	if f.OnlyNew {
		where = append(where, "m.first_seen_at > now() - "+arg(NewWindow.String())+"::interval")
	}
	clause := ""
	if len(where) > 0 {
		clause = "WHERE " + strings.Join(where, " AND ")
	}
	order := "DESC"
	if f.Sort == "oldest" {
		order = "ASC"
	}
	limit := f.Limit
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	items, err := d.queryItems(ctx, clause+" ORDER BY m.posted_at "+order+" NULLS LAST, m.id "+order+" LIMIT "+fmt.Sprint(limit), args...)
	if err != nil || f.SplitDups || len(items) == 0 {
		return items, err
	}
	return d.mergeDups(ctx, items)
}

func (d *DB) queryItems(ctx context.Context, tail string, args ...any) ([]Item, error) {
	q := `SELECT m.id, m.platform, m.external_id, m.url, m.media_type, m.caption, m.author, m.hashtags, m.posted_at,
		m.thumb_url, m.thumb_path, m.media_urls, m.first_seen_at, COALESCE(m.dup_of, 0),
		s.id, s.target, s.status, s.file_path, s.error, s.updated_at,
		ARRAY(SELECT l.id FROM item_labels il JOIN labels l ON l.id = il.label_id WHERE il.item_id = m.id ORDER BY lower(l.name)),
		ARRAY(SELECT l.name FROM item_labels il JOIN labels l ON l.id = il.label_id WHERE il.item_id = m.id ORDER BY lower(l.name))
		FROM media_items m
		LEFT JOIN saves s ON s.item_id = m.id AND s.user_id = ` + fmt.Sprint(DefaultUserID) + ` AND s.target = '` + TargetLocal + `'
		` + tail
	rows, err := d.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Item{}
	now := time.Now()
	for rows.Next() {
		var it Item
		var posted *time.Time
		var sid *int64
		var target, status, path, serr *string
		var updated *time.Time
		var labelIDs []int64
		var labelNames []string
		if err := rows.Scan(&it.ID, &it.Platform, &it.ExternalID, &it.URL, &it.MediaType, &it.Caption, &it.Author, &it.Hashtags, &posted,
			&it.ThumbURL, &it.ThumbPath, &it.MediaURLs, &it.FirstSeenAt, &it.DupOf,
			&sid, &target, &status, &path, &serr, &updated, &labelIDs, &labelNames); err != nil {
			return nil, err
		}
		if posted != nil {
			it.PostedAt = *posted
		}
		it.HasThumb = it.ThumbPath != ""
		it.Labels = make([]Label, len(labelIDs))
		for i, id := range labelIDs {
			it.Labels[i] = Label{ID: id, Name: labelNames[i]}
		}
		it.IsNew = now.Sub(it.FirstSeenAt) < NewWindow
		if sid != nil {
			it.Save = &Save{ID: *sid, ItemID: it.ID, Target: *target, Status: *status, FilePath: *path, Error: *serr, UpdatedAt: *updated}
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

func (d *DB) GetItem(ctx context.Context, id int64) (Item, error) {
	items, err := d.queryItems(ctx, "WHERE m.id = $1", id)
	if err != nil {
		return Item{}, err
	}
	if len(items) == 0 {
		return Item{}, ErrNotFound
	}
	return items[0], nil
}

// QueueSave creates a local save job, or re-queues a failed one. It returns
// the save and whether a job must be dispatched.
func (d *DB) QueueSave(ctx context.Context, itemID int64) (Save, bool, error) {
	tag, err := d.pool.Exec(ctx, `INSERT INTO saves (user_id, item_id, target, status) VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id, item_id, target) DO UPDATE SET status=EXCLUDED.status, error='', updated_at=now()
		WHERE saves.status = 'failed'`, DefaultUserID, itemID, TargetLocal, StatusQueued)
	if err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23503" {
			return Save{}, false, ErrNotFound
		}
		return Save{}, false, err
	}
	s, err := d.scanSave(d.pool.QueryRow(ctx, `SELECT id, item_id, target, status, file_path, error, updated_at FROM saves
		WHERE user_id=$1 AND item_id=$2 AND target=$3`, DefaultUserID, itemID, TargetLocal))
	return s, tag.RowsAffected() > 0, err
}

func (d *DB) GetSave(ctx context.Context, id int64) (Save, error) {
	return d.scanSave(d.pool.QueryRow(ctx, `SELECT id, item_id, target, status, file_path, error, updated_at FROM saves WHERE id=$1`, id))
}

func (d *DB) scanSave(row pgx.Row) (Save, error) {
	var s Save
	err := row.Scan(&s.ID, &s.ItemID, &s.Target, &s.Status, &s.FilePath, &s.Error, &s.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, ErrNotFound
	}
	return s, err
}

func (d *DB) UpdateSave(ctx context.Context, id int64, status, filePath, errMsg string) error {
	_, err := d.pool.Exec(ctx, `UPDATE saves SET status=$2, file_path=$3, error=$4, updated_at=now() WHERE id=$1`, id, status, filePath, errMsg)
	return err
}

// PendingSaves returns jobs left unfinished by a previous run, reset to queued.
func (d *DB) PendingSaves(ctx context.Context) ([]int64, error) {
	if _, err := d.pool.Exec(ctx, `UPDATE saves SET status='queued' WHERE status='downloading'`); err != nil {
		return nil, err
	}
	rows, err := d.pool.Query(ctx, `SELECT id FROM saves WHERE status='queued' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func nullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}
