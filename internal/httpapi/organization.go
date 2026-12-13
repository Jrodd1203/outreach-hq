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
