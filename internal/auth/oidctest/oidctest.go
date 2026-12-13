// Package oidctest is a small OpenID Connect provider for tests.
//
// It implements just enough of a real provider to exercise the whole
// authorization code flow: discovery, an authorization endpoint, a token
// endpoint that checks the client secret, the redirect URI, and the PKCE
// verifier, and ID tokens signed with a real key. Tests can also make it
// misbehave, to check that a client refuses what it should.
package oidctest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

const keyID = "test-key"

// The signing key is generated once and shared: generating RSA keys is slow.
var (
	keyOnce    sync.Once
	signingKey *rsa.PrivateKey
)

func key(t testing.TB) *rsa.PrivateKey {
	t.Helper()
	keyOnce.Do(func() {
		var err error
		if signingKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			t.Fatalf("generate signing key: %v", err)
		}
	})
	return signingKey
}

// User is who the provider says has signed in.
type User struct {
	Subject string
	Email   string
	// EmailVerified is sent as given. Set EmailVerifiedAsString to send the
	// string form some providers use.
	EmailVerified bool
	Name          string
}

// Provider is a running fake identity provider.
type Provider struct {
	server *httptest.Server
	key    *rsa.PrivateKey

	// ClientID and ClientSecret are what the token endpoint requires.
	ClientID     string
	ClientSecret string

	mu sync.Mutex
	// User is returned for the next sign-in.
	User User
	// The fields below make the provider misbehave.
	EmailVerifiedAsString bool // send email_verified as "true"/"false"
	OmitEmail             bool // leave the email claim out
	WrongNonce            bool // put a different nonce in the ID token
	WrongAudience         bool // issue the ID token for another client
	Expired               bool // issue an already expired ID token
	WrongIssuer           bool // claim a different issuer in the ID token
	ForeignKey            bool // sign the ID token with a key the provider does not publish
	OmitIDToken           bool // return a token response with no id_token

	pending map[string]authorization // by authorization code
}

type authorization struct {
	nonce         string
	codeChallenge string
	redirectURI   string
}

// New starts a provider. It is shut down when the test finishes.
func New(t testing.TB) *Provider {
	t.Helper()
	return start(t, nil)
}

// NewOnListener starts a provider on a listener the test already holds, so
// the provider appears at an address chosen in advance. It lets a test point
// a client at an address first and bring the provider up there later.
func NewOnListener(t testing.TB, listener net.Listener) *Provider {
	t.Helper()
	return start(t, listener)
}

func start(t testing.TB, listener net.Listener) *Provider {
	t.Helper()
	p := &Provider{
		key:          key(t),
		ClientID:     "test-client",
		ClientSecret: "test-secret",
		User: User{
			Subject:       "subject-1",
			Email:         "person@example.org",
			EmailVerified: true,
			Name:          "A. Person",
		},
		pending: map[string]authorization{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /keys", p.keys)
	mux.HandleFunc("GET /authorize", p.authorize)
	mux.HandleFunc("POST /token", p.token)
	p.server = httptest.NewUnstartedServer(mux)
	if listener != nil {
		p.server.Listener.Close()
		p.server.Listener = listener
	}
	p.server.Start()
	t.Cleanup(p.server.Close)
	return p
}

// Issuer is the provider's issuer URL.
func (p *Provider) Issuer() string { return p.server.URL }

// Stop shuts the provider down, to simulate an outage.
func (p *Provider) Stop() { p.server.Close() }

// Approve plays the part of the person at the provider's sign-in page. Given
// the URL an application redirected the browser to, it returns the URL the
// provider redirects the browser back to, carrying the code and the state.
func (p *Provider) Approve(t testing.TB, authURL string) *url.URL {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Get(authURL)
	if err != nil {
		t.Fatalf("visit authorization URL: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authorization endpoint answered %d, want a redirect", resp.StatusCode)
	}
	back, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("parse redirect back to the application: %v", err)
	}
	return back
}

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                p.server.URL,
		"authorization_endpoint":                p.server.URL + "/authorize",
		"token_endpoint":                        p.server.URL + "/token",
		"jwks_uri":                              p.server.URL + "/keys",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

func (p *Provider) keys(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
		Key: &p.key.PublicKey, KeyID: keyID, Algorithm: string(jose.RS256), Use: "sig",
	}}})
}

func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch {
	case q.Get("client_id") != p.ClientID:
		http.Error(w, "unknown client", http.StatusBadRequest)
		return
	case q.Get("response_type") != "code":
		http.Error(w, "unsupported response type", http.StatusBadRequest)
		return
	case q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "":
		http.Error(w, "PKCE with S256 is required", http.StatusBadRequest)
		return
	case q.Get("state") == "" || q.Get("nonce") == "":
		http.Error(w, "state and nonce are required", http.StatusBadRequest)
		return
	}

	code := randomString()
	p.mu.Lock()
	p.pending[code] = authorization{
		nonce:         q.Get("nonce"),
		codeChallenge: q.Get("code_challenge"),
		redirectURI:   q.Get("redirect_uri"),
	}
	p.mu.Unlock()

	back, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	values := back.Query()
	values.Set("code", code)
	values.Set("state", q.Get("state"))
	back.RawQuery = values.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		tokenError(w, "invalid_request")
		return
	}
	clientID, clientSecret, basic := r.BasicAuth()
	if !basic {
		clientID, clientSecret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id, err := url.QueryUnescape(clientID); err == nil {
		clientID = id
	}
	if secret, err := url.QueryUnescape(clientSecret); err == nil {
		clientSecret = secret
	}
	if clientID != p.ClientID || clientSecret != p.ClientSecret {
		w.Header().Set("WWW-Authenticate", `Basic realm="token"`)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	code := r.PostForm.Get("code")
	granted, ok := p.pending[code]
	// A code works once, whether or not the exchange succeeds.
	delete(p.pending, code)
	challenge := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	switch {
	case !ok:
		tokenError(w, "invalid_grant")
		return
	case r.PostForm.Get("grant_type") != "authorization_code":
		tokenError(w, "unsupported_grant_type")
		return
	case r.PostForm.Get("redirect_uri") != granted.redirectURI:
		tokenError(w, "invalid_grant")
		return
	case base64.RawURLEncoding.EncodeToString(challenge[:]) != granted.codeChallenge:
		tokenError(w, "invalid_grant")
		return
	}

	response := map[string]any{"access_token": randomString(), "token_type": "Bearer", "expires_in": 3600}
	if !p.OmitIDToken {
		idToken, err := p.idToken(granted.nonce)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		response["id_token"] = idToken
	}
	writeJSON(w, http.StatusOK, response)
}

// idToken builds and signs an ID token. The caller holds p.mu.
func (p *Provider) idToken(nonce string) (string, error) {
	now := time.Now()
	claims := map[string]any{
		"iss":   p.server.URL,
		"sub":   p.User.Subject,
		"aud":   p.ClientID,
		"iat":   now.Unix(),
		"exp":   now.Add(5 * time.Minute).Unix(),
		"nonce": nonce,
		"name":  p.User.Name,
	}
	if !p.OmitEmail {
		claims["email"] = p.User.Email
		claims["email_verified"] = p.User.EmailVerified
		if p.EmailVerifiedAsString {
			claims["email_verified"] = fmt.Sprint(p.User.EmailVerified)
		}
	}
	if p.WrongNonce {
		claims["nonce"] = "a-nonce-from-some-other-sign-in"
	}
	if p.WrongAudience {
		claims["aud"] = "some-other-client"
	}
	if p.WrongIssuer {
		claims["iss"] = "https://another-issuer.example"
	}
	if p.Expired {
		claims["iat"] = now.Add(-2 * time.Hour).Unix()
		claims["exp"] = now.Add(-time.Hour).Unix()
	}

	signWith := p.key
	if p.ForeignKey {
		var err error
		if signWith, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			return "", err
		}
	}
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: signWith, KeyID: keyID}},
		(&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		return "", err
	}
	return jwt.Signed(signer).Claims(claims).Serialize()
}

func tokenError(w http.ResponseWriter, code string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": code})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func randomString() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
