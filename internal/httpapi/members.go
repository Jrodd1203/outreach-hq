package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
	"github.com/Jrodd1203/outreach-hq/internal/campaign"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

// ListCampaignMembers returns the campaign's members. A lead gets the team
// directory; a chair or admin gets the full list with details.
func (s *Server) ListCampaignMembers(ctx context.Context, _ apigen.ListCampaignMembersRequestObject) (apigen.ListCampaignMembersResponseObject, error) {
	caller, err := mustCampaignActor(ctx)
	if err != nil {
		return nil, err
	}

	// Which view to return is decided here, once, and each view comes from
	// its own service method. A lead's response is never a chair's response
	// with fields removed.
	if caller.Campaign.Level < auth.LevelChair {
		directory, err := s.campaigns.ListMemberDirectory(ctx, caller.Campaign.CampaignID)
		if err != nil {
			return nil, err
		}
		response := apigen.ListCampaignMembers200JSONResponse{Members: make([]apigen.CampaignMember, 0, len(directory))}
		for _, member := range directory {
			response.Members = append(response.Members, memberSummaryResponse(member))
		}
		return response, nil
	}

	members, err := s.campaigns.ListMembers(ctx, caller.Campaign.CampaignID)
	if err != nil {
		return nil, err
	}
	response := apigen.ListCampaignMembers200JSONResponse{Members: make([]apigen.CampaignMember, 0, len(members))}
	for _, member := range members {
		response.Members = append(response.Members, memberResponse(member))
	}
	return response, nil
}

// UpdateCampaignMember changes a member's role or active state.
func (s *Server) UpdateCampaignMember(ctx context.Context, request apigen.UpdateCampaignMemberRequestObject) (apigen.UpdateCampaignMemberResponseObject, error) {
	caller, err := mustCampaignActor(ctx)
	if err != nil {
		return nil, err
	}

	change := campaign.MemberChange{Active: request.Body.Active}
	if request.Body.Role != nil {
		role := string(*request.Body.Role)
		change.Role = &role
	}

	updated, err := s.campaigns.UpdateMember(ctx, caller.manager(), request.UserId, change)
	var invalid *campaign.ValidationError
	switch {
	case errors.As(err, &invalid):
		return apigen.UpdateCampaignMember422ApplicationProblemPlusJSONResponse{
			UnprocessableEntityApplicationProblemPlusJSONResponse: apigen.UnprocessableEntityApplicationProblemPlusJSONResponse(
				validationProblem(invalid)),
		}, nil
	case errors.Is(err, campaign.ErrMemberNotFound):
		return apigen.UpdateCampaignMember404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: apigen.NotFoundApplicationProblemPlusJSONResponse(
				problem(http.StatusNotFound, "")),
		}, nil
	case errors.Is(err, campaign.ErrOwnMembership):
		return apigen.UpdateCampaignMember409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: apigen.ConflictApplicationProblemPlusJSONResponse(
				problem(http.StatusConflict, "You cannot change your own membership. Ask another chair or an admin.")),
		}, nil
	case errors.Is(err, campaign.ErrMembershipDeactivated):
		return apigen.UpdateCampaignMember409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: apigen.ConflictApplicationProblemPlusJSONResponse(
				problem(http.StatusConflict, "This person has been deactivated in the organization. An admin must reactivate them there first.")),
		}, nil
	case err != nil:
		return nil, err
	}
	return apigen.UpdateCampaignMember200JSONResponse(memberResponse(updated)), nil
}

func memberSummaryResponse(member campaign.MemberSummary) apigen.CampaignMember {
	return apigen.CampaignMember{
		UserId:      member.UserID,
		DisplayName: member.DisplayName,
		Role:        apigen.CampaignRole(member.Role),
	}
}

func memberResponse(member campaign.Member) apigen.CampaignMember {
	response := memberSummaryResponse(member.MemberSummary)
	details := apigen.CampaignMemberDetails{
		Email:         member.Email,
		Active:        member.Active,
		JoinedAt:      member.JoinedAt,
		DeactivatedAt: member.DeactivatedAt,
		Aliases:       make([]apigen.EmailAlias, 0, len(member.Aliases)),
	}
	for _, alias := range member.Aliases {
		details.Aliases = append(details.Aliases, apigen.EmailAlias{Id: alias.ID, Address: alias.Address})
	}
	response.Details = &details
	return response
}

// AddMemberAlias registers a sender address for a member.
func (s *Server) AddMemberAlias(ctx context.Context, request apigen.AddMemberAliasRequestObject) (apigen.AddMemberAliasResponseObject, error) {
	caller, err := mustCampaignActor(ctx)
	if err != nil {
		return nil, err
	}

	alias, err := s.campaigns.AddAlias(ctx, caller.manager(), request.UserId, request.Body.Address)
	var invalid *campaign.ValidationError
	switch {
	case errors.As(err, &invalid):
		return apigen.AddMemberAlias422ApplicationProblemPlusJSONResponse{
			UnprocessableEntityApplicationProblemPlusJSONResponse: apigen.UnprocessableEntityApplicationProblemPlusJSONResponse(
				validationProblem(invalid)),
		}, nil
	case errors.Is(err, campaign.ErrMemberNotFound):
		return apigen.AddMemberAlias404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: apigen.NotFoundApplicationProblemPlusJSONResponse(
				problem(http.StatusNotFound, "")),
		}, nil
	case errors.Is(err, campaign.ErrAliasExists):
		return apigen.AddMemberAlias409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: apigen.ConflictApplicationProblemPlusJSONResponse(
				problem(http.StatusConflict, "This member already has that address.")),
		}, nil
	case errors.Is(err, campaign.ErrAliasTaken):
		// Deliberately does not say who: the other member may be in a
		// campaign this chair cannot see.
		return apigen.AddMemberAlias409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: apigen.ConflictApplicationProblemPlusJSONResponse(
				problem(http.StatusConflict, "That address is already registered to another member of the organization.")),
		}, nil
	case err != nil:
		return nil, err
	}
	return apigen.AddMemberAlias201JSONResponse{Id: alias.ID, Address: alias.Address}, nil
}

// RemoveMemberAlias unregisters one of a member's sender addresses.
func (s *Server) RemoveMemberAlias(ctx context.Context, request apigen.RemoveMemberAliasRequestObject) (apigen.RemoveMemberAliasResponseObject, error) {
	caller, err := mustCampaignActor(ctx)
	if err != nil {
		return nil, err
	}

	err = s.campaigns.RemoveAlias(ctx, caller.manager(), request.UserId, request.AliasId)
	switch {
	case errors.Is(err, campaign.ErrMemberNotFound), errors.Is(err, campaign.ErrAliasNotFound):
		return apigen.RemoveMemberAlias404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: apigen.NotFoundApplicationProblemPlusJSONResponse(
				problem(http.StatusNotFound, "")),
		}, nil
	case err != nil:
		return nil, err
	}
	return apigen.RemoveMemberAlias204Response{}, nil
}
