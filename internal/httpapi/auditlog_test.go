package httpapi

import (
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

const organizationAuditPath = "/api/v1/organization/audit-log"

func (o org) campaignAuditPath() string {
	return "/api/v1/campaigns/" + o.campaignA.String() + "/audit-log"
}

// auditActions reads every page of an audit log and returns the actions, newest first.
func (o org) auditActions(t *testing.T, cookie *http.Cookie, path, query string) []string {
	t.Helper()
	var actions []string
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 50 {
			t.Fatal("pagination did not end")
		}
		url := path + "?" + query
		if cursor != "" {
			url += "&cursor=" + cursor
		}
		rec := o.do(t, http.MethodGet, url, "", nil, cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status = %d, want %d; body: %s", url, rec.Code, http.StatusOK, rec.Body.String())
		}
		page := decode[apigen.AuditLogPage](t, rec)
		for _, entry := range page.Entries {
			actions = append(actions, entry.Action)
		}
		if page.NextCursor == nil {
			return actions
		}
		cursor = *page.NextCursor
	}
}

// act performs one request as the given person and requires the given status.
func (o org) act(t *testing.T, cookie *http.Cookie, method, path, body string, want int) string {
	t.Helper()
	rec := o.do(t, method, path, body, nil, cookie)
	if rec.Code != want {
		t.Fatalf("%s %s: status = %d, want %d; body: %s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec.Body.String()
}

func TestEveryChangeMadeThroughTheAPIIsAudited(t *testing.T) {
	t.Parallel()
	o := newOrg(t)
	campaign := "/api/v1/campaigns/" + o.campaignA.String()
	member := campaign + "/members/" + o.leadAID.String()

	// One of every kind of change the API allows.
	o.act(t, o.admin, http.MethodPost, "/api/v1/campaigns", `{"name":"Campaign C","timezone":"UTC","starts_on":"2026-09-01"}`, http.StatusCreated)
	o.act(t, o.chairA, http.MethodPut, campaign, `{"name":"Campaign A","timezone":"UTC","starts_on":"2026-09-01"}`, http.StatusOK)

	invitation := decode[apigen.CreatedCampaignInvitation](t,
		o.do(t, http.MethodPost, campaign+"/invitations", `{"email":"new@example.org","role":"lead"}`, nil, o.chairA))
	o.act(t, o.chairA, http.MethodDelete, campaign+"/invitations/"+invitation.Invitation.Id.String(), "", http.StatusNoContent)
	accepted := decode[apigen.CreatedCampaignInvitation](t,
		o.do(t, http.MethodPost, campaign+"/invitations", `{"email":"joiner@example.org","role":"lead"}`, nil, o.chairA))
	joiner := o.signIn(t, "joiner@example.org")
	o.act(t, joiner, http.MethodPost, "/api/v1/invitations/accept",
		tokenBody(linkPattern.FindStringSubmatch(accepted.Link)[1]), http.StatusNoContent)

	o.act(t, o.chairA, http.MethodPatch, member, `{"role":"chair"}`, http.StatusOK)
	o.act(t, o.chairA, http.MethodPatch, member, `{"active":false}`, http.StatusOK)
	o.act(t, o.chairA, http.MethodPatch, member, `{"active":true}`, http.StatusOK)

	alias := decode[apigen.EmailAlias](t,
		o.do(t, http.MethodPost, member+"/aliases", `{"address":"extra@example.org"}`, nil, o.chairA))
	o.act(t, o.chairA, http.MethodDelete, member+"/aliases/"+alias.Id.String(), "", http.StatusNoContent)

	o.act(t, o.admin, http.MethodPatch, "/api/v1/organization", `{"name":"Renamed Org"}`, http.StatusOK)
	adminInvitation := decode[apigen.CreatedOrganizationInvitation](t,
		o.do(t, http.MethodPost, "/api/v1/organization/invitations", `{"email":"successor@example.org"}`, nil, o.admin))
	o.act(t, o.admin, http.MethodDelete, "/api/v1/organization/invitations/"+adminInvitation.Invitation.Id.String(), "", http.StatusNoContent)

	orgMember := "/api/v1/organization/members/" + o.leadBID.String()
	o.act(t, o.admin, http.MethodPatch, orgMember, `{"is_admin":true}`, http.StatusOK)
	o.act(t, o.admin, http.MethodPatch, orgMember, `{"is_admin":false}`, http.StatusOK)
	o.act(t, o.admin, http.MethodPatch, orgMember, `{"active":false}`, http.StatusOK)
	o.act(t, o.admin, http.MethodPatch, orgMember, `{"active":true}`, http.StatusOK)

	want := []string{
		"alias.add", "alias.remove",
		"campaign.create", "campaign.update",
		"invitation.accept", "invitation.create", "invitation.revoke",
		"member.deactivate", "member.reactivate", "member.role_change",
		"organization.update",
		"organization_member.deactivate", "organization_member.grant_admin",
		"organization_member.reactivate", "organization_member.revoke_admin",
	}

	got := map[string]int{}
	for _, action := range o.auditActions(t, o.admin, organizationAuditPath, "limit=200") {
		got[action]++
	}
	for _, action := range want {
		if got[action] == 0 {
			t.Errorf("no %q entry in the audit log", action)
		}
	}
	// And nothing is being recorded under a name this test does not know.
	var unexpected []string
	known := map[string]bool{}
	for _, action := range want {
		known[action] = true
	}
	for action := range got {
		if !known[action] {
			unexpected = append(unexpected, action)
		}
	}
	sort.Strings(unexpected)
	if len(unexpected) > 0 {
		t.Errorf("the audit log has actions this test does not list: %v; add them to the list", unexpected)
	}
	// Three invitations were created and two revoked, across both kinds.
	if got["invitation.create"] != 3 || got["invitation.revoke"] != 2 {
		t.Errorf("invitation.create = %d, invitation.revoke = %d; want 3 and 2", got["invitation.create"], got["invitation.revoke"])
	}
}

func TestAChairSeesOnlyTheirCampaignsHistory(t *testing.T) {
	t.Parallel()
	o := newOrg(t)
	campaignA := "/api/v1/campaigns/" + o.campaignA.String()
	campaignB := "/api/v1/campaigns/" + o.campaignB.String()

	o.act(t, o.chairA, http.MethodPost, campaignA+"/invitations", `{"email":"for-a@example.org","role":"lead"}`, http.StatusCreated)
	o.act(t, o.admin, http.MethodPost, campaignB+"/invitations", `{"email":"for-b@example.org","role":"lead"}`, http.StatusCreated)
	o.act(t, o.admin, http.MethodPatch, "/api/v1/organization", `{"name":"Renamed Org"}`, http.StatusOK)

	rec := o.do(t, http.MethodGet, o.campaignAuditPath(), "", nil, o.chairA)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	page := decode[apigen.AuditLogPage](t, rec)
	if len(page.Entries) != 1 {
		t.Fatalf("entries = %+v, want exactly the one change made in campaign A", page.Entries)
	}
	entry := page.Entries[0]
	if entry.Action != "invitation.create" || entry.CampaignId == nil || *entry.CampaignId != o.campaignA {
		t.Errorf("entry = %+v, want campaign A's invitation", entry)
	}
	if entry.Actor == nil || entry.Actor.UserId != o.chairAID || entry.Actor.DisplayName != "chair-a" {
		t.Errorf("actor = %+v, want the chair", entry.Actor)
	}
	if entry.Detail["email"] != "for-a@example.org" || entry.Id == "" || entry.CreatedAt.IsZero() {
		t.Errorf("entry = %+v, want its detail, an id, and a time", entry)
	}
	// Nothing about campaign B or the organization may appear, anywhere in the body.
	for _, leak := range []string{"for-b@example.org", "organization.update", "Renamed Org", o.campaignB.String()} {
		if strings.Contains(rec.Body.String(), leak) {
			t.Errorf("campaign A's log contains %q: %s", leak, rec.Body.String())
		}
	}

	t.Run("the admin's organization log has all three", func(t *testing.T) {
		got := o.auditActions(t, o.admin, organizationAuditPath, "")
		if want := "organization.update invitation.create invitation.create"; strings.Join(got, " ") != want {
			t.Errorf("actions = %v, want %q", got, want)
		}
	})
	t.Run("a chair cannot read the organization log, or another campaign's", func(t *testing.T) {
		if rec := o.do(t, http.MethodGet, organizationAuditPath, "", nil, o.chairA); rec.Code != http.StatusForbidden {
			t.Errorf("organization log status = %d, want %d", rec.Code, http.StatusForbidden)
		}
		if rec := o.do(t, http.MethodGet, campaignB+"/audit-log", "", nil, o.chairA); rec.Code != http.StatusNotFound {
			t.Errorf("campaign B log status = %d, want %d", rec.Code, http.StatusNotFound)
		}
	})
	t.Run("a lead cannot read the log at all", func(t *testing.T) {
		if rec := o.do(t, http.MethodGet, o.campaignAuditPath(), "", nil, o.leadA); rec.Code != http.StatusForbidden {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusForbidden)
		}
	})
}

func TestAuditLogPaginationAndFilters(t *testing.T) {
	t.Parallel()
	o := newOrg(t)
	campaign := "/api/v1/campaigns/" + o.campaignA.String()
	for _, email := range []string{"one", "two", "three", "four", "five"} {
		o.act(t, o.chairA, http.MethodPost, campaign+"/invitations", `{"email":"`+email+`@example.org","role":"lead"}`, http.StatusCreated)
	}
	o.act(t, o.admin, http.MethodPatch, campaign+"/members/"+o.leadAID.String(), `{"role":"chair"}`, http.StatusOK)

	t.Run("pages of two cover everything once, in order", func(t *testing.T) {
		got := o.auditActions(t, o.chairA, o.campaignAuditPath(), "limit=2")
		want := "member.role_change invitation.create invitation.create invitation.create invitation.create invitation.create"
		if strings.Join(got, " ") != want {
			t.Errorf("actions = %v, want %q", got, want)
		}
	})
	t.Run("the first page says there is more, the last says there is not", func(t *testing.T) {
		first := decode[apigen.AuditLogPage](t, o.do(t, http.MethodGet, o.campaignAuditPath()+"?limit=4", "", nil, o.chairA))
		if len(first.Entries) != 4 || first.NextCursor == nil {
			t.Fatalf("first page = %d entries, next %v; want 4 and a cursor", len(first.Entries), first.NextCursor)
		}
		last := o.do(t, http.MethodGet, o.campaignAuditPath()+"?limit=4&cursor="+*first.NextCursor, "", nil, o.chairA)
		if page := decode[apigen.AuditLogPage](t, last); len(page.Entries) != 2 || page.NextCursor != nil {
			t.Errorf("last page = %d entries, next %v; want 2 and no cursor", len(page.Entries), page.NextCursor)
		}
		if !strings.Contains(last.Body.String(), `"next_cursor":null`) {
			t.Errorf("body = %s, want an explicit null cursor", last.Body.String())
		}
	})
	t.Run("filter by action", func(t *testing.T) {
		got := o.auditActions(t, o.chairA, o.campaignAuditPath(), "action=member.role_change")
		if len(got) != 1 || got[0] != "member.role_change" {
			t.Errorf("actions = %v, want only the role change", got)
		}
	})
	t.Run("filter by actor", func(t *testing.T) {
		if got := o.auditActions(t, o.chairA, o.campaignAuditPath(), "actor_user_id="+o.chairAID.String()); len(got) != 5 {
			t.Errorf("the chair made %d changes, want 5", len(got))
		}
		if got := o.auditActions(t, o.chairA, o.campaignAuditPath(), "actor_user_id="+uuid.NewString()); len(got) != 0 {
			t.Errorf("an unknown actor matched %d entries, want 0", len(got))
		}
	})
	t.Run("an empty result is [], not null", func(t *testing.T) {
		rec := o.do(t, http.MethodGet, o.campaignAuditPath()+"?action=nothing.like.this", "", nil, o.chairA)
		if !strings.Contains(rec.Body.String(), `"entries":[]`) {
			t.Errorf("body = %s, want an explicit empty list", rec.Body.String())
		}
	})

	rejections := []struct {
		name, query string
		want        int
	}{
		{"a page size of zero", "limit=0", http.StatusUnprocessableEntity},
		{"a page size over the maximum", "limit=201", http.StatusUnprocessableEntity},
		{"a page size that is not a number", "limit=many", http.StatusBadRequest},
		{"a cursor the server never issued", "cursor=42", http.StatusBadRequest},
		{"an actor that is not an ID", "actor_user_id=someone", http.StatusBadRequest},
	}
	for _, tt := range rejections {
		t.Run(tt.name, func(t *testing.T) {
			rec := o.do(t, http.MethodGet, o.campaignAuditPath()+"?"+tt.query, "", nil, o.chairA)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.want, rec.Body.String())
			}
			decodeProblem(t, rec)
		})
	}
}
