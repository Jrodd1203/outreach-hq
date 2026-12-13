package campaign_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
	"github.com/Jrodd1203/outreach-hq/internal/dbtest"
	"github.com/Jrodd1203/outreach-hq/internal/token"
)

// env is a migrated database and a service on it.
type env struct {
	pool *pgxpool.Pool
	svc  *campaign.Service
}

func newEnv(t *testing.T) env {
	t.Helper()
	pool := dbtest.NewPool(t)
	return env{pool: pool, svc: campaign.NewService(pool, campaign.Options{})}
}

// serviceAt returns a service on the same database whose clock reads now+offset.
func (e env) serviceAt(offset time.Duration) *campaign.Service {
	return campaign.NewService(e.pool, campaign.Options{
		Now: func() time.Time { return time.Now().Add(offset) },
	})
}

func (e env) scanID(t *testing.T, sql string, args ...any) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&id); err != nil {
		t.Fatalf("fixture query failed: %v\n%s", err, sql)
	}
	return id
}

func (e env) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("fixture statement failed: %v\n%s", err, sql)
	}
}

func (e env) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("count query failed: %v\n%s", err, sql)
	}
	return n
}

// user creates a signed-in person who belongs to nothing yet.
func (e env) user(t *testing.T, email string) uuid.UUID {
	t.Helper()
	return e.scanID(t,
		`INSERT INTO users (oidc_issuer, oidc_subject, email, display_name)
		 VALUES ('https://issuer.example', $1, $1, $1) RETURNING id`, email)
}

// bootstrap creates the organization and returns its ID and the admin invitation token.
func (e env) bootstrap(t *testing.T) (uuid.UUID, string) {
	t.Helper()
	result, err := e.svc.Bootstrap(context.Background(), "Example Org", "admin@example.org")
	if err != nil {
		t.Fatalf("Bootstrap() error = %v", err)
	}
	return result.OrganizationID, result.Invitation.Token
}

// campaignInvitation inserts a campaign and an invitation to it, and returns
// the campaign ID and the invitation token. Creating campaign invitations
// through the service arrives with the authorization work.
func (e env) campaignInvitation(t *testing.T, org uuid.UUID, role string) (uuid.UUID, string) {
	t.Helper()
	campaignID := e.scanID(t,
		`INSERT INTO campaigns (organization_id, name, timezone, starts_on)
		 VALUES ($1, 'Example Campaign', 'America/New_York', '2026-09-01')
		 ON CONFLICT (organization_id, name) DO UPDATE SET name = EXCLUDED.name
		 RETURNING id`, org)

	inviteToken, err := token.New()
	if err != nil {
		t.Fatalf("token.New() error = %v", err)
	}
	e.exec(t,
		`INSERT INTO invitations (organization_id, campaign_id, campaign_role, email, token_hash, expires_at)
		 VALUES ($1, $2, $3, 'invited@example.org', $4, now() + interval '7 days')`,
		org, campaignID, role, token.Hash(inviteToken))
	return campaignID, inviteToken
}
