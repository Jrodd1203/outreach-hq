package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
)

// requirement is what a caller needs in order to use a route.
type requirement int

const (
	// public routes need nothing, not even a session.
	public requirement = iota + 1
	// signedIn routes need a session and nothing more. Their handlers return
	// only what belongs to the caller.
	signedIn
	// organizationAdmin routes need an active admin of the organization.
	organizationAdmin
	// campaignLead routes need any active member of the campaign in the path.
	campaignLead
	// campaignChair routes need a chair of the campaign in the path, or an
	// organization admin.
	campaignChair
)

// routePolicy says what every route requires, keyed by "METHOD pattern".
//
// This table is the authorization policy. A route that is missing from it is
// refused for everyone, so forgetting to add one fails closed, and a test
// fails until the route is listed both here and in the test's own table.
//
// Routes that are public here are marked `security: []` in api/openapi.yaml.
var routePolicy = map[string]requirement{
	"GET /healthz":             public,
	"GET /readyz":              public,
	"GET /api/v1/openapi.yaml": public,

	"GET /api/v1/sign-in-options": public,
	"GET /auth/login":             public, // registered only with an identity provider
	"GET /auth/callback":          public, // registered only with an identity provider
	"POST /auth/logout":           public,
	"POST /auth/dev-login":        public, // registered only in development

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

	// Leads get a reduced view of the member list; the handler picks the view.
	"GET /api/v1/campaigns/{campaign_id}/members":             campaignLead,
	"PATCH /api/v1/campaigns/{campaign_id}/members/{user_id}": campaignChair,

	"POST /api/v1/campaigns/{campaign_id}/members/{user_id}/aliases":              campaignChair,
	"DELETE /api/v1/campaigns/{campaign_id}/members/{user_id}/aliases/{alias_id}": campaignChair,
}

// campaignIDParam is the path parameter that names the campaign on every
// campaign-scoped route.
const campaignIDParam = "campaign_id"

// actor is who a request comes from and what they may do. Handlers read it
// from the context; they never work out permissions themselves.
type actor struct {
	UserID uuid.UUID
	// OrganizationID is set for organizationAdmin and campaign routes.
	OrganizationID uuid.UUID
	// Campaign is set for campaign routes.
	Campaign *auth.CampaignAccess
}

type actorKey struct{}

// actorFrom returns the caller. It is present for every route that is not public.
func actorFrom(ctx context.Context) (actor, bool) {
	a, ok := ctx.Value(actorKey{}).(actor)
	return a, ok
}

// mustActor is for handlers on routes whose policy guarantees a caller.
func mustActor(ctx context.Context) (actor, error) {
	a, ok := actorFrom(ctx)
	if !ok {
		return actor{}, errors.New("handler reached without an authorized caller")
	}
	return a, nil
}

// authorize enforces routePolicy. It is the only place that decides whether
// a request may proceed.
//
// It runs before the router dispatches, so nothing about the request has been
// decoded yet: a caller who is not allowed gets the same answer whether or
// not the rest of their request was well formed.
func (s *Server) authorize(routes chi.Routes) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Ask the router which route this request will reach. The real
			// routing happens after this middleware.
			match := chi.NewRouteContext()
			if !routes.Match(match, r.Method, r.URL.Path) {
				// No such route, or wrong method: let the router answer 404 or 405.
				next.ServeHTTP(w, r)
				return
			}

			required, known := routePolicy[r.Method+" "+match.RoutePattern()]
			if !known {
				s.handleResponseError(w, r, errors.New("route has no entry in routePolicy: "+r.Method+" "+match.RoutePattern()))
				return
			}
			if required == public {
				next.ServeHTTP(w, r)
				return
			}

			identity, ok := s.authenticate(w, r)
			if !ok {
				return
			}
			caller := actor{UserID: identity.UserID}

			switch required {
			case signedIn:
				// Nothing more to check.

			case organizationAdmin:
				organizationID, err := s.auth.AdminOrganization(r.Context(), identity.UserID)
				if errors.Is(err, auth.ErrNoAccess) {
					writeProblem(w, http.StatusForbidden, "Only an organization admin can do this.")
					return
				}
				if err != nil {
					s.handleResponseError(w, r, err)
					return
				}
				caller.OrganizationID = organizationID

			case campaignLead, campaignChair:
				access, ok := s.campaignAccess(w, r, identity, match.URLParam(campaignIDParam))
				if !ok {
					return
				}
				if required == campaignChair && access.Level < auth.LevelChair {
					writeProblem(w, http.StatusForbidden, "Only a chair of this campaign can do this.")
					return
				}
				caller.OrganizationID = access.OrganizationID
				caller.Campaign = &access

			default:
				s.handleResponseError(w, r, errors.New("routePolicy holds an unknown requirement"))
				return
			}

			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), actorKey{}, caller)))
		})
	}
}

// authenticate identifies the caller from the session cookie, or answers 401.
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (auth.Identity, bool) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		writeProblem(w, http.StatusUnauthorized, "")
		return auth.Identity{}, false
	}

	identity, err := s.auth.Authenticate(r.Context(), cookie.Value)
	if errors.Is(err, auth.ErrUnauthenticated) {
		// The browser is holding a cookie that will never work again.
		http.SetCookie(w, s.clearedSessionCookie())
		writeProblem(w, http.StatusUnauthorized, "")
		return auth.Identity{}, false
	}
	if err != nil {
		s.handleResponseError(w, r, err)
		return auth.Identity{}, false
	}
	return identity, true
}

// campaignAccess resolves the caller's standing in the campaign named in the
// path, or answers 404. A campaign the caller has no place in, a campaign
// that does not exist, and an ID that is not an ID all look the same, so the
// existence of other people's campaigns is never revealed.
func (s *Server) campaignAccess(w http.ResponseWriter, r *http.Request, identity auth.Identity, rawID string) (auth.CampaignAccess, bool) {
	campaignID, err := uuid.Parse(rawID)
	if err != nil {
		writeProblem(w, http.StatusNotFound, "")
		return auth.CampaignAccess{}, false
	}

	access, err := s.auth.CampaignAccess(r.Context(), identity.UserID, campaignID)
	if errors.Is(err, auth.ErrNoAccess) {
		writeProblem(w, http.StatusNotFound, "")
		return auth.CampaignAccess{}, false
	}
	if err != nil {
		s.handleResponseError(w, r, err)
		return auth.CampaignAccess{}, false
	}
	return access, true
}
