package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

const (
	invitationInvalidDetail = "This invitation cannot be used. It may have expired, been cancelled, or already been accepted."
	membershipDeactivated   = "Your membership has been deactivated. Ask a chair or admin to reactivate it."
	invitationWrongAddress  = "This invitation was sent to a different email address than the one you signed in with. Sign in with that address, or ask for an invitation to this one."
)

// problem builds the body of an error response declared in the contract.
// Use writeProblem instead when writing an error directly to the response.
func problem(status int, detail string) apigen.Problem {
	p := apigen.Problem{Type: "about:blank", Title: http.StatusText(status), Status: status}
	if detail != "" {
		p.Detail = &detail
	}
	return p
}

// LookupInvitation describes an invitation to someone who holds its link.
func (s *Server) LookupInvitation(ctx context.Context, request apigen.LookupInvitationRequestObject) (apigen.LookupInvitationResponseObject, error) {
	preview, err := s.campaigns.LookupInvitation(ctx, request.Body.Token)
	if errors.Is(err, campaign.ErrInvitationInvalid) {
		return apigen.LookupInvitation404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: apigen.NotFoundApplicationProblemPlusJSONResponse(
				problem(http.StatusNotFound, invitationInvalidDetail)),
		}, nil
	}
	if err != nil {
		return nil, err
	}

	response := apigen.LookupInvitation200JSONResponse{
		OrganizationName: preview.OrganizationName,
		CampaignName:     preview.CampaignName,
		GrantsAdmin:      preview.GrantsAdmin,
		ExpiresAt:        preview.ExpiresAt,
	}
	if preview.CampaignRole != nil {
		role := apigen.CampaignRole(*preview.CampaignRole)
		response.CampaignRole = &role
	}
	return response, nil
}

// AcceptInvitation gives the signed-in user what an invitation grants.
func (s *Server) AcceptInvitation(ctx context.Context, request apigen.AcceptInvitationRequestObject) (apigen.AcceptInvitationResponseObject, error) {
	caller, err := mustActor(ctx)
	if err != nil {
		return nil, err
	}

	err = s.campaigns.AcceptInvitation(ctx, request.Body.Token, caller.UserID)
	switch {
	case errors.Is(err, campaign.ErrInvitationInvalid):
		return apigen.AcceptInvitation404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: apigen.NotFoundApplicationProblemPlusJSONResponse(
				problem(http.StatusNotFound, invitationInvalidDetail)),
		}, nil
	case errors.Is(err, campaign.ErrInvitationEmailMismatch):
		return apigen.AcceptInvitation403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: apigen.ForbiddenApplicationProblemPlusJSONResponse(
				problem(http.StatusForbidden, invitationWrongAddress)),
		}, nil
	case errors.Is(err, campaign.ErrMembershipDeactivated):
		return apigen.AcceptInvitation409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: apigen.ConflictApplicationProblemPlusJSONResponse(
				problem(http.StatusConflict, membershipDeactivated)),
		}, nil
	case err != nil:
		return nil, err
	}
	return apigen.AcceptInvitation204Response{}, nil
}
