package campaign_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
)

func TestInviteAdmin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newAdminTeam(t)

	invitation, err := a.svc.InviteAdmin(ctx, a.admin, a.org, "  Successor@Example.org ")
	if err != nil {
		t.Fatalf("InviteAdmin() error = %v", err)
	}

	t.Run("accepting it makes a brand-new person an admin", func(t *testing.T) {
		preview, err := a.svc.LookupInvitation(ctx, invitation.Token)
		if err != nil {
			t.Fatalf("LookupInvitation() error = %v", err)
		}
		if !preview.GrantsAdmin || preview.CampaignName != nil {
			t.Errorf("preview = %+v, want an organization-level admin invitation", preview)
		}

		successor := a.user(t, "successor@example.org")
		if err := a.svc.AcceptInvitation(ctx, invitation.Token, successor); err != nil {
			t.Fatalf("AcceptInvitation() error = %v", err)
		}
		if n := a.count(t,
			`SELECT count(*) FROM organization_members WHERE user_id = $1 AND is_admin AND deactivated_at IS NULL`,
			successor); n != 1 {
			t.Error("the successor is not an active admin")
		}

		// With a second admin in place, the first can now step down.
		no := false
		if _, err := a.update(t, a.admin, a.admin, campaign.OrganizationMemberChange{IsAdmin: &no}); err != nil {
			t.Errorf("the original admin could not step down after the handoff: %v", err)
		}
	})

	t.Run("it records the normalized address, the inviter, and an audit entry", func(t *testing.T) {
		if n := a.count(t,
			`SELECT count(*) FROM invitations
			 WHERE id = $1 AND email = 'successor@example.org' AND invited_by = $2 AND grants_admin AND campaign_id IS NULL`,
			invitation.ID, a.admin); n != 1 {
			t.Error("the invitation row is not an admin invitation from the admin to the normalized address")
		}
		if n := a.count(t,
			`SELECT count(*) FROM audit_logs
			 WHERE action = 'invitation.create' AND entity_id = $1 AND actor_user_id = $2 AND campaign_id IS NULL`,
			invitation.ID.String(), a.admin); n != 1 {
			t.Error("the invitation was not audited against the organization and the admin")
		}
	})

	t.Run("an invalid address is rejected", func(t *testing.T) {
		_, err := a.svc.InviteAdmin(ctx, a.admin, a.org, "nope")
		var invalid *campaign.ValidationError
		if !errors.As(err, &invalid) || invalid.Fields[0].Field != "email" {
			t.Errorf("InviteAdmin() error = %v, want a ValidationError on email", err)
		}
	})
}

func TestListOrganizationInvitations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newAdminTeam(t)

	pending, err := a.svc.InviteAdmin(ctx, a.admin, a.org, "pending@example.org")
	if err != nil {
		t.Fatalf("InviteAdmin() error = %v", err)
	}
	// A campaign invitation must not appear in the organization's list.
	if _, err := a.svc.InviteToCampaign(ctx, a.asChair(), "campaign-only@example.org", "lead"); err != nil {
		t.Fatalf("InviteToCampaign() error = %v", err)
	}

	list, err := a.svc.ListOrganizationInvitations(ctx, a.org)
	if err != nil {
		t.Fatalf("ListOrganizationInvitations() error = %v", err)
	}

	got := map[string]campaign.OrganizationInvitation{}
	for _, invitation := range list {
		got[invitation.Email] = invitation
	}
	if len(got) != 2 {
		t.Fatalf("listed %d invitations, want the bootstrap one and the admin one: %+v", len(got), list)
	}

	if inv := got["pending@example.org"]; inv.ID != pending.ID || inv.Status != "pending" || !inv.GrantsAdmin ||
		inv.InvitedByName == nil || *inv.InvitedByName != "admin@example.org" {
		t.Errorf("admin invitation = %+v, want pending, granting admin, invited by the admin", inv)
	}
	// The bootstrap invitation was accepted by the admin, and nobody in the
	// application sent it.
	if inv := got["admin@example.org"]; inv.Status != "accepted" || inv.InvitedByName != nil || inv.AcceptedAt == nil {
		t.Errorf("bootstrap invitation = %+v, want accepted with no inviter", inv)
	}
	if _, listed := got["campaign-only@example.org"]; listed {
		t.Error("a campaign invitation appears in the organization's list")
	}
	if list[0].Email != "pending@example.org" {
		t.Errorf("first = %s, want the newest invitation", list[0].Email)
	}
}

func TestRevokeOrganizationInvitation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newAdminTeam(t)

	invitation, err := a.svc.InviteAdmin(ctx, a.admin, a.org, "successor@example.org")
	if err != nil {
		t.Fatalf("InviteAdmin() error = %v", err)
	}
	if err := a.svc.RevokeOrganizationInvitation(ctx, a.admin, a.org, invitation.ID); err != nil {
		t.Fatalf("RevokeOrganizationInvitation() error = %v", err)
	}

	t.Run("the link stops working", func(t *testing.T) {
		if err := a.svc.AcceptInvitation(ctx, invitation.Token, a.user(t, "successor@example.org")); !errors.Is(err, campaign.ErrInvitationInvalid) {
			t.Errorf("AcceptInvitation() error = %v, want ErrInvitationInvalid", err)
		}
		if n := a.count(t, `SELECT count(*) FROM organization_members WHERE is_admin`); n != 1 {
			t.Errorf("%d admins exist, want still 1", n)
		}
	})

	t.Run("revoking again succeeds and is audited only once", func(t *testing.T) {
		if err := a.svc.RevokeOrganizationInvitation(ctx, a.admin, a.org, invitation.ID); err != nil {
			t.Errorf("second revoke error = %v, want nil", err)
		}
		if n := a.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'invitation.revoke' AND campaign_id IS NULL`); n != 1 {
			t.Errorf("%d revoke audit entries, want 1", n)
		}
	})

	t.Run("an unknown invitation is not found", func(t *testing.T) {
		if err := a.svc.RevokeOrganizationInvitation(ctx, a.admin, a.org, uuid.New()); !errors.Is(err, campaign.ErrInvitationNotFound) {
			t.Errorf("error = %v, want ErrInvitationNotFound", err)
		}
	})

	t.Run("a campaign invitation cannot be revoked as an organization one", func(t *testing.T) {
		campaignInvitation, err := a.svc.InviteToCampaign(ctx, a.asChair(), "lead@example.org", "lead")
		if err != nil {
			t.Fatalf("InviteToCampaign() error = %v", err)
		}
		if err := a.svc.RevokeOrganizationInvitation(ctx, a.admin, a.org, campaignInvitation.ID); !errors.Is(err, campaign.ErrInvitationNotFound) {
			t.Fatalf("error = %v, want ErrInvitationNotFound", err)
		}
		if _, err := a.svc.LookupInvitation(ctx, campaignInvitation.Token); err != nil {
			t.Errorf("the campaign invitation was revoked anyway: %v", err)
		}
	})

	t.Run("an accepted invitation cannot be revoked", func(t *testing.T) {
		// The bootstrap invitation was accepted when the fixture's admin joined.
		bootstrapID := a.scanID(t, `SELECT id FROM invitations WHERE campaign_id IS NULL AND accepted_at IS NOT NULL`)
		if err := a.svc.RevokeOrganizationInvitation(ctx, a.admin, a.org, bootstrapID); !errors.Is(err, campaign.ErrInvitationAccepted) {
			t.Errorf("error = %v, want ErrInvitationAccepted", err)
		}
	})
}
