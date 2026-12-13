// Package dbtest supports integration tests that need a real PostgreSQL.
package dbtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jrodd1203/outreach-hq/internal/db"
)

// EnvVar names the environment variable holding the test database URL.
const EnvVar = "TEST_DATABASE_URL"

// URL returns the test database URL. It skips the calling test when the
// variable is unset, so `go test ./...` works without a database, while
// `make test` and CI set it and run everything.
//
// A URL that is set but unreachable is not skipped: the test fails. In CI,
// an unset URL fails too.
func URL(t testing.TB) string {
	t.Helper()
	u := os.Getenv(EnvVar)
	if u == "" {
		// CI sets CI=true. There, running without a database would report
		// success while testing almost nothing, so it is a failure instead.
		if os.Getenv("CI") != "" {
			t.Fatalf("%s is not set in CI; database integration tests must not be skipped", EnvVar)
		}
		t.Skipf("%s is not set; skipping database integration test", EnvVar)
	}
	return u
}

// NewDatabase creates an empty database on the test server and returns its
// URL. The database is dropped when the test finishes. Each test gets its own,
// so tests can run in parallel and never see each other's data.
//
// The database has no schema. Apply migrations if the test needs tables.
func NewDatabase(t testing.TB) string {
	t.Helper()
	adminURL := URL(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("connect to test server: %v", err)
	}
	defer admin.Close(context.Background())

	name := "t_" + randomHex(t, 8)
	// name is generated above from hex digits, so it is safe to interpolate.
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create test database: %v", err)
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		conn, err := pgx.Connect(ctx, adminURL)
		if err != nil {
			t.Errorf("connect to drop test database %s: %v", name, err)
			return
		}
		defer conn.Close(context.Background())
		if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("drop test database %s: %v", name, err)
		}
	})

	parsed, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("%s must be a URL (postgres://...): %v", EnvVar, err)
	}
	parsed.Path = "/" + name
	return parsed.String()
}

func randomHex(t testing.TB, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("generate random name: %v", err)
	}
	return hex.EncodeToString(b)
}

// NewPool returns a connection pool on a fresh database with every migration
// applied. This is what most integration tests want. The pool is closed and
// the database dropped when the test finishes.
func NewPool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pool, err := db.Open(ctx, NewDatabase(t))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(pool.Close)

	migrator, err := db.NewMigrator(pool)
	if err != nil {
		t.Fatalf("load migrations: %v", err)
	}
	if _, err := migrator.Up(ctx); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}
	return pool
}
