package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

// ListOrganizationMembers returns everyone in the caller's organization.
func (s *Server) ListOrganizationMembers(ctx context.Context, _ apigen.ListOrganizationMembersRequestObject) (apigen.ListOrganizationMembersResponseObject, error) {
	caller, err := mustActor(ctx)
	if err != nil {
		return nil, err
	}

	members, err := s.campaigns.ListOrganizationMembers(ctx, caller.OrganizationID)
	if err != nil {
		return nil, err
	}
	response := apigen.ListOrganizationMembers200JSONResponse{
		Members: make([]apigen.OrganizationMember, 0, len(members)),
	}
	for _, member := range members {
		response.Members = append(response.Members, organizationMemberResponse(member))
	}
	return response, nil
}

// UpdateOrganizationMember changes someone's admin rights or active state.
func (s *Server) UpdateOrganizationMember(ctx context.Context, request apigen.UpdateOrganizationMemberRequestObject) (apigen.UpdateOrganizationMemberResponseObject, error) {
	caller, err := mustActor(ctx)
	if err != nil {
		return nil, err
	}

	updated, err := s.campaigns.UpdateOrganizationMember(ctx, caller.UserID, caller.OrganizationID, request.UserId,
		campaign.OrganizationMemberChange{IsAdmin: request.Body.IsAdmin, Active: request.Body.Active})
	switch {
	case errors.Is(err, campaign.ErrMemberNotFound):
		return apigen.UpdateOrganizationMember404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: apigen.NotFoundApplicationProblemPlusJSONResponse(
				problem(http.StatusNotFound, "")),
		}, nil
	case errors.Is(err, campaign.ErrLastAdmin):
		return apigen.UpdateOrganizationMember409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: apigen.ConflictApplicationProblemPlusJSONResponse(
				problem(http.StatusConflict, "The organization must keep at least one active admin. Make someone else an admin first.")),
		}, nil
	case err != nil:
		return nil, err
	}
	return apigen.UpdateOrganizationMember200JSONResponse(organizationMemberResponse(updated)), nil
}

func organizationMemberResponse(member campaign.OrganizationMember) apigen.OrganizationMember {
	return apigen.OrganizationMember{
		UserId:        member.UserID,
		DisplayName:   member.DisplayName,
		Email:         member.Email,
		IsAdmin:       member.IsAdmin,
		Active:        member.Active,
		JoinedAt:      member.JoinedAt,
		DeactivatedAt: member.DeactivatedAt,
	}
}

// ListOrganizationInvitations returns the organization-level invitations.
func (s *Server) ListOrganizationInvitations(ctx context.Context, _ apigen.ListOrganizationInvitationsRequestObject) (apigen.ListOrganizationInvitationsResponseObject, error) {
	caller, err := mustActor(ctx)
	if err != nil {
		return nil, err
	}

	invitations, err := s.campaigns.ListOrganizationInvitations(ctx, caller.OrganizationID)
	if err != nil {
		return nil, err
	}
	response := apigen.ListOrganizationInvitations200JSONResponse{
		Invitations: make([]apigen.OrganizationInvitation, 0, len(invitations)),
	}
	for _, invitation := range invitations {
		response.Invitations = append(response.Invitations, organizationInvitationResponse(invitation))
	}
	return response, nil
}

// CreateAdminInvitation invites someone to be an admin and returns the link
// to give them.
func (s *Server) CreateAdminInvitation(ctx context.Context, request apigen.CreateAdminInvitationRequestObject) (apigen.CreateAdminInvitationResponseObject, error) {
	caller, err := mustActor(ctx)
	if err != nil {
		return nil, err
	}

	created, err := s.campaigns.InviteAdmin(ctx, caller.UserID, caller.OrganizationID, request.Body.Email)
	var invalid *campaign.ValidationError
	if errors.As(err, &invalid) {
		return apigen.CreateAdminInvitation422ApplicationProblemPlusJSONResponse{
			UnprocessableEntityApplicationProblemPlusJSONResponse: apigen.UnprocessableEntityApplicationProblemPlusJSONResponse(
				validationProblem(invalid)),
		}, nil
	}
	if err != nil {
		return nil, err
	}

	// Read the stored row back so the response matches what the list shows.
	invitations, err := s.campaigns.ListOrganizationInvitations(ctx, caller.OrganizationID)
	if err != nil {
		return nil, err
	}
	for _, invitation := range invitations {
		if invitation.ID == created.ID {
			return apigen.CreateAdminInvitation201JSONResponse{
				Invitation: organizationInvitationResponse(invitation),
				Link:       campaign.InvitationLink(s.baseURL, created.Token),
			}, nil
		}
	}
	return nil, errors.New("created invitation is missing from the organization's list")
}

// RevokeOrganizationInvitation cancels an organization-level invitation.
func (s *Server) RevokeOrganizationInvitation(ctx context.Context, request apigen.RevokeOrganizationInvitationRequestObject) (apigen.RevokeOrganizationInvitationResponseObject, error) {
	caller, err := mustActor(ctx)
	if err != nil {
		return nil, err
	}

	err = s.campaigns.RevokeOrganizationInvitation(ctx, caller.UserID, caller.OrganizationID, request.InvitationId)
	switch {
	case errors.Is(err, campaign.ErrInvitationNotFound):
		return apigen.RevokeOrganizationInvitation404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: apigen.NotFoundApplicationProblemPlusJSONResponse(
				problem(http.StatusNotFound, "")),
		}, nil
	case errors.Is(err, campaign.ErrInvitationAccepted):
		return apigen.RevokeOrganizationInvitation409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: apigen.ConflictApplicationProblemPlusJSONResponse(
				problem(http.StatusConflict, "This invitation has already been accepted, so it cannot be revoked. Change the member's admin rights instead.")),
		}, nil
	case err != nil:
		return nil, err
	}
	return apigen.RevokeOrganizationInvitation204Response{}, nil
}

func organizationInvitationResponse(invitation campaign.OrganizationInvitation) apigen.OrganizationInvitation {
	return apigen.OrganizationInvitation{
		Id:            invitation.ID,
		Email:         invitation.Email,
		GrantsAdmin:   invitation.GrantsAdmin,
		Status:        apigen.InvitationStatus(invitation.Status),
		InvitedByName: invitation.InvitedByName,
		CreatedAt:     invitation.CreatedAt,
		ExpiresAt:     invitation.ExpiresAt,
		AcceptedAt:    invitation.AcceptedAt,
	}
}

// GetOrganization returns the caller's organization.
func (s *Server) GetOrganization(ctx context.Context, _ apigen.GetOrganizationRequestObject) (apigen.GetOrganizationResponseObject, error) {
	caller, err := mustActor(ctx)
	if err != nil {
		return nil, err
	}
	organization, err := s.campaigns.GetOrganization(ctx, caller.OrganizationID)
	if err != nil {
		return nil, err
	}
	return apigen.GetOrganization200JSONResponse(organizationResponse(organization)), nil
}

// UpdateOrganization changes the caller's organization's settings.
func (s *Server) UpdateOrganization(ctx context.Context, request apigen.UpdateOrganizationRequestObject) (apigen.UpdateOrganizationResponseObject, error) {
	caller, err := mustActor(ctx)
	if err != nil {
		return nil, err
	}

	updated, err := s.campaigns.UpdateOrganization(ctx, caller.UserID, caller.OrganizationID,
		campaign.OrganizationChange{Name: request.Body.Name, InternalDomains: request.Body.InternalDomains})
	var invalid *campaign.ValidationError
	if errors.As(err, &invalid) {
		return apigen.UpdateOrganization422ApplicationProblemPlusJSONResponse{
			UnprocessableEntityApplicationProblemPlusJSONResponse: apigen.UnprocessableEntityApplicationProblemPlusJSONResponse(
				validationProblem(invalid)),
		}, nil
	}
	if err != nil {
		return nil, err
	}
	return apigen.UpdateOrganization200JSONResponse(organizationResponse(updated)), nil
}

func organizationResponse(organization campaign.Organization) apigen.Organization {
	return apigen.Organization{
		Id:              organization.ID,
		Name:            organization.Name,
		InternalDomains: organization.InternalDomains,
	}
}
