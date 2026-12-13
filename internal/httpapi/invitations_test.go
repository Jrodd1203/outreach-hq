package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

// bootstrapToken creates the organization and returns the admin invitation token.
func (a app) bootstrapToken(t *testing.T) string {
	t.Helper()
	result, err := a.campaigns.Bootstrap(context.Background(), "Example Org", "admin@example.org")
	if err != nil {
		t.Fatalf("Bootstrap() error = %v", err)
	}
	return result.Invitation.Token
}

func tokenBody(inviteToken string) string {
	return `{"token":"` + inviteToken + `"}`
}

func TestLookupInvitationNeedsNoSession(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)
	inviteToken := a.bootstrapToken(t)

	rec := a.do(t, http.MethodPost, "/api/v1/invitations/lookup", tokenBody(inviteToken), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var preview apigen.InvitationPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if preview.OrganizationName != "Example Org" || !preview.GrantsAdmin ||
		preview.CampaignName != nil || preview.CampaignRole != nil || preview.ExpiresAt.IsZero() {
		t.Errorf("preview = %+v, want an admin invitation to Example Org with no campaign", preview)
	}
	// The contract promises explicit nulls, and nothing about who was invited.
	for _, want := range []string{`"campaign_name":null`, `"campaign_role":null`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("body = %s, want it to contain %s", rec.Body.String(), want)
		}
	}
	if strings.Contains(rec.Body.String(), "admin@example.org") {
		t.Errorf("the preview reveals the invited address: %s", rec.Body.String())
	}

	t.Run("looking twice is fine", func(t *testing.T) {
		if rec := a.do(t, http.MethodPost, "/api/v1/invitations/lookup", tokenBody(inviteToken), nil); rec.Code != http.StatusOK {
			t.Errorf("second lookup status = %d, want %d", rec.Code, http.StatusOK)
		}
	})
}

func TestLookupInvitationRejections(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)
	a.bootstrapToken(t)

	tests := []struct {
		name, body string
		want       int
	}{
		{"a token that was never issued", tokenBody(strings.Repeat("A", 43)), http.StatusNotFound},
		{"a malformed token", tokenBody("nope"), http.StatusNotFound},
		{"an empty token", tokenBody(""), http.StatusNotFound},
		{"no token field", `{}`, http.StatusNotFound},
		{"not JSON", `token=abc`, http.StatusBadRequest},
		{"an empty body", ``, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := a.do(t, http.MethodPost, "/api/v1/invitations/lookup", tt.body, nil)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.want, rec.Body.String())
			}
			decodeProblem(t, rec)
		})
	}
}

func TestAcceptInvitationEndToEnd(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)
	inviteToken := a.bootstrapToken(t)

	t.Run("refused without a session, before the body is even read", func(t *testing.T) {
		for _, body := range []string{tokenBody(inviteToken), `not json`, ``} {
			rec := a.do(t, http.MethodPost, "/api/v1/invitations/accept", body, nil)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("body %q: status = %d, want %d", body, rec.Code, http.StatusUnauthorized)
			}
		}
		// The refused attempts must not have used the invitation up.
		if rec := a.do(t, http.MethodPost, "/api/v1/invitations/lookup", tokenBody(inviteToken), nil); rec.Code != http.StatusOK {
			t.Fatalf("invitation no longer usable after refused attempts: status = %d", rec.Code)
		}
	})

	cookie := a.signIn(t, "admin@example.org")

	t.Run("a signed-in user with a bad token gets 404", func(t *testing.T) {
		rec := a.do(t, http.MethodPost, "/api/v1/invitations/accept", tokenBody(strings.Repeat("A", 43)), nil, cookie)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
		}
		decodeProblem(t, rec)
	})

	t.Run("accepting makes the user an admin, visible in me", func(t *testing.T) {
		rec := a.do(t, http.MethodPost, "/api/v1/invitations/accept", tokenBody(inviteToken), nil, cookie)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusNoContent, rec.Body.String())
		}

		rec = a.do(t, http.MethodGet, "/api/v1/me", "", nil, cookie)
		var me apigen.Me
		if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
			t.Fatalf("decode me: %v", err)
		}
		if me.Organization == nil || me.Organization.Name != "Example Org" || !me.Organization.IsAdmin {
			t.Errorf("organization = %+v, want Example Org as admin", me.Organization)
		}
	})

	t.Run("the invitation is now used up, for lookup and for acceptance", func(t *testing.T) {
		if rec := a.do(t, http.MethodPost, "/api/v1/invitations/lookup", tokenBody(inviteToken), nil); rec.Code != http.StatusNotFound {
			t.Errorf("lookup status = %d, want %d", rec.Code, http.StatusNotFound)
		}
		other := a.signIn(t, "someone-else@example.org")
		if rec := a.do(t, http.MethodPost, "/api/v1/invitations/accept", tokenBody(inviteToken), nil, other); rec.Code != http.StatusNotFound {
			t.Errorf("second acceptance status = %d, want %d", rec.Code, http.StatusNotFound)
		}
	})
}

func TestAcceptInvitationRefusesADeactivatedMember(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t, nil)
	inviteToken := a.bootstrapToken(t)
	cookie := a.signIn(t, "former@example.org")

	// The user was once a member of the organization and has been deactivated.
	if _, err := a.pool.Exec(ctx,
		`INSERT INTO organization_members (organization_id, user_id, deactivated_at)
		 SELECT o.id, u.id, now() FROM organizations o, users u WHERE u.email = 'former@example.org'`); err != nil {
		t.Fatalf("insert deactivated membership: %v", err)
	}

	rec := a.do(t, http.MethodPost, "/api/v1/invitations/accept", tokenBody(inviteToken), nil, cookie)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusConflict, rec.Body.String())
	}
	problem := decodeProblem(t, rec)
	if problem.Detail == nil || !strings.Contains(*problem.Detail, "deactivated") {
		t.Errorf("detail = %v, want it to explain the deactivation", problem.Detail)
	}
	// The invitation is still there for whoever it was really meant for.
	if rec := a.do(t, http.MethodPost, "/api/v1/invitations/lookup", tokenBody(inviteToken), nil); rec.Code != http.StatusOK {
		t.Errorf("a refused acceptance used the invitation up: lookup status = %d", rec.Code)
	}
}

func TestInvitationTokensNeverReachTheLog(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)
	inviteToken := a.bootstrapToken(t)
	cookie := a.signIn(t, "admin@example.org")

	a.do(t, http.MethodPost, "/api/v1/invitations/lookup", tokenBody(inviteToken), nil)
	a.do(t, http.MethodPost, "/api/v1/invitations/lookup", `{"token":"`+inviteToken, nil) // truncated JSON
	a.do(t, http.MethodPost, "/api/v1/invitations/accept", tokenBody(inviteToken), nil, cookie)

	if a.logs.Len() == 0 {
		t.Fatal("nothing was logged; the test is not capturing the request log")
	}
	if strings.Contains(a.logs.String(), inviteToken) {
		t.Error("an invitation token appears in the log")
	}
}

func TestOversizedBodiesAreRefused(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)

	huge := `{"token":"` + strings.Repeat("a", maxRequestBody+1) + `"}`
	rec := a.do(t, http.MethodPost, "/api/v1/invitations/lookup", huge, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d for a body over the limit", rec.Code, http.StatusBadRequest)
	}
	decodeProblem(t, rec)
}

func TestAcceptInvitationRefusesAVerifiedAddressThatDoesNotMatch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t, nil)
	inviteToken := a.bootstrapToken(t) // addressed to admin@example.org

	// Someone whose provider has verified a different address.
	cookie := a.signIn(t, "stranger@example.org")
	if _, err := a.pool.Exec(ctx, `UPDATE users SET email_verified = true WHERE email = 'stranger@example.org'`); err != nil {
		t.Fatalf("mark user verified: %v", err)
	}

	rec := a.do(t, http.MethodPost, "/api/v1/invitations/accept", tokenBody(inviteToken), nil, cookie)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusForbidden, rec.Body.String())
	}
	problem := decodeProblem(t, rec)
	if problem.Detail == nil || !strings.Contains(*problem.Detail, "different email address") {
		t.Errorf("detail = %v, want it to explain the mismatch", problem.Detail)
	}
	// The response must not disclose which address the invitation was for.
	if strings.Contains(rec.Body.String(), "admin@example.org") {
		t.Errorf("the refusal reveals the invited address: %s", rec.Body.String())
	}

	me := decode[apigen.Me](t, a.do(t, http.MethodGet, "/api/v1/me", "", nil, cookie))
	if me.Organization != nil {
		t.Error("the stranger joined the organization despite the refusal")
	}
	if rec := a.do(t, http.MethodPost, "/api/v1/invitations/lookup", tokenBody(inviteToken), nil); rec.Code != http.StatusOK {
		t.Errorf("the refusal used the invitation up: lookup status = %d", rec.Code)
	}
}
