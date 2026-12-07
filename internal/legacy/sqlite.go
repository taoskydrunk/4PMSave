// Package legacy imports data from the SQLite database used before v0.0.3.
package legacy

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	_ "modernc.org/sqlite"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

type Stats struct{ Items, Saves int }

// ImportSQLite copies media items and finished or failed saves from an old
// 4pmsave.db into PostgreSQL. Running it twice is safe: items are upserted
// and existing saves are left alone.
func ImportSQLite(ctx context.Context, path string, to *db.DB) (Stats, error) {
	var st Stats
	src, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return st, err
	}
	defer src.Close()

	hasMedia := false
	cols, err := src.QueryContext(ctx, `SELECT name FROM pragma_table_info('media_items')`)
	if err != nil {
		return st, fmt.Errorf("read %s: %w", path, err)
	}
	for cols.Next() {
		var n string
		cols.Scan(&n)
		if n == "media_urls" {
			hasMedia = true
		}
	}
	cols.Close()
	mediaCol := "'[]'"
	if hasMedia {
		mediaCol = "media_urls"
	}
	rows, err := src.QueryContext(ctx, `SELECT id, platform, external_id, url, media_type, caption, author, hashtags, posted_at, thumb_url, `+mediaCol+` FROM media_items ORDER BY id`)
	if err != nil {
		return st, err
	}
	var items []db.Item
	var oldIDs []int64
	for rows.Next() {
		var it db.Item
		var oldID int64
		var tags, media string
		var posted sql.NullTime
		if err := rows.Scan(&oldID, &it.Platform, &it.ExternalID, &it.URL, &it.MediaType, &it.Caption, &it.Author, &tags, &posted, &it.ThumbURL, &media); err != nil {
			rows.Close()
			return st, err
		}
		json.Unmarshal([]byte(tags), &it.Hashtags)
		json.Unmarshal([]byte(media), &it.MediaURLs)
		if posted.Valid {
			it.PostedAt = posted.Time
		}
		items = append(items, it)
		oldIDs = append(oldIDs, oldID)
	}
	rows.Close()
	if len(items) == 0 {
		return st, nil
	}
	newIDs, _, err := to.UpsertItems(ctx, items)
	if err != nil {
		return st, err
	}
	st.Items = len(newIDs)
	idMap := map[int64]int64{}
	for i, old := range oldIDs {
		idMap[old] = newIDs[i]
	}

	srows, err := src.QueryContext(ctx, `SELECT item_id, status, file_path, error FROM saves WHERE target='local' AND status IN ('done','failed')`)
	if err != nil {
		return st, err
	}
	defer srows.Close()
	for srows.Next() {
		var oldItem int64
		var status, path, msg string
		if err := srows.Scan(&oldItem, &status, &path, &msg); err != nil {
			return st, err
		}
		id, ok := idMap[oldItem]
		if !ok {
			continue
		}
		sv, created, err := to.QueueSave(ctx, id)
		if err != nil {
			return st, err
		}
		if !created && sv.Status == db.StatusDone {
			continue // already imported
		}
		if err := to.UpdateSave(ctx, sv.ID, status, path, msg); err != nil {
			return st, err
		}
		st.Saves++
	}
	return st, srows.Err()
}
