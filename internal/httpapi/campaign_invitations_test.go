package httpapi

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

var linkPattern = regexp.MustCompile(`^https://outreach\.example\.org/invite#token=([A-Za-z0-9_-]{43})$`)

func (o org) invitationsPath() string {
	return "/api/v1/campaigns/" + o.campaignA.String() + "/invitations"
}

// invite creates an invitation as the chair and returns the response.
func (o org) invite(t *testing.T, email, role string) apigen.CreatedCampaignInvitation {
	t.Helper()
	rec := o.do(t, http.MethodPost, o.invitationsPath(), `{"email":"`+email+`","role":"`+role+`"}`, nil, o.chairA)
	if rec.Code != http.StatusCreated {
		t.Fatalf("invite status = %d, want %d; body: %s", rec.Code, http.StatusCreated, rec.Body.String())
	}
	return decode[apigen.CreatedCampaignInvitation](t, rec)
}

func (o org) listInvitations(t *testing.T, cookie *http.Cookie) []apigen.CampaignInvitation {
	t.Helper()
	rec := o.do(t, http.MethodGet, o.invitationsPath(), "", nil, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	return decode[struct {
		Invitations []apigen.CampaignInvitation `json:"invitations"`
	}](t, rec).Invitations
}

func TestChairInvitesALeadWhoThenJoins(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	created := o.invite(t, "New.Lead@Example.org", "lead")
	if created.Invitation.Email != "new.lead@example.org" || created.Invitation.Role != apigen.CampaignRoleLead ||
		created.Invitation.Status != apigen.Pending || created.Invitation.AcceptedAt != nil {
		t.Errorf("invitation = %+v, want a pending lead invitation to the normalized address", created.Invitation)
	}
	if created.Invitation.InvitedByName == nil || *created.Invitation.InvitedByName != "chair-a" {
		t.Errorf("invited by = %v, want the chair", created.Invitation.InvitedByName)
	}
	match := linkPattern.FindStringSubmatch(created.Link)
	if match == nil {
		t.Fatalf("link = %q, want the configured base URL with the token in the fragment", created.Link)
	}
	inviteToken := match[1]

	// The invited person signs in and accepts, with no help from the chair.
	newcomer := o.signIn(t, "new.lead@example.org")
	if rec := o.do(t, http.MethodPost, "/api/v1/invitations/accept", tokenBody(inviteToken), nil, newcomer); rec.Code != http.StatusNoContent {
		t.Fatalf("accept status = %d, want %d; body: %s", rec.Code, http.StatusNoContent, rec.Body.String())
	}

	t.Run("the newcomer can now see the campaign, as a lead", func(t *testing.T) {
		rec := o.do(t, http.MethodGet, "/api/v1/campaigns/"+o.campaignA.String(), "", nil, newcomer)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
		if got := decode[apigen.Campaign](t, rec); got.Access != apigen.CampaignAccessLead {
			t.Errorf("access = %s, want lead", got.Access)
		}
	})
	t.Run("but cannot see or send invitations", func(t *testing.T) {
		if rec := o.do(t, http.MethodGet, o.invitationsPath(), "", nil, newcomer); rec.Code != http.StatusForbidden {
			t.Errorf("list status = %d, want %d", rec.Code, http.StatusForbidden)
		}
		if rec := o.do(t, http.MethodPost, o.invitationsPath(), `{"email":"x@example.org","role":"chair"}`, nil, newcomer); rec.Code != http.StatusForbidden {
			t.Errorf("invite status = %d, want %d", rec.Code, http.StatusForbidden)
		}
	})
	t.Run("the chair's list shows it as accepted", func(t *testing.T) {
		for _, invitation := range o.listInvitations(t, o.chairA) {
			if invitation.Id == created.Invitation.Id {
				if invitation.Status != apigen.Accepted || invitation.AcceptedAt == nil {
					t.Errorf("invitation = %+v, want accepted with a time", invitation)
				}
				return
			}
		}
		t.Error("the invitation is missing from the chair's list")
	})
}

func TestTheInvitationLinkIsShownOnlyOnce(t *testing.T) {
	t.Parallel()
	o := newOrg(t)
	created := o.invite(t, "lead@example.org", "lead")
	inviteToken := linkPattern.FindStringSubmatch(created.Link)[1]

	rec := o.do(t, http.MethodGet, o.invitationsPath(), "", nil, o.chairA)
	if strings.Contains(rec.Body.String(), inviteToken) || strings.Contains(rec.Body.String(), "token") {
		t.Errorf("the list exposes invitation tokens: %s", rec.Body.String())
	}
	if strings.Contains(o.logs.String(), inviteToken) {
		t.Error("the invitation token appears in the log")
	}
}

func TestInvitationListIsPerCampaign(t *testing.T) {
	t.Parallel()
	o := newOrg(t)
	o.invite(t, "for-a@example.org", "lead")

	t.Run("an admin sees campaign A's invitations", func(t *testing.T) {
		emails := map[string]bool{}
		for _, invitation := range o.listInvitations(t, o.admin) {
			emails[invitation.Email] = true
		}
		if !emails["for-a@example.org"] || !emails["invited@example.org"] {
			t.Errorf("listed %v, want both of campaign A's invitations", emails)
		}
	})
	t.Run("campaign B's list does not include them", func(t *testing.T) {
		rec := o.do(t, http.MethodGet, "/api/v1/campaigns/"+o.campaignB.String()+"/invitations", "", nil, o.admin)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
		if !strings.Contains(rec.Body.String(), `"invitations":[]`) {
			t.Errorf("body = %s, want an explicit empty list", rec.Body.String())
		}
	})
	t.Run("a chair of campaign A cannot reach campaign B's list", func(t *testing.T) {
		rec := o.do(t, http.MethodGet, "/api/v1/campaigns/"+o.campaignB.String()+"/invitations", "", nil, o.chairA)
		if rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusNotFound)
		}
	})
}

func TestCreateInvitationRejections(t *testing.T) {
	t.Parallel()
	o := newOrg(t)
	tests := []struct {
		name, body string
		want       int
		wantField  string
	}{
		{"not an email address", `{"email":"nope","role":"lead"}`, http.StatusUnprocessableEntity, "email"},
		{"two addresses", `{"email":"a@example.org, b@example.org","role":"lead"}`, http.StatusUnprocessableEntity, "email"},
		{"a role that does not exist", `{"email":"lead@example.org","role":"admin"}`, http.StatusUnprocessableEntity, "role"},
		{"no role", `{"email":"lead@example.org"}`, http.StatusUnprocessableEntity, "role"},
		{"not JSON", `email=lead@example.org`, http.StatusBadRequest, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := o.do(t, http.MethodPost, o.invitationsPath(), tt.body, nil, o.chairA)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.want, rec.Body.String())
			}
			problem := decodeProblem(t, rec)
			if tt.wantField == "" {
				return
			}
			if problem.Errors == nil || len(*problem.Errors) != 1 || (*problem.Errors)[0].Field != tt.wantField {
				t.Errorf("errors = %+v, want exactly one, on %s", problem.Errors, tt.wantField)
			}
		})
	}
}

func TestRevokeInvitationEndpoint(t *testing.T) {
	t.Parallel()
	o := newOrg(t)
	created := o.invite(t, "lead@example.org", "lead")
	inviteToken := linkPattern.FindStringSubmatch(created.Link)[1]
	path := o.invitationsPath() + "/" + created.Invitation.Id.String()

	t.Run("a lead cannot revoke", func(t *testing.T) {
		if rec := o.do(t, http.MethodDelete, path, "", nil, o.leadA); rec.Code != http.StatusForbidden {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusForbidden)
		}
		if rec := o.do(t, http.MethodPost, "/api/v1/invitations/lookup", tokenBody(inviteToken), nil); rec.Code != http.StatusOK {
			t.Errorf("the refused revocation took effect: lookup status = %d", rec.Code)
		}
	})

	t.Run("a chair revokes, and the link stops working", func(t *testing.T) {
		if rec := o.do(t, http.MethodDelete, path, "", nil, o.chairA); rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusNoContent, rec.Body.String())
		}
		if rec := o.do(t, http.MethodPost, "/api/v1/invitations/lookup", tokenBody(inviteToken), nil); rec.Code != http.StatusNotFound {
			t.Errorf("lookup status = %d, want %d after revocation", rec.Code, http.StatusNotFound)
		}
		for _, invitation := range o.listInvitations(t, o.chairA) {
			if invitation.Id == created.Invitation.Id && invitation.Status != apigen.Revoked {
				t.Errorf("status = %s, want revoked", invitation.Status)
			}
		}
	})

	t.Run("revoking again still succeeds", func(t *testing.T) {
		if rec := o.do(t, http.MethodDelete, path, "", nil, o.chairA); rec.Code != http.StatusNoContent {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusNoContent)
		}
	})

	t.Run("an invitation that does not exist is a 404", func(t *testing.T) {
		rec := o.do(t, http.MethodDelete, o.invitationsPath()+"/"+uuid.NewString(), "", nil, o.chairA)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
		}
		decodeProblem(t, rec)
	})

	t.Run("an ID that is not an ID is a 400, but only for someone allowed to ask", func(t *testing.T) {
		if rec := o.do(t, http.MethodDelete, o.invitationsPath()+"/not-a-uuid", "", nil, o.chairA); rec.Code != http.StatusBadRequest {
			t.Errorf("chair status = %d, want %d", rec.Code, http.StatusBadRequest)
		}
		if rec := o.do(t, http.MethodDelete, o.invitationsPath()+"/not-a-uuid", "", nil, o.leadA); rec.Code != http.StatusForbidden {
			t.Errorf("lead status = %d, want %d", rec.Code, http.StatusForbidden)
		}
		if rec := o.do(t, http.MethodDelete, o.invitationsPath()+"/not-a-uuid", "", nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("anonymous status = %d, want %d", rec.Code, http.StatusUnauthorized)
		}
	})

	t.Run("an accepted invitation is a 409", func(t *testing.T) {
		used := o.invite(t, "joined@example.org", "lead")
		joined := o.signIn(t, "joined@example.org")
		usedToken := linkPattern.FindStringSubmatch(used.Link)[1]
		if rec := o.do(t, http.MethodPost, "/api/v1/invitations/accept", tokenBody(usedToken), nil, joined); rec.Code != http.StatusNoContent {
			t.Fatalf("accept status = %d", rec.Code)
		}

		rec := o.do(t, http.MethodDelete, o.invitationsPath()+"/"+used.Invitation.Id.String(), "", nil, o.chairA)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusConflict, rec.Body.String())
		}
		decodeProblem(t, rec)
	})

	t.Run("campaign A's invitation cannot be revoked through campaign B", func(t *testing.T) {
		fresh := o.invite(t, "another@example.org", "lead")
		rec := o.do(t, http.MethodDelete,
			"/api/v1/campaigns/"+o.campaignB.String()+"/invitations/"+fresh.Invitation.Id.String(), "", nil, o.admin)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
		}
		freshToken := linkPattern.FindStringSubmatch(fresh.Link)[1]
		if rec := o.do(t, http.MethodPost, "/api/v1/invitations/lookup", tokenBody(freshToken), nil); rec.Code != http.StatusOK {
			t.Errorf("the invitation was revoked through the wrong campaign: lookup status = %d", rec.Code)
		}
	})
}
