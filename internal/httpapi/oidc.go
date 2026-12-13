package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
	"github.com/Jrodd1203/outreach-hq/internal/token"
)

// IdentityProvider signs people in through an external provider.
// *auth.OIDC satisfies it.
type IdentityProvider interface {
	// AuthCodeURL returns where to send the browser to begin signing in.
	AuthCodeURL(state, nonce, codeVerifier string) (string, error)
	// Exchange completes a sign-in and returns who the provider says the
	// person is, having verified everything about the provider's answer.
	Exchange(ctx context.Context, code, codeVerifier, nonce string) (auth.ExternalIdentity, error)
}

const (
	// signInFlowCookie holds one sign-in attempt's secrets while the browser
	// is away at the identity provider.
	signInFlowCookie = "sign_in"
	signInFlowTTL    = 10 * time.Minute

	// signInPage is the frontend route that explains a failed sign-in. It is
	// given a short code, never the provider's own error text.
	signInPage = "/sign-in"
)

// signInFlow is what must survive the round trip to the identity provider.
//
// state ties the provider's answer to this browser. nonce ties the ID token
// to this attempt. verifier is the secret half of PKCE, which ties the
// authorization code to this attempt. None of them is useful to anyone
// without the others and the provider's cooperation, and the cookie that
// carries them is unreadable to scripts and scoped to the sign-in routes.
type signInFlow struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	ReturnTo string `json:"r"`
}

// handleLogin begins signing in: it sends the browser to the identity provider.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	flow := signInFlow{ReturnTo: safeReturnTo(r.URL.Query().Get("return_to"))}
	var err error
	for _, secret := range []*string{&flow.State, &flow.Nonce, &flow.Verifier} {
		if *secret, err = token.New(); err != nil {
			s.handleResponseError(w, r, err)
			return
		}
	}

	authURL, err := s.identityProvider.AuthCodeURL(flow.State, flow.Nonce, flow.Verifier)
	if err != nil {
		// Almost always the provider being unreachable. Say so, and let the
		// person try again, rather than showing a server error.
		s.logSignInFailure(r, "identity provider unavailable", err)
		s.redirectSignInError(w, r, "unavailable")
		return
	}

	encoded, err := json.Marshal(flow)
	if err != nil {
		s.handleResponseError(w, r, err)
		return
	}
	http.SetCookie(w, s.flowCookie(base64.RawURLEncoding.EncodeToString(encoded), int(signInFlowTTL.Seconds())))
	http.Redirect(w, r, authURL, http.StatusFound)
}

// handleCallback completes signing in when the identity provider sends the
// browser back.
//
// This is the one GET route that changes state, because the provider can only
// redirect. It is safe from forgery by construction: it does nothing unless
// the state in the URL matches the one in this browser's cookie, and the code
// it is given is useless without the verifier in that same cookie.
func (s *Server) handleCallback(w http.ResponseWriter, r *http.Request) {
	flow, ok := readSignInFlow(r)
	// An attempt is used once, whatever happens next.
	http.SetCookie(w, s.flowCookie("", -1))
	if !ok {
		// No attempt in progress: the cookie expired, or this URL was opened
		// in a different browser than the one that started signing in.
		s.redirectSignInError(w, r, "expired")
		return
	}

	query := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(flow.State)) != 1 {
		s.redirectSignInError(w, r, "invalid")
		return
	}
	if query.Get("error") != "" {
		// The person declined, or the provider refused. Its description is
		// not shown: it is the provider's text, not ours to vouch for.
		s.redirectSignInError(w, r, "cancelled")
		return
	}
	code := query.Get("code")
	if code == "" {
		s.redirectSignInError(w, r, "invalid")
		return
	}

	identity, err := s.identityProvider.Exchange(r.Context(), code, flow.Verifier, flow.Nonce)
	if err != nil {
		s.logSignInFailure(r, "sign-in could not be completed", err)
		s.redirectSignInError(w, r, "failed")
		return
	}

	session, err := s.auth.SignIn(r.Context(), identity)
	switch {
	case errors.Is(err, auth.ErrInvalidEmail):
		// The provider shared no usable email address for this account.
		s.redirectSignInError(w, r, "no_email")
		return
	case err != nil:
		s.logSignInFailure(r, "sign-in could not be recorded", err)
		s.redirectSignInError(w, r, "failed")
		return
	}

	http.SetCookie(w, s.sessionCookie(session))
	http.Redirect(w, r, flow.ReturnTo, http.StatusFound)
}

// GetSignInOptions tells the sign-in page which ways of signing in exist.
func (s *Server) GetSignInOptions(context.Context, apigen.GetSignInOptionsRequestObject) (apigen.GetSignInOptionsResponseObject, error) {
	return apigen.GetSignInOptions200JSONResponse{
		IdentityProvider: s.identityProvider != nil,
		DevLogin:         s.devLogin,
	}, nil
}

func (s *Server) flowCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:  signInFlowCookie,
		Value: value,
		// Sent only to the sign-in routes, and nowhere else in the application.
		Path:     "/auth",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.secureCookies,
		// Lax, not Strict: the provider's redirect back is a cross-site
		// navigation, and the cookie must come with it.
		SameSite: http.SameSiteLaxMode,
	}
}

func readSignInFlow(r *http.Request) (signInFlow, bool) {
	cookie, err := r.Cookie(signInFlowCookie)
	if err != nil {
		return signInFlow{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return signInFlow{}, false
	}
	var flow signInFlow
	if err := json.Unmarshal(raw, &flow); err != nil {
		return signInFlow{}, false
	}
	if flow.State == "" || flow.Nonce == "" || flow.Verifier == "" {
		return signInFlow{}, false
	}
	// Checked again on the way out: the cookie is not something we signed.
	flow.ReturnTo = safeReturnTo(flow.ReturnTo)
	return flow, true
}

// safeReturnTo returns where to send someone after signing in. Only a path
// within this application is allowed, so the sign-in flow cannot be used to
// bounce people to another site. Anything else becomes the home page.
func safeReturnTo(raw string) string {
	const home = "/"
	if raw == "" || raw[0] != '/' || len(raw) > 2000 {
		return home
	}
	// "//host" and "/\host" are read by browsers as another site.
	if len(raw) > 1 && (raw[1] == '/' || raw[1] == '\\') {
		return home
	}
	if strings.ContainsAny(raw, "\\\r\n\t") {
		return home
	}
	u, err := url.Parse(raw)
	if err != nil || u.IsAbs() || u.Host != "" || u.User != nil {
		return home
	}
	return raw
}

func (s *Server) redirectSignInError(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, signInPage+"?error="+code, http.StatusFound)
}

// logSignInFailure records why a sign-in failed. The error comes from the
// identity provider's libraries and does not contain the authorization code,
// the tokens, or the person's details.
func (s *Server) logSignInFailure(r *http.Request, message string, err error) {
	s.logger.LogAttrs(r.Context(), slog.LevelWarn, message, slog.String("error", err.Error()))
}
