package campaign_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
	"github.com/Jrodd1203/outreach-hq/internal/mail"
	"github.com/Jrodd1203/outreach-hq/internal/token"
)

func TestBootstrapCreatesTheOrganizationAndAnAdminInvitation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)

	result, err := e.svc.Bootstrap(ctx, "  Example Org  ", " Admin@Example.org ")
	if err != nil {
		t.Fatalf("Bootstrap() error = %v", err)
	}
	if !result.Created || result.OrganizationName != "Example Org" {
		t.Errorf("result = %+v, want a newly created organization named Example Org", result)
	}
	if !token.WellFormed(result.Invitation.Token) {
		t.Errorf("invitation token %q is not well formed", result.Invitation.Token)
	}
	if got := time.Until(result.Invitation.ExpiresAt); got < campaign.InvitationLifetime-time.Minute || got > campaign.InvitationLifetime+time.Minute {
		t.Errorf("invitation expires in %v, want about %v", got, campaign.InvitationLifetime)
	}

	t.Run("the invitation grants admin on the organization, to the normalized address", func(t *testing.T) {
		var email string
		var grantsAdmin, hasCampaign, hasInviter bool
		if err := e.pool.QueryRow(ctx,
			`SELECT email, grants_admin, campaign_id IS NOT NULL, invited_by IS NOT NULL FROM invitations`).
			Scan(&email, &grantsAdmin, &hasCampaign, &hasInviter); err != nil {
			t.Fatalf("read invitation: %v", err)
		}
		if email != "admin@example.org" || !grantsAdmin || hasCampaign || hasInviter {
			t.Errorf("invitation = (email %q, admin %v, campaign %v, inviter %v); want admin@example.org, true, false, false",
				email, grantsAdmin, hasCampaign, hasInviter)
		}
	})

	t.Run("only the token's hash is stored", func(t *testing.T) {
		var stored []byte
		if err := e.pool.QueryRow(ctx, `SELECT token_hash FROM invitations`).Scan(&stored); err != nil {
			t.Fatalf("read invitation: %v", err)
		}
		if string(stored) != string(token.Hash(result.Invitation.Token)) {
			t.Error("stored value is not the SHA-256 of the token")
		}
		if strings.Contains(string(stored), result.Invitation.Token) {
			t.Error("the raw token is stored in the database")
		}
	})

	t.Run("both steps are audited, without the token", func(t *testing.T) {
		for _, action := range []string{"organization.bootstrap", "invitation.create"} {
			if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE action = $1 AND actor_user_id IS NULL`, action); n != 1 {
				t.Errorf("audit log has %d %q entries, want 1", n, action)
			}
		}
		if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%' || $1 || '%'`,
			result.Invitation.Token); n != 0 {
			t.Error("the invitation token appears in the audit log")
		}
	})
}

func TestBootstrapAgainBeforeAnyAdminExistsReplacesTheInvitation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)

	first, err := e.svc.Bootstrap(ctx, "Example Org", "admin@example.org")
	if err != nil {
		t.Fatalf("Bootstrap() error = %v", err)
	}
	// A different name is ignored: the organization already exists.
	second, err := e.svc.Bootstrap(ctx, "Another Name", "other-admin@example.org")
	if err != nil {
		t.Fatalf("second Bootstrap() error = %v", err)
	}

	if second.Created {
		t.Error("second Bootstrap() reports creating an organization")
	}
	if second.OrganizationID != first.OrganizationID || second.OrganizationName != "Example Org" {
		t.Errorf("second result = %+v, want the existing organization unchanged", second)
	}
	if n := e.count(t, `SELECT count(*) FROM organizations`); n != 1 {
		t.Errorf("%d organizations exist, want 1", n)
	}
	if second.Invitation.Token == first.Invitation.Token {
		t.Error("the second bootstrap reused the first token")
	}

	if _, err := e.svc.LookupInvitation(ctx, first.Invitation.Token); !errors.Is(err, campaign.ErrInvitationInvalid) {
		t.Errorf("the replaced invitation still works: error = %v", err)
	}
	if _, err := e.svc.LookupInvitation(ctx, second.Invitation.Token); err != nil {
		t.Errorf("the new invitation does not work: %v", err)
	}
}

func TestBootstrapIsRefusedOnceAnAdminExists(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	_, inviteToken := e.bootstrap(t)
	if err := e.svc.AcceptInvitation(ctx, inviteToken, e.user(t, "admin@example.org")); err != nil {
		t.Fatalf("AcceptInvitation() error = %v", err)
	}

	before := e.count(t, `SELECT count(*) FROM invitations`)
	if _, err := e.svc.Bootstrap(ctx, "Example Org", "intruder@example.org"); !errors.Is(err, campaign.ErrAlreadyBootstrapped) {
		t.Fatalf("Bootstrap() error = %v, want ErrAlreadyBootstrapped", err)
	}
	if after := e.count(t, `SELECT count(*) FROM invitations`); after != before {
		t.Errorf("a refused bootstrap created %d invitations", after-before)
	}

	t.Run("allowed again if the only admin is deactivated", func(t *testing.T) {
		e.exec(t, `UPDATE organization_members SET deactivated_at = now()`)
		if _, err := e.svc.Bootstrap(ctx, "", "successor@example.org"); err != nil {
			t.Errorf("Bootstrap() error = %v, want a recovery invitation", err)
		}
	})
}

func TestBootstrapRejectsBadInput(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)

	if _, err := e.svc.Bootstrap(ctx, "Example Org", "not-an-email"); !errors.Is(err, mail.ErrInvalidAddress) {
		t.Errorf("Bootstrap(bad email) error = %v, want ErrInvalidAddress", err)
	}
	if _, err := e.svc.Bootstrap(ctx, "   ", "admin@example.org"); !errors.Is(err, campaign.ErrOrganizationNameRequired) {
		t.Errorf("Bootstrap(blank name) error = %v, want ErrOrganizationNameRequired", err)
	}
	if n := e.count(t, `SELECT (SELECT count(*) FROM organizations) + (SELECT count(*) FROM invitations) + (SELECT count(*) FROM audit_logs)`); n != 0 {
		t.Errorf("rejected bootstraps left %d rows behind", n)
	}
}

func TestConcurrentBootstrapsCreateOneOrganization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)

	const attempts = 8
	errs := make(chan error, attempts)
	for range attempts {
		go func() {
			_, err := e.svc.Bootstrap(ctx, "Example Org", "admin@example.org")
			errs <- err
		}()
	}
	for range attempts {
		if err := <-errs; err != nil {
			t.Errorf("Bootstrap() error = %v", err)
		}
	}

	if n := e.count(t, `SELECT count(*) FROM organizations`); n != 1 {
		t.Errorf("%d organizations exist after concurrent bootstraps, want 1", n)
	}
	// Each run replaces the one before it, so exactly one invitation is live.
	if n := e.count(t, `SELECT count(*) FROM invitations WHERE revoked_at IS NULL`); n != 1 {
		t.Errorf("%d bootstrap invitations are live, want 1", n)
	}
}
