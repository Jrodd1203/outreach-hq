package campaign_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
)

// adminTeam is a team plus the organization's admin.
type adminTeam struct {
	team
	admin uuid.UUID
}

func newAdminTeam(t *testing.T) adminTeam {
	t.Helper()
	tm := newTeam(t)
	return adminTeam{team: tm, admin: tm.scanID(t, `SELECT user_id FROM organization_members WHERE is_admin`)}
}

func (a adminTeam) update(t *testing.T, actor, target uuid.UUID, change campaign.OrganizationMemberChange) (campaign.OrganizationMember, error) {
	t.Helper()
	return a.svc.UpdateOrganizationMember(context.Background(), actor, a.org, target, change)
}

func (a adminTeam) session(t *testing.T, user uuid.UUID, label string) {
	t.Helper()
	a.exec(t, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, now() + interval '1 day')`,
		[]byte(label), user)
}

func TestListOrganizationMembers(t *testing.T) {
	t.Parallel()
	a := newAdminTeam(t)
	a.exec(t, `UPDATE organization_members SET deactivated_at = now() WHERE user_id = $1`, a.leadTwo)

	members, err := a.svc.ListOrganizationMembers(context.Background(), a.org)
	if err != nil {
		t.Fatalf("ListOrganizationMembers() error = %v", err)
	}

	parts := make([]string, len(members))
	for i, m := range members {
		parts[i] = m.Email
	}
	// Active first, the admin before others, then by name; deactivated last.
	if got, want := strings.Join(parts, ", "),
		"admin@example.org, chair@example.org, lead-one@example.org, lead-two@example.org"; got != want {
		t.Fatalf("members = %s, want %s", got, want)
	}
	if m := members[0]; !m.IsAdmin || !m.Active || m.DeactivatedAt != nil || m.JoinedAt.IsZero() {
		t.Errorf("admin = %+v, want an active admin with a join time", m)
	}
	if m := members[3]; m.Active || m.DeactivatedAt == nil || m.IsAdmin {
		t.Errorf("deactivated lead = %+v, want inactive with a time", m)
	}
}

func TestGrantAndRevokeAdmin(t *testing.T) {
	t.Parallel()
	a := newAdminTeam(t)
	yes, no := true, false

	granted, err := a.update(t, a.admin, a.chair, campaign.OrganizationMemberChange{IsAdmin: &yes})
	if err != nil {
		t.Fatalf("grant admin error = %v", err)
	}
	if !granted.IsAdmin || !granted.Active {
		t.Errorf("granted = %+v, want an active admin", granted)
	}
	if n := a.count(t,
		`SELECT count(*) FROM audit_logs
		 WHERE action = 'organization_member.grant_admin' AND entity_id = $1 AND actor_user_id = $2 AND campaign_id IS NULL`,
		a.chair.String(), a.admin); n != 1 {
		t.Error("granting admin was not audited against the organization and the actor")
	}

	t.Run("granting again changes and audits nothing", func(t *testing.T) {
		if _, err := a.update(t, a.admin, a.chair, campaign.OrganizationMemberChange{IsAdmin: &yes}); err != nil {
			t.Fatalf("second grant error = %v", err)
		}
		if n := a.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'organization_member.grant_admin'`); n != 1 {
			t.Errorf("%d grant audit entries, want 1", n)
		}
	})

	t.Run("the original admin can now step down: this is the handoff", func(t *testing.T) {
		stepped, err := a.update(t, a.admin, a.admin, campaign.OrganizationMemberChange{IsAdmin: &no})
		if err != nil {
			t.Fatalf("revoke own admin error = %v", err)
		}
		if stepped.IsAdmin || !stepped.Active {
			t.Errorf("stepped down = %+v, want an active non-admin", stepped)
		}
		if n := a.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'organization_member.revoke_admin'`); n != 1 {
			t.Error("revoking admin was not audited")
		}
	})

	t.Run("and the successor is now the last admin", func(t *testing.T) {
		if _, err := a.update(t, a.chair, a.chair, campaign.OrganizationMemberChange{IsAdmin: &no}); !errors.Is(err, campaign.ErrLastAdmin) {
			t.Errorf("revoke last admin error = %v, want ErrLastAdmin", err)
		}
	})
}

func TestTheLastAdminCannotBeRemoved(t *testing.T) {
	t.Parallel()
	a := newAdminTeam(t)
	no := false

	for name, change := range map[string]campaign.OrganizationMemberChange{
		"demoted":                 {IsAdmin: &no},
		"deactivated":             {Active: &no},
		"demoted and deactivated": {IsAdmin: &no, Active: &no},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := a.update(t, a.admin, a.admin, change); !errors.Is(err, campaign.ErrLastAdmin) {
				t.Fatalf("error = %v, want ErrLastAdmin", err)
			}
		})
	}

	if n := a.count(t,
		`SELECT count(*) FROM organization_members WHERE user_id = $1 AND is_admin AND deactivated_at IS NULL`, a.admin); n != 1 {
		t.Error("the last admin was changed despite the refusals")
	}
	if n := a.count(t, `SELECT count(*) FROM audit_logs WHERE action LIKE 'organization_member.%'`); n != 0 {
		t.Errorf("refused changes wrote %d audit entries", n)
	}

	t.Run("a deactivated admin does not count as one", func(t *testing.T) {
		yes := true
		// A second admin who is then deactivated leaves the first as the only active one.
		if _, err := a.update(t, a.admin, a.chair, campaign.OrganizationMemberChange{IsAdmin: &yes}); err != nil {
			t.Fatalf("grant error = %v", err)
		}
		if _, err := a.update(t, a.admin, a.chair, campaign.OrganizationMemberChange{Active: &no}); err != nil {
			t.Fatalf("deactivate second admin error = %v", err)
		}
		if _, err := a.update(t, a.admin, a.admin, campaign.OrganizationMemberChange{IsAdmin: &no}); !errors.Is(err, campaign.ErrLastAdmin) {
			t.Errorf("error = %v, want ErrLastAdmin", err)
		}
	})
}

func TestTwoAdminsCannotRemoveEachOtherAtOnce(t *testing.T) {
	t.Parallel()
	a := newAdminTeam(t)
	yes, no := true, false
	if _, err := a.update(t, a.admin, a.chair, campaign.OrganizationMemberChange{IsAdmin: &yes}); err != nil {
		t.Fatalf("grant error = %v", err)
	}

	// Each of the two admins demotes the other at the same moment. Without a
	// lock both would see "there is another admin" and both would succeed.
	for round := range 10 {
		errs := make(chan error, 2)
		go func() {
			_, err := a.update(t, a.admin, a.chair, campaign.OrganizationMemberChange{IsAdmin: &no})
			errs <- err
		}()
		go func() {
			_, err := a.update(t, a.chair, a.admin, campaign.OrganizationMemberChange{IsAdmin: &no})
			errs <- err
		}()

		refused := 0
		for range 2 {
			switch err := <-errs; {
			case errors.Is(err, campaign.ErrLastAdmin):
				refused++
			case err != nil:
				t.Fatalf("round %d: error = %v, want nil or ErrLastAdmin", round, err)
			}
		}
		if refused != 1 {
			t.Fatalf("round %d: %d demotions were refused, want exactly 1", round, refused)
		}
		if n := a.count(t, `SELECT count(*) FROM organization_members WHERE is_admin AND deactivated_at IS NULL`); n != 1 {
			t.Fatalf("round %d: %d active admins remain, want 1", round, n)
		}
		// Restore two admins for the next round.
		a.exec(t, `UPDATE organization_members SET is_admin = true WHERE user_id IN ($1, $2)`, a.admin, a.chair)
	}
}

func TestDeactivatingSomeoneEndsTheirSessionsAndKeepsTheirHistory(t *testing.T) {
	t.Parallel()
	a := newAdminTeam(t)
	no, yes := false, true
	a.session(t, a.leadOne, "lead-one-laptop")
	a.session(t, a.leadOne, "lead-one-phone")
	a.session(t, a.leadTwo, "lead-two-laptop")

	deactivated, err := a.update(t, a.admin, a.leadOne, campaign.OrganizationMemberChange{Active: &no})
	if err != nil {
		t.Fatalf("deactivate error = %v", err)
	}
	if deactivated.Active || deactivated.DeactivatedAt == nil || time.Since(*deactivated.DeactivatedAt) > time.Minute {
		t.Errorf("deactivated = %+v, want inactive as of now", deactivated)
	}

	if n := a.count(t, `SELECT count(*) FROM sessions WHERE user_id = $1`, a.leadOne); n != 0 {
		t.Errorf("%d of the deactivated member's sessions remain, want 0", n)
	}
	if n := a.count(t, `SELECT count(*) FROM sessions WHERE user_id = $1`, a.leadTwo); n != 1 {
		t.Error("someone else's session was ended too")
	}

	t.Run("nothing about what they did is erased", func(t *testing.T) {
		if n := a.count(t, `SELECT count(*) FROM campaign_members WHERE user_id = $1 AND deactivated_at IS NULL`, a.leadOne); n != 1 {
			t.Error("their campaign membership was changed or removed")
		}
		if n := a.count(t, `SELECT count(*) FROM email_aliases WHERE user_id = $1`, a.leadOne); n != 1 {
			t.Error("their aliases were removed")
		}
		if n := a.count(t, `SELECT count(*) FROM users WHERE id = $1`, a.leadOne); n != 1 {
			t.Error("the user was deleted")
		}
	})

	t.Run("they no longer appear in the campaign's team directory", func(t *testing.T) {
		directory, err := a.svc.ListMemberDirectory(context.Background(), a.campaignID)
		if err != nil {
			t.Fatalf("ListMemberDirectory() error = %v", err)
		}
		for _, entry := range directory {
			if entry.UserID == a.leadOne {
				t.Error("the deactivated member is still in the directory")
			}
		}
	})

	t.Run("reactivating restores them to where they were", func(t *testing.T) {
		reactivated, err := a.update(t, a.admin, a.leadOne, campaign.OrganizationMemberChange{Active: &yes})
		if err != nil {
			t.Fatalf("reactivate error = %v", err)
		}
		if !reactivated.Active || reactivated.DeactivatedAt != nil {
			t.Errorf("reactivated = %+v, want active", reactivated)
		}
		directory, err := a.svc.ListMemberDirectory(context.Background(), a.campaignID)
		if err != nil {
			t.Fatalf("ListMemberDirectory() error = %v", err)
		}
		found := false
		for _, entry := range directory {
			found = found || entry.UserID == a.leadOne
		}
		if !found {
			t.Error("the reactivated member is not back in the campaign's directory")
		}
		for _, action := range []string{"organization_member.deactivate", "organization_member.reactivate"} {
			if n := a.count(t, `SELECT count(*) FROM audit_logs WHERE action = $1 AND entity_id = $2`, action, a.leadOne.String()); n != 1 {
				t.Errorf("%d %s audit entries, want 1", n, action)
			}
		}
	})
}

func TestUpdateOrganizationMemberRefusals(t *testing.T) {
	t.Parallel()
	a := newAdminTeam(t)
	no := false

	t.Run("someone who is not in the organization", func(t *testing.T) {
		stranger := a.user(t, "stranger@example.org")
		for _, target := range []uuid.UUID{stranger, uuid.New()} {
			if _, err := a.update(t, a.admin, target, campaign.OrganizationMemberChange{Active: &no}); !errors.Is(err, campaign.ErrMemberNotFound) {
				t.Errorf("error = %v, want ErrMemberNotFound", err)
			}
		}
	})

	t.Run("an empty change is a harmless no-op", func(t *testing.T) {
		before := a.count(t, `SELECT count(*) FROM audit_logs`)
		if _, err := a.update(t, a.admin, a.leadOne, campaign.OrganizationMemberChange{}); err != nil {
			t.Errorf("error = %v, want nil", err)
		}
		if after := a.count(t, `SELECT count(*) FROM audit_logs`); after != before {
			t.Error("an empty change wrote an audit entry")
		}
	})
}
