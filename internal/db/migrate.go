package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"github.com/Jrodd1203/outreach-hq/db/migrations"
)

// ErrMigrationsPending means the database schema is older than this binary expects.
var ErrMigrationsPending = errors.New("database migrations are pending; run `outreach-hq migrate`")

// Migrator applies the embedded migrations and reports whether any are pending.
type Migrator struct {
	provider *goose.Provider
}

// NewMigrator prepares the embedded migrations for pool's database. It does
// not touch the database.
func NewMigrator(pool *pgxpool.Pool) (*Migrator, error) {
	// A session-level advisory lock makes concurrent `migrate` runs wait for
	// each other instead of racing.
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return nil, fmt.Errorf("create migration lock: %w", err)
	}
	provider, err := goose.NewProvider(
		goose.DialectPostgres,
		stdlib.OpenDBFromPool(pool),
		migrations.FS,
		goose.WithSessionLocker(locker),
	)
	if err != nil {
		return nil, fmt.Errorf("load migrations: %w", err)
	}
	return &Migrator{provider: provider}, nil
}

// Up applies every pending migration and returns how many it applied.
// Running it when nothing is pending is a no-op.
func (m *Migrator) Up(ctx context.Context) (int, error) {
	results, err := m.provider.Up(ctx)
	if err != nil {
		return len(results), fmt.Errorf("apply migrations: %w", err)
	}
	return len(results), nil
}

// Pending reports whether any embedded migration has not been applied.
func (m *Migrator) Pending(ctx context.Context) (bool, error) {
	pending, err := m.provider.HasPending(ctx)
	if err != nil {
		return false, fmt.Errorf("check migrations: %w", err)
	}
	return pending, nil
}

// Readiness reports whether the database can serve the application: it is
// reachable and its schema is current.
type Readiness struct {
	Pool     *pgxpool.Pool
	Migrator *Migrator
}

// Ready returns nil when the database is reachable and fully migrated.
func (r Readiness) Ready(ctx context.Context) error {
	if err := r.Pool.Ping(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	pending, err := r.Migrator.Pending(ctx)
	if err != nil {
		return err
	}
	if pending {
		return ErrMigrationsPending
	}
	return nil
}
