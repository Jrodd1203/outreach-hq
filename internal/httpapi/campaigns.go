package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

// ListCampaigns returns the campaigns the caller can see.
func (s *Server) ListCampaigns(ctx context.Context, _ apigen.ListCampaignsRequestObject) (apigen.ListCampaignsResponseObject, error) {
	caller, err := mustActor(ctx)
	if err != nil {
		return nil, err
	}

	campaigns, err := s.campaigns.ListCampaigns(ctx, caller.UserID)
	if err != nil {
		return nil, err
	}

	response := apigen.ListCampaigns200JSONResponse{Campaigns: make([]apigen.Campaign, 0, len(campaigns))}
	for _, c := range campaigns {
		response.Campaigns = append(response.Campaigns, campaignResponse(c.Campaign, c.Access))
	}
	return response, nil
}

// CreateCampaign creates a campaign in the caller's organization.
func (s *Server) CreateCampaign(ctx context.Context, request apigen.CreateCampaignRequestObject) (apigen.CreateCampaignResponseObject, error) {
	caller, err := mustActor(ctx)
	if err != nil {
		return nil, err
	}

	created, err := s.campaigns.CreateCampaign(ctx, caller.UserID, caller.OrganizationID, campaignSettings(*request.Body))
	var invalid *campaign.ValidationError
	if errors.As(err, &invalid) {
		return apigen.CreateCampaign422ApplicationProblemPlusJSONResponse{
			UnprocessableEntityApplicationProblemPlusJSONResponse: apigen.UnprocessableEntityApplicationProblemPlusJSONResponse(
				validationProblem(invalid)),
		}, nil
	}
	if err != nil {
		return nil, err
	}

	// Only an organization admin can reach this handler.
	return apigen.CreateCampaign201JSONResponse(campaignResponse(created, "admin")), nil
}

// GetCampaign returns the campaign in the path.
func (s *Server) GetCampaign(ctx context.Context, _ apigen.GetCampaignRequestObject) (apigen.GetCampaignResponseObject, error) {
	caller, err := mustCampaignActor(ctx)
	if err != nil {
		return nil, err
	}

	// The ID comes from the authorized access, not from the request again.
	found, err := s.campaigns.GetCampaign(ctx, caller.Campaign.CampaignID)
	if err != nil {
		return nil, err
	}
	return apigen.GetCampaign200JSONResponse(campaignResponse(found, caller.Campaign.Level.String())), nil
}

// UpdateCampaign replaces the settings of the campaign in the path.
func (s *Server) UpdateCampaign(ctx context.Context, request apigen.UpdateCampaignRequestObject) (apigen.UpdateCampaignResponseObject, error) {
	caller, err := mustCampaignActor(ctx)
	if err != nil {
		return nil, err
	}

	updated, err := s.campaigns.UpdateCampaign(ctx, caller.manager(), campaignSettings(*request.Body))
	var invalid *campaign.ValidationError
	if errors.As(err, &invalid) {
		return apigen.UpdateCampaign422ApplicationProblemPlusJSONResponse{
			UnprocessableEntityApplicationProblemPlusJSONResponse: apigen.UnprocessableEntityApplicationProblemPlusJSONResponse(
				validationProblem(invalid)),
		}, nil
	}
	if err != nil {
		return nil, err
	}
	return apigen.UpdateCampaign200JSONResponse(campaignResponse(updated, caller.Campaign.Level.String())), nil
}

func campaignSettings(body apigen.CampaignSettings) campaign.CampaignSettings {
	return campaign.CampaignSettings{
		Name:          body.Name,
		Timezone:      body.Timezone,
		StartsOn:      body.StartsOn.Time,
		EndsOn:        optionalTime(body.EndsOn),
		EventStartsOn: optionalTime(body.EventStartsOn),
		EventEndsOn:   optionalTime(body.EventEndsOn),
	}
}

func campaignResponse(c campaign.Campaign, access string) apigen.Campaign {
	return apigen.Campaign{
		Id:            c.ID,
		Name:          c.Name,
		Timezone:      c.Timezone,
		StartsOn:      openapi_types.Date{Time: c.StartsOn},
		EndsOn:        optionalDate(c.EndsOn),
		EventStartsOn: optionalDate(c.EventStartsOn),
		EventEndsOn:   optionalDate(c.EventEndsOn),
		Archived:      c.Archived,
		Access:        apigen.CampaignAccess(access),
	}
}

func optionalDate(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	return &openapi_types.Date{Time: *t}
}

func optionalTime(d *openapi_types.Date) *time.Time {
	if d == nil {
		return nil
	}
	return &d.Time
}

// validationProblem turns a domain validation error into a 422 body that
// names each rejected field.
func validationProblem(invalid *campaign.ValidationError) apigen.Problem {
	p := problem(http.StatusUnprocessableEntity, "Some fields are not acceptable.")
	fields := make([]apigen.FieldError, 0, len(invalid.Fields))
	for _, f := range invalid.Fields {
		fields = append(fields, apigen.FieldError{Field: f.Field, Message: f.Message})
	}
	p.Errors = &fields
	return p
}
