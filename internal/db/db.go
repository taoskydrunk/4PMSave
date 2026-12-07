// Package db stores media items, searches and save jobs in SQLite.
package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// DefaultUserID is used until login exists. Keeping user_id in the schema
// lets auth be added later without a migration of existing rows.
const DefaultUserID = 1

const (
	StatusQueued      = "queued"
	StatusDownloading = "downloading"
	StatusDone        = "done"
	StatusFailed      = "failed"

	TargetLocal = "local"
)

var ErrNotFound = errors.New("not found")

type Item struct {
	ID         int64     `json:"id"`
	Platform   string    `json:"platform"`
	ExternalID string    `json:"external_id"`
	URL        string    `json:"url"`
	MediaType  string    `json:"media_type"`
	Caption    string    `json:"caption"`
	Author     string    `json:"author"`
	Hashtags   []string  `json:"hashtags"`
	PostedAt   time.Time `json:"posted_at"`
	ThumbURL   string    `json:"thumb_url"`
	MediaURLs  []string  `json:"-"` // direct image links, when the source gives them
	Save       *Save     `json:"save,omitempty"`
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

type DB struct{ sql *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS users (
  id INTEGER PRIMARY KEY,
  email TEXT
);
INSERT OR IGNORE INTO users (id, email) VALUES (1, NULL);

CREATE TABLE IF NOT EXISTS media_items (
  id INTEGER PRIMARY KEY,
  platform TEXT NOT NULL,
  external_id TEXT NOT NULL,
  url TEXT NOT NULL,
  media_type TEXT NOT NULL DEFAULT 'video',
  caption TEXT NOT NULL DEFAULT '',
  author TEXT NOT NULL DEFAULT '',
  hashtags TEXT NOT NULL DEFAULT '[]',
  posted_at TIMESTAMP,
  thumb_url TEXT NOT NULL DEFAULT '',
  fetched_at TIMESTAMP NOT NULL,
  UNIQUE (platform, external_id)
);
CREATE INDEX IF NOT EXISTS idx_items_posted ON media_items (posted_at);

CREATE TABLE IF NOT EXISTS searches (
  id INTEGER PRIMARY KEY,
  platform TEXT NOT NULL,
  query TEXT NOT NULL,
  fetched_at TIMESTAMP NOT NULL,
  UNIQUE (platform, query)
);

CREATE TABLE IF NOT EXISTS search_results (
  search_id INTEGER NOT NULL REFERENCES searches(id) ON DELETE CASCADE,
  item_id INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
  PRIMARY KEY (search_id, item_id)
);

CREATE TABLE IF NOT EXISTS saves (
  id INTEGER PRIMARY KEY,
  user_id INTEGER NOT NULL DEFAULT 1 REFERENCES users(id),
  item_id INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
  target TEXT NOT NULL,
  status TEXT NOT NULL,
  file_path TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMP NOT NULL,
  updated_at TIMESTAMP NOT NULL,
  UNIQUE (user_id, item_id, target)
);
`

func Open(path string) (*DB, error) {
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	s, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	s.SetMaxOpenConns(1) // SQLite: one writer; avoids SQLITE_BUSY under concurrent workers
	if _, err := s.Exec(schema); err != nil {
		s.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if err := addColumn(s, "media_items", "media_urls", "TEXT NOT NULL DEFAULT '[]'"); err != nil {
		s.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return &DB{sql: s}, nil
}

func (d *DB) Close() error { return d.sql.Close() }

// addColumn adds a column to a table created by an older version.
func addColumn(s *sql.DB, table, col, def string) error {
	rows, err := s.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if name == col {
			return nil
		}
	}
	rows.Close()
	_, err = s.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` ` + def)
	return err
}

// RecentSearch returns the cached items of a search fetched after since.
func (d *DB) RecentSearch(ctx context.Context, platform, query string, since time.Time) ([]Item, bool, error) {
	var id int64
	var fetched time.Time
	err := d.sql.QueryRowContext(ctx, `SELECT id, fetched_at FROM searches WHERE platform=? AND query=?`, platform, query).Scan(&id, &fetched)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && fetched.Before(since)) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	items, err := d.listItems(ctx, `JOIN search_results sr ON sr.item_id = m.id WHERE sr.search_id = ?`, []any{id}, "newest")
	return items, true, err
}

// StoreSearch upserts items and records them as the result of the search.
func (d *DB) StoreSearch(ctx context.Context, platform, query string, items []Item) ([]Item, error) {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	var sid int64
	err = tx.QueryRowContext(ctx, `INSERT INTO searches (platform, query, fetched_at) VALUES (?, ?, ?)
		ON CONFLICT(platform, query) DO UPDATE SET fetched_at=excluded.fetched_at RETURNING id`, platform, query, now).Scan(&sid)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM search_results WHERE search_id=?`, sid); err != nil {
		return nil, err
	}
	for _, it := range items {
		tags, _ := json.Marshal(it.Hashtags)
		if it.MediaURLs == nil {
			it.MediaURLs = []string{}
		}
		media, _ := json.Marshal(it.MediaURLs)
		var id int64
		err := tx.QueryRowContext(ctx, `INSERT INTO media_items
			(platform, external_id, url, media_type, caption, author, hashtags, posted_at, thumb_url, media_urls, fetched_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(platform, external_id) DO UPDATE SET
			  url=excluded.url, media_type=excluded.media_type, caption=excluded.caption, author=excluded.author,
			  hashtags=excluded.hashtags, posted_at=excluded.posted_at, thumb_url=excluded.thumb_url, media_urls=excluded.media_urls, fetched_at=excluded.fetched_at
			RETURNING id`,
			it.Platform, it.ExternalID, it.URL, it.MediaType, it.Caption, it.Author, string(tags), nullTime(it.PostedAt), it.ThumbURL, string(media), now).Scan(&id)
		if err != nil {
			return nil, fmt.Errorf("upsert %s/%s: %w", it.Platform, it.ExternalID, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO search_results (search_id, item_id) VALUES (?, ?)`, sid, id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.listItems(ctx, `JOIN search_results sr ON sr.item_id = m.id WHERE sr.search_id = ?`, []any{sid}, "newest")
}

type LibraryFilter struct {
	Platform string
	Hashtag  string // without '#'
	Status   string // "" (downloaded only), "all", "unsaved", or a save status
	Sort     string // "newest" (default) or "oldest"
}

func (d *DB) Library(ctx context.Context, f LibraryFilter) ([]Item, error) {
	var where []string
	var args []any
	if f.Platform != "" {
		where = append(where, `m.platform = ?`)
		args = append(args, f.Platform)
	}
	if f.Hashtag != "" {
		where = append(where, `EXISTS (SELECT 1 FROM json_each(m.hashtags) WHERE lower(value) = lower(?))`)
		args = append(args, strings.TrimPrefix(f.Hashtag, "#"))
	}
	switch f.Status {
	case "", "saved":
		where = append(where, `s.status = 'done'`)
	case "all":
	case "unsaved":
		where = append(where, `s.id IS NULL`)
	default:
		where = append(where, `s.status = ?`)
		args = append(args, f.Status)
	}
	clause := ""
	if len(where) > 0 {
		clause = "WHERE " + strings.Join(where, " AND ")
	}
	return d.listItems(ctx, clause, args, f.Sort)
}

func (d *DB) listItems(ctx context.Context, clause string, args []any, sort string) ([]Item, error) {
	order := "DESC"
	if sort == "oldest" {
		order = "ASC"
	}
	q := `SELECT m.id, m.platform, m.external_id, m.url, m.media_type, m.caption, m.author, m.hashtags, m.posted_at, m.thumb_url, m.media_urls,
		s.id, s.target, s.status, s.file_path, s.error, s.updated_at
		FROM media_items m
		LEFT JOIN saves s ON s.item_id = m.id AND s.user_id = ` + fmt.Sprint(DefaultUserID) + ` AND s.target = '` + TargetLocal + `'
		` + clause + `
		ORDER BY m.posted_at IS NULL, m.posted_at ` + order + `, m.id ` + order
	rows, err := d.sql.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Item{}
	for rows.Next() {
		var it Item
		var tags, media string
		var posted sql.NullTime
		var sid sql.NullInt64
		var target, status, path, serr sql.NullString
		var updated sql.NullTime
		if err := rows.Scan(&it.ID, &it.Platform, &it.ExternalID, &it.URL, &it.MediaType, &it.Caption, &it.Author, &tags, &posted, &it.ThumbURL, &media,
			&sid, &target, &status, &path, &serr, &updated); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(tags), &it.Hashtags)
		_ = json.Unmarshal([]byte(media), &it.MediaURLs)
		if it.Hashtags == nil {
			it.Hashtags = []string{}
		}
		if posted.Valid {
			it.PostedAt = posted.Time
		}
		if sid.Valid {
			it.Save = &Save{ID: sid.Int64, ItemID: it.ID, Target: target.String, Status: status.String, FilePath: path.String, Error: serr.String, UpdatedAt: updated.Time}
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

func (d *DB) GetItem(ctx context.Context, id int64) (Item, error) {
	items, err := d.listItems(ctx, `WHERE m.id = ?`, []any{id}, "newest")
	if err != nil {
		return Item{}, err
	}
	if len(items) == 0 {
		return Item{}, ErrNotFound
	}
	return items[0], nil
}

// QueueSave creates a local save job, or re-queues a failed one.
// It returns the save and whether a new job must be dispatched.
func (d *DB) QueueSave(ctx context.Context, itemID int64) (Save, bool, error) {
	now := time.Now().UTC()
	res, err := d.sql.ExecContext(ctx, `INSERT INTO saves (user_id, item_id, target, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id, item_id, target) DO UPDATE SET status=excluded.status, error='', updated_at=excluded.updated_at
		WHERE saves.status = 'failed'`,
		DefaultUserID, itemID, TargetLocal, StatusQueued, now, now)
	if err != nil {
		return Save{}, false, err
	}
	n, _ := res.RowsAffected()
	s, err := d.saveByItem(ctx, itemID)
	return s, n > 0, err
}

func (d *DB) saveByItem(ctx context.Context, itemID int64) (Save, error) {
	return d.scanSave(d.sql.QueryRowContext(ctx, `SELECT id, item_id, target, status, file_path, error, updated_at FROM saves
		WHERE user_id=? AND item_id=? AND target=?`, DefaultUserID, itemID, TargetLocal))
}

func (d *DB) GetSave(ctx context.Context, id int64) (Save, error) {
	return d.scanSave(d.sql.QueryRowContext(ctx, `SELECT id, item_id, target, status, file_path, error, updated_at FROM saves WHERE id=?`, id))
}

func (d *DB) scanSave(row *sql.Row) (Save, error) {
	var s Save
	err := row.Scan(&s.ID, &s.ItemID, &s.Target, &s.Status, &s.FilePath, &s.Error, &s.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	return s, err
}

func (d *DB) UpdateSave(ctx context.Context, id int64, status, filePath, errMsg string) error {
	_, err := d.sql.ExecContext(ctx, `UPDATE saves SET status=?, file_path=?, error=?, updated_at=? WHERE id=?`,
		status, filePath, errMsg, time.Now().UTC(), id)
	return err
}

// PendingSaves returns jobs left unfinished by a previous run, reset to queued.
func (d *DB) PendingSaves(ctx context.Context) ([]int64, error) {
	if _, err := d.sql.ExecContext(ctx, `UPDATE saves SET status='queued' WHERE status='downloading'`); err != nil {
		return nil, err
	}
	rows, err := d.sql.QueryContext(ctx, `SELECT id FROM saves WHERE status='queued' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC()
}
