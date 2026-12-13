package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
)

// Level is what a user may do within one campaign. Levels are ordered: each
// includes everything the levels below it allow.
type Level int

const (
	// LevelLead sees and manages their own outreach.
	LevelLead Level = iota + 1
	// LevelChair manages the campaign and sees everyone's activity.
	LevelChair
	// LevelAdmin is an organization admin, who has chair rights in every
	// campaign of the organization plus what only admins may do.
	LevelAdmin
)

// String returns the level's name as used in the API.
func (l Level) String() string {
	switch l {
	case LevelLead:
		return "lead"
	case LevelChair:
		return "chair"
	case LevelAdmin:
		return "admin"
	default:
		return fmt.Sprintf("Level(%d)", int(l))
	}
}

// ErrNoAccess means the user may not see the thing at all. Callers turn it
// into "not found", so the existence of other people's campaigns is not revealed.
var ErrNoAccess = errors.New("no access")

// CampaignAccess is a user's standing in one campaign.
type CampaignAccess struct {
	CampaignID     uuid.UUID
	OrganizationID uuid.UUID
	Level          Level
}

// CampaignAccess returns what userID may do in campaignID, or ErrNoAccess if
// the campaign does not exist or the user has no place in it.
//
// Access requires an active organization membership. On top of that, an
// organization admin has LevelAdmin in every campaign; anyone else needs an
// active membership of the campaign itself.
func (s *Service) CampaignAccess(ctx context.Context, userID, campaignID uuid.UUID) (CampaignAccess, error) {
	row, err := s.q.GetCampaignAccess(ctx, dbgen.GetCampaignAccessParams{
		UserID:     userID,
		CampaignID: campaignID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return CampaignAccess{}, ErrNoAccess
	}
	if err != nil {
		return CampaignAccess{}, fmt.Errorf("load campaign access: %w", err)
	}
	if !row.OrganizationMember {
		return CampaignAccess{}, ErrNoAccess
	}

	access := CampaignAccess{CampaignID: campaignID, OrganizationID: row.OrganizationID}
	switch {
	case row.OrganizationAdmin:
		access.Level = LevelAdmin
	case row.CampaignRole == nil:
		return CampaignAccess{}, ErrNoAccess
	case *row.CampaignRole == "chair":
		access.Level = LevelChair
	case *row.CampaignRole == "lead":
		access.Level = LevelLead
	default:
		// The database constrains the role, so this means the schema and
		// this code have drifted apart. Refuse rather than guess.
		return CampaignAccess{}, fmt.Errorf("unknown campaign role %q", *row.CampaignRole)
	}
	return access, nil
}

// AdminOrganization returns the organization userID is an active admin of, or
// ErrNoAccess if there is none.
func (s *Service) AdminOrganization(ctx context.Context, userID uuid.UUID) (uuid.UUID, error) {
	membership, err := s.q.GetActiveOrganizationMembership(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNoAccess
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("load organization membership: %w", err)
	}
	if !membership.IsAdmin {
		return uuid.Nil, ErrNoAccess
	}
	return membership.ID, nil
}
