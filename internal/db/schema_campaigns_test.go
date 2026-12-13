package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgreSQL error codes the schema tests expect.
const (
	uniqueViolation     = "23505"
	checkViolation      = "23514"
	foreignKeyViolation = "23503"
	restrictViolation   = "23001" // raised by the audit_logs append-only trigger
)

// tenancyFixture is two organizations, each with one member, so tests can try
// to cross the boundary between them.
type tenancyFixture struct {
	orgA, orgB           string
	userA, userB         string // userA belongs to orgA, userB to orgB
	campaignA, campaignB string
}

func mustScan(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&id); err != nil {
		t.Fatalf("fixture query failed: %v\n%s", err, sql)
	}
	return id
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("fixture statement failed: %v\n%s", err, sql)
	}
}

func newTenancyFixture(t *testing.T, pool *pgxpool.Pool) tenancyFixture {
	t.Helper()
	var f tenancyFixture

	f.orgA = mustScan(t, pool, `INSERT INTO organizations (name) VALUES ('Org A') RETURNING id`)
	f.orgB = mustScan(t, pool, `INSERT INTO organizations (name) VALUES ('Org B') RETURNING id`)

	const insertUser = `INSERT INTO users (oidc_issuer, oidc_subject, email, display_name)
	                    VALUES ('https://issuer.example', $1, $2, $3) RETURNING id`
	f.userA = mustScan(t, pool, insertUser, "subject-a", "a@example.org", "User A")
	f.userB = mustScan(t, pool, insertUser, "subject-b", "b@example.org", "User B")

	const insertMember = `INSERT INTO organization_members (organization_id, user_id) VALUES ($1, $2)`
	mustExec(t, pool, insertMember, f.orgA, f.userA)
	mustExec(t, pool, insertMember, f.orgB, f.userB)

	const insertCampaign = `INSERT INTO campaigns (organization_id, name, timezone, starts_on)
	                        VALUES ($1, $2, 'America/New_York', '2026-09-01') RETURNING id`
	f.campaignA = mustScan(t, pool, insertCampaign, f.orgA, "Campaign A")
	f.campaignB = mustScan(t, pool, insertCampaign, f.orgB, "Campaign B")

	return f
}

// expectRejected runs sql and requires PostgreSQL to refuse it with wantCode.
func expectRejected(t *testing.T, pool *pgxpool.Pool, wantCode, sql string, args ...any) {
	t.Helper()
	_, err := pool.Exec(context.Background(), sql, args...)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("error = %v, want a PostgreSQL error with code %s", err, wantCode)
	}
	if pgErr.Code != wantCode {
		t.Errorf("SQLSTATE = %s (%s), want %s", pgErr.Code, pgErr.Message, wantCode)
	}
}

func TestCampaignConstraints(t *testing.T) {
	t.Parallel()
	pool := openMigrated(t)
	f := newTenancyFixture(t, pool)

	t.Run("duplicate name within an organization", func(t *testing.T) {
		expectRejected(t, pool, uniqueViolation,
			`INSERT INTO campaigns (organization_id, name, timezone, starts_on)
			 VALUES ($1, 'Campaign A', 'America/New_York', '2026-09-01')`, f.orgA)
	})
	t.Run("same name in another organization is allowed", func(t *testing.T) {
		mustExec(t, pool,
			`INSERT INTO campaigns (organization_id, name, timezone, starts_on)
			 VALUES ($1, 'Campaign A', 'America/New_York', '2026-09-01')`, f.orgB)
	})
	t.Run("ends before it starts", func(t *testing.T) {
		expectRejected(t, pool, checkViolation,
			`INSERT INTO campaigns (organization_id, name, timezone, starts_on, ends_on)
			 VALUES ($1, 'Backwards', 'America/New_York', '2026-09-01', '2026-08-31')`, f.orgA)
	})
}

func TestCampaignMembershipCannotCrossOrganizations(t *testing.T) {
	t.Parallel()
	pool := openMigrated(t)
	f := newTenancyFixture(t, pool)

	const insert = `INSERT INTO campaign_members (campaign_id, organization_id, user_id, role)
	                VALUES ($1, $2, $3, $4)`

	t.Run("member of the campaign's organization is accepted", func(t *testing.T) {
		mustExec(t, pool, insert, f.campaignA, f.orgA, f.userA, "lead")
	})
	t.Run("user from another organization", func(t *testing.T) {
		// userB is not a member of orgA, so the (organization, user) key has no match.
		expectRejected(t, pool, foreignKeyViolation, insert, f.campaignA, f.orgA, f.userB, "lead")
	})
	t.Run("organization column that does not match the campaign", func(t *testing.T) {
		// Claiming campaignA belongs to orgB: the (campaign, organization) key has no match.
		expectRejected(t, pool, foreignKeyViolation, insert, f.campaignA, f.orgB, f.userB, "lead")
	})
	t.Run("unknown role", func(t *testing.T) {
		expectRejected(t, pool, checkViolation, insert, f.campaignB, f.orgB, f.userB, "owner")
	})
	t.Run("same member twice", func(t *testing.T) {
		expectRejected(t, pool, uniqueViolation, insert, f.campaignA, f.orgA, f.userA, "chair")
	})
}

func TestInvitationConstraints(t *testing.T) {
	t.Parallel()
	pool := openMigrated(t)
	f := newTenancyFixture(t, pool)

	t.Run("campaign invitation is accepted", func(t *testing.T) {
		mustExec(t, pool,
			`INSERT INTO invitations (organization_id, campaign_id, campaign_role, email, token_hash, invited_by, expires_at)
			 VALUES ($1, $2, 'lead', 'new@example.org', '\x10', $3, now() + interval '7 days')`,
			f.orgA, f.campaignA, f.userA)
	})
	t.Run("organization admin invitation is accepted", func(t *testing.T) {
		mustExec(t, pool,
			`INSERT INTO invitations (organization_id, grants_admin, email, token_hash, expires_at)
			 VALUES ($1, true, 'admin@example.org', '\x11', now() + interval '7 days')`, f.orgA)
	})
	t.Run("campaign invitation without a role", func(t *testing.T) {
		expectRejected(t, pool, checkViolation,
			`INSERT INTO invitations (organization_id, campaign_id, email, token_hash, expires_at)
			 VALUES ($1, $2, 'x@example.org', '\x12', now())`, f.orgA, f.campaignA)
	})
	t.Run("role without a campaign", func(t *testing.T) {
		expectRejected(t, pool, checkViolation,
			`INSERT INTO invitations (organization_id, campaign_role, grants_admin, email, token_hash, expires_at)
			 VALUES ($1, 'lead', true, 'x@example.org', '\x13', now())`, f.orgA)
	})
	t.Run("invitation that grants nothing", func(t *testing.T) {
		expectRejected(t, pool, checkViolation,
			`INSERT INTO invitations (organization_id, email, token_hash, expires_at)
			 VALUES ($1, 'x@example.org', '\x14', now())`, f.orgA)
	})
	t.Run("campaign from another organization", func(t *testing.T) {
		expectRejected(t, pool, foreignKeyViolation,
			`INSERT INTO invitations (organization_id, campaign_id, campaign_role, email, token_hash, expires_at)
			 VALUES ($1, $2, 'lead', 'x@example.org', '\x15', now())`, f.orgA, f.campaignB)
	})
	t.Run("token hash reused", func(t *testing.T) {
		expectRejected(t, pool, uniqueViolation,
			`INSERT INTO invitations (organization_id, grants_admin, email, token_hash, expires_at)
			 VALUES ($1, true, 'x@example.org', '\x10', now())`, f.orgA)
	})
	t.Run("email that is not lowercase", func(t *testing.T) {
		expectRejected(t, pool, checkViolation,
			`INSERT INTO invitations (organization_id, grants_admin, email, token_hash, expires_at)
			 VALUES ($1, true, 'X@Example.org', '\x16', now())`, f.orgA)
	})
	t.Run("accepted time without the accepting user", func(t *testing.T) {
		expectRejected(t, pool, checkViolation,
			`INSERT INTO invitations (organization_id, grants_admin, email, token_hash, expires_at, accepted_at)
			 VALUES ($1, true, 'x@example.org', '\x17', now(), now())`, f.orgA)
	})
}

func TestEmailAliasConstraints(t *testing.T) {
	t.Parallel()
	pool := openMigrated(t)
	f := newTenancyFixture(t, pool)

	const insert = `INSERT INTO email_aliases (organization_id, user_id, address) VALUES ($1, $2, $3)`
	mustExec(t, pool, insert, f.orgA, f.userA, "lead@example.org")

	t.Run("address already registered in the organization", func(t *testing.T) {
		expectRejected(t, pool, uniqueViolation, insert, f.orgA, f.userA, "lead@example.org")
	})
	t.Run("same address in another organization is allowed", func(t *testing.T) {
		mustExec(t, pool, insert, f.orgB, f.userB, "lead@example.org")
	})
	t.Run("address that is not lowercase", func(t *testing.T) {
		expectRejected(t, pool, checkViolation, insert, f.orgA, f.userA, "Lead2@Example.org")
	})
	t.Run("user who is not a member of the organization", func(t *testing.T) {
		expectRejected(t, pool, foreignKeyViolation, insert, f.orgA, f.userB, "other@example.org")
	})
}

func TestAuditLogIsAppendOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := openMigrated(t)
	f := newTenancyFixture(t, pool)

	mustExec(t, pool,
		`INSERT INTO audit_logs (organization_id, campaign_id, actor_user_id, action, entity_type, entity_id, detail)
		 VALUES ($1, $2, $3, 'member.deactivate', 'campaign_member', 'example', '{"before": "active"}')`,
		f.orgA, f.campaignA, f.userA)
	// System actions have no actor and may have no campaign.
	mustExec(t, pool,
		`INSERT INTO audit_logs (organization_id, action, entity_type, entity_id)
		 VALUES ($1, 'organization.bootstrap', 'organization', 'example')`, f.orgA)

	t.Run("rows cannot be changed", func(t *testing.T) {
		expectRejected(t, pool, restrictViolation, `UPDATE audit_logs SET action = 'rewritten'`)
	})
	t.Run("rows cannot be removed", func(t *testing.T) {
		expectRejected(t, pool, restrictViolation, `DELETE FROM audit_logs`)
	})

	var count int
	var action string
	if err := pool.QueryRow(ctx,
		`SELECT count(*), min(action) FROM audit_logs`).Scan(&count, &action); err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	if count != 2 || action != "member.deactivate" {
		t.Errorf("audit log has %d rows, first action %q; want 2 rows left untouched", count, action)
	}
}
