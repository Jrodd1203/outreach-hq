package db_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jrodd1203/outreach-hq/db/migrations"
	"github.com/Jrodd1203/outreach-hq/internal/db"
	"github.com/Jrodd1203/outreach-hq/internal/dbtest"
)

// openEmpty returns a pool on a fresh database with no schema.
func openEmpty(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := db.Open(context.Background(), dbtest.NewDatabase(t))
	if err != nil {
		t.Fatalf("db.Open() error = %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// openMigrated returns a pool on a fresh database with every migration applied.
func openMigrated(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := openEmpty(t)
	m, err := db.NewMigrator(pool)
	if err != nil {
		t.Fatalf("db.NewMigrator() error = %v", err)
	}
	if _, err := m.Up(context.Background()); err != nil {
		t.Fatalf("Up() error = %v", err)
	}
	return pool
}

func TestMigrateAppliesOnceAndIsIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := openEmpty(t)

	m, err := db.NewMigrator(pool)
	if err != nil {
		t.Fatalf("db.NewMigrator() error = %v", err)
	}

	if pending, err := m.Pending(ctx); err != nil || !pending {
		t.Fatalf("Pending() on empty database = %v, %v; want true, nil", pending, err)
	}

	applied, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("Up() error = %v", err)
	}
	if applied == 0 {
		t.Fatal("Up() applied 0 migrations on an empty database")
	}

	if pending, err := m.Pending(ctx); err != nil || pending {
		t.Fatalf("Pending() after Up = %v, %v; want false, nil", pending, err)
	}

	again, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("second Up() error = %v", err)
	}
	if again != 0 {
		t.Errorf("second Up() applied %d migrations, want 0", again)
	}
}

func TestReadinessFollowsMigrationState(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := openEmpty(t)

	m, err := db.NewMigrator(pool)
	if err != nil {
		t.Fatalf("db.NewMigrator() error = %v", err)
	}
	ready := db.Readiness{Pool: pool, Migrator: m}

	if err := ready.Ready(ctx); !errors.Is(err, db.ErrMigrationsPending) {
		t.Fatalf("Ready() before migrating = %v, want db.ErrMigrationsPending", err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("Up() error = %v", err)
	}
	if err := ready.Ready(ctx); err != nil {
		t.Errorf("Ready() after migrating = %v, want nil", err)
	}
}

func TestIdentityAndTenancyTablesExist(t *testing.T) {
	t.Parallel()
	pool := openMigrated(t)

	for _, table := range []string{"organizations", "users", "organization_members", "sessions"} {
		var exists bool
		err := pool.QueryRow(context.Background(),
			`SELECT EXISTS (SELECT 1 FROM information_schema.tables
			                WHERE table_schema = 'public' AND table_name = $1)`, table).Scan(&exists)
		if err != nil {
			t.Fatalf("look up %s: %v", table, err)
		}
		if !exists {
			t.Errorf("table %s does not exist after migrating", table)
		}
	}
}

func TestIdentityConstraints(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := openMigrated(t)

	var orgID, userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO organizations (name) VALUES ('Example Org') RETURNING id`).Scan(&orgID); err != nil {
		t.Fatalf("insert organization: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (oidc_issuer, oidc_subject, email, display_name)
		 VALUES ('https://issuer.example', 'subject-1', 'lead@example.org', 'Sample Lead')
		 RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO organization_members (organization_id, user_id) VALUES ($1, $2)`, orgID, userID); err != nil {
		t.Fatalf("insert organization member: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ('\x01', $1, now() + interval '1 day')`,
		userID); err != nil {
		t.Fatalf("insert session: %v", err)
	}

	rejected := []struct {
		name string
		// SQLSTATE: 23505 unique violation, 23514 check violation, 23503 foreign key violation.
		wantCode string
		sql      string
		args     []any
	}{
		{
			name:     "same issuer and subject twice",
			wantCode: "23505",
			sql: `INSERT INTO users (oidc_issuer, oidc_subject, email, display_name)
			      VALUES ('https://issuer.example', 'subject-1', 'other@example.org', 'Other')`,
		},
		{
			name:     "email that is not lowercase",
			wantCode: "23514",
			sql: `INSERT INTO users (oidc_issuer, oidc_subject, email, display_name)
			      VALUES ('https://issuer.example', 'subject-2', 'Lead@Example.org', 'Mixed Case')`,
		},
		{
			name:     "same member twice in one organization",
			wantCode: "23505",
			sql:      `INSERT INTO organization_members (organization_id, user_id) VALUES ($1, $2)`,
			args:     []any{orgID, userID},
		},
		{
			name:     "member of an organization that does not exist",
			wantCode: "23503",
			sql:      `INSERT INTO organization_members (organization_id, user_id) VALUES (gen_random_uuid(), $1)`,
			args:     []any{userID},
		},
		{
			name:     "same session token hash twice",
			wantCode: "23505",
			sql:      `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ('\x01', $1, now())`,
			args:     []any{userID},
		},
		{
			name:     "deleting a user who is still an organization member",
			wantCode: "23503",
			sql:      `DELETE FROM users WHERE id = $1`,
			args:     []any{userID},
		},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			_, err := pool.Exec(ctx, tt.sql, tt.args...)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) {
				t.Fatalf("error = %v, want a PostgreSQL error with code %s", err, tt.wantCode)
			}
			if pgErr.Code != tt.wantCode {
				t.Errorf("SQLSTATE = %s (%s), want %s", pgErr.Code, pgErr.Message, tt.wantCode)
			}
		})
	}

	// The same subject under a different issuer is a different person.
	if _, err := pool.Exec(ctx,
		`INSERT INTO users (oidc_issuer, oidc_subject, email, display_name)
		 VALUES ('https://other-issuer.example', 'subject-1', 'lead@example.org', 'Same Subject')`); err != nil {
		t.Errorf("same subject under another issuer was rejected: %v", err)
	}
}

func TestDeletingAUserDeletesTheirSessions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := openMigrated(t)

	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (oidc_issuer, oidc_subject, email, display_name)
		 VALUES ('https://issuer.example', 'subject-1', 'lead@example.org', 'Sample Lead')
		 RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ('\x02', $1, now())`, userID); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID); err != nil {
		t.Fatalf("delete user: %v", err)
	}

	var remaining int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sessions`).Scan(&remaining); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if remaining != 0 {
		t.Errorf("%d sessions remain after deleting their user, want 0", remaining)
	}
}

func TestEmbeddedMigrationFilesFollowTheRules(t *testing.T) {
	t.Parallel()
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatalf("read embedded migrations: %v", err)
	}

	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		t.Fatal("no embedded migrations found")
	}

	// fs.ReadDir returns names sorted, so zero-padded prefixes are in order.
	for i, name := range names {
		wantPrefix := fmt.Sprintf("%05d_", i+1)
		if !strings.HasPrefix(name, wantPrefix) {
			t.Errorf("migration %q: want prefix %q (numbered from 00001 with no gaps or duplicates)", name, wantPrefix)
		}

		body, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if !strings.Contains(string(body), "-- +goose Up") {
			t.Errorf("migration %q has no `-- +goose Up` section", name)
		}
		// Migrations are forward-only: a mistake is fixed by a new migration.
		if strings.Contains(string(body), "-- +goose Down") {
			t.Errorf("migration %q has a Down section; migrations are forward-only", name)
		}
	}
}
