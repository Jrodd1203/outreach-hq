package campaign_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
)

// manager describes user managing campaignID as a chair.
func manager(user, org, campaignID uuid.UUID) campaign.Manager {
	return campaign.Manager{UserID: user, OrganizationID: org, CampaignID: campaignID}
}

// chairOf creates a campaign and a chair for it, and returns both with the organization.
func (e env) chairOf(t *testing.T) (org, campaignID, chair uuid.UUID) {
	t.Helper()
	org, admin := e.admin(t)
	created, err := e.svc.CreateCampaign(context.Background(), admin, org, validCampaign())
	if err != nil {
		t.Fatalf("CreateCampaign() error = %v", err)
	}
	chair = e.user(t, "chair@example.org")
	e.exec(t, `INSERT INTO organization_members (organization_id, user_id) VALUES ($1, $2)`, org, chair)
	e.exec(t, `INSERT INTO campaign_members (campaign_id, organization_id, user_id, role) VALUES ($1, $2, $3, 'chair')`,
		created.ID, org, chair)
	return org, created.ID, chair
}

func TestInviteToCampaign(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, campaignID, chair := e.chairOf(t)

	invitation, err := e.svc.InviteToCampaign(ctx, manager(chair, org, campaignID), "  New.Lead@Example.org ", "lead")
	if err != nil {
		t.Fatalf("InviteToCampaign() error = %v", err)
	}

	t.Run("the link it produces can be accepted, and grants the role", func(t *testing.T) {
		preview, err := e.svc.LookupInvitation(ctx, invitation.Token)
		if err != nil {
			t.Fatalf("LookupInvitation() error = %v", err)
		}
		if preview.CampaignRole == nil || *preview.CampaignRole != "lead" || preview.GrantsAdmin {
			t.Errorf("preview = %+v, want a lead invitation that does not grant admin", preview)
		}

		newcomer := e.user(t, "new.lead@example.org")
		if err := e.svc.AcceptInvitation(ctx, invitation.Token, newcomer); err != nil {
			t.Fatalf("AcceptInvitation() error = %v", err)
		}
		if n := e.count(t, `SELECT count(*) FROM campaign_members WHERE campaign_id = $1 AND user_id = $2 AND role = 'lead'`,
			campaignID, newcomer); n != 1 {
			t.Error("the newcomer is not a lead of the campaign")
		}
	})

	t.Run("it is recorded with the normalized address, the inviter, and an audit entry", func(t *testing.T) {
		if n := e.count(t,
			`SELECT count(*) FROM invitations WHERE id = $1 AND email = 'new.lead@example.org' AND invited_by = $2`,
			invitation.ID, chair); n != 1 {
			t.Error("the invitation row does not have the normalized address and the inviter")
		}
		if n := e.count(t,
			`SELECT count(*) FROM audit_logs
			 WHERE action = 'invitation.create' AND campaign_id = $1 AND actor_user_id = $2 AND entity_id = $3`,
			campaignID, chair, invitation.ID.String()); n != 1 {
			t.Error("the invitation was not audited against the campaign and the chair")
		}
	})

	t.Run("invalid input is rejected field by field", func(t *testing.T) {
		before := e.count(t, `SELECT count(*) FROM invitations`)
		tests := []struct {
			email, role string
			wantFields  string
		}{
			{"not-an-email", "lead", "email"},
			{"a@example.org, b@example.org", "lead", "email"},
			{"lead@example.org", "admin", "role"},
			{"lead@example.org", "", "role"},
			{"", "owner", "email,role"},
		}
		for _, tt := range tests {
			_, err := e.svc.InviteToCampaign(ctx, manager(chair, org, campaignID), tt.email, tt.role)
			var invalid *campaign.ValidationError
			if !errors.As(err, &invalid) {
				t.Errorf("InviteToCampaign(%q, %q) error = %v, want a ValidationError", tt.email, tt.role, err)
				continue
			}
			got := make([]string, len(invalid.Fields))
			for i, f := range invalid.Fields {
				got[i] = f.Field
			}
			if strings.Join(got, ",") != tt.wantFields {
				t.Errorf("InviteToCampaign(%q, %q) fields = %v, want %s", tt.email, tt.role, got, tt.wantFields)
			}
		}
		if after := e.count(t, `SELECT count(*) FROM invitations`); after != before {
			t.Errorf("rejected input created %d invitations", after-before)
		}
	})
}

func TestListCampaignInvitationsShowsEachStatus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, campaignID, chair := e.chairOf(t)

	invite := func(email string) campaign.Invitation {
		t.Helper()
		invitation, err := e.svc.InviteToCampaign(ctx, manager(chair, org, campaignID), email, "lead")
		if err != nil {
			t.Fatalf("InviteToCampaign(%s) error = %v", email, err)
		}
		return invitation
	}

	accepted := invite("accepted@example.org")
	if err := e.svc.AcceptInvitation(ctx, accepted.Token, e.user(t, "accepted@example.org")); err != nil {
		t.Fatalf("AcceptInvitation() error = %v", err)
	}
	revoked := invite("revoked@example.org")
	if err := e.svc.RevokeCampaignInvitation(ctx, manager(chair, org, campaignID), revoked.ID); err != nil {
		t.Fatalf("RevokeCampaignInvitation() error = %v", err)
	}
	expired := invite("expired@example.org")
	e.exec(t, `UPDATE invitations SET expires_at = now() - interval '1 minute' WHERE id = $1`, expired.ID)
	invite("pending@example.org")

	// An invitation to a different campaign must not appear.
	otherCampaign := e.scanID(t,
		`INSERT INTO campaigns (organization_id, name, timezone, starts_on)
		 VALUES ($1, 'Other Campaign', 'UTC', '2026-09-01') RETURNING id`, org)
	if _, err := e.svc.InviteToCampaign(ctx, manager(chair, org, otherCampaign), "elsewhere@example.org", "lead"); err != nil {
		t.Fatalf("InviteToCampaign(other campaign) error = %v", err)
	}

	list, err := e.svc.ListCampaignInvitations(ctx, campaignID)
	if err != nil {
		t.Fatalf("ListCampaignInvitations() error = %v", err)
	}

	got := map[string]string{}
	for _, invitation := range list {
		got[invitation.Email] = invitation.Status
		if invitation.Role != "lead" {
			t.Errorf("%s: role = %q, want lead", invitation.Email, invitation.Role)
		}
		if invitation.InvitedByName == nil || *invitation.InvitedByName != "chair@example.org" {
			t.Errorf("%s: invited by %v, want the chair's display name", invitation.Email, invitation.InvitedByName)
		}
		if (invitation.Status == "accepted") != (invitation.AcceptedAt != nil) {
			t.Errorf("%s: status %q but accepted_at = %v", invitation.Email, invitation.Status, invitation.AcceptedAt)
		}
	}
	want := map[string]string{
		"accepted@example.org": "accepted",
		"revoked@example.org":  "revoked",
		"expired@example.org":  "expired",
		"pending@example.org":  "pending",
	}
	if len(got) != len(want) {
		t.Fatalf("listed %v, want exactly %v", got, want)
	}
	for email, status := range want {
		if got[email] != status {
			t.Errorf("%s: status = %q, want %q", email, got[email], status)
		}
	}

	t.Run("newest first", func(t *testing.T) {
		if list[0].Email != "pending@example.org" {
			t.Errorf("first = %s, want the most recent invitation", list[0].Email)
		}
	})

	t.Run("a campaign with none gets an empty list, not nil", func(t *testing.T) {
		empty := e.scanID(t,
			`INSERT INTO campaigns (organization_id, name, timezone, starts_on)
			 VALUES ($1, 'Empty Campaign', 'UTC', '2026-09-01') RETURNING id`, org)
		list, err := e.svc.ListCampaignInvitations(ctx, empty)
		if err != nil {
			t.Fatalf("ListCampaignInvitations() error = %v", err)
		}
		if list == nil || len(list) != 0 {
			t.Errorf("list = %#v, want an empty, non-nil list", list)
		}
	})
}

func TestRevokeCampaignInvitation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, campaignID, chair := e.chairOf(t)

	invitation, err := e.svc.InviteToCampaign(ctx, manager(chair, org, campaignID), "lead@example.org", "lead")
	if err != nil {
		t.Fatalf("InviteToCampaign() error = %v", err)
	}
	if err := e.svc.RevokeCampaignInvitation(ctx, manager(chair, org, campaignID), invitation.ID); err != nil {
		t.Fatalf("RevokeCampaignInvitation() error = %v", err)
	}

	t.Run("the link stops working", func(t *testing.T) {
		if _, err := e.svc.LookupInvitation(ctx, invitation.Token); !errors.Is(err, campaign.ErrInvitationInvalid) {
			t.Errorf("LookupInvitation() error = %v, want ErrInvitationInvalid", err)
		}
		if err := e.svc.AcceptInvitation(ctx, invitation.Token, e.user(t, "lead@example.org")); !errors.Is(err, campaign.ErrInvitationInvalid) {
			t.Errorf("AcceptInvitation() error = %v, want ErrInvitationInvalid", err)
		}
	})

	t.Run("revoking again succeeds and is audited only once", func(t *testing.T) {
		if err := e.svc.RevokeCampaignInvitation(ctx, manager(chair, org, campaignID), invitation.ID); err != nil {
			t.Errorf("second RevokeCampaignInvitation() error = %v, want nil", err)
		}
		if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'invitation.revoke'`); n != 1 {
			t.Errorf("%d invitation.revoke audit entries, want 1", n)
		}
	})

	t.Run("an unknown invitation is not found", func(t *testing.T) {
		if err := e.svc.RevokeCampaignInvitation(ctx, manager(chair, org, campaignID), uuid.New()); !errors.Is(err, campaign.ErrInvitationNotFound) {
			t.Errorf("RevokeCampaignInvitation(unknown) error = %v, want ErrInvitationNotFound", err)
		}
	})

	t.Run("an invitation to another campaign cannot be revoked from this one", func(t *testing.T) {
		otherCampaign := e.scanID(t,
			`INSERT INTO campaigns (organization_id, name, timezone, starts_on)
			 VALUES ($1, 'Other Campaign', 'UTC', '2026-09-01') RETURNING id`, org)
		other, err := e.svc.InviteToCampaign(ctx, manager(chair, org, otherCampaign), "elsewhere@example.org", "lead")
		if err != nil {
			t.Fatalf("InviteToCampaign(other campaign) error = %v", err)
		}

		if err := e.svc.RevokeCampaignInvitation(ctx, manager(chair, org, campaignID), other.ID); !errors.Is(err, campaign.ErrInvitationNotFound) {
			t.Fatalf("RevokeCampaignInvitation(other campaign's invitation) error = %v, want ErrInvitationNotFound", err)
		}
		if _, err := e.svc.LookupInvitation(ctx, other.Token); err != nil {
			t.Errorf("the other campaign's invitation was revoked anyway: %v", err)
		}
	})

	t.Run("the bootstrap invitation cannot be revoked through a campaign", func(t *testing.T) {
		bootstrapID := e.scanID(t, `SELECT id FROM invitations WHERE campaign_id IS NULL LIMIT 1`)
		if err := e.svc.RevokeCampaignInvitation(ctx, manager(chair, org, campaignID), bootstrapID); !errors.Is(err, campaign.ErrInvitationNotFound) {
			t.Errorf("RevokeCampaignInvitation(organization invitation) error = %v, want ErrInvitationNotFound", err)
		}
	})

	t.Run("an accepted invitation cannot be revoked", func(t *testing.T) {
		used, err := e.svc.InviteToCampaign(ctx, manager(chair, org, campaignID), "joined@example.org", "lead")
		if err != nil {
			t.Fatalf("InviteToCampaign() error = %v", err)
		}
		joined := e.user(t, "joined@example.org")
		if err := e.svc.AcceptInvitation(ctx, used.Token, joined); err != nil {
			t.Fatalf("AcceptInvitation() error = %v", err)
		}

		if err := e.svc.RevokeCampaignInvitation(ctx, manager(chair, org, campaignID), used.ID); !errors.Is(err, campaign.ErrInvitationAccepted) {
			t.Fatalf("RevokeCampaignInvitation(accepted) error = %v, want ErrInvitationAccepted", err)
		}
		if n := e.count(t, `SELECT count(*) FROM campaign_members WHERE user_id = $1 AND deactivated_at IS NULL`, joined); n != 1 {
			t.Error("the refused revocation still removed the member")
		}
	})
}

func TestInvitationLinkKeepsTheTokenInTheFragment(t *testing.T) {
	link := campaign.InvitationLink("https://outreach.example.org", "TOKEN")
	if link != "https://outreach.example.org/invite#token=TOKEN" {
		t.Errorf("InvitationLink() = %q", link)
	}
	beforeFragment, _, _ := strings.Cut(link, "#")
	if strings.Contains(beforeFragment, "TOKEN") {
		t.Error("the token appears before the #, where it would be sent to servers and logged")
	}
}
