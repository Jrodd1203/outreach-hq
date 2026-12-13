package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

// sessionCookieName must match the sessionCookie security scheme in the contract.
const sessionCookieName = "session"

// publicOperations lists the operations that do not need a session, by the
// name the generated code gives them. Every other operation requires one, so
// an operation added to the contract is private until it is listed here.
//
// Keep this in step with the operations marked `security: []` in
// api/openapi.yaml. A test fails if a route answers without a session and is
// not on the test's own list.
var publicOperations = map[string]bool{
	"GetHealthz":     true,
	"GetReadyz":      true,
	"GetOpenAPISpec": true,
	"Logout":         true,
}

type identityKey struct{}

// identityFrom returns who the request comes from. It is present for every
// operation that is not public.
func identityFrom(ctx context.Context) (auth.Identity, bool) {
	identity, ok := ctx.Value(identityKey{}).(auth.Identity)
	return identity, ok
}

// requireSession rejects requests to non-public operations that do not carry
// a live session, and makes the caller's identity available to the handler.
func (s *Server) requireSession(next apigen.StrictHandlerFunc, operationID string) apigen.StrictHandlerFunc {
	if publicOperations[operationID] {
		return next
	}
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, request any) (any, error) {
		cookie, err := r.Cookie(sessionCookieName)
		if err != nil {
			writeProblem(w, http.StatusUnauthorized, "")
			return nil, nil
		}

		identity, err := s.auth.Authenticate(ctx, cookie.Value)
		if errors.Is(err, auth.ErrUnauthenticated) {
			// The browser is holding a cookie that will never work again.
			http.SetCookie(w, s.clearedSessionCookie())
			writeProblem(w, http.StatusUnauthorized, "")
			return nil, nil
		}
		if err != nil {
			return nil, err
		}

		return next(context.WithValue(ctx, identityKey{}, identity), w, r, request)
	}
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
