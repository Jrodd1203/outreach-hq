package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
	"github.com/Jrodd1203/outreach-hq/internal/campaign"
	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
	"github.com/Jrodd1203/outreach-hq/internal/dbtest"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

// app is a router backed by a real database, as the binary builds it in
// development unless a test changes the options.
type app struct {
	handler   http.Handler
	pool      *pgxpool.Pool
	campaigns *campaign.Service
	logs      *bytes.Buffer
}

func newApp(t *testing.T, configure func(*Options)) app {
	t.Helper()
	pool := dbtest.NewPool(t)
	logs := &bytes.Buffer{}

	opts := Options{
		Logger:   slog.New(slog.NewJSONHandler(logs, nil)),
		Database: fakeDB{},
		DevLogin: true,
	}
	if configure != nil {
		configure(&opts)
	}
	opts.Auth = auth.NewService(dbgen.New(pool), auth.Options{AllowDevLogin: opts.DevLogin})
	opts.Campaigns = campaign.NewService(pool, campaign.Options{})

	return app{handler: NewRouter(opts), pool: pool, campaigns: opts.Campaigns, logs: logs}
}

// do sends one request. body may be nil; cookies are sent as given.
func (a app) do(t *testing.T, method, path, body string, headers map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	a.handler.ServeHTTP(rec, req)
	return rec
}

// sessionCookieFrom returns the session cookie a response set, or nil.
func sessionCookieFrom(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName {
			return c
		}
	}
	return nil
}

// signIn uses dev login and returns the session cookie.
func (a app) signIn(t *testing.T, email string) *http.Cookie {
	t.Helper()
	rec := a.do(t, http.MethodPost, "/auth/dev-login", `{"email":"`+email+`"}`, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("dev login status = %d, want %d; body: %s", rec.Code, http.StatusNoContent, rec.Body.String())
	}
	cookie := sessionCookieFrom(rec)
	if cookie == nil {
		t.Fatal("dev login set no session cookie")
	}
	return cookie
}

func TestMeRequiresASession(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)

	t.Run("no cookie", func(t *testing.T) {
		rec := a.do(t, http.MethodGet, "/api/v1/me", "", nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
		}
		decodeProblem(t, rec)
	})

	t.Run("a cookie that is not a session is refused and cleared", func(t *testing.T) {
		rec := a.do(t, http.MethodGet, "/api/v1/me", "", nil,
			&http.Cookie{Name: sessionCookieName, Value: strings.Repeat("x", 43)})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
		}
		decodeProblem(t, rec)
		cleared := sessionCookieFrom(rec)
		if cleared == nil || cleared.MaxAge >= 0 || cleared.Value != "" {
			t.Errorf("response did not clear the dead cookie: %+v", cleared)
		}
	})
}

func TestDevLoginSetsAHardenedCookie(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		secure     bool
		wantSecure bool
	}{
		{"served over plain HTTP", false, false},
		{"served over HTTPS", true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a := newApp(t, func(o *Options) { o.SecureCookies = tt.secure })
			cookie := a.signIn(t, "lead@example.org")

			if !cookie.HttpOnly {
				t.Error("cookie is readable by scripts: HttpOnly is not set")
			}
			if cookie.SameSite != http.SameSiteLaxMode {
				t.Errorf("SameSite = %v, want Lax", cookie.SameSite)
			}
			if cookie.Path != "/" {
				t.Errorf("Path = %q, want /", cookie.Path)
			}
			if cookie.Secure != tt.wantSecure {
				t.Errorf("Secure = %v, want %v", cookie.Secure, tt.wantSecure)
			}
			if cookie.Domain != "" {
				t.Errorf("Domain = %q, want none so the cookie stays on this host", cookie.Domain)
			}
			if got := time.Until(cookie.Expires); got < auth.SessionLifetime-time.Hour || got > auth.SessionLifetime+time.Hour {
				t.Errorf("cookie expires in %v, want about %v", got, auth.SessionLifetime)
			}
		})
	}
}

func TestMeReturnsTheSignedInUser(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newApp(t, nil)
	cookie := a.signIn(t, "lead@example.org")

	getMe := func() apigen.Me {
		t.Helper()
		rec := a.do(t, http.MethodGet, "/api/v1/me", "", nil, cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
		}
		var me apigen.Me
		if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
			t.Fatalf("decode body: %v\n%s", err, rec.Body.String())
		}
		return me
	}

	t.Run("a user who belongs to nothing yet", func(t *testing.T) {
		rec := a.do(t, http.MethodGet, "/api/v1/me", "", nil, cookie)
		// The contract promises explicit null and [], not missing keys.
		for _, want := range []string{`"organization":null`, `"campaigns":[]`} {
			if !strings.Contains(rec.Body.String(), want) {
				t.Errorf("body = %s, want it to contain %s", rec.Body.String(), want)
			}
		}
		me := getMe()
		if me.User.Email != "lead@example.org" || me.User.DisplayName != "lead" {
			t.Errorf("user = %+v, want the signed-in user", me.User)
		}
	})

	t.Run("with an organization and a campaign", func(t *testing.T) {
		me := getMe()
		var orgID, campaignID string
		if err := a.pool.QueryRow(ctx,
			`INSERT INTO organizations (name) VALUES ('Example Org') RETURNING id`).Scan(&orgID); err != nil {
			t.Fatalf("insert organization: %v", err)
		}
		if _, err := a.pool.Exec(ctx,
			`INSERT INTO organization_members (organization_id, user_id, is_admin) VALUES ($1, $2, true)`,
			orgID, me.User.Id); err != nil {
			t.Fatalf("insert organization member: %v", err)
		}
		if err := a.pool.QueryRow(ctx,
			`INSERT INTO campaigns (organization_id, name, timezone, starts_on)
			 VALUES ($1, 'Example Campaign', 'America/New_York', '2026-09-01') RETURNING id`,
			orgID).Scan(&campaignID); err != nil {
			t.Fatalf("insert campaign: %v", err)
		}
		if _, err := a.pool.Exec(ctx,
			`INSERT INTO campaign_members (campaign_id, organization_id, user_id, role) VALUES ($1, $2, $3, 'chair')`,
			campaignID, orgID, me.User.Id); err != nil {
			t.Fatalf("insert campaign member: %v", err)
		}

		me = getMe()
		if me.Organization == nil || me.Organization.Name != "Example Org" || !me.Organization.IsAdmin {
			t.Errorf("organization = %+v, want Example Org as admin", me.Organization)
		}
		if len(me.Campaigns) != 1 || me.Campaigns[0].Name != "Example Campaign" ||
			me.Campaigns[0].Role != apigen.Chair || me.Campaigns[0].Archived {
			t.Errorf("campaigns = %+v, want one active chair membership", me.Campaigns)
		}
	})
}

func TestEachUserSeesOnlyThemselves(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)
	alpha := a.signIn(t, "alpha@example.org")
	beta := a.signIn(t, "beta@example.org")

	for cookie, want := range map[*http.Cookie]string{alpha: "alpha@example.org", beta: "beta@example.org"} {
		rec := a.do(t, http.MethodGet, "/api/v1/me", "", nil, cookie)
		var me apigen.Me
		if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if me.User.Email != want {
			t.Errorf("session for %s returned %s", want, me.User.Email)
		}
	}
}

func TestLogout(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)
	cookie := a.signIn(t, "lead@example.org")

	rec := a.do(t, http.MethodPost, "/auth/logout", "", nil, cookie)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusNoContent, rec.Body.String())
	}
	cleared := sessionCookieFrom(rec)
	if cleared == nil {
		t.Fatalf("logout did not send a session cookie; Set-Cookie: %q", rec.Header().Values("Set-Cookie"))
	}
	if cleared.MaxAge >= 0 || cleared.Value != "" || cleared.Path != "/" || !cleared.HttpOnly {
		t.Errorf("logout cookie does not clear the session: %+v", cleared)
	}

	t.Run("the old cookie no longer works", func(t *testing.T) {
		if rec := a.do(t, http.MethodGet, "/api/v1/me", "", nil, cookie); rec.Code != http.StatusUnauthorized {
			t.Errorf("status = %d, want %d after logout", rec.Code, http.StatusUnauthorized)
		}
	})
	t.Run("signing out again, or with no session, still succeeds", func(t *testing.T) {
		if rec := a.do(t, http.MethodPost, "/auth/logout", "", nil, cookie); rec.Code != http.StatusNoContent {
			t.Errorf("repeat logout status = %d, want %d", rec.Code, http.StatusNoContent)
		}
		if rec := a.do(t, http.MethodPost, "/auth/logout", "", nil); rec.Code != http.StatusNoContent {
			t.Errorf("logout without a cookie status = %d, want %d", rec.Code, http.StatusNoContent)
		}
	})
}

func TestDevLoginRouteExistsOnlyWhenEnabled(t *testing.T) {
	t.Parallel()
	a := newApp(t, func(o *Options) { o.DevLogin = false })

	rec := a.do(t, http.MethodPost, "/auth/dev-login", `{"email":"lead@example.org"}`, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d: the route must not exist outside development", rec.Code, http.StatusNotFound)
	}
	if sessionCookieFrom(rec) != nil {
		t.Error("a disabled dev login set a session cookie")
	}
	var users int
	if err := a.pool.QueryRow(context.Background(), `SELECT count(*) FROM users`).Scan(&users); err != nil {
		t.Fatalf("count users: %v", err)
	}
	if users != 0 {
		t.Errorf("a disabled dev login created %d users", users)
	}
}

func TestDevLoginRejectsBadRequests(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)
	tests := []struct {
		name, body string
		want       int
	}{
		{"not JSON", `email=lead@example.org`, http.StatusBadRequest},
		{"empty body", ``, http.StatusBadRequest},
		{"unknown field", `{"email":"lead@example.org","is_admin":true}`, http.StatusBadRequest},
		{"oversized body", `{"email":"` + strings.Repeat("a", 8<<10) + `@example.org"}`, http.StatusBadRequest},
		{"missing email", `{}`, http.StatusUnprocessableEntity},
		{"not an email address", `{"email":"lead"}`, http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := a.do(t, http.MethodPost, "/auth/dev-login", tt.body, nil)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.want, rec.Body.String())
			}
			decodeProblem(t, rec)
			if sessionCookieFrom(rec) != nil {
				t.Error("a rejected login set a session cookie")
			}
		})
	}
}

func TestCrossOriginStateChangesAreRejected(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)
	cookie := a.signIn(t, "lead@example.org")

	t.Run("a cross-site POST is refused before it reaches the handler", func(t *testing.T) {
		rec := a.do(t, http.MethodPost, "/auth/logout", "", map[string]string{"Sec-Fetch-Site": "cross-site"}, cookie)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
		}
		decodeProblem(t, rec)
		// The session must have survived: the forged logout did nothing.
		if rec := a.do(t, http.MethodGet, "/api/v1/me", "", nil, cookie); rec.Code != http.StatusOK {
			t.Errorf("session was ended by a cross-site request: status = %d", rec.Code)
		}
	})
	t.Run("a POST whose Origin is another host is refused", func(t *testing.T) {
		rec := a.do(t, http.MethodPost, "/auth/dev-login", `{"email":"x@example.org"}`,
			map[string]string{"Origin": "https://attacker.example"})
		if rec.Code != http.StatusForbidden {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusForbidden)
		}
	})
	t.Run("a same-origin POST passes", func(t *testing.T) {
		rec := a.do(t, http.MethodPost, "/auth/logout", "", map[string]string{"Sec-Fetch-Site": "same-origin"}, cookie)
		if rec.Code != http.StatusNoContent {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusNoContent)
		}
	})
	t.Run("a cross-site GET passes, because GET changes nothing", func(t *testing.T) {
		rec := a.do(t, http.MethodGet, "/healthz", "", map[string]string{"Sec-Fetch-Site": "cross-site"})
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
		}
	})
}

// TestEveryRouteRequiresASessionUnlessListedHere is the start of the
// authorization matrix. It walks every registered route and sends a request
// with no session. Anything that does not answer 401 must be on the list
// below, so making a route public is always a deliberate, reviewed change.
func TestEveryRouteRequiresASessionUnlessListedHere(t *testing.T) {
	t.Parallel()
	public := map[string]bool{
		"GET /healthz":                    true,
		"GET /readyz":                     true,
		"GET /api/v1/openapi.yaml":        true,
		"POST /auth/logout":               true,
		"POST /auth/dev-login":            true,
		"POST /api/v1/invitations/lookup": true,
	}

	a := newApp(t, nil)
	routes, ok := a.handler.(chi.Routes)
	if !ok {
		t.Fatalf("router is %T, want something chi can walk", a.handler)
	}

	seen := map[string]bool{}
	err := chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		key := method + " " + route
		seen[key] = true

		// Path parameters are filled with a harmless placeholder.
		path := strings.NewReplacer("{", "", "}", "").Replace(route)
		rec := a.do(t, method, path, "", nil)

		switch {
		case public[key] && rec.Code == http.StatusUnauthorized:
			t.Errorf("%s is listed as public but answered 401", key)
		case !public[key] && rec.Code != http.StatusUnauthorized:
			t.Errorf("%s answered %d without a session; require a session or add it to the public list", key, rec.Code)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk routes: %v", err)
	}

	for key := range public {
		if !seen[key] {
			t.Errorf("public list names %s, which is not a registered route", key)
		}
	}
	if !seen["GET /api/v1/me"] {
		t.Error("GET /api/v1/me is not registered; the walk is not seeing the generated routes")
	}
}

func TestSessionTokensNeverReachTheLog(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)
	cookie := a.signIn(t, "lead@example.org")

	a.do(t, http.MethodGet, "/api/v1/me", "", nil, cookie)
	a.do(t, http.MethodGet, "/api/v1/me?session="+cookie.Value, "", nil, cookie)
	a.do(t, http.MethodPost, "/auth/logout", "", nil, cookie)

	logged := a.logs.String()
	if logged == "" {
		t.Fatal("nothing was logged; the test is not capturing the request log")
	}
	if strings.Contains(logged, cookie.Value) {
		t.Error("a session token appears in the log")
	}
	if strings.Contains(logged, "lead@example.org") {
		t.Error("an email address appears in the log")
	}
}
