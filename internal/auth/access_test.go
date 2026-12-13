package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
)

// world is two organizations with a campaign each, and helpers to place the
// fixture user in them.
type world struct {
	fixture
	orgA, orgB           uuid.UUID
	campaignA, campaignB uuid.UUID // campaignA is in orgA, campaignB in orgB
}

func newWorld(t *testing.T) world {
	t.Helper()
	w := world{fixture: newFixture(t)}
	w.orgA = scanID(t, w.pool, `INSERT INTO organizations (name) VALUES ('Org A') RETURNING id`)
	w.orgB = scanID(t, w.pool, `INSERT INTO organizations (name) VALUES ('Org B') RETURNING id`)
	const insertCampaign = `INSERT INTO campaigns (organization_id, name, timezone, starts_on)
	                        VALUES ($1, $2, 'America/New_York', '2026-09-01') RETURNING id`
	w.campaignA = scanID(t, w.pool, insertCampaign, w.orgA, "Campaign A")
	w.campaignB = scanID(t, w.pool, insertCampaign, w.orgB, "Campaign B")
	return w
}

func (w world) joinOrg(t *testing.T, org uuid.UUID, admin bool) {
	t.Helper()
	exec(t, w.pool, `INSERT INTO organization_members (organization_id, user_id, is_admin) VALUES ($1, $2, $3)`,
		org, w.user.ID, admin)
}

func (w world) joinCampaign(t *testing.T, campaign, org uuid.UUID, role string) {
	t.Helper()
	exec(t, w.pool, `INSERT INTO campaign_members (campaign_id, organization_id, user_id, role) VALUES ($1, $2, $3, $4)`,
		campaign, org, w.user.ID, role)
}

func TestCampaignAccessLevels(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(t *testing.T, w world)
		want  auth.Level // zero means no access
	}{
		{"a lead of the campaign", func(t *testing.T, w world) {
			w.joinOrg(t, w.orgA, false)
			w.joinCampaign(t, w.campaignA, w.orgA, "lead")
		}, auth.LevelLead},
		{"a chair of the campaign", func(t *testing.T, w world) {
			w.joinOrg(t, w.orgA, false)
			w.joinCampaign(t, w.campaignA, w.orgA, "chair")
		}, auth.LevelChair},
		{"an organization admin who is not a campaign member", func(t *testing.T, w world) {
			w.joinOrg(t, w.orgA, true)
		}, auth.LevelAdmin},
		{"an organization admin who is also a lead", func(t *testing.T, w world) {
			w.joinOrg(t, w.orgA, true)
			w.joinCampaign(t, w.campaignA, w.orgA, "lead")
		}, auth.LevelAdmin},

		{"someone who belongs to nothing", func(*testing.T, world) {}, 0},
		{"an organization member who is not in the campaign", func(t *testing.T, w world) {
			w.joinOrg(t, w.orgA, false)
		}, 0},
		{"a member whose campaign membership was deactivated", func(t *testing.T, w world) {
			w.joinOrg(t, w.orgA, false)
			w.joinCampaign(t, w.campaignA, w.orgA, "chair")
			exec(t, w.pool, `UPDATE campaign_members SET deactivated_at = now() WHERE user_id = $1`, w.user.ID)
		}, 0},
		{"a campaign member whose organization membership was deactivated", func(t *testing.T, w world) {
			w.joinOrg(t, w.orgA, false)
			w.joinCampaign(t, w.campaignA, w.orgA, "chair")
			exec(t, w.pool, `UPDATE organization_members SET deactivated_at = now() WHERE user_id = $1`, w.user.ID)
		}, 0},
		{"an admin whose organization membership was deactivated", func(t *testing.T, w world) {
			w.joinOrg(t, w.orgA, true)
			exec(t, w.pool, `UPDATE organization_members SET deactivated_at = now() WHERE user_id = $1`, w.user.ID)
		}, 0},
		{"an admin of a different organization", func(t *testing.T, w world) {
			w.joinOrg(t, w.orgB, true)
		}, 0},
		{"a chair of a campaign in a different organization", func(t *testing.T, w world) {
			w.joinOrg(t, w.orgB, false)
			w.joinCampaign(t, w.campaignB, w.orgB, "chair")
		}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			tt.setup(t, w)

			access, err := w.service(0).CampaignAccess(context.Background(), w.user.ID, w.campaignA)
			if tt.want == 0 {
				if !errors.Is(err, auth.ErrNoAccess) {
					t.Fatalf("CampaignAccess() = %+v, %v; want ErrNoAccess", access, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("CampaignAccess() error = %v", err)
			}
			if access.Level != tt.want {
				t.Errorf("level = %v, want %v", access.Level, tt.want)
			}
			if access.CampaignID != w.campaignA || access.OrganizationID != w.orgA {
				t.Errorf("access = %+v, want campaign A in org A", access)
			}
		})
	}
}

func TestCampaignAccessToAnUnknownCampaign(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.joinOrg(t, w.orgA, true)

	if _, err := w.service(0).CampaignAccess(context.Background(), w.user.ID, uuid.New()); !errors.Is(err, auth.ErrNoAccess) {
		t.Errorf("CampaignAccess(unknown campaign) error = %v, want ErrNoAccess", err)
	}
}

func TestLevelsAreOrdered(t *testing.T) {
	if !(auth.LevelLead < auth.LevelChair && auth.LevelChair < auth.LevelAdmin) {
		t.Error("levels must increase from lead to chair to admin; comparisons depend on it")
	}
	for level, want := range map[auth.Level]string{auth.LevelLead: "lead", auth.LevelChair: "chair", auth.LevelAdmin: "admin"} {
		if got := level.String(); got != want {
			t.Errorf("Level(%d).String() = %q, want %q", int(level), got, want)
		}
	}
}

func TestAdminOrganization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("an active admin", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		w.joinOrg(t, w.orgA, true)
		org, err := w.service(0).AdminOrganization(ctx, w.user.ID)
		if err != nil || org != w.orgA {
			t.Errorf("AdminOrganization() = %v, %v; want org A", org, err)
		}
	})

	refused := map[string]func(t *testing.T, w world){
		"someone who belongs to nothing": func(*testing.T, world) {},
		"a member who is not an admin":   func(t *testing.T, w world) { w.joinOrg(t, w.orgA, false) },
		"a deactivated admin": func(t *testing.T, w world) {
			w.joinOrg(t, w.orgA, true)
			exec(t, w.pool, `UPDATE organization_members SET deactivated_at = now() WHERE user_id = $1`, w.user.ID)
		},
	}
	for name, setup := range refused {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			setup(t, w)
			if org, err := w.service(0).AdminOrganization(ctx, w.user.ID); !errors.Is(err, auth.ErrNoAccess) {
				t.Errorf("AdminOrganization() = %v, %v; want ErrNoAccess", org, err)
			}
		})
	}
}
