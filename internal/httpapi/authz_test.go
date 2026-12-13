package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// org is a world to test authorization in: one organization, two campaigns,
// and one signed-in person for every kind of standing someone can have.
//
// Campaign A is the campaign every campaign-scoped request in these tests
// targets. Campaign B exists so that "a member, but of a different campaign"
// is a real case.
type org struct {
	app
	orgID                uuid.UUID
	campaignA, campaignB uuid.UUID
	// invitationA is a pending invitation to campaign A.
	invitationA uuid.UUID
	// adminInvitation is a pending invitation to the organization, as an admin.
	adminInvitation uuid.UUID
	// User IDs of some of the people below.
	chairAID, leadAID, leadBID uuid.UUID
	// Session cookies, by who they belong to.
	admin        *http.Cookie // organization admin, member of no campaign
	chairA       *http.Cookie // chair of campaign A
	leadA        *http.Cookie // lead of campaign A
	leadB        *http.Cookie // lead of campaign B only
	outsider     *http.Cookie // signed in, belongs to nothing
	removedLeadA *http.Cookie // was a lead of campaign A; campaign membership deactivated
	formerMember *http.Cookie // chair of campaign A on paper; organization membership deactivated
}

func newOrg(t *testing.T) org {
	t.Helper()
	ctx := context.Background()
	o := org{app: newApp(t, nil)}

	if err := o.pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ('Example Org') RETURNING id`).Scan(&o.orgID); err != nil {
		t.Fatalf("insert organization: %v", err)
	}
	orgID := o.orgID
	const insertCampaign = `INSERT INTO campaigns (organization_id, name, timezone, starts_on)
	                        VALUES ($1, $2, 'America/New_York', $3) RETURNING id`
	if err := o.pool.QueryRow(ctx, insertCampaign, orgID, "Campaign A", "2026-09-01").Scan(&o.campaignA); err != nil {
		t.Fatalf("insert campaign A: %v", err)
	}
	if err := o.pool.QueryRow(ctx, insertCampaign, orgID, "Campaign B", "2025-09-01").Scan(&o.campaignB); err != nil {
		t.Fatalf("insert campaign B: %v", err)
	}
	if err := o.pool.QueryRow(ctx,
		`INSERT INTO invitations (organization_id, campaign_id, campaign_role, email, token_hash, expires_at)
		 VALUES ($1, $2, 'lead', 'invited@example.org', '\x00', now() + interval '7 days') RETURNING id`,
		orgID, o.campaignA).Scan(&o.invitationA); err != nil {
		t.Fatalf("insert invitation: %v", err)
	}
	if err := o.pool.QueryRow(ctx,
		`INSERT INTO invitations (organization_id, grants_admin, email, token_hash, expires_at)
		 VALUES ($1, true, 'future-admin@example.org', '\x01', now() + interval '7 days') RETURNING id`,
		orgID).Scan(&o.adminInvitation); err != nil {
		t.Fatalf("insert admin invitation: %v", err)
	}

	// person signs someone in and gives them the standing described.
	person := func(email string, orgMember, admin bool, campaign uuid.UUID, role string) *http.Cookie {
		t.Helper()
		cookie := o.signIn(t, email)
		if !orgMember {
			return cookie
		}
		var userID uuid.UUID
		if err := o.pool.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, email).Scan(&userID); err != nil {
			t.Fatalf("look up %s: %v", email, err)
		}
		if _, err := o.pool.Exec(ctx,
			`INSERT INTO organization_members (organization_id, user_id, is_admin) VALUES ($1, $2, $3)`,
			orgID, userID, admin); err != nil {
			t.Fatalf("add %s to the organization: %v", email, err)
		}
		if role != "" {
			if _, err := o.pool.Exec(ctx,
				`INSERT INTO campaign_members (campaign_id, organization_id, user_id, role) VALUES ($1, $2, $3, $4)`,
				campaign, orgID, userID, role); err != nil {
				t.Fatalf("add %s to a campaign: %v", email, err)
			}
		}
		return cookie
	}

	o.admin = person("admin@example.org", true, true, uuid.Nil, "")
	o.chairA = person("chair-a@example.org", true, false, o.campaignA, "chair")
	o.leadA = person("lead-a@example.org", true, false, o.campaignA, "lead")
	o.leadB = person("lead-b@example.org", true, false, o.campaignB, "lead")
	o.outsider = person("outsider@example.org", false, false, uuid.Nil, "")

	for email, id := range map[string]*uuid.UUID{
		"chair-a@example.org": &o.chairAID,
		"lead-a@example.org":  &o.leadAID,
		"lead-b@example.org":  &o.leadBID,
	} {
		if err := o.pool.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, email).Scan(id); err != nil {
			t.Fatalf("look up %s: %v", email, err)
		}
	}

	o.removedLeadA = person("removed-lead-a@example.org", true, false, o.campaignA, "lead")
	o.formerMember = person("former-member@example.org", true, false, o.campaignA, "chair")
	for sql, email := range map[string]string{
		`UPDATE campaign_members SET deactivated_at = now() WHERE user_id = (SELECT id FROM users WHERE email = $1)`:     "removed-lead-a@example.org",
		`UPDATE organization_members SET deactivated_at = now() WHERE user_id = (SELECT id FROM users WHERE email = $1)`: "former-member@example.org",
	} {
		if _, err := o.pool.Exec(ctx, sql, email); err != nil {
			t.Fatalf("deactivate %s: %v", email, err)
		}
	}
	return o
}

// newAlias registers a fresh sender address for userID and returns its ID.
func (o org) newAlias(t *testing.T, userID uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := o.pool.QueryRow(context.Background(),
		`INSERT INTO email_aliases (organization_id, user_id, address) VALUES ($1, $2, $3) RETURNING id`,
		o.orgID, userID, "alias-"+uuid.NewString()+"@example.org").Scan(&id); err != nil {
		t.Fatalf("insert alias: %v", err)
	}
	return id
}

// outcome is how an authorization decision shows up in a response.
type outcome string

const (
	allowed      outcome = "allowed"
	unauthorized outcome = "401"
	forbidden    outcome = "403"
	notFound     outcome = "404"
)

func outcomeOf(rec *httptest.ResponseRecorder) outcome {
	switch rec.Code {
	case http.StatusUnauthorized:
		return unauthorized
	case http.StatusForbidden:
		return forbidden
	case http.StatusNotFound:
		return notFound
	default:
		// Anything else means the request got past authorization. These
		// requests carry no body, so an allowed write answers 400, which is fine.
		return allowed
	}
}

// TestAuthorizationMatrix is the authorization policy written down a second
// time, independently of the server's own table, and checked against every
// registered route for every kind of caller.
//
// Adding a route means adding it here. That is deliberate: who may use a
// route is decided twice, by two edits, and the two must agree.
func TestAuthorizationMatrix(t *testing.T) {
	t.Parallel()

	// What each kind of route does for each kind of caller. Campaign-scoped
	// requests target campaign A.
	type expectation struct {
		anonymous, outsider, leadB, removedLeadA, formerMember, leadA, chairA, admin outcome
	}
	expectations := map[requirement]expectation{
		public: {
			allowed, allowed, allowed, allowed, allowed, allowed, allowed, allowed,
		},
		signedIn: {
			unauthorized, allowed, allowed, allowed, allowed, allowed, allowed, allowed,
		},
		organizationAdmin: {
			unauthorized, forbidden, forbidden, forbidden, forbidden, forbidden, forbidden, allowed,
		},
		// People with no place in campaign A get 404, exactly as if it did
		// not exist. That includes members of another campaign and anyone
		// who has been deactivated.
		campaignLead: {
			unauthorized, notFound, notFound, notFound, notFound, allowed, allowed, allowed,
		},
		// A lead of campaign A knows it exists, so they get 403, not 404.
		campaignChair: {
			unauthorized, notFound, notFound, notFound, notFound, forbidden, allowed, allowed,
		},
	}

	routes := map[string]requirement{
		"GET /healthz":                public,
		"GET /readyz":                 public,
		"GET /api/v1/openapi.yaml":    public,
		"GET /api/v1/sign-in-options": public,
		"GET /auth/login":             public,
		"GET /auth/callback":          public,
		"POST /auth/logout":           public,
		"POST /auth/dev-login":        public,

		"GET /api/v1/me": signedIn,

		"POST /api/v1/invitations/lookup": public,
		"POST /api/v1/invitations/accept": signedIn,

		"GET /api/v1/organization":   organizationAdmin,
		"PATCH /api/v1/organization": organizationAdmin,

		"GET /api/v1/organization/audit-log": organizationAdmin,

		"GET /api/v1/organization/members":             organizationAdmin,
		"PATCH /api/v1/organization/members/{user_id}": organizationAdmin,

		"GET /api/v1/organization/invitations":                    organizationAdmin,
		"POST /api/v1/organization/invitations":                   organizationAdmin,
		"DELETE /api/v1/organization/invitations/{invitation_id}": organizationAdmin,

		"GET /api/v1/campaigns":               signedIn,
		"POST /api/v1/campaigns":              organizationAdmin,
		"GET /api/v1/campaigns/{campaign_id}": campaignLead,
		"PUT /api/v1/campaigns/{campaign_id}": campaignChair,

		"GET /api/v1/campaigns/{campaign_id}/audit-log": campaignChair,

		"GET /api/v1/campaigns/{campaign_id}/invitations":                    campaignChair,
		"POST /api/v1/campaigns/{campaign_id}/invitations":                   campaignChair,
		"DELETE /api/v1/campaigns/{campaign_id}/invitations/{invitation_id}": campaignChair,

		"GET /api/v1/campaigns/{campaign_id}/members":             campaignLead,
		"PATCH /api/v1/campaigns/{campaign_id}/members/{user_id}": campaignChair,

		"POST /api/v1/campaigns/{campaign_id}/members/{user_id}/aliases":              campaignChair,
		"DELETE /api/v1/campaigns/{campaign_id}/members/{user_id}/aliases/{alias_id}": campaignChair,
	}

	o := newOrg(t)
	// Path parameters are filled with things that exist in campaign A, so an
	// allowed caller never gets a 404 that could be mistaken for a refusal.
	// The path is built afresh for every request, because some requests
	// consume what they name: an alias can only be deleted once.
	pathFor := func(pattern string) string {
		// The same parameter name means a different kind of invitation
		// depending on whether the route is under a campaign.
		invitation := o.invitationA
		if strings.HasPrefix(pattern, "/api/v1/organization/") {
			invitation = o.adminInvitation
		}
		path := strings.NewReplacer(
			"{campaign_id}", o.campaignA.String(),
			"{invitation_id}", invitation.String(),
			"{user_id}", o.leadAID.String(),
		).Replace(pattern)
		if strings.Contains(path, "{alias_id}") {
			path = strings.ReplaceAll(path, "{alias_id}", o.newAlias(t, o.leadAID).String())
		}
		return path
	}
	router, ok := o.handler.(chi.Routes)
	if !ok {
		t.Fatalf("router is %T, want something chi can walk", o.handler)
	}

	registered := map[string]bool{}
	err := chi.Walk(router, func(method, pattern string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		key := method + " " + pattern
		registered[key] = true

		required, listed := routes[key]
		if !listed {
			t.Errorf("%s is registered but not in this test's table; decide who may use it and add it", key)
			return nil
		}
		want := expectations[required]
		if strings.Contains(pathFor(pattern), "{") {
			t.Errorf("%s has a path parameter this test does not know how to fill", key)
			return nil
		}

		check := func(who string, want outcome, cookies ...*http.Cookie) {
			t.Helper()
			if got := outcomeOf(o.do(t, method, pathFor(pattern), "", nil, cookies...)); got != want {
				t.Errorf("%s as %s: %s, want %s", key, who, got, want)
			}
		}

		check("anonymous", want.anonymous)
		if required == public {
			// Public routes are not tried with real sessions: one of them is
			// logout, which would end the session the other checks rely on.
			return nil
		}
		check("outsider", want.outsider, o.outsider)
		check("lead of another campaign", want.leadB, o.leadB)
		check("removed lead", want.removedLeadA, o.removedLeadA)
		check("deactivated organization member", want.formerMember, o.formerMember)
		check("lead", want.leadA, o.leadA)
		check("chair", want.chairA, o.chairA)
		check("admin", want.admin, o.admin)
		return nil
	})
	if err != nil {
		t.Fatalf("walk routes: %v", err)
	}

	for key := range routes {
		if !registered[key] {
			t.Errorf("this test's table names %s, which is not a registered route", key)
		}
	}

	t.Run("the server's policy table matches the registered routes exactly", func(t *testing.T) {
		var problems []string
		for key := range registered {
			if _, ok := routePolicy[key]; !ok {
				problems = append(problems, key+" is registered but missing from routePolicy")
			}
		}
		for key := range routePolicy {
			if !registered[key] {
				problems = append(problems, key+" is in routePolicy but is not a registered route")
			}
		}
		sort.Strings(problems)
		for _, p := range problems {
			t.Error(p)
		}
	})
}

func TestARouteWithNoPolicyIsRefusedForEveryone(t *testing.T) {
	t.Parallel()
	o := newOrg(t)
	s := &Server{logger: discardLogger()}

	reached := false
	r := chi.NewRouter()
	r.Use(s.authorize(r))
	r.Get("/api/v1/forgotten", func(http.ResponseWriter, *http.Request) { reached = true })

	for who, cookie := range map[string]*http.Cookie{"anonymous": nil, "admin": o.admin} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/forgotten", nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Errorf("as %s: status = %d, want %d", who, rec.Code, http.StatusInternalServerError)
		}
	}
	if reached {
		t.Error("the handler of a route with no policy was reached")
	}
}

func TestCampaignRoutesTreatEveryUnusableIDAsNotFound(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	ids := map[string]string{
		"a campaign that does not exist": uuid.NewString(),
		"something that is not an ID":    "not-a-uuid",
		"an ID with trailing junk":       o.campaignA.String() + "x",
	}
	for name, id := range ids {
		t.Run(name, func(t *testing.T) {
			// Even an admin, who can see every real campaign, gets a plain 404.
			rec := o.do(t, http.MethodGet, "/api/v1/campaigns/"+id, "", nil, o.admin)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
			}
			decodeProblem(t, rec)

			// And someone who is not signed in learns nothing at all.
			if rec := o.do(t, http.MethodGet, "/api/v1/campaigns/"+id, "", nil); rec.Code != http.StatusUnauthorized {
				t.Errorf("anonymous status = %d, want %d", rec.Code, http.StatusUnauthorized)
			}
		})
	}

	t.Run("a hidden campaign and a missing one are indistinguishable", func(t *testing.T) {
		hidden := o.do(t, http.MethodGet, "/api/v1/campaigns/"+o.campaignB.String(), "", nil, o.leadA)
		missing := o.do(t, http.MethodGet, "/api/v1/campaigns/"+uuid.NewString(), "", nil, o.leadA)
		if hidden.Code != http.StatusNotFound || missing.Code != http.StatusNotFound {
			t.Fatalf("statuses = %d and %d, want 404 and 404", hidden.Code, missing.Code)
		}
		if hidden.Body.String() != missing.Body.String() {
			t.Errorf("bodies differ, so the two cases can be told apart:\n%s\n%s", hidden.Body.String(), missing.Body.String())
		}
	})
}
