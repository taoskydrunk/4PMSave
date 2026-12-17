package db

import (
	"context"
	"errors"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Watch is a followed hashtag or search that is synced on a schedule.
type Watch struct {
	ID              int64      `json:"id"`
	Platform        string     `json:"platform"`
	Query           string     `json:"query"`
	IntervalMinutes int        `json:"interval_minutes"`
	MaxItems        int        `json:"max_items"`
	Enabled         bool       `json:"enabled"`
	AutoDownload    bool       `json:"auto_download"`
	AutoMedia       string     `json:"auto_media"`        // all | video | image
	AutoMaxAgeDays  int        `json:"auto_max_age_days"` // 0 = any age
	NextRunAt       time.Time  `json:"next_run_at"`
	LastRunAt       *time.Time `json:"last_run_at"`
	LastStatus      string     `json:"last_status"`
	LastError       string     `json:"last_error,omitempty"`
	ItemCount       int        `json:"item_count"`
	NewCount        int        `json:"new_count"`
}

// Auto-download media rules.
const (
	AutoMediaAll   = "all"
	AutoMediaVideo = "video"
	AutoMediaImage = "image"
)

// MaxAutoAgeDays caps the post-age rule (about ten years).
const MaxAutoAgeDays = 3650

// WantsAuto reports whether the watch's auto-download rules take item at now.
func (w Watch) WantsAuto(it Item, now time.Time) bool {
	if !w.AutoDownload {
		return false
	}
	if w.AutoMedia != "" && w.AutoMedia != AutoMediaAll && it.MediaType != w.AutoMedia {
		return false
	}
	// a post without a date passes: better one file too many than a lost one
	if w.AutoMaxAgeDays > 0 && !it.PostedAt.IsZero() && now.Sub(it.PostedAt) > time.Duration(w.AutoMaxAgeDays)*24*time.Hour {
		return false
	}
	return true
}

type SyncRun struct {
	ID         int64      `json:"id"`
	WatchID    int64      `json:"watch_id"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Status     string     `json:"status"`
	Found      int        `json:"found"`
	NewCount   int        `json:"new_count"`
	AutoQueued int        `json:"auto_queued"`
	Error      string     `json:"error,omitempty"`
}

const watchCols = `w.id, w.platform, w.query, w.interval_minutes, w.max_items, w.enabled, w.auto_download,
	w.auto_media, w.auto_max_age_days, w.next_run_at, w.last_run_at, w.last_status, w.last_error,
	(SELECT count(*) FROM watch_items wi WHERE wi.watch_id = w.id),
	(SELECT count(*) FROM watch_items wi WHERE wi.watch_id = w.id AND wi.first_seen_at > now() - interval '24 hours')`

func scanWatch(row pgx.Row) (Watch, error) {
	var w Watch
	err := row.Scan(&w.ID, &w.Platform, &w.Query, &w.IntervalMinutes, &w.MaxItems, &w.Enabled, &w.AutoDownload,
		&w.AutoMedia, &w.AutoMaxAgeDays, &w.NextRunAt, &w.LastRunAt, &w.LastStatus, &w.LastError, &w.ItemCount, &w.NewCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return w, ErrNotFound
	}
	return w, err
}

// ListWatches returns every watch, the platforms of one query next to each other.
func (d *DB) ListWatches(ctx context.Context) ([]Watch, error) {
	return d.queryWatches(ctx, `SELECT `+watchCols+` FROM watches w WHERE w.user_id=$1 ORDER BY lower(w.query), w.platform`, DefaultUserID)
}

func (d *DB) queryWatches(ctx context.Context, sql string, args ...any) ([]Watch, error) {
	rows, err := d.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Watch{}
	for rows.Next() {
		w, err := scanWatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (d *DB) GetWatch(ctx context.Context, id int64) (Watch, error) {
	return scanWatch(d.pool.QueryRow(ctx, `SELECT `+watchCols+` FROM watches w WHERE w.id=$1 AND w.user_id=$2`, id, DefaultUserID))
}

// FindWatch returns the watch for platform and query (case-insensitive).
func (d *DB) FindWatch(ctx context.Context, platform, query string) (Watch, error) {
	return scanWatch(d.pool.QueryRow(ctx, `SELECT `+watchCols+` FROM watches w WHERE w.user_id=$1 AND w.platform=$2 AND lower(w.query)=lower($3)`,
		DefaultUserID, platform, strings.TrimSpace(query)))
}

// FindWatches returns the watches for query on every platform.
func (d *DB) FindWatches(ctx context.Context, query string) ([]Watch, error) {
	return d.queryWatches(ctx, `SELECT `+watchCols+` FROM watches w WHERE w.user_id=$1 AND lower(w.query)=lower($2) ORDER BY w.platform`,
		DefaultUserID, strings.TrimSpace(query))
}

// CreateWatch adds a watch that is due immediately.
func (d *DB) CreateWatch(ctx context.Context, w Watch) (Watch, error) {
	var id int64
	if w.AutoMedia == "" {
		w.AutoMedia = AutoMediaAll
	}
	err := d.pool.QueryRow(ctx, `INSERT INTO watches (user_id, platform, query, interval_minutes, max_items, enabled, auto_download, auto_media, auto_max_age_days)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
		DefaultUserID, w.Platform, strings.TrimSpace(w.Query), w.IntervalMinutes, w.MaxItems, w.Enabled, w.AutoDownload,
		w.AutoMedia, w.AutoMaxAgeDays).Scan(&id)
	if err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			return Watch{}, ErrDuplicate
		}
		return Watch{}, err
	}
	return d.GetWatch(ctx, id)
}

type WatchUpdate struct {
	IntervalMinutes *int    `json:"interval_minutes"`
	MaxItems        *int    `json:"max_items"`
	Enabled         *bool   `json:"enabled"`
	AutoDownload    *bool   `json:"auto_download"`
	AutoMedia       *string `json:"auto_media"`
	AutoMaxAgeDays  *int    `json:"auto_max_age_days"`
}

func (d *DB) UpdateWatch(ctx context.Context, id int64, u WatchUpdate) (Watch, error) {
	tag, err := d.pool.Exec(ctx, `UPDATE watches SET
		interval_minutes = COALESCE($2, interval_minutes),
		max_items = COALESCE($3, max_items),
		enabled = COALESCE($4, enabled),
		auto_download = COALESCE($5, auto_download),
		auto_media = COALESCE($7, auto_media),
		auto_max_age_days = COALESCE($8, auto_max_age_days)
		WHERE id=$1 AND user_id=$6`, id, u.IntervalMinutes, u.MaxItems, u.Enabled, u.AutoDownload, DefaultUserID,
		u.AutoMedia, u.AutoMaxAgeDays)
	if err != nil {
		return Watch{}, err
	}
	if tag.RowsAffected() == 0 {
		return Watch{}, ErrNotFound
	}
	return d.GetWatch(ctx, id)
}

func (d *DB) DeleteWatch(ctx context.Context, id int64) error {
	tag, err := d.pool.Exec(ctx, `DELETE FROM watches WHERE id=$1 AND user_id=$2`, id, DefaultUserID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// DueWatches returns enabled watches on the given platforms whose next run
// time has passed, oldest first.
func (d *DB) DueWatches(ctx context.Context, now time.Time, platforms []string) ([]int64, error) {
	rows, err := d.pool.Query(ctx, `SELECT id FROM watches WHERE enabled AND last_status <> 'running' AND next_run_at <= $1 AND platform = ANY($2) ORDER BY next_run_at`, now, platforms)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// StartRun marks the watch running and opens a sync run. It fails with
// ErrDuplicate when the watch is already running.
func (d *DB) StartRun(ctx context.Context, watchID int64) (int64, error) {
	var runID int64
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE watches SET last_status='running', last_error='' WHERE id=$1 AND last_status <> 'running'`, watchID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			if _, err := d.GetWatch(ctx, watchID); err != nil {
				return err
			}
			return ErrDuplicate
		}
		return tx.QueryRow(ctx, `INSERT INTO sync_runs (watch_id) VALUES ($1) RETURNING id`, watchID).Scan(&runID)
	})
	return runID, err
}

// FinishRun links the found items to the watch, closes the run and schedules
// the next one with ±10% jitter so syncs do not line up into a pattern.
func (d *DB) FinishRun(ctx context.Context, runID, watchID int64, itemIDs []int64, runErr error) (newCount int, err error) {
	err = pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		for _, id := range itemIDs {
			tag, err := tx.Exec(ctx, `INSERT INTO watch_items (watch_id, item_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, watchID, id)
			if err != nil {
				return err
			}
			newCount += int(tag.RowsAffected())
		}
		status, msg := "ok", ""
		if runErr != nil {
			status, msg = "failed", runErr.Error()
		}
		if _, err := tx.Exec(ctx, `UPDATE sync_runs SET finished_at=now(), status=$2, found=$3, new_count=$4, error=$5 WHERE id=$1`,
			runID, status, len(itemIDs), newCount, msg); err != nil {
			return err
		}
		var interval int
		if err := tx.QueryRow(ctx, `SELECT interval_minutes FROM watches WHERE id=$1`, watchID).Scan(&interval); err != nil {
			return err
		}
		next := time.Duration(float64(interval)*(0.9+0.2*rand.Float64())) * time.Minute
		if runErr != nil && next > time.Hour {
			next = time.Hour // retry failures sooner
		}
		_, err := tx.Exec(ctx, `UPDATE watches SET last_status=$2, last_error=$3, last_run_at=now(), next_run_at=now() + $4::interval WHERE id=$1`,
			watchID, status, msg, next.String())
		return err
	})
	return newCount, err
}

// SetRunAutoQueued records how many downloads a run started by itself.
func (d *DB) SetRunAutoQueued(ctx context.Context, runID int64, n int) error {
	_, err := d.pool.Exec(ctx, `UPDATE sync_runs SET auto_queued=$2 WHERE id=$1`, runID, n)
	return err
}

// ResetRunning clears runs left "running" by a crash so they can run again.
func (d *DB) ResetRunning(ctx context.Context) error {
	_, err := d.pool.Exec(ctx, `UPDATE sync_runs SET status='failed', error='interrupted', finished_at=now() WHERE status='running'`)
	if err == nil {
		_, err = d.pool.Exec(ctx, `UPDATE watches SET last_status='failed', last_error='interrupted' WHERE last_status='running'`)
	}
	return err
}

func (d *DB) ListRuns(ctx context.Context, watchID int64, limit int) ([]SyncRun, error) {
	rows, err := d.pool.Query(ctx, `SELECT id, watch_id, started_at, finished_at, status, found, new_count, auto_queued, error
		FROM sync_runs WHERE watch_id=$1 ORDER BY started_at DESC LIMIT $2`, watchID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (SyncRun, error) {
		var s SyncRun
		err := r.Scan(&s.ID, &s.WatchID, &s.StartedAt, &s.FinishedAt, &s.Status, &s.Found, &s.NewCount, &s.AutoQueued, &s.Error)
		return s, err
	})
}
