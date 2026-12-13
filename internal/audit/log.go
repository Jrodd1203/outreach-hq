package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
)

// Page size limits for List.
const (
	DefaultPageSize = 50
	MaxPageSize     = 200
)

// Log reads the audit log. Writing is done with Record, inside the
// transaction of the change being recorded.
type Log struct {
	pool *pgxpool.Pool
}

// NewLog returns a Log that reads from pool's database.
func NewLog(pool *pgxpool.Pool) *Log {
	return &Log{pool: pool}
}

// Item is one recorded change, as read back.
type Item struct {
	ID        int64
	CreatedAt time.Time
	Action    string
	// EntityType and EntityID identify what changed.
	EntityType string
	EntityID   string
	// CampaignID is nil for changes that are not about one campaign.
	CampaignID *uuid.UUID
	// ActorUserID and ActorName are nil for actions taken by the system or
	// from the command line.
	ActorUserID *uuid.UUID
	ActorName   *string
	// Detail holds the before and after values. Never nil.
	Detail map[string]any
}

// Filter selects which entries List returns.
type Filter struct {
	// OrganizationID is required: the log is never read across organizations.
	OrganizationID uuid.UUID
	// CampaignID, if set, limits the result to entries about that campaign.
	// Entries about the organization as a whole are then left out.
	CampaignID *uuid.UUID
	// Action and ActorUserID, if set, must match exactly.
	Action      *string
	ActorUserID *uuid.UUID
	// Before, if set, returns only entries older than the one with this ID.
	// Pass a previous Page's Next to continue from where it stopped.
	Before *int64
	// Limit is the page size, from 1 to MaxPageSize. Zero means DefaultPageSize.
	Limit int
}

// Page is one page of the log, newest entry first.
type Page struct {
	Items []Item
	// Next is the value to pass as Filter.Before for the following page. It
	// is nil when this is the last page.
	Next *int64
}

// List returns one page of the audit log, newest first.
func (l *Log) List(ctx context.Context, f Filter) (Page, error) {
	limit := f.Limit
	if limit == 0 {
		limit = DefaultPageSize
	}
	if limit < 1 || limit > MaxPageSize {
		return Page{}, fmt.Errorf("audit page size %d is outside 1 to %d", limit, MaxPageSize)
	}

	// One more row than asked for says whether another page follows, without
	// a second query.
	rows, err := dbgen.New(l.pool).ListAuditLogs(ctx, dbgen.ListAuditLogsParams{
		OrganizationID: f.OrganizationID,
		CampaignID:     nullUUID(f.CampaignID),
		Action:         f.Action,
		ActorUserID:    nullUUID(f.ActorUserID),
		BeforeID:       f.Before,
		RowLimit:       int32(limit + 1),
	})
	if err != nil {
		return Page{}, fmt.Errorf("list audit log: %w", err)
	}

	page := Page{Items: make([]Item, 0, min(len(rows), limit))}
	for i, row := range rows {
		if i == limit {
			next := page.Items[limit-1].ID
			page.Next = &next
			break
		}
		item := Item{
			ID:         row.ID,
			CreatedAt:  row.CreatedAt,
			Action:     row.Action,
			EntityType: row.EntityType,
			EntityID:   row.EntityID,
			ActorName:  row.ActorName,
			Detail:     map[string]any{},
		}
		if row.CampaignID.Valid {
			item.CampaignID = &row.CampaignID.UUID
		}
		if row.ActorUserID.Valid {
			item.ActorUserID = &row.ActorUserID.UUID
		}
		if len(row.Detail) > 0 {
			if err := json.Unmarshal(row.Detail, &item.Detail); err != nil {
				return Page{}, fmt.Errorf("decode detail of audit entry %d: %w", row.ID, err)
			}
		}
		page.Items = append(page.Items, item)
	}
	return page, nil
}
