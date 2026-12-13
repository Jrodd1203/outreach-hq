package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Jrodd1203/outreach-hq/internal/db"
	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
	"github.com/Jrodd1203/outreach-hq/internal/dbtest"
)

func TestInTx(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := dbtest.NewPool(t)

	organizations := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM organizations`).Scan(&n); err != nil {
			t.Fatalf("count organizations: %v", err)
		}
		return n
	}

	t.Run("commits when the function succeeds", func(t *testing.T) {
		err := db.InTx(ctx, pool, func(q *dbgen.Queries) error {
			_, err := q.CreateOrganization(ctx, "Committed")
			return err
		})
		if err != nil {
			t.Fatalf("InTx() error = %v", err)
		}
		if n := organizations(); n != 1 {
			t.Errorf("%d organizations after a committed transaction, want 1", n)
		}
	})

	t.Run("rolls back everything when the function fails", func(t *testing.T) {
		boom := errors.New("boom")
		err := db.InTx(ctx, pool, func(q *dbgen.Queries) error {
			if _, err := q.CreateOrganization(ctx, "Rolled back"); err != nil {
				return err
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("InTx() error = %v, want the function's own error", err)
		}
		if n := organizations(); n != 1 {
			t.Errorf("%d organizations after a failed transaction, want still 1", n)
		}
	})

	t.Run("rolls back when the function panics", func(t *testing.T) {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("the panic did not propagate")
				}
			}()
			_ = db.InTx(ctx, pool, func(q *dbgen.Queries) error {
				if _, err := q.CreateOrganization(ctx, "Panicked"); err != nil {
					t.Fatalf("CreateOrganization() error = %v", err)
				}
				panic("boom")
			})
		}()
		if n := organizations(); n != 1 {
			t.Errorf("%d organizations after a panicked transaction, want still 1", n)
		}
		// The connection must have gone back to the pool in a usable state.
		if err := pool.Ping(ctx); err != nil {
			t.Errorf("pool unusable after a panic inside a transaction: %v", err)
		}
	})
}
