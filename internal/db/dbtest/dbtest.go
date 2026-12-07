// Package dbtest gives each test its own empty PostgreSQL schema.
package dbtest

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

// New opens a migrated database in a fresh schema, dropped after the test.
// It skips the test when TEST_DATABASE_URL is not set.
func New(t testing.TB) *db.DB {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL not set (docker compose up -d, then export TEST_DATABASE_URL=postgres://fourpm:fourpm@127.0.0.1:5432/fourpm?sslmode=disable)")
	}
	ctx := context.Background()
	schema := fmt.Sprintf("test_%d", rand.Int64())
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	d, err := db.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.Close()
		admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
		admin.Close(ctx)
	})
	return d
}
