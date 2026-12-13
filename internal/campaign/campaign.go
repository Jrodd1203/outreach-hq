// Package campaign manages organizations, campaigns, and the people in them:
// setup, invitations, and memberships.
package campaign

import (
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Service implements the package's operations on top of the database.
type Service struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

// Options configures a Service.
type Options struct {
	// Now returns the current time. Nil means time.Now.
	Now func() time.Time
}

// NewService returns a Service that stores its state in pool's database.
func NewService(pool *pgxpool.Pool, opts Options) *Service {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Service{pool: pool, now: now}
}
