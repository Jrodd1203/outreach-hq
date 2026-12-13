package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
)

// InTx runs fn inside one transaction. The transaction commits if fn returns
// nil and rolls back if fn returns an error or panics, so a multi-step change
// is applied completely or not at all.
//
// fn must use only the queries it is given. It must not make network calls:
// a slow call would hold the transaction, and its locks, open.
func InTx(ctx context.Context, pool *pgxpool.Pool, fn func(q *dbgen.Queries) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	// Rollback after a successful commit is a harmless no-op, so deferring it
	// covers both an error return and a panic.
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if err := fn(dbgen.New(tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

var _ dbgen.DBTX = (pgx.Tx)(nil)
