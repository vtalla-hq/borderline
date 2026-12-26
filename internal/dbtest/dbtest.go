// Package dbtest gives each test its own empty PostgreSQL schema.
package dbtest

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// URL returns a database URL that only this test uses. The test is skipped if
// BORDERLINE_TEST_DATABASE_URL is not set; `make test-db` and CI set it.
func URL(t *testing.T) string {
	t.Helper()
	base := os.Getenv("BORDERLINE_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("BORDERLINE_TEST_DATABASE_URL is not set; run make test-db")
	}
	schema := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	exec := func(ctx context.Context, sql string) {
		conn, err := pgx.Connect(ctx, base)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(ctx) }()
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Error(err)
		}
	}
	exec(t.Context(), "CREATE SCHEMA "+schema)
	t.Cleanup(func() { exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })

	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}
