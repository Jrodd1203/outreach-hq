package campaign_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
	"github.com/Jrodd1203/outreach-hq/internal/token"
)

func TestLookupInvitation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, adminToken := e.bootstrap(t)
	_, leadToken := e.campaignInvitation(t, org, "lead")

	t.Run("an organization-level admin invitation", func(t *testing.T) {
		preview, err := e.svc.LookupInvitation(ctx, adminToken)
		if err != nil {
			t.Fatalf("LookupInvitation() error = %v", err)
		}
		if preview.OrganizationName != "Example Org" || !preview.GrantsAdmin ||
			preview.CampaignName != nil || preview.CampaignRole != nil {
			t.Errorf("preview = %+v, want Example Org, admin, no campaign", preview)
		}
	})

	t.Run("a campaign invitation", func(t *testing.T) {
		preview, err := e.svc.LookupInvitation(ctx, leadToken)
		if err != nil {
			t.Fatalf("LookupInvitation() error = %v", err)
		}
		if preview.CampaignName == nil || *preview.CampaignName != "Example Campaign" ||
			preview.CampaignRole == nil || *preview.CampaignRole != "lead" || preview.GrantsAdmin {
			t.Errorf("preview = %+v, want Example Campaign as lead, not admin", preview)
		}
	})

	t.Run("looking does not use the invitation up", func(t *testing.T) {
		if _, err := e.svc.LookupInvitation(ctx, adminToken); err != nil {
			t.Errorf("second LookupInvitation() error = %v", err)
		}
	})

	neverIssued, err := token.New()
	if err != nil {
		t.Fatalf("token.New() error = %v", err)
	}
	for name, bad := range map[string]string{
		"empty":                     "",
		"malformed":                 "not-a-token",
		"well formed, never issued": neverIssued,
		"very long":                 strings.Repeat("a", 10_000),
	} {
		t.Run("rejects a token that is "+name, func(t *testing.T) {
			if _, err := e.svc.LookupInvitation(ctx, bad); !errors.Is(err, campaign.ErrInvitationInvalid) {
				t.Errorf("LookupInvitation() error = %v, want ErrInvitationInvalid", err)
			}
		})
	}
}

func TestUnusableInvitationsAllLookTheSame(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, _ := e.bootstrap(t)
	user := e.user(t, "lead@example.org")

	tests := []struct {
		name  string
		spoil func(t *testing.T, inviteToken string)
	}{
		{"expired", func(t *testing.T, _ string) {
			e.exec(t, `UPDATE invitations SET expires_at = now() - interval '1 minute' WHERE campaign_id IS NOT NULL`)
		}},
		{"revoked", func(t *testing.T, _ string) {
			e.exec(t, `UPDATE invitations SET revoked_at = now() WHERE campaign_id IS NOT NULL`)
		}},
		{"already accepted", func(t *testing.T, inviteToken string) {
			if err := e.svc.AcceptInvitation(ctx, inviteToken, e.user(t, "first@example.org")); err != nil {
				t.Fatalf("first AcceptInvitation() error = %v", err)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, inviteToken := e.campaignInvitation(t, org, "lead")
			tt.spoil(t, inviteToken)

			if _, err := e.svc.LookupInvitation(ctx, inviteToken); !errors.Is(err, campaign.ErrInvitationInvalid) {
				t.Errorf("LookupInvitation() error = %v, want ErrInvitationInvalid", err)
			}
			if err := e.svc.AcceptInvitation(ctx, inviteToken, user); !errors.Is(err, campaign.ErrInvitationInvalid) {
				t.Errorf("AcceptInvitation() error = %v, want ErrInvitationInvalid", err)
			}
			// Leave no usable campaign invitation behind for the next case.
			e.exec(t, `DELETE FROM invitations WHERE campaign_id IS NOT NULL`)
		})
	}

	if n := e.count(t, `SELECT count(*) FROM campaign_members WHERE user_id = $1`, user); n != 0 {
		t.Errorf("an unusable invitation still created %d memberships", n)
	}
}

func TestInvitationCreatedInThePastIsExpired(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)

	// A minute past the lifetime, not a nanosecond: the invitation is stamped
	// by this process's clock and checked against the database's, and the two
	// can disagree by a few milliseconds.
	longAgo := e.serviceAt(-(campaign.InvitationLifetime + time.Minute))
	result, err := longAgo.Bootstrap(ctx, "Example Org", "admin@example.org")
	if err != nil {
		t.Fatalf("Bootstrap() error = %v", err)
	}
	if _, err := e.svc.LookupInvitation(ctx, result.Invitation.Token); !errors.Is(err, campaign.ErrInvitationInvalid) {
		t.Errorf("LookupInvitation() error = %v, want ErrInvitationInvalid after the lifetime", err)
	}
}

func TestAcceptingTheBootstrapInvitationMakesAnAdmin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, inviteToken := e.bootstrap(t)
	user := e.user(t, "admin@example.org")

	if err := e.svc.AcceptInvitation(ctx, inviteToken, user); err != nil {
		t.Fatalf("AcceptInvitation() error = %v", err)
	}

	if n := e.count(t,
		`SELECT count(*) FROM organization_members
		 WHERE organization_id = $1 AND user_id = $2 AND is_admin AND deactivated_at IS NULL`, org, user); n != 1 {
		t.Error("the accepting user is not an active admin of the organization")
	}
	if n := e.count(t,
		`SELECT count(*) FROM email_aliases WHERE organization_id = $1 AND user_id = $2 AND address = 'admin@example.org'`,
		org, user); n != 1 {
		t.Error("the sign-in address was not registered as an alias")
	}
	if n := e.count(t, `SELECT count(*) FROM invitations WHERE accepted_by = $1 AND accepted_at IS NOT NULL`, user); n != 1 {
		t.Error("the invitation was not marked accepted by the user")
	}
	if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'invitation.accept' AND actor_user_id = $1`, user); n != 1 {
		t.Error("acceptance was not audited with the user as actor")
	}

	t.Run("it cannot be used again, by anyone", func(t *testing.T) {
		for _, who := range []uuid.UUID{user, e.user(t, "someone-else@example.org")} {
			if err := e.svc.AcceptInvitation(ctx, inviteToken, who); !errors.Is(err, campaign.ErrInvitationInvalid) {
				t.Errorf("second AcceptInvitation() error = %v, want ErrInvitationInvalid", err)
			}
		}
		if n := e.count(t, `SELECT count(*) FROM organization_members`); n != 1 {
			t.Errorf("%d organization members exist, want 1", n)
		}
	})
}

func TestAcceptingACampaignInvitation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, _ := e.bootstrap(t)
	campaignID, inviteToken := e.campaignInvitation(t, org, "lead")
	user := e.user(t, "lead@example.org")

	if err := e.svc.AcceptInvitation(ctx, inviteToken, user); err != nil {
		t.Fatalf("AcceptInvitation() error = %v", err)
	}

	if n := e.count(t,
		`SELECT count(*) FROM campaign_members WHERE campaign_id = $1 AND user_id = $2 AND role = 'lead'`,
		campaignID, user); n != 1 {
		t.Error("the user is not a lead of the campaign")
	}
	if n := e.count(t,
		`SELECT count(*) FROM organization_members WHERE organization_id = $1 AND user_id = $2 AND NOT is_admin`,
		org, user); n != 1 {
		t.Error("the user is not a non-admin member of the organization")
	}
	if n := e.count(t,
		`SELECT count(*) FROM audit_logs WHERE action = 'invitation.accept' AND campaign_id = $1`, campaignID); n != 1 {
		t.Error("acceptance was not audited against the campaign")
	}

	t.Run("a later invitation does not change an existing member's role", func(t *testing.T) {
		_, chairToken := e.campaignInvitation(t, org, "chair")
		if err := e.svc.AcceptInvitation(ctx, chairToken, user); err != nil {
			t.Fatalf("AcceptInvitation() error = %v", err)
		}
		if n := e.count(t,
			`SELECT count(*) FROM campaign_members WHERE campaign_id = $1 AND user_id = $2 AND role = 'lead'`,
			campaignID, user); n != 1 {
			t.Error("the member's role changed by accepting another invitation")
		}
	})
}

func TestAnAdminInvitationCanPromoteAnExistingMember(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, _ := e.bootstrap(t)
	_, leadToken := e.campaignInvitation(t, org, "lead")
	user := e.user(t, "lead@example.org")
	if err := e.svc.AcceptInvitation(ctx, leadToken, user); err != nil {
		t.Fatalf("AcceptInvitation(lead) error = %v", err)
	}

	// Still no active admin, so bootstrap issues a fresh admin invitation.
	result, err := e.svc.Bootstrap(ctx, "", "lead@example.org")
	if err != nil {
		t.Fatalf("Bootstrap() error = %v", err)
	}
	if err := e.svc.AcceptInvitation(ctx, result.Invitation.Token, user); err != nil {
		t.Fatalf("AcceptInvitation(admin) error = %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM organization_members WHERE user_id = $1 AND is_admin`, user); n != 1 {
		t.Error("the existing member was not made an admin")
	}
}

func TestADeactivatedMemberCannotRejoinByInvitation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, _ := e.bootstrap(t)
	user := e.user(t, "former@example.org")

	t.Run("deactivated in the organization", func(t *testing.T) {
		e.exec(t, `INSERT INTO organization_members (organization_id, user_id, deactivated_at) VALUES ($1, $2, now())`, org, user)
		_, inviteToken := e.campaignInvitation(t, org, "lead")

		if err := e.svc.AcceptInvitation(ctx, inviteToken, user); !errors.Is(err, campaign.ErrMembershipDeactivated) {
			t.Fatalf("AcceptInvitation() error = %v, want ErrMembershipDeactivated", err)
		}
		if n := e.count(t, `SELECT count(*) FROM organization_members WHERE user_id = $1 AND deactivated_at IS NULL`, user); n != 0 {
			t.Error("the invitation reactivated the organization membership")
		}
		if n := e.count(t, `SELECT count(*) FROM campaign_members WHERE user_id = $1`, user); n != 0 {
			t.Error("a campaign membership was created despite the refusal")
		}
		// Nothing was written, so the invitation is still there for someone else.
		if _, err := e.svc.LookupInvitation(ctx, inviteToken); err != nil {
			t.Errorf("the refused invitation was used up: %v", err)
		}
		e.exec(t, `DELETE FROM invitations WHERE campaign_id IS NOT NULL`)
	})

	t.Run("deactivated in the campaign only", func(t *testing.T) {
		e.exec(t, `UPDATE organization_members SET deactivated_at = NULL WHERE user_id = $1`, user)
		campaignID, inviteToken := e.campaignInvitation(t, org, "lead")
		e.exec(t,
			`INSERT INTO campaign_members (campaign_id, organization_id, user_id, role, deactivated_at)
			 VALUES ($1, $2, $3, 'lead', now())`, campaignID, org, user)

		if err := e.svc.AcceptInvitation(ctx, inviteToken, user); !errors.Is(err, campaign.ErrMembershipDeactivated) {
			t.Fatalf("AcceptInvitation() error = %v, want ErrMembershipDeactivated", err)
		}
		if n := e.count(t, `SELECT count(*) FROM campaign_members WHERE user_id = $1 AND deactivated_at IS NULL`, user); n != 0 {
			t.Error("the invitation reactivated the campaign membership")
		}
	})
}

func TestAcceptanceStillSucceedsWhenTheAddressBelongsToSomeoneElse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, adminToken := e.bootstrap(t)
	admin := e.user(t, "admin@example.org")
	if err := e.svc.AcceptInvitation(ctx, adminToken, admin); err != nil {
		t.Fatalf("AcceptInvitation(admin) error = %v", err)
	}
	// The admin has registered the newcomer's address as one of their own.
	e.exec(t, `INSERT INTO email_aliases (organization_id, user_id, address) VALUES ($1, $2, 'shared@example.org')`, org, admin)

	_, inviteToken := e.campaignInvitation(t, org, "lead")
	newcomer := e.user(t, "shared@example.org")
	if err := e.svc.AcceptInvitation(ctx, inviteToken, newcomer); err != nil {
		t.Fatalf("AcceptInvitation() error = %v, want success without the alias", err)
	}
	if n := e.count(t, `SELECT count(*) FROM email_aliases WHERE address = 'shared@example.org' AND user_id = $1`, admin); n != 1 {
		t.Error("the existing alias was taken away from its owner")
	}
	if n := e.count(t, `SELECT count(*) FROM campaign_members WHERE user_id = $1`, newcomer); n != 1 {
		t.Error("the newcomer was not added to the campaign")
	}
}

func TestAcceptanceIsAllOrNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, _ := e.bootstrap(t)
	_, inviteToken := e.campaignInvitation(t, org, "lead")

	// A user ID that does not exist makes a late step fail.
	if err := e.svc.AcceptInvitation(ctx, inviteToken, uuid.New()); err == nil {
		t.Fatal("AcceptInvitation(unknown user) error = nil, want an error")
	}

	if n := e.count(t, `SELECT count(*) FROM campaign_members`); n != 0 {
		t.Errorf("%d campaign memberships were left behind by a failed acceptance", n)
	}
	if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'invitation.accept'`); n != 0 {
		t.Error("a failed acceptance was audited as if it happened")
	}
	if _, err := e.svc.LookupInvitation(ctx, inviteToken); err != nil {
		t.Errorf("a failed acceptance used the invitation up: %v", err)
	}
}

func TestAnInvitationAcceptedTwiceAtOnceIsAcceptedOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, _ := e.bootstrap(t)
	_, inviteToken := e.campaignInvitation(t, org, "lead")

	const racers = 8
	users := make([]uuid.UUID, racers)
	for i := range users {
		users[i] = e.user(t, "racer-"+uuid.NewString()+"@example.org")
	}

	errs := make(chan error, racers)
	for _, user := range users {
		go func() { errs <- e.svc.AcceptInvitation(ctx, inviteToken, user) }()
	}

	succeeded := 0
	for range racers {
		switch err := <-errs; {
		case err == nil:
			succeeded++
		case !errors.Is(err, campaign.ErrInvitationInvalid):
			t.Errorf("AcceptInvitation() error = %v, want nil or ErrInvitationInvalid", err)
		}
	}
	if succeeded != 1 {
		t.Errorf("%d acceptances succeeded, want exactly 1", succeeded)
	}
	if n := e.count(t, `SELECT count(*) FROM campaign_members`); n != 1 {
		t.Errorf("%d campaign memberships exist, want 1", n)
	}
}

// verifiedUser creates a signed-in person whose identity provider has
// verified their email address.
func (e env) verifiedUser(t *testing.T, email string) uuid.UUID {
	t.Helper()
	return e.scanID(t,
		`INSERT INTO users (oidc_issuer, oidc_subject, email, display_name, email_verified)
		 VALUES ('https://issuer.example', $1, $1, $1, true) RETURNING id`, email)
}

func TestAVerifiedAddressMustMatchTheInvitation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, _ := e.bootstrap(t)
	// The fixture invitation is addressed to invited@example.org.
	_, inviteToken := e.campaignInvitation(t, org, "lead")

	t.Run("someone else, with a verified address, is refused", func(t *testing.T) {
		wrongPerson := e.verifiedUser(t, "someone-else@example.org")
		if err := e.svc.AcceptInvitation(ctx, inviteToken, wrongPerson); !errors.Is(err, campaign.ErrInvitationEmailMismatch) {
			t.Fatalf("AcceptInvitation() error = %v, want ErrInvitationEmailMismatch", err)
		}
		if n := e.count(t, `SELECT count(*) FROM organization_members WHERE user_id = $1`, wrongPerson); n != 0 {
			t.Error("the wrong person was added to the organization anyway")
		}
		if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'invitation.accept'`); n != 0 {
			t.Error("a refused acceptance was audited as if it happened")
		}
	})

	t.Run("the refusal does not use the invitation up", func(t *testing.T) {
		if _, err := e.svc.LookupInvitation(ctx, inviteToken); err != nil {
			t.Fatalf("the invitation is no longer usable: %v", err)
		}
	})

	t.Run("the invited person, with a verified address, is accepted", func(t *testing.T) {
		rightPerson := e.verifiedUser(t, "invited@example.org")
		if err := e.svc.AcceptInvitation(ctx, inviteToken, rightPerson); err != nil {
			t.Fatalf("AcceptInvitation() error = %v", err)
		}
		if n := e.count(t, `SELECT count(*) FROM campaign_members WHERE user_id = $1`, rightPerson); n != 1 {
			t.Error("the invited person was not added to the campaign")
		}
	})
}

func TestAnUnverifiedAddressIsNotHeldAgainstTheInvitation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, _ := e.bootstrap(t)
	_, inviteToken := e.campaignInvitation(t, org, "lead")

	// e.user creates an unverified user, as dev login does. Nothing is known
	// about who really holds their address, so the link alone decides.
	unverified := e.user(t, "a-different-address@example.org")
	if err := e.svc.AcceptInvitation(ctx, inviteToken, unverified); err != nil {
		t.Errorf("AcceptInvitation() error = %v, want nil", err)
	}
}

func TestTheAddressCheckAppliesToAdminInvitationsToo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	// The bootstrap invitation is addressed to admin@example.org.
	_, inviteToken := e.bootstrap(t)

	stranger := e.verifiedUser(t, "stranger@example.org")
	if err := e.svc.AcceptInvitation(ctx, inviteToken, stranger); !errors.Is(err, campaign.ErrInvitationEmailMismatch) {
		t.Fatalf("AcceptInvitation() error = %v, want ErrInvitationEmailMismatch", err)
	}
	if n := e.count(t, `SELECT count(*) FROM organization_members WHERE is_admin`); n != 0 {
		t.Error("a stranger holding the bootstrap link became an admin")
	}
}
