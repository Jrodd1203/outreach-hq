package auth_test

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"
	"testing"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
	"github.com/Jrodd1203/outreach-hq/internal/auth/oidctest"
)

const redirectURL = "https://outreach.example.org/auth/callback"

func newOIDC(p *oidctest.Provider) *auth.OIDC {
	return auth.NewOIDC(auth.OIDCConfig{
		IssuerURL:    p.Issuer(),
		ClientID:     p.ClientID,
		ClientSecret: p.ClientSecret,
		RedirectURL:  redirectURL,
	})
}

// attempt is one sign-in attempt's secrets, as an application would hold them.
type attempt struct{ state, nonce, verifier string }

var firstAttempt = attempt{
	state:    "state-0000000000000000000000000000000000000",
	nonce:    "nonce-0000000000000000000000000000000000000",
	verifier: "verifier-0000000000000000000000000000000000",
}

// begin starts a sign-in and has the person approve it at the provider. It
// returns the authorization code the provider sent back.
func begin(t *testing.T, client *auth.OIDC, p *oidctest.Provider, a attempt) string {
	t.Helper()
	authURL, err := client.AuthCodeURL(a.state, a.nonce, a.verifier)
	if err != nil {
		t.Fatalf("AuthCodeURL() error = %v", err)
	}
	back := p.Approve(t, authURL)
	if got := back.Query().Get("state"); got != a.state {
		t.Fatalf("provider returned state %q, want %q", got, a.state)
	}
	return back.Query().Get("code")
}

func TestOIDCSignInEndToEnd(t *testing.T) {
	t.Parallel()
	p := oidctest.New(t)
	client := newOIDC(p)

	authURL, err := client.AuthCodeURL(firstAttempt.state, firstAttempt.nonce, firstAttempt.verifier)
	if err != nil {
		t.Fatalf("AuthCodeURL() error = %v", err)
	}
	t.Run("the browser is sent to the provider with what the flow requires", func(t *testing.T) {
		u, err := url.Parse(authURL)
		if err != nil {
			t.Fatalf("parse authorization URL: %v", err)
		}
		if !strings.HasPrefix(authURL, p.Issuer()+"/authorize?") {
			t.Errorf("authorization URL = %s, want the provider's endpoint", authURL)
		}
		q := u.Query()
		for name, want := range map[string]string{
			"client_id":             p.ClientID,
			"redirect_uri":          redirectURL,
			"response_type":         "code",
			"state":                 firstAttempt.state,
			"nonce":                 firstAttempt.nonce,
			"code_challenge_method": "S256",
		} {
			if got := q.Get(name); got != want {
				t.Errorf("%s = %q, want %q", name, got, want)
			}
		}
		if scope := q.Get("scope"); !strings.Contains(scope, "openid") || !strings.Contains(scope, "email") {
			t.Errorf("scope = %q, want openid and email", scope)
		}
		// The verifier is the secret half of PKCE and must never be sent here.
		if strings.Contains(authURL, firstAttempt.verifier) || q.Get("code_challenge") == "" {
			t.Errorf("authorization URL must carry a challenge and never the verifier: %s", authURL)
		}
		if strings.Contains(authURL, p.ClientSecret) {
			t.Error("the client secret appears in the authorization URL")
		}
	})

	code := p.Approve(t, authURL).Query().Get("code")
	identity, err := client.Exchange(context.Background(), code, firstAttempt.verifier, firstAttempt.nonce)
	if err != nil {
		t.Fatalf("Exchange() error = %v", err)
	}
	want := auth.ExternalIdentity{
		Issuer: p.Issuer(), Subject: "subject-1",
		Email: "person@example.org", EmailVerified: true, DisplayName: "A. Person",
	}
	if identity != want {
		t.Errorf("identity = %+v, want %+v", identity, want)
	}

	t.Run("an authorization code works only once", func(t *testing.T) {
		if _, err := client.Exchange(context.Background(), code, firstAttempt.verifier, firstAttempt.nonce); err == nil {
			t.Error("Exchange() with a used code succeeded")
		}
	})
}

func TestOIDCRefusesWhatItShould(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// break makes the provider or the attempt wrong in one way.
		breakIt func(p *oidctest.Provider, a *attempt)
		wantErr error // nil means any error will do
	}{
		{"a token for a different sign-in attempt", func(p *oidctest.Provider, _ *attempt) { p.WrongNonce = true }, auth.ErrNonceMismatch},
		{"the nonce of a different attempt presented at exchange", func(_ *oidctest.Provider, a *attempt) { a.nonce = "another-nonce" }, auth.ErrNonceMismatch},
		{"a token issued for a different application", func(p *oidctest.Provider, _ *attempt) { p.WrongAudience = true }, nil},
		{"a token from a different issuer", func(p *oidctest.Provider, _ *attempt) { p.WrongIssuer = true }, nil},
		{"an expired token", func(p *oidctest.Provider, _ *attempt) { p.Expired = true }, nil},
		{"a token signed with a key the provider does not publish", func(p *oidctest.Provider, _ *attempt) { p.ForeignKey = true }, nil},
		{"a response with no id token", func(p *oidctest.Provider, _ *attempt) { p.OmitIDToken = true }, nil},
		{"the wrong PKCE verifier", func(_ *oidctest.Provider, a *attempt) { a.verifier = "a-verifier-from-somewhere-else-000000000000" }, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := oidctest.New(t)
			client := newOIDC(p)
			code := begin(t, client, p, firstAttempt)

			broken := firstAttempt
			tt.breakIt(p, &broken)
			identity, err := client.Exchange(context.Background(), code, broken.verifier, broken.nonce)
			if err == nil {
				t.Fatalf("Exchange() = %+v, nil; want an error", identity)
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Errorf("Exchange() error = %v, want %v", err, tt.wantErr)
			}
			if identity != (auth.ExternalIdentity{}) {
				t.Errorf("Exchange() returned identity %+v alongside an error", identity)
			}
		})
	}

	t.Run("the wrong client secret", func(t *testing.T) {
		t.Parallel()
		p := oidctest.New(t)
		code := begin(t, newOIDC(p), p, firstAttempt)

		impostor := auth.NewOIDC(auth.OIDCConfig{
			IssuerURL: p.Issuer(), ClientID: p.ClientID, ClientSecret: "not-the-secret", RedirectURL: redirectURL,
		})
		if _, err := impostor.Exchange(context.Background(), code, firstAttempt.verifier, firstAttempt.nonce); err == nil {
			t.Error("Exchange() with the wrong client secret succeeded")
		}
	})

	t.Run("a code that was never issued", func(t *testing.T) {
		t.Parallel()
		p := oidctest.New(t)
		if _, err := newOIDC(p).Exchange(context.Background(), "made-up-code", firstAttempt.verifier, firstAttempt.nonce); err == nil {
			t.Error("Exchange() with a made-up code succeeded")
		}
	})
}

func TestOIDCEmailVerification(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		setup    func(p *oidctest.Provider)
		verified bool
		email    string
	}{
		{"verified", func(p *oidctest.Provider) {}, true, "person@example.org"},
		{"not verified", func(p *oidctest.Provider) { p.User.EmailVerified = false }, false, "person@example.org"},
		{"verified, sent as the string \"true\"", func(p *oidctest.Provider) { p.EmailVerifiedAsString = true }, true, "person@example.org"},
		{"not verified, sent as the string \"false\"", func(p *oidctest.Provider) {
			p.EmailVerifiedAsString, p.User.EmailVerified = true, false
		}, false, "person@example.org"},
		{"no email claim at all", func(p *oidctest.Provider) { p.OmitEmail = true }, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := oidctest.New(t)
			tt.setup(p)
			client := newOIDC(p)
			code := begin(t, client, p, firstAttempt)

			identity, err := client.Exchange(context.Background(), code, firstAttempt.verifier, firstAttempt.nonce)
			if err != nil {
				t.Fatalf("Exchange() error = %v", err)
			}
			if identity.EmailVerified != tt.verified || identity.Email != tt.email {
				t.Errorf("identity = %+v, want email %q, verified %v", identity, tt.email, tt.verified)
			}
		})
	}
}

func TestOIDCStartsWithoutTheProviderAndReportsWhenItIsDown(t *testing.T) {
	t.Parallel()
	p := oidctest.New(t)
	// Creating the client makes no network call, so this cannot fail.
	client := newOIDC(p)
	p.Stop()

	if _, err := client.AuthCodeURL(firstAttempt.state, firstAttempt.nonce, firstAttempt.verifier); err == nil {
		t.Error("AuthCodeURL() succeeded with the provider down")
	}
	if _, err := client.Exchange(context.Background(), "code", firstAttempt.verifier, firstAttempt.nonce); err == nil {
		t.Error("Exchange() succeeded with the provider down")
	}
}

func TestOIDCRecoversOnceTheProviderIsReachable(t *testing.T) {
	t.Parallel()

	// Reserve an address, then leave nothing listening on it.
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve an address: %v", err)
	}
	address := reserved.Addr().String()
	reserved.Close()

	client := auth.NewOIDC(auth.OIDCConfig{
		IssuerURL: "http://" + address, ClientID: "test-client", ClientSecret: "test-secret", RedirectURL: redirectURL,
	})
	for range 2 {
		if _, err := client.AuthCodeURL(firstAttempt.state, firstAttempt.nonce, firstAttempt.verifier); err == nil {
			t.Fatal("AuthCodeURL() succeeded with nothing listening")
		}
	}

	// The provider comes up at that address. The same client, which has
	// already failed twice, must now work: a failure is not remembered.
	listener, err := net.Listen("tcp", address)
	if err != nil {
		t.Skipf("could not listen on the reserved address again: %v", err)
	}
	p := oidctest.NewOnListener(t, listener)

	code := begin(t, client, p, firstAttempt)
	identity, err := client.Exchange(context.Background(), code, firstAttempt.verifier, firstAttempt.nonce)
	if err != nil {
		t.Fatalf("Exchange() error = %v, want the client to have recovered", err)
	}
	if identity.Subject != "subject-1" {
		t.Errorf("identity = %+v, want the provider's user", identity)
	}
}
