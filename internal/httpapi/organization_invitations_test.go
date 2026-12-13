package httpapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

const organizationInvitationsPath = "/api/v1/organization/invitations"

func (o org) organizationInvitations(t *testing.T) []apigen.OrganizationInvitation {
	t.Helper()
	rec := o.do(t, http.MethodGet, organizationInvitationsPath, "", nil, o.admin)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	return decode[struct {
		Invitations []apigen.OrganizationInvitation `json:"invitations"`
	}](t, rec).Invitations
}

func TestAdminInvitesASuccessorWhoThenTakesOver(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	rec := o.do(t, http.MethodPost, organizationInvitationsPath, `{"email":"Successor@Example.org"}`, nil, o.admin)
	if rec.Code != http.StatusCreated {
		t.Fatalf("invite status = %d, want %d; body: %s", rec.Code, http.StatusCreated, rec.Body.String())
	}
	created := decode[apigen.CreatedOrganizationInvitation](t, rec)
	if created.Invitation.Email != "successor@example.org" || !created.Invitation.GrantsAdmin ||
		created.Invitation.Status != apigen.Pending {
		t.Errorf("invitation = %+v, want a pending admin invitation to the normalized address", created.Invitation)
	}
	match := linkPattern.FindStringSubmatch(created.Link)
	if match == nil {
		t.Fatalf("link = %q, want the configured base URL with the token in the fragment", created.Link)
	}

	// Someone who has never been in the organization signs in and accepts.
	successor := o.signIn(t, "successor@example.org")
	if rec := o.do(t, http.MethodGet, organizationInvitationsPath, "", nil, successor); rec.Code != http.StatusForbidden {
		t.Fatalf("before accepting: status = %d, want %d", rec.Code, http.StatusForbidden)
	}
	if rec := o.do(t, http.MethodPost, "/api/v1/invitations/accept", tokenBody(match[1]), nil, successor); rec.Code != http.StatusNoContent {
		t.Fatalf("accept status = %d, want %d; body: %s", rec.Code, http.StatusNoContent, rec.Body.String())
	}

	t.Run("the successor is now an admin with access to everything", func(t *testing.T) {
		if rec := o.do(t, http.MethodGet, organizationInvitationsPath, "", nil, successor); rec.Code != http.StatusOK {
			t.Errorf("organization invitations status = %d, want %d", rec.Code, http.StatusOK)
		}
		rec := o.do(t, http.MethodGet, "/api/v1/campaigns/"+o.campaignA.String(), "", nil, successor)
		if rec.Code != http.StatusOK {
			t.Fatalf("campaign status = %d, want %d", rec.Code, http.StatusOK)
		}
		if got := decode[apigen.Campaign](t, rec); got.Access != apigen.CampaignAccessAdmin {
			t.Errorf("campaign access = %s, want admin", got.Access)
		}
	})

	t.Run("the list shows the invitation as accepted and never shows its token", func(t *testing.T) {
		rec := o.do(t, http.MethodGet, organizationInvitationsPath, "", nil, o.admin)
		if strings.Contains(rec.Body.String(), match[1]) || strings.Contains(rec.Body.String(), "token") {
			t.Errorf("the list exposes invitation tokens: %s", rec.Body.String())
		}
		for _, invitation := range o.organizationInvitations(t) {
			if invitation.Id == created.Invitation.Id && invitation.Status != apigen.Accepted {
				t.Errorf("status = %s, want accepted", invitation.Status)
			}
		}
	})
}

func TestOrganizationInvitationListIsSeparateFromCampaignInvitations(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	ids := map[uuid.UUID]bool{}
	for _, invitation := range o.organizationInvitations(t) {
		ids[invitation.Id] = true
	}
	if !ids[o.adminInvitation] {
		t.Error("the organization invitation is missing from the organization's list")
	}
	if ids[o.invitationA] {
		t.Error("a campaign invitation appears in the organization's list")
	}
	for _, invitation := range o.listInvitations(t, o.admin) {
		if invitation.Id == o.adminInvitation {
			t.Error("the organization invitation appears in a campaign's list")
		}
	}
}

func TestOrganizationInvitationRefusals(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	t.Run("a chair cannot invite an admin", func(t *testing.T) {
		rec := o.do(t, http.MethodPost, organizationInvitationsPath, `{"email":"friend@example.org"}`, nil, o.chairA)
		if rec.Code != http.StatusForbidden {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusForbidden)
		}
	})
	t.Run("an invalid address is a 422 on email", func(t *testing.T) {
		rec := o.do(t, http.MethodPost, organizationInvitationsPath, `{"email":"nope"}`, nil, o.admin)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnprocessableEntity)
		}
		problem := decodeProblem(t, rec)
		if problem.Errors == nil || (*problem.Errors)[0].Field != "email" {
			t.Errorf("errors = %+v, want one on email", problem.Errors)
		}
	})
	t.Run("a campaign invitation cannot be revoked through the organization route", func(t *testing.T) {
		rec := o.do(t, http.MethodDelete, organizationInvitationsPath+"/"+o.invitationA.String(), "", nil, o.admin)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
		}
		for _, invitation := range o.listInvitations(t, o.admin) {
			if invitation.Id == o.invitationA && invitation.Status != apigen.Pending {
				t.Errorf("the campaign invitation is now %s", invitation.Status)
			}
		}
	})
	t.Run("an organization invitation cannot be revoked through a campaign route", func(t *testing.T) {
		rec := o.do(t, http.MethodDelete, o.invitationsPath()+"/"+o.adminInvitation.String(), "", nil, o.admin)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
		}
	})
	t.Run("an admin revokes, and revoking again still succeeds", func(t *testing.T) {
		path := organizationInvitationsPath + "/" + o.adminInvitation.String()
		for range 2 {
			if rec := o.do(t, http.MethodDelete, path, "", nil, o.admin); rec.Code != http.StatusNoContent {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusNoContent, rec.Body.String())
			}
		}
		for _, invitation := range o.organizationInvitations(t) {
			if invitation.Id == o.adminInvitation && invitation.Status != apigen.Revoked {
				t.Errorf("status = %s, want revoked", invitation.Status)
			}
		}
	})
}
