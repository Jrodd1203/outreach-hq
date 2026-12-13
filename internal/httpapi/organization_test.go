package httpapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

const organizationMembersPath = "/api/v1/organization/members"

func (o org) organizationMembers(t *testing.T) map[string]apigen.OrganizationMember {
	t.Helper()
	rec := o.do(t, http.MethodGet, organizationMembersPath, "", nil, o.admin)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	members := decode[struct {
		Members []apigen.OrganizationMember `json:"members"`
	}](t, rec).Members
	byEmail := map[string]apigen.OrganizationMember{}
	for _, m := range members {
		byEmail[m.Email] = m
	}
	return byEmail
}

func (o org) patchOrganizationMember(t *testing.T, cookie *http.Cookie, userID uuid.UUID, body string) int {
	t.Helper()
	return o.do(t, http.MethodPatch, organizationMembersPath+"/"+userID.String(), body, nil, cookie).Code
}

func TestAdminListsEveryoneInTheOrganization(t *testing.T) {
	t.Parallel()
	o := newOrg(t)
	members := o.organizationMembers(t)

	// Everyone who was added to the organization, and not the outsider.
	for _, email := range []string{
		"admin@example.org", "chair-a@example.org", "lead-a@example.org", "lead-b@example.org",
		"removed-lead-a@example.org", "former-member@example.org",
	} {
		if _, ok := members[email]; !ok {
			t.Errorf("%s is missing from the list", email)
		}
	}
	if _, ok := members["outsider@example.org"]; ok {
		t.Error("someone who is not in the organization is listed")
	}

	if m := members["admin@example.org"]; !m.IsAdmin || !m.Active {
		t.Errorf("admin = %+v, want an active admin", m)
	}
	// Removed from a campaign only: still an active organization member.
	if m := members["removed-lead-a@example.org"]; !m.Active || m.DeactivatedAt != nil {
		t.Errorf("removed lead = %+v, want active in the organization", m)
	}
	if m := members["former-member@example.org"]; m.Active || m.DeactivatedAt == nil {
		t.Errorf("former member = %+v, want deactivated with a time", m)
	}
}

func TestADeactivatedMembersNextRequestIsRefused(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	if rec := o.do(t, http.MethodGet, "/api/v1/me", "", nil, o.leadA); rec.Code != http.StatusOK {
		t.Fatalf("before: status = %d, want %d", rec.Code, http.StatusOK)
	}
	if code := o.patchOrganizationMember(t, o.admin, o.leadAID, `{"active":false}`); code != http.StatusOK {
		t.Fatalf("deactivate status = %d, want %d", code, http.StatusOK)
	}

	t.Run("their existing session no longer works anywhere", func(t *testing.T) {
		for _, path := range []string{"/api/v1/me", "/api/v1/campaigns", "/api/v1/campaigns/" + o.campaignA.String()} {
			rec := o.do(t, http.MethodGet, path, "", nil, o.leadA)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("GET %s: status = %d, want %d", path, rec.Code, http.StatusUnauthorized)
			}
		}
	})

	t.Run("signing in again gets them a session, but with no place in anything", func(t *testing.T) {
		fresh := o.signIn(t, "lead-a@example.org")
		rec := o.do(t, http.MethodGet, "/api/v1/me", "", nil, fresh)
		if rec.Code != http.StatusOK {
			t.Fatalf("me status = %d, want %d", rec.Code, http.StatusOK)
		}
		me := decode[apigen.Me](t, rec)
		if me.Organization != nil || len(me.Campaigns) != 0 {
			t.Errorf("me = %+v, want no organization and no campaigns", me)
		}
		if rec := o.do(t, http.MethodGet, "/api/v1/campaigns/"+o.campaignA.String(), "", nil, fresh); rec.Code != http.StatusNotFound {
			t.Errorf("campaign status = %d, want %d", rec.Code, http.StatusNotFound)
		}
	})

	t.Run("other people's sessions are untouched", func(t *testing.T) {
		if rec := o.do(t, http.MethodGet, "/api/v1/me", "", nil, o.chairA); rec.Code != http.StatusOK {
			t.Errorf("chair status = %d, want %d", rec.Code, http.StatusOK)
		}
	})

	t.Run("reactivating gives the access back", func(t *testing.T) {
		if code := o.patchOrganizationMember(t, o.admin, o.leadAID, `{"active":true}`); code != http.StatusOK {
			t.Fatalf("reactivate status = %d, want %d", code, http.StatusOK)
		}
		fresh := o.signIn(t, "lead-a@example.org")
		if rec := o.do(t, http.MethodGet, "/api/v1/campaigns/"+o.campaignA.String(), "", nil, fresh); rec.Code != http.StatusOK {
			t.Errorf("campaign status = %d, want %d", rec.Code, http.StatusOK)
		}
	})
}

func TestHandingTheOrganizationToASuccessor(t *testing.T) {
	t.Parallel()
	o := newOrg(t)
	var adminID uuid.UUID
	if err := o.pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = 'admin@example.org'`).Scan(&adminID); err != nil {
		t.Fatalf("look up admin: %v", err)
	}

	t.Run("the only admin cannot step down or be deactivated", func(t *testing.T) {
		for _, body := range []string{`{"is_admin":false}`, `{"active":false}`} {
			rec := o.do(t, http.MethodPatch, organizationMembersPath+"/"+adminID.String(), body, nil, o.admin)
			if rec.Code != http.StatusConflict {
				t.Fatalf("%s: status = %d, want %d; body: %s", body, rec.Code, http.StatusConflict, rec.Body.String())
			}
			problem := decodeProblem(t, rec)
			if problem.Detail == nil || !strings.Contains(*problem.Detail, "at least one active admin") {
				t.Errorf("detail = %v, want it to explain the rule", problem.Detail)
			}
		}
		if rec := o.do(t, http.MethodGet, organizationMembersPath, "", nil, o.admin); rec.Code != http.StatusOK {
			t.Errorf("the admin lost access after a refused change: status = %d", rec.Code)
		}
	})

	t.Run("a chair is not an admin until made one", func(t *testing.T) {
		if rec := o.do(t, http.MethodGet, organizationMembersPath, "", nil, o.chairA); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
		}
		if code := o.patchOrganizationMember(t, o.chairA, o.chairAID, `{"is_admin":true}`); code != http.StatusForbidden {
			t.Errorf("a chair made themselves admin: status = %d", code)
		}
	})

	t.Run("grant the successor admin, then step down", func(t *testing.T) {
		if code := o.patchOrganizationMember(t, o.admin, o.chairAID, `{"is_admin":true}`); code != http.StatusOK {
			t.Fatalf("grant status = %d, want %d", code, http.StatusOK)
		}
		if rec := o.do(t, http.MethodGet, organizationMembersPath, "", nil, o.chairA); rec.Code != http.StatusOK {
			t.Fatalf("the successor cannot use admin routes: status = %d", rec.Code)
		}
		if code := o.patchOrganizationMember(t, o.admin, adminID, `{"is_admin":false}`); code != http.StatusOK {
			t.Fatalf("step down status = %d, want %d", code, http.StatusOK)
		}
	})

	t.Run("the former admin has lost admin rights, on their very next request", func(t *testing.T) {
		if rec := o.do(t, http.MethodGet, organizationMembersPath, "", nil, o.admin); rec.Code != http.StatusForbidden {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusForbidden)
		}
		// They were never a campaign member, so the campaign is now hidden too.
		if rec := o.do(t, http.MethodGet, "/api/v1/campaigns/"+o.campaignA.String(), "", nil, o.admin); rec.Code != http.StatusNotFound {
			t.Errorf("campaign status = %d, want %d", rec.Code, http.StatusNotFound)
		}
	})

	t.Run("and the successor is now the one who cannot step down", func(t *testing.T) {
		if code := o.patchOrganizationMember(t, o.chairA, o.chairAID, `{"is_admin":false}`); code != http.StatusConflict {
			t.Errorf("status = %d, want %d", code, http.StatusConflict)
		}
	})
}

func TestUpdateOrganizationMemberEndpointRefusals(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	tests := []struct {
		name   string
		cookie *http.Cookie
		target string
		body   string
		want   int
	}{
		{"someone who does not exist", o.admin, uuid.NewString(), `{"active":false}`, http.StatusNotFound},
		{"an ID that is not an ID", o.admin, "not-a-uuid", `{"active":false}`, http.StatusBadRequest},
		{"a body that is not JSON", o.admin, o.leadAID.String(), `active=false`, http.StatusBadRequest},
		{"a value of the wrong type", o.admin, o.leadAID.String(), `{"is_admin":"yes"}`, http.StatusBadRequest},
		{"a lead", o.leadA, o.leadAID.String(), `{"is_admin":true}`, http.StatusForbidden},
		{"a non-admin with a malformed request still gets 403", o.leadA, "not-a-uuid", `not json`, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := o.do(t, http.MethodPatch, organizationMembersPath+"/"+tt.target, tt.body, nil, tt.cookie)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.want, rec.Body.String())
			}
			decodeProblem(t, rec)
		})
	}
}
