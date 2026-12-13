package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// oidcHTTPTimeout bounds every call to the identity provider: discovery, the
// code exchange, and fetching signing keys.
const oidcHTTPTimeout = 10 * time.Second

// ErrNonceMismatch means the ID token was not issued for this sign-in
// attempt. It is how a replayed or substituted token is caught.
var ErrNonceMismatch = errors.New("id token nonce does not match the sign-in attempt")

// OIDCConfig identifies this application to an OpenID Connect provider.
type OIDCConfig struct {
	// IssuerURL is the provider, such as https://accounts.google.com. Its
	// endpoints are found through OpenID Connect discovery.
	IssuerURL    string
	ClientID     string
	ClientSecret string
	// RedirectURL is where the provider sends the browser back to. It must
	// be registered with the provider exactly as written.
	RedirectURL string
}

// OIDC signs people in through an OpenID Connect provider using the
// authorization code flow with PKCE.
//
// It contacts the provider lazily, on first use, and retries if that fails.
// The application therefore starts even when the provider is unreachable,
// and sign-in begins working as soon as the provider is back.
type OIDC struct {
	cfg  OIDCConfig
	http *http.Client

	mu       sync.Mutex
	provider *oidc.Provider
}

// NewOIDC returns a client for the configured provider. It makes no network call.
func NewOIDC(cfg OIDCConfig) *OIDC {
	return &OIDC{cfg: cfg, http: &http.Client{Timeout: oidcHTTPTimeout}}
}

// discover returns the provider's metadata, fetching it the first time.
func (o *OIDC) discover() (*oidc.Provider, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.provider != nil {
		return o.provider, nil
	}

	// The provider keeps this context to fetch signing keys later, long
	// after the request that triggered discovery has finished. So it must
	// not be a request's context. The HTTP client's timeout bounds each call.
	ctx := oidc.ClientContext(context.Background(), o.http)
	provider, err := oidc.NewProvider(ctx, o.cfg.IssuerURL)
	if err != nil {
		return nil, fmt.Errorf("discover identity provider: %w", err)
	}
	o.provider = provider
	return provider, nil
}

func (o *OIDC) oauthConfig(provider *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     o.cfg.ClientID,
		ClientSecret: o.cfg.ClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  o.cfg.RedirectURL,
		Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
	}
}

// AuthCodeURL returns where to send the browser to begin signing in.
//
// state, nonce, and codeVerifier must be fresh random values for each
// attempt, kept by the caller and presented again to Exchange. Between them
// they tie the provider's answer to this browser and this attempt.
func (o *OIDC) AuthCodeURL(state, nonce, codeVerifier string) (string, error) {
	provider, err := o.discover()
	if err != nil {
		return "", err
	}
	return o.oauthConfig(provider).AuthCodeURL(state,
		oidc.Nonce(nonce),
		oauth2.S256ChallengeOption(codeVerifier),
	), nil
}

// Exchange completes a sign-in: it trades the authorization code for an ID
// token, verifies the token, and returns who the provider says the person is.
//
// The token's signature, issuer, audience, and expiry are verified, and its
// nonce must be the one given to AuthCodeURL for this attempt.
func (o *OIDC) Exchange(ctx context.Context, code, codeVerifier, nonce string) (ExternalIdentity, error) {
	provider, err := o.discover()
	if err != nil {
		return ExternalIdentity{}, err
	}
	ctx = oidc.ClientContext(ctx, o.http)

	tokens, err := o.oauthConfig(provider).Exchange(ctx, code, oauth2.VerifierOption(codeVerifier))
	if err != nil {
		return ExternalIdentity{}, fmt.Errorf("exchange authorization code: %w", err)
	}
	rawIDToken, ok := tokens.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return ExternalIdentity{}, errors.New("identity provider returned no id token")
	}

	idToken, err := provider.Verifier(&oidc.Config{ClientID: o.cfg.ClientID}).Verify(ctx, rawIDToken)
	if err != nil {
		return ExternalIdentity{}, fmt.Errorf("verify id token: %w", err)
	}
	if idToken.Nonce != nonce {
		return ExternalIdentity{}, ErrNonceMismatch
	}

	var claims struct {
		Email         string       `json:"email"`
		EmailVerified flexibleBool `json:"email_verified"`
		Name          string       `json:"name"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return ExternalIdentity{}, fmt.Errorf("read id token claims: %w", err)
	}

	return ExternalIdentity{
		Issuer:        idToken.Issuer,
		Subject:       idToken.Subject,
		Email:         claims.Email,
		EmailVerified: bool(claims.EmailVerified),
		DisplayName:   claims.Name,
	}, nil
}

// flexibleBool reads a claim that should be a JSON boolean but that some
// providers send as the string "true" or "false". Anything else is false:
// an address is treated as verified only when the provider clearly says so.
type flexibleBool bool

func (b *flexibleBool) UnmarshalJSON(data []byte) error {
	var asBool bool
	if err := json.Unmarshal(data, &asBool); err == nil {
		*b = flexibleBool(asBool)
		return nil
	}
	var asString string
	if err := json.Unmarshal(data, &asString); err == nil {
		*b = asString == "true"
		return nil
	}
	*b = false
	return nil
}
