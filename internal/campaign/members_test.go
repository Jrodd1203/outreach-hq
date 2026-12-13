package campaign_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
)

// team is a campaign with a chair and two leads.
type team struct {
	env
	org, campaignID         uuid.UUID
	chair, leadOne, leadTwo uuid.UUID
}

func newTeam(t *testing.T) team {
	t.Helper()
	tm := team{env: newEnv(t)}
	tm.org, tm.campaignID, tm.chair = tm.chairOf(t)
	tm.leadOne = tm.join(t, "lead-one@example.org", "lead")
	tm.leadTwo = tm.join(t, "lead-two@example.org", "lead")
	return tm
}

// join adds a new person to the organization and the campaign.
func (tm team) join(t *testing.T, email, role string) uuid.UUID {
	t.Helper()
	user := tm.user(t, email)
	tm.exec(t, `INSERT INTO organization_members (organization_id, user_id) VALUES ($1, $2)`, tm.org, user)
	tm.exec(t, `INSERT INTO campaign_members (campaign_id, organization_id, user_id, role) VALUES ($1, $2, $3, $4)`,
		tm.campaignID, tm.org, user, role)
	tm.exec(t, `INSERT INTO email_aliases (organization_id, user_id, address) VALUES ($1, $2, $3)`, tm.org, user, email)
	return user
}

func (tm team) asChair() campaign.Manager {
	return campaign.Manager{UserID: tm.chair, OrganizationID: tm.org, CampaignID: tm.campaignID}
}

func emailsOf(members []campaign.Member) string {
	parts := make([]string, len(members))
	for i, m := range members {
		parts[i] = m.Email
	}
	return strings.Join(parts, ", ")
}

func TestListMembers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tm := newTeam(t)
	tm.exec(t, `UPDATE campaign_members SET deactivated_at = now() WHERE user_id = $1`, tm.leadTwo)
	tm.exec(t, `INSERT INTO email_aliases (organization_id, user_id, address) VALUES ($1, $2, 'alt-one@example.org')`,
		tm.org, tm.leadOne)

	members, err := tm.svc.ListMembers(ctx, tm.campaignID)
	if err != nil {
		t.Fatalf("ListMembers() error = %v", err)
	}

	// Active first, chairs before leads; the deactivated lead is last.
	if got, want := emailsOf(members), "chair@example.org, lead-one@example.org, lead-two@example.org"; got != want {
		t.Fatalf("members = %s, want %s", got, want)
	}

	chair, leadOne, leadTwo := members[0], members[1], members[2]
	if chair.Role != "chair" || !chair.Active || chair.DeactivatedAt != nil || chair.JoinedAt.IsZero() {
		t.Errorf("chair = %+v, want an active chair with a join time", chair)
	}
	if len(chair.Aliases) != 0 || chair.Aliases == nil {
		t.Errorf("chair aliases = %#v, want an empty, non-nil list", chair.Aliases)
	}
	if len(leadOne.Aliases) != 2 || leadOne.Aliases[0].Address != "alt-one@example.org" || leadOne.Aliases[1].Address != "lead-one@example.org" {
		t.Errorf("lead one aliases = %+v, want both addresses in order", leadOne.Aliases)
	}
	if leadTwo.Active || leadTwo.DeactivatedAt == nil {
		t.Errorf("lead two = %+v, want deactivated with a time", leadTwo)
	}

	t.Run("someone deactivated in the organization shows as inactive", func(t *testing.T) {
		tm.exec(t, `UPDATE organization_members SET deactivated_at = now() WHERE user_id = $1`, tm.leadOne)
		members, err := tm.svc.ListMembers(ctx, tm.campaignID)
		if err != nil {
			t.Fatalf("ListMembers() error = %v", err)
		}
		for _, m := range members {
			if m.UserID == tm.leadOne && (m.Active || m.DeactivatedAt != nil) {
				t.Errorf("lead one = %+v, want inactive but with the campaign membership itself untouched", m)
			}
		}
	})

	t.Run("members of another campaign are not listed", func(t *testing.T) {
		other := tm.scanID(t,
			`INSERT INTO campaigns (organization_id, name, timezone, starts_on)
			 VALUES ($1, 'Other Campaign', 'UTC', '2026-09-01') RETURNING id`, tm.org)
		members, err := tm.svc.ListMembers(ctx, other)
		if err != nil {
			t.Fatalf("ListMembers() error = %v", err)
		}
		if members == nil || len(members) != 0 {
			t.Errorf("members = %#v, want an empty, non-nil list", members)
		}
	})
}

func TestMemberDirectoryShowsOnlyActiveNamesAndRoles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tm := newTeam(t)
	tm.exec(t, `UPDATE campaign_members SET deactivated_at = now() WHERE user_id = $1`, tm.leadTwo)

	directory, err := tm.svc.ListMemberDirectory(ctx, tm.campaignID)
	if err != nil {
		t.Fatalf("ListMemberDirectory() error = %v", err)
	}
	if len(directory) != 2 {
		t.Fatalf("directory = %+v, want the two active members", directory)
	}
	if directory[0].UserID != tm.chair || directory[0].Role != "chair" || directory[1].UserID != tm.leadOne {
		t.Errorf("directory = %+v, want the chair then the active lead", directory)
	}
	for _, entry := range directory {
		if entry.UserID == tm.leadTwo {
			t.Error("the directory lists a deactivated member")
		}
	}
}

func TestUpdateMemberRole(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tm := newTeam(t)

	chair := "chair"
	updated, err := tm.svc.UpdateMember(ctx, tm.asChair(), tm.leadOne, campaign.MemberChange{Role: &chair})
	if err != nil {
		t.Fatalf("UpdateMember() error = %v", err)
	}
	if updated.Role != "chair" || !updated.Active {
		t.Errorf("updated = %+v, want an active chair", updated)
	}
	if n := tm.count(t,
		`SELECT count(*) FROM audit_logs
		 WHERE action = 'member.role_change' AND entity_id = $1 AND actor_user_id = $2
		   AND detail->>'before' = 'lead' AND detail->>'after' = 'chair'`,
		tm.leadOne.String(), tm.chair); n != 1 {
		t.Error("the role change was not audited with before and after")
	}

	t.Run("setting the role it already has changes and audits nothing", func(t *testing.T) {
		if _, err := tm.svc.UpdateMember(ctx, tm.asChair(), tm.leadOne, campaign.MemberChange{Role: &chair}); err != nil {
			t.Fatalf("UpdateMember() error = %v", err)
		}
		if n := tm.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'member.role_change'`); n != 1 {
			t.Errorf("%d role change audit entries, want 1", n)
		}
	})

	t.Run("a role that does not exist is rejected", func(t *testing.T) {
		owner := "owner"
		_, err := tm.svc.UpdateMember(ctx, tm.asChair(), tm.leadTwo, campaign.MemberChange{Role: &owner})
		var invalid *campaign.ValidationError
		if !errors.As(err, &invalid) || invalid.Fields[0].Field != "role" {
			t.Errorf("UpdateMember() error = %v, want a ValidationError on role", err)
		}
	})
}

func TestDeactivateAndReactivateMember(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tm := newTeam(t)
	no, yes := false, true

	deactivated, err := tm.svc.UpdateMember(ctx, tm.asChair(), tm.leadOne, campaign.MemberChange{Active: &no})
	if err != nil {
		t.Fatalf("UpdateMember(deactivate) error = %v", err)
	}
	if deactivated.Active || deactivated.DeactivatedAt == nil {
		t.Errorf("deactivated = %+v, want inactive with a time", deactivated)
	}

	t.Run("their history is kept", func(t *testing.T) {
		if n := tm.count(t, `SELECT count(*) FROM campaign_members WHERE user_id = $1`, tm.leadOne); n != 1 {
			t.Error("the membership row was deleted")
		}
		if n := tm.count(t, `SELECT count(*) FROM email_aliases WHERE user_id = $1`, tm.leadOne); n != 1 {
			t.Error("the member's aliases were deleted, which would break attribution of their past outreach")
		}
	})

	t.Run("deactivating again changes and audits nothing", func(t *testing.T) {
		again, err := tm.svc.UpdateMember(ctx, tm.asChair(), tm.leadOne, campaign.MemberChange{Active: &no})
		if err != nil {
			t.Fatalf("UpdateMember() error = %v", err)
		}
		if !again.DeactivatedAt.Equal(*deactivated.DeactivatedAt) {
			t.Error("the deactivation time moved on a repeated request")
		}
		if n := tm.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'member.deactivate'`); n != 1 {
			t.Errorf("%d deactivate audit entries, want 1", n)
		}
	})

	t.Run("reactivating restores them", func(t *testing.T) {
		reactivated, err := tm.svc.UpdateMember(ctx, tm.asChair(), tm.leadOne, campaign.MemberChange{Active: &yes})
		if err != nil {
			t.Fatalf("UpdateMember(reactivate) error = %v", err)
		}
		if !reactivated.Active || reactivated.DeactivatedAt != nil || reactivated.Role != "lead" {
			t.Errorf("reactivated = %+v, want an active lead", reactivated)
		}
		if n := tm.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'member.reactivate'`); n != 1 {
			t.Error("reactivation was not audited")
		}
	})

	t.Run("role and active state can change together, each audited", func(t *testing.T) {
		chair := "chair"
		updated, err := tm.svc.UpdateMember(ctx, tm.asChair(), tm.leadTwo, campaign.MemberChange{Role: &chair, Active: &no})
		if err != nil {
			t.Fatalf("UpdateMember() error = %v", err)
		}
		if updated.Role != "chair" || updated.Active {
			t.Errorf("updated = %+v, want a deactivated chair", updated)
		}
		if n := tm.count(t, `SELECT count(*) FROM audit_logs WHERE entity_id = $1`, tm.leadTwo.String()); n != 2 {
			t.Errorf("%d audit entries for the member, want 2", n)
		}
	})
}

func TestUpdateMemberRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tm := newTeam(t)
	no, yes, lead := false, true, "lead"

	t.Run("a chair cannot change their own membership", func(t *testing.T) {
		for name, change := range map[string]campaign.MemberChange{
			"demote":     {Role: &lead},
			"deactivate": {Active: &no},
		} {
			if _, err := tm.svc.UpdateMember(ctx, tm.asChair(), tm.chair, change); !errors.Is(err, campaign.ErrOwnMembership) {
				t.Errorf("%s self: error = %v, want ErrOwnMembership", name, err)
			}
		}
		if n := tm.count(t,
			`SELECT count(*) FROM campaign_members WHERE user_id = $1 AND role = 'chair' AND deactivated_at IS NULL`,
			tm.chair); n != 1 {
			t.Error("the chair's own membership changed despite the refusal")
		}
	})

	t.Run("an admin may change their own membership", func(t *testing.T) {
		admin := tm.asChair()
		admin.Admin = true
		if _, err := tm.svc.UpdateMember(ctx, admin, tm.chair, campaign.MemberChange{Role: &lead}); err != nil {
			t.Errorf("UpdateMember() as admin on self error = %v, want nil", err)
		}
	})

	t.Run("someone who is not a member of the campaign", func(t *testing.T) {
		stranger := tm.user(t, "stranger@example.org")
		if _, err := tm.svc.UpdateMember(ctx, tm.asChair(), stranger, campaign.MemberChange{Active: &no}); !errors.Is(err, campaign.ErrMemberNotFound) {
			t.Errorf("UpdateMember(stranger) error = %v, want ErrMemberNotFound", err)
		}
		if _, err := tm.svc.UpdateMember(ctx, tm.asChair(), uuid.New(), campaign.MemberChange{Active: &no}); !errors.Is(err, campaign.ErrMemberNotFound) {
			t.Errorf("UpdateMember(unknown user) error = %v, want ErrMemberNotFound", err)
		}
	})

	t.Run("a member of another campaign cannot be changed from this one", func(t *testing.T) {
		other := tm.scanID(t,
			`INSERT INTO campaigns (organization_id, name, timezone, starts_on)
			 VALUES ($1, 'Other Campaign', 'UTC', '2026-09-01') RETURNING id`, tm.org)
		elsewhere := tm.user(t, "elsewhere@example.org")
		tm.exec(t, `INSERT INTO organization_members (organization_id, user_id) VALUES ($1, $2)`, tm.org, elsewhere)
		tm.exec(t, `INSERT INTO campaign_members (campaign_id, organization_id, user_id, role) VALUES ($1, $2, $3, 'lead')`,
			other, tm.org, elsewhere)

		if _, err := tm.svc.UpdateMember(ctx, tm.asChair(), elsewhere, campaign.MemberChange{Active: &no}); !errors.Is(err, campaign.ErrMemberNotFound) {
			t.Fatalf("UpdateMember() error = %v, want ErrMemberNotFound", err)
		}
		if n := tm.count(t, `SELECT count(*) FROM campaign_members WHERE user_id = $1 AND deactivated_at IS NULL`, elsewhere); n != 1 {
			t.Error("the other campaign's member was deactivated anyway")
		}
	})

	t.Run("someone deactivated in the organization cannot be reactivated here", func(t *testing.T) {
		tm.exec(t, `UPDATE campaign_members SET deactivated_at = now() WHERE user_id = $1`, tm.leadOne)
		tm.exec(t, `UPDATE organization_members SET deactivated_at = now() WHERE user_id = $1`, tm.leadOne)

		if _, err := tm.svc.UpdateMember(ctx, tm.asChair(), tm.leadOne, campaign.MemberChange{Active: &yes}); !errors.Is(err, campaign.ErrMembershipDeactivated) {
			t.Fatalf("UpdateMember(reactivate) error = %v, want ErrMembershipDeactivated", err)
		}
		if n := tm.count(t, `SELECT count(*) FROM campaign_members WHERE user_id = $1 AND deactivated_at IS NULL`, tm.leadOne); n != 0 {
			t.Error("the campaign membership was reactivated despite the refusal")
		}
	})

	t.Run("an empty change is a harmless no-op", func(t *testing.T) {
		before := tm.count(t, `SELECT count(*) FROM audit_logs`)
		if _, err := tm.svc.UpdateMember(ctx, tm.asChair(), tm.leadTwo, campaign.MemberChange{}); err != nil {
			t.Errorf("UpdateMember(no change) error = %v, want nil", err)
		}
		if after := tm.count(t, `SELECT count(*) FROM audit_logs`); after != before {
			t.Error("an empty change wrote an audit entry")
		}
	})
}
