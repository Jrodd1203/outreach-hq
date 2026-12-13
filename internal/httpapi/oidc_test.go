package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

func cookieNamed(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// startSignIn requests /auth/login and returns the flow cookie the browser
// would now hold and the provider URL it would be sent to.
func (a app) startSignIn(t *testing.T, query string) (*http.Cookie, string) {
	t.Helper()
	rec := a.do(t, http.MethodGet, "/auth/login"+query, "", nil)
	if rec.Code != http.StatusFound {
		t.Fatalf("login status = %d, want %d; body: %s", rec.Code, http.StatusFound, rec.Body.String())
	}
	flow := cookieNamed(rec, signInFlowCookie)
	if flow == nil {
		t.Fatal("login set no flow cookie")
	}
	return flow, rec.Header().Get("Location")
}

// callbackPath turns the provider's redirect into the path the browser requests.
func callbackPath(back *url.URL) string {
	return "/auth/callback?" + back.RawQuery
}

// signInThroughProvider runs the whole flow as a browser would and returns
// the final response.
func (a app) signInThroughProvider(t *testing.T, loginQuery string) *httptest.ResponseRecorder {
	t.Helper()
	flow, authURL := a.startSignIn(t, loginQuery)
	back := a.idp.Approve(t, authURL)
	return a.do(t, http.MethodGet, callbackPath(back), "", nil, flow)
}

func TestSignInThroughTheIdentityProvider(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)

	flow, authURL := a.startSignIn(t, "?return_to=/campaigns")

	t.Run("the browser is sent to the provider, holding a short-lived private cookie", func(t *testing.T) {
		if !strings.HasPrefix(authURL, a.idp.Issuer()+"/authorize?") {
			t.Errorf("redirect = %s, want the provider's authorization endpoint", authURL)
		}
		if !flow.HttpOnly || flow.SameSite != http.SameSiteLaxMode || flow.Path != "/auth" {
			t.Errorf("flow cookie = %+v, want HttpOnly, SameSite=Lax, scoped to /auth", flow)
		}
		if flow.MaxAge <= 0 || flow.MaxAge > 600 {
			t.Errorf("flow cookie max age = %d seconds, want up to ten minutes", flow.MaxAge)
		}
	})

	back := a.idp.Approve(t, authURL)
	rec := a.do(t, http.MethodGet, callbackPath(back), "", nil, flow)

	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/campaigns" {
		t.Fatalf("callback = %d to %q, want a redirect to /campaigns; body: %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	session := sessionCookieFrom(rec)
	if session == nil || !session.HttpOnly || session.Value == "" {
		t.Fatalf("callback set no usable session cookie: %+v", session)
	}
	if cleared := cookieNamed(rec, signInFlowCookie); cleared == nil || cleared.MaxAge >= 0 {
		t.Errorf("the flow cookie was not cleared: %+v", cleared)
	}

	t.Run("the session is the person the provider vouched for", func(t *testing.T) {
		me := decode[apigen.Me](t, a.do(t, http.MethodGet, "/api/v1/me", "", nil, session))
		if me.User.Email != "person@example.org" || me.User.DisplayName != "A. Person" {
			t.Errorf("user = %+v, want the provider's user", me.User)
		}
		if me.Organization != nil || len(me.Campaigns) != 0 {
			t.Errorf("me = %+v, want no memberships: signing in grants nothing", me)
		}
		var issuer, subject string
		var verified bool
		if err := a.pool.QueryRow(context.Background(),
			`SELECT oidc_issuer, oidc_subject, email_verified FROM users WHERE email = 'person@example.org'`).
			Scan(&issuer, &subject, &verified); err != nil {
			t.Fatalf("read user: %v", err)
		}
		if issuer != a.idp.Issuer() || subject != "subject-1" || !verified {
			t.Errorf("stored identity = (%q, %q, verified %v), want what the provider asserted", issuer, subject, verified)
		}
	})

	t.Run("the same callback cannot be replayed", func(t *testing.T) {
		replay := a.do(t, http.MethodGet, callbackPath(back), "", nil, flow)
		if sessionCookieFrom(replay) != nil {
			t.Error("a replayed callback produced a second session")
		}
		if loc := replay.Header().Get("Location"); !strings.HasPrefix(loc, signInPage+"?error=") {
			t.Errorf("replay redirected to %q, want the sign-in error page", loc)
		}
	})

	t.Run("signing in again is the same user", func(t *testing.T) {
		again := a.signInThroughProvider(t, "")
		if again.Header().Get("Location") != "/" {
			t.Errorf("redirect = %q, want the home page when no return_to is given", again.Header().Get("Location"))
		}
		var users int
		if err := a.pool.QueryRow(context.Background(), `SELECT count(*) FROM users`).Scan(&users); err != nil {
			t.Fatalf("count users: %v", err)
		}
		if users != 1 {
			t.Errorf("%d users exist after two sign-ins by one person, want 1", users)
		}
	})
}

func TestSignInThenAcceptAnInvitation(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)
	inviteToken := a.bootstrapToken(t) // addressed to admin@example.org

	t.Run("someone whose verified address is not the invited one is refused", func(t *testing.T) {
		// The provider's default user is person@example.org, verified.
		session := sessionCookieFrom(a.signInThroughProvider(t, ""))
		rec := a.do(t, http.MethodPost, "/api/v1/invitations/accept", tokenBody(inviteToken), nil, session)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusForbidden, rec.Body.String())
		}
	})

	t.Run("the invited person signs in and becomes the admin", func(t *testing.T) {
		a.idp.User.Subject, a.idp.User.Email, a.idp.User.Name = "subject-admin", "admin@example.org", "The Admin"
		session := sessionCookieFrom(a.signInThroughProvider(t, "?return_to=/invite"))
		if session == nil {
			t.Fatal("sign-in produced no session")
		}
		rec := a.do(t, http.MethodPost, "/api/v1/invitations/accept", tokenBody(inviteToken), nil, session)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("accept status = %d, want %d; body: %s", rec.Code, http.StatusNoContent, rec.Body.String())
		}
		me := decode[apigen.Me](t, a.do(t, http.MethodGet, "/api/v1/me", "", nil, session))
		if me.Organization == nil || !me.Organization.IsAdmin {
			t.Errorf("organization = %+v, want the admin of the organization", me.Organization)
		}
	})
}

func TestSignInFailuresLeadToTheErrorPageAndNoSession(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		// run drives the flow wrongly and returns the callback's response.
		run       func(t *testing.T, a app) *httptest.ResponseRecorder
		wantError string
	}{
		{"no sign-in was in progress in this browser", func(t *testing.T, a app) *httptest.ResponseRecorder {
			_, authURL := a.startSignIn(t, "")
			return a.do(t, http.MethodGet, callbackPath(a.idp.Approve(t, authURL)), "", nil) // no cookie
		}, "expired"},
		{"the answer belongs to a different sign-in attempt", func(t *testing.T, a app) *httptest.ResponseRecorder {
			flowA, _ := a.startSignIn(t, "")
			_, authURLB := a.startSignIn(t, "")
			return a.do(t, http.MethodGet, callbackPath(a.idp.Approve(t, authURLB)), "", nil, flowA)
		}, "invalid"},
		{"the state was tampered with", func(t *testing.T, a app) *httptest.ResponseRecorder {
			flow, authURL := a.startSignIn(t, "")
			back := a.idp.Approve(t, authURL)
			q := back.Query()
			q.Set("state", q.Get("state")+"x")
			return a.do(t, http.MethodGet, "/auth/callback?"+q.Encode(), "", nil, flow)
		}, "invalid"},
		{"the person declined at the provider", func(t *testing.T, a app) *httptest.ResponseRecorder {
			flow, authURL := a.startSignIn(t, "")
			state := a.idp.Approve(t, authURL).Query().Get("state")
			return a.do(t, http.MethodGet,
				"/auth/callback?error=access_denied&error_description=<script>alert(1)</script>&state="+state, "", nil, flow)
		}, "cancelled"},
		{"the provider sent no code", func(t *testing.T, a app) *httptest.ResponseRecorder {
			flow, authURL := a.startSignIn(t, "")
			state := a.idp.Approve(t, authURL).Query().Get("state")
			return a.do(t, http.MethodGet, "/auth/callback?state="+state, "", nil, flow)
		}, "invalid"},
		{"a made-up code", func(t *testing.T, a app) *httptest.ResponseRecorder {
			flow, authURL := a.startSignIn(t, "")
			state := a.idp.Approve(t, authURL).Query().Get("state")
			return a.do(t, http.MethodGet, "/auth/callback?code=made-up&state="+state, "", nil, flow)
		}, "failed"},
		{"the token is for a different sign-in attempt", func(t *testing.T, a app) *httptest.ResponseRecorder {
			a.idp.WrongNonce = true
			return a.signInThroughProvider(t, "")
		}, "failed"},
		{"the token is for a different application", func(t *testing.T, a app) *httptest.ResponseRecorder {
			a.idp.WrongAudience = true
			return a.signInThroughProvider(t, "")
		}, "failed"},
		{"the token is signed with an unknown key", func(t *testing.T, a app) *httptest.ResponseRecorder {
			a.idp.ForeignKey = true
			return a.signInThroughProvider(t, "")
		}, "failed"},
		{"the account shares no email address", func(t *testing.T, a app) *httptest.ResponseRecorder {
			a.idp.OmitEmail = true
			return a.signInThroughProvider(t, "")
		}, "no_email"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a := newApp(t, nil)
			rec := tt.run(t, a)

			if rec.Code != http.StatusFound {
				t.Fatalf("status = %d, want a redirect; body: %s", rec.Code, rec.Body.String())
			}
			if got, want := rec.Header().Get("Location"), signInPage+"?error="+tt.wantError; got != want {
				t.Errorf("redirect = %q, want %q", got, want)
			}
			if sessionCookieFrom(rec) != nil {
				t.Error("a failed sign-in set a session cookie")
			}
			// Nothing of the provider's own wording, or anything a caller
			// supplied, is reflected back.
			if strings.Contains(rec.Header().Get("Location")+rec.Body.String(), "script") {
				t.Errorf("the response reflects input: %s %s", rec.Header().Get("Location"), rec.Body.String())
			}

			var rows int
			if err := a.pool.QueryRow(context.Background(),
				`SELECT (SELECT count(*) FROM users) + (SELECT count(*) FROM sessions)`).Scan(&rows); err != nil {
				t.Fatalf("count rows: %v", err)
			}
			if rows != 0 {
				t.Errorf("a failed sign-in left %d user or session rows behind", rows)
			}
		})
	}
}

func TestSignInWhenTheProviderIsDown(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)
	a.idp.Stop()

	rec := a.do(t, http.MethodGet, "/auth/login", "", nil)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != signInPage+"?error=unavailable" {
		t.Errorf("login = %d to %q, want a redirect to the error page saying unavailable", rec.Code, rec.Header().Get("Location"))
	}
	if cookieNamed(rec, signInFlowCookie) != nil {
		t.Error("a flow cookie was set although signing in could not begin")
	}
	// The rest of the application is unaffected.
	if rec := a.do(t, http.MethodGet, "/healthz", "", nil); rec.Code != http.StatusOK {
		t.Errorf("healthz status = %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestReturnToStaysWithinTheApplication(t *testing.T) {
	t.Parallel()

	t.Run("the rule", func(t *testing.T) {
		allowed := []string{"/", "/campaigns", "/invite", "/campaigns/123?tab=members", "/a/b/c#section"}
		for _, path := range allowed {
			if got := safeReturnTo(path); got != path {
				t.Errorf("safeReturnTo(%q) = %q, want it kept", path, got)
			}
		}
		refused := []string{
			"",
			"https://evil.example",
			"http://evil.example/campaigns",
			"//evil.example",
			"/\\evil.example",
			"\\\\evil.example",
			"javascript:alert(1)",
			"campaigns", // not absolute
			"/campaigns\r\nSet-Cookie: x=y",
			"/ok\\..\\evil",
			"/" + strings.Repeat("a", 3000),
		}
		for _, path := range refused {
			if got := safeReturnTo(path); got != "/" {
				t.Errorf("safeReturnTo(%q) = %q, want the home page", path, got)
			}
		}
	})

	t.Run("through the whole flow, another site is never the destination", func(t *testing.T) {
		a := newApp(t, nil)
		for _, attempt := range []string{"https://evil.example", "//evil.example", "/\\evil.example"} {
			rec := a.signInThroughProvider(t, "?return_to="+url.QueryEscape(attempt))
			if got := rec.Header().Get("Location"); got != "/" {
				t.Errorf("return_to=%q: redirected to %q, want the home page", attempt, got)
			}
			if sessionCookieFrom(rec) == nil {
				t.Errorf("return_to=%q: sign-in itself should still succeed", attempt)
			}
		}
	})
}

func TestSignInOptions(t *testing.T) {
	t.Parallel()

	t.Run("with an identity provider and dev login", func(t *testing.T) {
		a := newApp(t, nil)
		got := decode[apigen.SignInOptions](t, a.do(t, http.MethodGet, "/api/v1/sign-in-options", "", nil))
		if !got.IdentityProvider || !got.DevLogin {
			t.Errorf("options = %+v, want both available", got)
		}
	})

	t.Run("with neither, the sign-in routes do not exist", func(t *testing.T) {
		a := newApp(t, func(o *Options) { o.IdentityProvider, o.DevLogin = nil, false })
		got := decode[apigen.SignInOptions](t, a.do(t, http.MethodGet, "/api/v1/sign-in-options", "", nil))
		if got.IdentityProvider || got.DevLogin {
			t.Errorf("options = %+v, want neither available", got)
		}
		for _, path := range []string{"/auth/login", "/auth/callback"} {
			if rec := a.do(t, http.MethodGet, path, "", nil); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s status = %d, want %d", path, rec.Code, http.StatusNotFound)
			}
		}
	})
}

func TestSignInSecretsNeverReachTheLog(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)

	flow, authURL := a.startSignIn(t, "")
	back := a.idp.Approve(t, authURL)
	ok := a.do(t, http.MethodGet, callbackPath(back), "", nil, flow)
	session := sessionCookieFrom(ok)

	// And a failure, which is what gets logged in detail.
	a.idp.WrongNonce = true
	a.signInThroughProvider(t, "")

	logged := a.logs.String()
	if !strings.Contains(logged, "sign-in could not be completed") {
		t.Fatalf("the failed sign-in was not logged: %s", logged)
	}
	authQuery, _ := url.Parse(authURL)
	for name, secret := range map[string]string{
		"authorization code": back.Query().Get("code"),
		"state":              back.Query().Get("state"),
		"nonce":              authQuery.Query().Get("nonce"),
		"flow cookie":        flow.Value,
		"session token":      session.Value,
		"client secret":      a.idp.ClientSecret,
		"email address":      "person@example.org",
	} {
		if secret == "" {
			t.Fatalf("test setup: no %s to look for", name)
		}
		if strings.Contains(logged, secret) {
			t.Errorf("the %s appears in the log", name)
		}
	}
}
