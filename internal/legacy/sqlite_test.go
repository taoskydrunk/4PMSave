package legacy

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/taoskydrunk/4pmsave/internal/db"
	"github.com/taoskydrunk/4pmsave/internal/db/dbtest"
)

func TestImportSQLite(t *testing.T) {
	ctx := context.Background()
	to := dbtest.New(t)
	path := filepath.Join(t.TempDir(), "4pmsave.db")
	src, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	// schema of v0.0.2
	for _, q := range []string{
		`CREATE TABLE media_items (id INTEGER PRIMARY KEY, platform TEXT NOT NULL, external_id TEXT NOT NULL, url TEXT NOT NULL,
		 media_type TEXT NOT NULL DEFAULT 'video', caption TEXT NOT NULL DEFAULT '', author TEXT NOT NULL DEFAULT '',
		 hashtags TEXT NOT NULL DEFAULT '[]', posted_at TIMESTAMP, thumb_url TEXT NOT NULL DEFAULT '', fetched_at TIMESTAMP NOT NULL,
		 media_urls TEXT NOT NULL DEFAULT '[]', UNIQUE (platform, external_id))`,
		`CREATE TABLE saves (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL DEFAULT 1, item_id INTEGER NOT NULL, target TEXT NOT NULL,
		 status TEXT NOT NULL, file_path TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '', created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL)`,
		`INSERT INTO media_items VALUES (7, 'tiktok', 'a', 'https://t/a', 'video', 'cat', 'u', '["cat"]', '2026-12-01 10:00:00+00:00', '', '2026-12-01 10:00:00+00:00', '[]')`,
		`INSERT INTO media_items VALUES (8, 'facebook', 'b', 'https://f/b', 'image', 'dog', 'p', '["dog"]', NULL, '', '2026-12-01 10:00:00+00:00', '["https://x/1.jpg"]')`,
		`INSERT INTO saves VALUES (1, 1, 7, 'local', 'done', '/dl/a.mp4', '', '2026-12-01', '2026-12-01')`,
		`INSERT INTO saves VALUES (2, 1, 8, 'local', 'queued', '', '', '2026-12-01', '2026-12-01')`,
	} {
		if _, err := src.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	src.Close()

	for i := 0; i < 2; i++ { // importing twice is harmless
		st, err := ImportSQLite(ctx, path, to)
		if err != nil {
			t.Fatal(err)
		}
		if st.Items != 2 || (i == 0 && st.Saves != 1) || (i == 1 && st.Saves != 0) {
			t.Fatalf("run %d: %+v", i, st)
		}
	}
	saved, _ := to.Items(ctx, db.ItemFilter{Status: "saved"})
	if len(saved) != 1 || saved[0].Save.FilePath != "/dl/a.mp4" || saved[0].PostedAt.IsZero() {
		t.Fatalf("saved: %+v", saved)
	}
	all, _ := to.Items(ctx, db.ItemFilter{Platform: "facebook"})
	if len(all) != 1 || len(all[0].MediaURLs) != 1 || all[0].Save != nil {
		t.Fatalf("facebook item (queued save not imported): %+v", all)
	}
}
