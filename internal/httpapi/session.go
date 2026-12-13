package httpapi

import (
	"context"
	"net/http"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

// sessionCookieName must match the sessionCookie security scheme in the contract.
const sessionCookieName = "session"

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
	caller, err := mustActor(ctx)
	if err != nil {
		return nil, err
	}

	profile, err := s.auth.Profile(ctx, caller.UserID)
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
