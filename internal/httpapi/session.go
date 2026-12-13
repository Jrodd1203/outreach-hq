package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

// sessionCookieName must match the sessionCookie security scheme in the contract.
const sessionCookieName = "session"

// publicRoutes lists the routes that do not need a session, as "METHOD pattern".
// Every other route requires one, so a route added to the contract is private
// until it is listed here.
//
// Keep this in step with the operations marked `security: []` in
// api/openapi.yaml. A test walks every registered route without a session and
// fails on any that answers and is not on the test's own copy of this list.
var publicRoutes = map[string]bool{
	"GET /healthz":                    true,
	"GET /readyz":                     true,
	"GET /api/v1/openapi.yaml":        true,
	"POST /auth/logout":               true,
	"POST /api/v1/invitations/lookup": true,
}

type identityKey struct{}

// identityFrom returns who the request comes from. It is present for every
// route that is not public.
func identityFrom(ctx context.Context) (auth.Identity, bool) {
	identity, ok := ctx.Value(identityKey{}).(auth.Identity)
	return identity, ok
}

// requireSession rejects requests to non-public routes that do not carry a
// live session, and makes the caller's identity available to the handler.
//
// It runs before the request body or parameters are decoded, so a caller who
// is not signed in learns nothing about how their input would be treated.
func (s *Server) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if publicRoutes[r.Method+" "+chi.RouteContext(r.Context()).RoutePattern()] {
			next.ServeHTTP(w, r)
			return
		}

		cookie, err := r.Cookie(sessionCookieName)
		if err != nil {
			writeProblem(w, http.StatusUnauthorized, "")
			return
		}

		identity, err := s.auth.Authenticate(r.Context(), cookie.Value)
		if errors.Is(err, auth.ErrUnauthenticated) {
			// The browser is holding a cookie that will never work again.
			http.SetCookie(w, s.clearedSessionCookie())
			writeProblem(w, http.StatusUnauthorized, "")
			return
		}
		if err != nil {
			s.handleResponseError(w, r, err)
			return
		}

		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identityKey{}, identity)))
	})
}

// sessionCookie carries a session token to the browser. HttpOnly keeps it
// away from scripts, SameSite=Lax keeps it off cross-site subrequests, and
// Secure keeps it off plain HTTP wherever the app is served over HTTPS.
func (s *Server) sessionCookie(session auth.Session) *http.Cookie {
	return &http.Cookie{
		Name:     sessionCookieName,
		Value:    session.Token,
		Path:     "/",
		Expires:  session.ExpiresAt,
		HttpOnly: true,
		Secure:   s.secureCookies,
		SameSite: http.SameSiteLaxMode,
	}
}

// clearedSessionCookie tells the browser to forget the session cookie.
func (s *Server) clearedSessionCookie() *http.Cookie {
	return &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.secureCookies,
		SameSite: http.SameSiteLaxMode,
	}
}

// Logout ends the current session, if there is one, and clears the cookie.
func (s *Server) Logout(ctx context.Context, request apigen.LogoutRequestObject) (apigen.LogoutResponseObject, error) {
	if request.Params.Session != nil {
		if err := s.auth.EndSession(ctx, *request.Params.Session); err != nil {
			return nil, err
		}
	}
	cleared := s.clearedSessionCookie().String()
	return apigen.Logout204Response{
		Headers: apigen.Logout204ResponseHeaders{SetCookie: &cleared},
	}, nil
}

// GetMe returns the signed-in user's details and memberships.
func (s *Server) GetMe(ctx context.Context, _ apigen.GetMeRequestObject) (apigen.GetMeResponseObject, error) {
	identity, ok := identityFrom(ctx)
	if !ok {
		// requireSession guarantees an identity for this operation.
		return nil, errors.New("GetMe reached without an identity")
	}

	profile, err := s.auth.Profile(ctx, identity.UserID)
	if err != nil {
		return nil, err
	}

	me := apigen.Me{
		User: apigen.User{
			Id:          profile.UserID,
			Email:       profile.Email,
			DisplayName: profile.DisplayName,
		},
		Campaigns: make([]apigen.CampaignMembership, 0, len(profile.Campaigns)),
	}
	if org := profile.Organization; org != nil {
		me.Organization = &apigen.OrganizationMembership{
			Id:      org.OrganizationID,
			Name:    org.Name,
			IsAdmin: org.IsAdmin,
		}
	}
	for _, c := range profile.Campaigns {
		me.Campaigns = append(me.Campaigns, apigen.CampaignMembership{
			Id:       c.CampaignID,
			Name:     c.Name,
			Role:     apigen.CampaignRole(c.Role),
			Archived: c.Archived,
		})
	}
	return apigen.GetMe200JSONResponse(me), nil
}
