package campaign

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Jrodd1203/outreach-hq/internal/audit"
	"github.com/Jrodd1203/outreach-hq/internal/db"
	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
)

const maxCampaignNameLength = 120

// ErrCampaignNotFound means no campaign has the given ID.
var ErrCampaignNotFound = errors.New("campaign not found")

// FieldError says what is wrong with one input field.
type FieldError struct {
	Field   string
	Message string
}

// ValidationError means the input was understood but is not acceptable. Its
// messages are written for the person who typed the input and are safe to show.
type ValidationError struct {
	Fields []FieldError
}

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		parts[i] = f.Field + ": " + f.Message
	}
	return "invalid input: " + strings.Join(parts, "; ")
}

// Campaign is one outreach effort, such as a single year's event.
type Campaign struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	Name           string
	// Timezone is the IANA zone that reporting periods are computed in.
	Timezone string
	// The dates below are calendar dates in Timezone; only year, month, and
	// day are meaningful.
	StartsOn      time.Time
	EndsOn        *time.Time
	EventStartsOn *time.Time
	EventEndsOn   *time.Time
	Archived      bool
}

// CampaignSettings is everything about a campaign that a person sets. It is
// the input for both creating a campaign and replacing its settings.
type CampaignSettings struct {
	Name          string
	Timezone      string
	StartsOn      time.Time
	EndsOn        *time.Time
	EventStartsOn *time.Time
	EventEndsOn   *time.Time
}

// CampaignForUser is a campaign together with what a particular user may do in it.
type CampaignForUser struct {
	Campaign
	// Access is "lead", "chair", or "admin".
	Access string
}

func (in *CampaignSettings) validate() error {
	var fields []FieldError
	add := func(field, message string) { fields = append(fields, FieldError{field, message}) }

	in.Name = strings.TrimSpace(in.Name)
	switch {
	case in.Name == "":
		add("name", "is required")
	case utf8.RuneCountInString(in.Name) > maxCampaignNameLength:
		add("name", fmt.Sprintf("must be at most %d characters", maxCampaignNameLength))
	}

	in.Timezone = strings.TrimSpace(in.Timezone)
	if !validTimezone(in.Timezone) {
		add("timezone", "must be an IANA time zone name such as America/New_York")
	}

	if in.StartsOn.IsZero() {
		add("starts_on", "is required")
	}
	if in.EndsOn != nil && !in.StartsOn.IsZero() && in.EndsOn.Before(in.StartsOn) {
		add("ends_on", "must not be before starts_on")
	}
	if in.EventStartsOn != nil && in.EventEndsOn != nil && in.EventEndsOn.Before(*in.EventStartsOn) {
		add("event_ends_on", "must not be before event_starts_on")
	}

	if len(fields) > 0 {
		return &ValidationError{Fields: fields}
	}
	return nil
}

// validTimezone accepts only real IANA zone names. time.LoadLocation also
// accepts "" (UTC) and "Local" (whatever the server is set to); neither is a
// deliberate choice of zone, so both are refused.
func validTimezone(name string) bool {
	if name == "" || name == "Local" {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

// CreateCampaign creates a campaign in organizationID on behalf of actorID.
// The caller must already have established that actorID is an admin of that
// organization.
//
// The creator is not made a member: admins reach every campaign through their
// admin rights, and membership means doing outreach.
func (s *Service) CreateCampaign(ctx context.Context, actorID, organizationID uuid.UUID, in CampaignSettings) (Campaign, error) {
	if err := in.validate(); err != nil {
		return Campaign{}, err
	}

	var created dbgen.Campaign
	err := db.InTx(ctx, s.pool, func(q *dbgen.Queries) error {
		var err error
		created, err = q.CreateCampaign(ctx, dbgen.CreateCampaignParams{
			OrganizationID: organizationID,
			Name:           in.Name,
			Timezone:       in.Timezone,
			StartsOn:       in.StartsOn,
			EndsOn:         in.EndsOn,
			EventStartsOn:  in.EventStartsOn,
			EventEndsOn:    in.EventEndsOn,
		})
		if isUniqueViolation(err) {
			return &ValidationError{Fields: []FieldError{{"name", "is already used by another campaign"}}}
		}
		if err != nil {
			return fmt.Errorf("create campaign: %w", err)
		}
		return audit.Record(ctx, q, audit.Entry{
			OrganizationID: organizationID,
			CampaignID:     &created.ID,
			ActorUserID:    &actorID,
			Action:         "campaign.create",
			EntityType:     "campaign",
			EntityID:       created.ID.String(),
			Detail:         map[string]any{"name": created.Name, "timezone": created.Timezone},
		})
	})
	if err != nil {
		return Campaign{}, err
	}
	return campaignFromRow(created), nil
}

// UpdateCampaign replaces the settings of m's campaign with in. Every field
// is set: a nil date clears that date. Each setting that actually changes is
// recorded in the audit log with its old and new value; a request that
// changes nothing is not audited.
func (s *Service) UpdateCampaign(ctx context.Context, m Manager, in CampaignSettings) (Campaign, error) {
	if err := in.validate(); err != nil {
		return Campaign{}, err
	}

	var updated dbgen.Campaign
	err := db.InTx(ctx, s.pool, func(q *dbgen.Queries) error {
		current, err := q.LockCampaign(ctx, m.CampaignID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCampaignNotFound
		}
		if err != nil {
			return fmt.Errorf("lock campaign: %w", err)
		}
		updated = current

		detail := map[string]any{}
		changed := func(field string, before, after any) {
			if before != after {
				detail[field] = map[string]any{"before": before, "after": after}
			}
		}
		changed("name", current.Name, in.Name)
		changed("timezone", current.Timezone, in.Timezone)
		changed("starts_on", dateString(&current.StartsOn), dateString(&in.StartsOn))
		changed("ends_on", dateString(current.EndsOn), dateString(in.EndsOn))
		changed("event_starts_on", dateString(current.EventStartsOn), dateString(in.EventStartsOn))
		changed("event_ends_on", dateString(current.EventEndsOn), dateString(in.EventEndsOn))
		if len(detail) == 0 {
			return nil
		}

		updated, err = q.UpdateCampaignSettings(ctx, dbgen.UpdateCampaignSettingsParams{
			ID:            m.CampaignID,
			Name:          in.Name,
			Timezone:      in.Timezone,
			StartsOn:      in.StartsOn,
			EndsOn:        in.EndsOn,
			EventStartsOn: in.EventStartsOn,
			EventEndsOn:   in.EventEndsOn,
		})
		if isUniqueViolation(err) {
			return &ValidationError{Fields: []FieldError{{"name", "is already used by another campaign"}}}
		}
		if err != nil {
			return fmt.Errorf("update campaign: %w", err)
		}
		return audit.Record(ctx, q, audit.Entry{
			OrganizationID: m.OrganizationID,
			CampaignID:     &m.CampaignID,
			ActorUserID:    &m.UserID,
			Action:         "campaign.update",
			EntityType:     "campaign",
			EntityID:       m.CampaignID.String(),
			Detail:         detail,
		})
	})
	if err != nil {
		return Campaign{}, err
	}
	return campaignFromRow(updated), nil
}

// dateString renders a calendar date for comparison and for the audit log.
// A nil date is the empty string.
func dateString(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

// GetCampaign returns one campaign. The caller must already have established
// that whoever asked may see it.
func (s *Service) GetCampaign(ctx context.Context, campaignID uuid.UUID) (Campaign, error) {
	row, err := dbgen.New(s.pool).GetCampaign(ctx, campaignID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Campaign{}, ErrCampaignNotFound
	}
	if err != nil {
		return Campaign{}, fmt.Errorf("load campaign: %w", err)
	}
	return campaignFromRow(row), nil
}

// ListCampaigns returns the campaigns userID may see, newest first: every
// campaign of the organization for an admin, and otherwise the campaigns the
// user is an active member of. A user who belongs to nothing gets an empty list.
func (s *Service) ListCampaigns(ctx context.Context, userID uuid.UUID) ([]CampaignForUser, error) {
	q := dbgen.New(s.pool)

	membership, err := q.GetActiveOrganizationMembership(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return []CampaignForUser{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load organization membership: %w", err)
	}

	if membership.IsAdmin {
		rows, err := q.ListOrganizationCampaigns(ctx, membership.ID)
		if err != nil {
			return nil, fmt.Errorf("list organization campaigns: %w", err)
		}
		campaigns := make([]CampaignForUser, 0, len(rows))
		for _, row := range rows {
			campaigns = append(campaigns, CampaignForUser{Campaign: campaignFromRow(row), Access: "admin"})
		}
		return campaigns, nil
	}

	rows, err := q.ListMemberCampaigns(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list member campaigns: %w", err)
	}
	campaigns := make([]CampaignForUser, 0, len(rows))
	for _, row := range rows {
		campaigns = append(campaigns, CampaignForUser{Campaign: campaignFromRow(row.Campaign), Access: row.Role})
	}
	return campaigns, nil
}

func campaignFromRow(row dbgen.Campaign) Campaign {
	return Campaign{
		ID:             row.ID,
		OrganizationID: row.OrganizationID,
		Name:           row.Name,
		Timezone:       row.Timezone,
		StartsOn:       row.StartsOn,
		EndsOn:         row.EndsOn,
		EventStartsOn:  row.EventStartsOn,
		EventEndsOn:    row.EventEndsOn,
		Archived:       row.ArchivedAt != nil,
	}
}

// isUniqueViolation reports whether err is PostgreSQL refusing a duplicate.
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
