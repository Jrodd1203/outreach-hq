package httpapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

func (o org) membersPath() string {
	return "/api/v1/campaigns/" + o.campaignA.String() + "/members"
}

func (o org) members(t *testing.T, cookie *http.Cookie) []apigen.CampaignMember {
	t.Helper()
	rec := o.do(t, http.MethodGet, o.membersPath(), "", nil, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("list members status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	return decode[struct {
		Members []apigen.CampaignMember `json:"members"`
	}](t, rec).Members
}

func namesOf(members []apigen.CampaignMember) string {
	parts := make([]string, len(members))
	for i, m := range members {
		parts[i] = m.DisplayName + ":" + string(m.Role)
	}
	return strings.Join(parts, ", ")
}

func TestALeadSeesTheTeamDirectoryAndNothingMore(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	rec := o.do(t, http.MethodGet, o.membersPath(), "", nil, o.leadA)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	members := o.members(t, o.leadA)

	// Campaign A's active members: the chair and the lead. Not the removed
	// lead, and not the chair whose organization membership was deactivated.
	if got, want := namesOf(members), "chair-a:chair, lead-a:lead"; got != want {
		t.Errorf("members = %s, want %s", got, want)
	}
	for _, m := range members {
		if m.Details != nil {
			t.Errorf("%s: a lead was given details: %+v", m.DisplayName, *m.Details)
		}
	}
	// Check the raw body too: nothing about email addresses may be present,
	// under any field name.
	for _, leak := range []string{"@example.org", "details", "email", "aliases", "joined_at", "removed-lead-a", "former-member"} {
		if strings.Contains(rec.Body.String(), leak) {
			t.Errorf("a lead's member list contains %q: %s", leak, rec.Body.String())
		}
	}
}

func TestAChairSeesEveryMemberWithDetails(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	for who, cookie := range map[string]*http.Cookie{"chair": o.chairA, "admin": o.admin} {
		members := o.members(t, cookie)
		if got, want := namesOf(members), "chair-a:chair, lead-a:lead, former-member:chair, removed-lead-a:lead"; got != want {
			t.Errorf("as %s: members = %s, want %s", who, got, want)
		}
		byName := map[string]apigen.CampaignMember{}
		for _, m := range members {
			if m.Details == nil {
				t.Fatalf("as %s: %s has no details", who, m.DisplayName)
			}
			byName[m.DisplayName] = m
		}

		if d := byName["lead-a"].Details; d.Email != "lead-a@example.org" || !d.Active || d.DeactivatedAt != nil || d.Aliases == nil {
			t.Errorf("as %s: lead-a details = %+v, want an active member with an alias list", who, d)
		}
		if d := byName["removed-lead-a"].Details; d.Active || d.DeactivatedAt == nil {
			t.Errorf("as %s: removed-lead-a details = %+v, want inactive with a deactivation time", who, d)
		}
		// Deactivated in the organization, not in the campaign.
		if d := byName["former-member"].Details; d.Active || d.DeactivatedAt != nil {
			t.Errorf("as %s: former-member details = %+v, want inactive with the campaign membership untouched", who, d)
		}
	}

	t.Run("the list is the campaign's own", func(t *testing.T) {
		rec := o.do(t, http.MethodGet, "/api/v1/campaigns/"+o.campaignB.String()+"/members", "", nil, o.admin)
		members := decode[struct {
			Members []apigen.CampaignMember `json:"members"`
		}](t, rec).Members
		if got, want := namesOf(members), "lead-b:lead"; got != want {
			t.Errorf("campaign B members = %s, want %s", got, want)
		}
	})
}

func (o org) patchMember(t *testing.T, cookie *http.Cookie, userID uuid.UUID, body string) (int, apigen.CampaignMember) {
	t.Helper()
	rec := o.do(t, http.MethodPatch, o.membersPath()+"/"+userID.String(), body, nil, cookie)
	if rec.Code != http.StatusOK {
		return rec.Code, apigen.CampaignMember{}
	}
	return rec.Code, decode[apigen.CampaignMember](t, rec)
}

func TestDeactivatingAMemberCutsTheirAccessImmediately(t *testing.T) {
	t.Parallel()
	o := newOrg(t)
	campaignPath := "/api/v1/campaigns/" + o.campaignA.String()

	if rec := o.do(t, http.MethodGet, campaignPath, "", nil, o.leadA); rec.Code != http.StatusOK {
		t.Fatalf("before: lead status = %d, want %d", rec.Code, http.StatusOK)
	}

	code, member := o.patchMember(t, o.chairA, o.leadAID, `{"active":false}`)
	if code != http.StatusOK {
		t.Fatalf("deactivate status = %d, want %d", code, http.StatusOK)
	}
	if member.Details == nil || member.Details.Active || member.Details.DeactivatedAt == nil {
		t.Errorf("member = %+v, want deactivated", member.Details)
	}

	t.Run("the same session now gets 404 for the campaign", func(t *testing.T) {
		if rec := o.do(t, http.MethodGet, campaignPath, "", nil, o.leadA); rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusNotFound)
		}
		if rec := o.do(t, http.MethodGet, o.membersPath(), "", nil, o.leadA); rec.Code != http.StatusNotFound {
			t.Errorf("members status = %d, want %d", rec.Code, http.StatusNotFound)
		}
	})
	t.Run("and the campaign is gone from their list", func(t *testing.T) {
		rec := o.do(t, http.MethodGet, "/api/v1/campaigns", "", nil, o.leadA)
		if !strings.Contains(rec.Body.String(), `"campaigns":[]`) {
			t.Errorf("campaign list = %s, want empty", rec.Body.String())
		}
	})
	t.Run("they are still signed in, just with no place in the campaign", func(t *testing.T) {
		if rec := o.do(t, http.MethodGet, "/api/v1/me", "", nil, o.leadA); rec.Code != http.StatusOK {
			t.Errorf("me status = %d, want %d", rec.Code, http.StatusOK)
		}
	})
	t.Run("reactivating gives the access back", func(t *testing.T) {
		if code, _ := o.patchMember(t, o.chairA, o.leadAID, `{"active":true}`); code != http.StatusOK {
			t.Fatalf("reactivate status = %d, want %d", code, http.StatusOK)
		}
		if rec := o.do(t, http.MethodGet, campaignPath, "", nil, o.leadA); rec.Code != http.StatusOK {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
		}
	})
}

func TestPromotingALeadGivesThemChairRights(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	if rec := o.do(t, http.MethodGet, o.invitationsPath(), "", nil, o.leadA); rec.Code != http.StatusForbidden {
		t.Fatalf("before: status = %d, want %d", rec.Code, http.StatusForbidden)
	}
	code, member := o.patchMember(t, o.chairA, o.leadAID, `{"role":"chair"}`)
	if code != http.StatusOK || member.Role != apigen.CampaignRoleChair {
		t.Fatalf("promote: status = %d, member = %+v", code, member)
	}
	if rec := o.do(t, http.MethodGet, o.invitationsPath(), "", nil, o.leadA); rec.Code != http.StatusOK {
		t.Errorf("after: status = %d, want %d", rec.Code, http.StatusOK)
	}

	t.Run("and demoting takes them away again", func(t *testing.T) {
		if code, _ := o.patchMember(t, o.chairA, o.leadAID, `{"role":"lead"}`); code != http.StatusOK {
			t.Fatalf("demote status = %d", code)
		}
		if rec := o.do(t, http.MethodGet, o.invitationsPath(), "", nil, o.leadA); rec.Code != http.StatusForbidden {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusForbidden)
		}
	})
}

func TestUpdateMemberEndpointRefusals(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	tests := []struct {
		name   string
		cookie *http.Cookie
		userID uuid.UUID
		body   string
		want   int
	}{
		{"a lead cannot change anyone", o.leadA, o.chairAID, `{"active":false}`, http.StatusForbidden},
		{"a lead cannot promote themselves", o.leadA, o.leadAID, `{"role":"chair"}`, http.StatusForbidden},
		{"a chair cannot deactivate themselves", o.chairA, o.chairAID, `{"active":false}`, http.StatusConflict},
		{"a chair cannot demote themselves", o.chairA, o.chairAID, `{"role":"lead"}`, http.StatusConflict},
		{"a member of another campaign is not found", o.chairA, o.leadBID, `{"active":false}`, http.StatusNotFound},
		{"someone who does not exist is not found", o.chairA, uuid.New(), `{"active":false}`, http.StatusNotFound},
		{"a role that does not exist", o.chairA, o.leadAID, `{"role":"owner"}`, http.StatusUnprocessableEntity},
		{"a body that is not JSON", o.chairA, o.leadAID, `active=false`, http.StatusBadRequest},
		{"a value of the wrong type", o.chairA, o.leadAID, `{"active":"no"}`, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := o.do(t, http.MethodPatch, o.membersPath()+"/"+tt.userID.String(), tt.body, nil, tt.cookie)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.want, rec.Body.String())
			}
			decodeProblem(t, rec)
		})
	}

	t.Run("nothing above changed anyone", func(t *testing.T) {
		if got, want := namesOf(o.members(t, o.leadA)), "chair-a:chair, lead-a:lead"; got != want {
			t.Errorf("members = %s, want %s", got, want)
		}
		if rec := o.do(t, http.MethodGet, "/api/v1/campaigns/"+o.campaignB.String(), "", nil, o.leadB); rec.Code != http.StatusOK {
			t.Errorf("the other campaign's lead lost access: status = %d", rec.Code)
		}
	})

	t.Run("someone deactivated in the organization cannot be reactivated here", func(t *testing.T) {
		var formerID uuid.UUID
		if err := o.pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = 'former-member@example.org'`).Scan(&formerID); err != nil {
			t.Fatalf("look up user: %v", err)
		}
		// Deactivate the campaign membership too, then try to bring it back.
		if code, _ := o.patchMember(t, o.admin, formerID, `{"active":false}`); code != http.StatusOK {
			t.Fatalf("deactivate status = %d", code)
		}
		rec := o.do(t, http.MethodPatch, o.membersPath()+"/"+formerID.String(), `{"active":true}`, nil, o.chairA)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusConflict, rec.Body.String())
		}
		problem := decodeProblem(t, rec)
		if problem.Detail == nil || !strings.Contains(*problem.Detail, "organization") {
			t.Errorf("detail = %v, want it to point at the organization", problem.Detail)
		}
	})
}

func TestAnAdminCanManageAnyCampaignsMembers(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	// The admin is not a member of campaign A, and can still manage it.
	code, member := o.patchMember(t, o.admin, o.chairAID, `{"role":"lead"}`)
	if code != http.StatusOK || member.Role != apigen.CampaignRoleLead {
		t.Fatalf("status = %d, member = %+v; want the chair demoted", code, member)
	}
	if rec := o.do(t, http.MethodGet, o.invitationsPath(), "", nil, o.chairA); rec.Code != http.StatusForbidden {
		t.Errorf("the demoted chair still has chair rights: status = %d", rec.Code)
	}
}
