package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/audit"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

// auditQuery is the query string of an audit log request, in one shape for
// both the campaign and the organization endpoints.
type auditQuery struct {
	limit  *apigen.Limit
	cursor *apigen.Cursor
	action *apigen.AuditAction
	actor  *apigen.AuditActorId
}

// auditPage reads one page of the audit log. It returns a problem instead of
// a page when the query string is not acceptable: status 400 for a cursor the
// server never issued, 422 for a page size out of range.
func (s *Server) auditPage(ctx context.Context, organizationID uuid.UUID, campaignID *uuid.UUID, q auditQuery) (apigen.AuditLogPage, *apigen.Problem, error) {
	filter := audit.Filter{
		OrganizationID: organizationID,
		CampaignID:     campaignID,
		Action:         q.action,
		ActorUserID:    q.actor,
	}
	if q.limit != nil {
		if *q.limit < 1 || *q.limit > audit.MaxPageSize {
			p := problem(http.StatusUnprocessableEntity, "Some fields are not acceptable.")
			p.Errors = &[]apigen.FieldError{{Field: "limit", Message: fmt.Sprintf("must be from 1 to %d", audit.MaxPageSize)}}
			return apigen.AuditLogPage{}, &p, nil
		}
		filter.Limit = *q.limit
	}
	if q.cursor != nil {
		before, err := decodeCursor(*q.cursor)
		if err != nil {
			p := problem(http.StatusBadRequest, "The cursor is not one this server issued.")
			return apigen.AuditLogPage{}, &p, nil //nolint:nilerr // a bad cursor is the caller's mistake, answered with a 400
		}
		filter.Before = &before
	}

	page, err := s.auditLog.List(ctx, filter)
	if err != nil {
		return apigen.AuditLogPage{}, nil, err
	}

	response := apigen.AuditLogPage{Entries: make([]apigen.AuditEntry, 0, len(page.Items))}
	for _, item := range page.Items {
		entry := apigen.AuditEntry{
			Id:         strconv.FormatInt(item.ID, 10),
			CreatedAt:  item.CreatedAt,
			Action:     item.Action,
			EntityType: item.EntityType,
			EntityId:   item.EntityID,
			CampaignId: item.CampaignID,
			Detail:     item.Detail,
		}
		if item.ActorUserID != nil {
			actor := apigen.AuditActor{UserId: *item.ActorUserID}
			if item.ActorName != nil {
				actor.DisplayName = *item.ActorName
			}
			entry.Actor = &actor
		}
		response.Entries = append(response.Entries, entry)
	}
	if page.Next != nil {
		next := encodeCursor(*page.Next)
		response.NextCursor = &next
	}
	return response, nil, nil
}

// ListCampaignAuditLog returns the recorded changes within the campaign.
func (s *Server) ListCampaignAuditLog(ctx context.Context, request apigen.ListCampaignAuditLogRequestObject) (apigen.ListCampaignAuditLogResponseObject, error) {
	caller, err := mustCampaignActor(ctx)
	if err != nil {
		return nil, err
	}

	// The campaign comes from the authorized access, so a chair can only
	// ever read their own campaign's entries.
	page, refused, err := s.auditPage(ctx, caller.OrganizationID, &caller.Campaign.CampaignID, auditQuery{
		limit: request.Params.Limit, cursor: request.Params.Cursor,
		action: request.Params.Action, actor: request.Params.ActorUserId,
	})
	switch {
	case err != nil:
		return nil, err
	case refused != nil && refused.Status == http.StatusBadRequest:
		return apigen.ListCampaignAuditLog400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: apigen.BadRequestApplicationProblemPlusJSONResponse(*refused),
		}, nil
	case refused != nil:
		return apigen.ListCampaignAuditLog422ApplicationProblemPlusJSONResponse{
			UnprocessableEntityApplicationProblemPlusJSONResponse: apigen.UnprocessableEntityApplicationProblemPlusJSONResponse(*refused),
		}, nil
	}
	return apigen.ListCampaignAuditLog200JSONResponse(page), nil
}

// ListOrganizationAuditLog returns every recorded change in the organization.
func (s *Server) ListOrganizationAuditLog(ctx context.Context, request apigen.ListOrganizationAuditLogRequestObject) (apigen.ListOrganizationAuditLogResponseObject, error) {
	caller, err := mustActor(ctx)
	if err != nil {
		return nil, err
	}

	page, refused, err := s.auditPage(ctx, caller.OrganizationID, nil, auditQuery{
		limit: request.Params.Limit, cursor: request.Params.Cursor,
		action: request.Params.Action, actor: request.Params.ActorUserId,
	})
	switch {
	case err != nil:
		return nil, err
	case refused != nil && refused.Status == http.StatusBadRequest:
		return apigen.ListOrganizationAuditLog400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: apigen.BadRequestApplicationProblemPlusJSONResponse(*refused),
		}, nil
	case refused != nil:
		return apigen.ListOrganizationAuditLog422ApplicationProblemPlusJSONResponse{
			UnprocessableEntityApplicationProblemPlusJSONResponse: apigen.UnprocessableEntityApplicationProblemPlusJSONResponse(*refused),
		}, nil
	}
	return apigen.ListOrganizationAuditLog200JSONResponse(page), nil
}
