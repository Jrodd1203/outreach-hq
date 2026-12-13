package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
	"github.com/Jrodd1203/outreach-hq/internal/campaign"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

// mustCampaignActor is for handlers on campaign routes, whose policy
// guarantees the caller's access to the campaign in the path.
func mustCampaignActor(ctx context.Context) (actor, error) {
	caller, err := mustActor(ctx)
	if err != nil {
		return actor{}, err
	}
	if caller.Campaign == nil {
		return actor{}, errors.New("campaign handler reached without campaign access")
	}
	return caller, nil
}

// manager describes the caller to the campaign service. It is only meaningful
// for a caller that came from mustCampaignActor.
func (a actor) manager() campaign.Manager {
	return campaign.Manager{
		UserID:         a.UserID,
		OrganizationID: a.OrganizationID,
		CampaignID:     a.Campaign.CampaignID,
		Admin:          a.Campaign.Level == auth.LevelAdmin,
	}
}

// ListCampaignInvitations returns the campaign's invitations.
func (s *Server) ListCampaignInvitations(ctx context.Context, _ apigen.ListCampaignInvitationsRequestObject) (apigen.ListCampaignInvitationsResponseObject, error) {
	caller, err := mustCampaignActor(ctx)
	if err != nil {
		return nil, err
	}

	invitations, err := s.campaigns.ListCampaignInvitations(ctx, caller.Campaign.CampaignID)
	if err != nil {
		return nil, err
	}

	response := apigen.ListCampaignInvitations200JSONResponse{
		Invitations: make([]apigen.CampaignInvitation, 0, len(invitations)),
	}
	for _, invitation := range invitations {
		response.Invitations = append(response.Invitations, campaignInvitationResponse(invitation))
	}
	return response, nil
}

// CreateCampaignInvitation invites someone and returns the link to give them.
func (s *Server) CreateCampaignInvitation(ctx context.Context, request apigen.CreateCampaignInvitationRequestObject) (apigen.CreateCampaignInvitationResponseObject, error) {
	caller, err := mustCampaignActor(ctx)
	if err != nil {
		return nil, err
	}

	created, err := s.campaigns.InviteToCampaign(ctx, caller.manager(), request.Body.Email, string(request.Body.Role))
	var invalid *campaign.ValidationError
	if errors.As(err, &invalid) {
		return apigen.CreateCampaignInvitation422ApplicationProblemPlusJSONResponse{
			UnprocessableEntityApplicationProblemPlusJSONResponse: apigen.UnprocessableEntityApplicationProblemPlusJSONResponse(
				validationProblem(invalid)),
		}, nil
	}
	if err != nil {
		return nil, err
	}

	// Read the stored row back so the response matches what the list shows.
	invitations, err := s.campaigns.ListCampaignInvitations(ctx, caller.Campaign.CampaignID)
	if err != nil {
		return nil, err
	}
	for _, invitation := range invitations {
		if invitation.ID == created.ID {
			return apigen.CreateCampaignInvitation201JSONResponse{
				Invitation: campaignInvitationResponse(invitation),
				Link:       campaign.InvitationLink(s.baseURL, created.Token),
			}, nil
		}
	}
	return nil, errors.New("created invitation is missing from the campaign's list")
}

// RevokeCampaignInvitation cancels an invitation to the campaign.
func (s *Server) RevokeCampaignInvitation(ctx context.Context, request apigen.RevokeCampaignInvitationRequestObject) (apigen.RevokeCampaignInvitationResponseObject, error) {
	caller, err := mustCampaignActor(ctx)
	if err != nil {
		return nil, err
	}

	err = s.campaigns.RevokeCampaignInvitation(ctx, caller.manager(), request.InvitationId)
	switch {
	case errors.Is(err, campaign.ErrInvitationNotFound):
		return apigen.RevokeCampaignInvitation404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: apigen.NotFoundApplicationProblemPlusJSONResponse(
				problem(http.StatusNotFound, "")),
		}, nil
	case errors.Is(err, campaign.ErrInvitationAccepted):
		return apigen.RevokeCampaignInvitation409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: apigen.ConflictApplicationProblemPlusJSONResponse(
				problem(http.StatusConflict, "This invitation has already been accepted, so it cannot be revoked. Deactivate the member instead.")),
		}, nil
	case err != nil:
		return nil, err
	}
	return apigen.RevokeCampaignInvitation204Response{}, nil
}

func campaignInvitationResponse(invitation campaign.CampaignInvitation) apigen.CampaignInvitation {
	return apigen.CampaignInvitation{
		Id:            invitation.ID,
		Email:         invitation.Email,
		Role:          apigen.CampaignRole(invitation.Role),
		Status:        apigen.CampaignInvitationStatus(invitation.Status),
		InvitedByName: invitation.InvitedByName,
		CreatedAt:     invitation.CreatedAt,
		ExpiresAt:     invitation.ExpiresAt,
		AcceptedAt:    invitation.AcceptedAt,
	}
}
