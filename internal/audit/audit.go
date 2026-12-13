// Package audit writes the append-only record of who changed what.
//
// An audit entry is written in the same transaction as the change it
// describes, so the log can never say something happened that did not, or
// miss something that did.
package audit

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
)

// Entry describes one change.
type Entry struct {
	OrganizationID uuid.UUID
	// CampaignID is nil for changes that are not about one campaign.
	CampaignID *uuid.UUID
	// ActorUserID is nil for actions taken by the system or from the command line.
	ActorUserID *uuid.UUID
	// Action names what happened as "entity.verb", such as "invitation.accept".
	Action string
	// EntityType and EntityID identify the row that changed.
	EntityType string
	EntityID   string
	// Detail holds before and after values. It must never contain secrets
	// (tokens, credentials) or message content.
	Detail map[string]any
}

// Record writes e using q. Pass the queries of the transaction that makes the
// change being recorded.
func Record(ctx context.Context, q *dbgen.Queries, e Entry) error {
	detail := []byte("{}")
	if len(e.Detail) > 0 {
		var err error
		if detail, err = json.Marshal(e.Detail); err != nil {
			return fmt.Errorf("encode audit detail for %s: %w", e.Action, err)
		}
	}

	if err := q.InsertAuditLog(ctx, dbgen.InsertAuditLogParams{
		OrganizationID: e.OrganizationID,
		CampaignID:     nullUUID(e.CampaignID),
		ActorUserID:    nullUUID(e.ActorUserID),
		Action:         e.Action,
		EntityType:     e.EntityType,
		EntityID:       e.EntityID,
		Detail:         detail,
	}); err != nil {
		return fmt.Errorf("write audit entry %s: %w", e.Action, err)
	}
	return nil
}

func nullUUID(id *uuid.UUID) uuid.NullUUID {
	if id == nil {
		return uuid.NullUUID{}
	}
	return uuid.NullUUID{UUID: *id, Valid: true}
}
