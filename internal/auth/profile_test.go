package auth_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
)

func scanID(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&id); err != nil {
		t.Fatalf("fixture query failed: %v\n%s", err, sql)
	}
	return id
}

func exec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("fixture statement failed: %v\n%s", err, sql)
	}
}

func TestProfileOfAUserWithNoMemberships(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	profile, err := f.service(0).Profile(context.Background(), f.user.ID)
	if err != nil {
		t.Fatalf("Profile() error = %v", err)
	}
	if profile.UserID != f.user.ID || profile.Email != "lead@example.org" || profile.DisplayName != "Sample Lead" {
		t.Errorf("Profile() = %+v, want the fixture user's details", profile)
	}
	if profile.Organization != nil {
		t.Errorf("Organization = %+v, want nil", profile.Organization)
	}
	if profile.Campaigns == nil || len(profile.Campaigns) != 0 {
		t.Errorf("Campaigns = %#v, want an empty, non-nil list", profile.Campaigns)
	}
}

func TestProfileListsActiveMembershipsOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	svc := f.service(0)

	org := scanID(t, f.pool, `INSERT INTO organizations (name) VALUES ('Example Org') RETURNING id`)
	exec(t, f.pool, `INSERT INTO organization_members (organization_id, user_id, is_admin) VALUES ($1, $2, true)`,
		org, f.user.ID)

	const insertCampaign = `INSERT INTO campaigns (organization_id, name, timezone, starts_on, archived_at)
	                        VALUES ($1, $2, 'America/New_York', $3, $4) RETURNING id`
	current := scanID(t, f.pool, insertCampaign, org, "Current Campaign", "2026-09-01", nil)
	previous := scanID(t, f.pool, insertCampaign, org, "Previous Campaign", "2025-09-01", "2026-03-01T00:00:00Z")
	left := scanID(t, f.pool, insertCampaign, org, "Campaign I Left", "2026-10-01", nil)

	const insertMember = `INSERT INTO campaign_members (campaign_id, organization_id, user_id, role, deactivated_at)
	                      VALUES ($1, $2, $3, $4, $5)`
	exec(t, f.pool, insertMember, current, org, f.user.ID, "chair", nil)
	exec(t, f.pool, insertMember, previous, org, f.user.ID, "lead", nil)
	exec(t, f.pool, insertMember, left, org, f.user.ID, "lead", "2026-11-01T00:00:00Z")

	profile, err := svc.Profile(ctx, f.user.ID)
	if err != nil {
		t.Fatalf("Profile() error = %v", err)
	}

	wantOrg := auth.OrganizationMembership{OrganizationID: org, Name: "Example Org", IsAdmin: true}
	if profile.Organization == nil || *profile.Organization != wantOrg {
		t.Errorf("Organization = %+v, want %+v", profile.Organization, wantOrg)
	}

	// Newest campaign first; the one the user was deactivated from is absent.
	want := []auth.CampaignMembership{
		{CampaignID: current, Name: "Current Campaign", Role: "chair", Archived: false},
		{CampaignID: previous, Name: "Previous Campaign", Role: "lead", Archived: true},
	}
	if len(profile.Campaigns) != len(want) {
		t.Fatalf("Campaigns = %+v, want %+v", profile.Campaigns, want)
	}
	for i := range want {
		if profile.Campaigns[i] != want[i] {
			t.Errorf("Campaigns[%d] = %+v, want %+v", i, profile.Campaigns[i], want[i])
		}
	}

	t.Run("deactivating the organization membership removes everything", func(t *testing.T) {
		exec(t, f.pool, `UPDATE organization_members SET deactivated_at = now() WHERE user_id = $1`, f.user.ID)

		profile, err := svc.Profile(ctx, f.user.ID)
		if err != nil {
			t.Fatalf("Profile() error = %v", err)
		}
		if profile.Organization != nil {
			t.Errorf("Organization = %+v, want nil after deactivation", profile.Organization)
		}
		if len(profile.Campaigns) != 0 {
			t.Errorf("Campaigns = %+v, want none after deactivation", profile.Campaigns)
		}
	})
}

func TestProfileOfAnUnknownUserIsAnError(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	if _, err := f.service(0).Profile(context.Background(), uuid.New()); err == nil {
		t.Error("Profile(unknown user) error = nil, want an error")
	}
}
