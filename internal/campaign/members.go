package campaign

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Jrodd1203/outreach-hq/internal/audit"
	"github.com/Jrodd1203/outreach-hq/internal/db"
	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
)

var (
	// ErrMemberNotFound means the campaign has no member with that user ID.
	ErrMemberNotFound = errors.New("member not found")

	// ErrOwnMembership means a chair tried to change their own membership. A
	// chair who demotes or deactivates themselves can leave a campaign with
	// nobody able to manage it, so another chair or an admin must do it.
	ErrOwnMembership = errors.New("a chair cannot change their own membership")
)

// MemberSummary is what every member of a campaign may know about the others:
// who is on the team and in what role. It carries no contact details.
type MemberSummary struct {
	UserID      uuid.UUID
	DisplayName string
	Role        string
}

// Member is a campaign member as a chair sees them.
type Member struct {
	MemberSummary
	Email string
	// Active is false if the person has been deactivated in the campaign or
	// in the organization.
	Active        bool
	JoinedAt      time.Time
	DeactivatedAt *time.Time
	// Aliases are the sender addresses outreach is attributed by. Never nil.
	Aliases []Alias
}

// Alias is one sender address registered to a member.
type Alias struct {
	ID      uuid.UUID
	Address string
}

// MemberChange says what to change about a membership. Nil fields are left alone.
type MemberChange struct {
	Role   *string
	Active *bool
}

// ListMemberDirectory returns the campaign's active members by name and role:
// the view every member is allowed. It deliberately leaves out email
// addresses and anyone who has been deactivated.
func (s *Service) ListMemberDirectory(ctx context.Context, campaignID uuid.UUID) ([]MemberSummary, error) {
	rows, err := dbgen.New(s.pool).ListCampaignMembers(ctx, campaignID)
	if err != nil {
		return nil, fmt.Errorf("list campaign members: %w", err)
	}
	directory := make([]MemberSummary, 0, len(rows))
	for _, row := range rows {
		if row.Active {
			directory = append(directory, MemberSummary{UserID: row.UserID, DisplayName: row.DisplayName, Role: row.Role})
		}
	}
	return directory, nil
}

// ListMembers returns everyone who has ever been a member of the campaign,
// with the details a chair needs to manage them. Only for chairs and admins.
func (s *Service) ListMembers(ctx context.Context, campaignID uuid.UUID) ([]Member, error) {
	q := dbgen.New(s.pool)

	rows, err := q.ListCampaignMembers(ctx, campaignID)
	if err != nil {
		return nil, fmt.Errorf("list campaign members: %w", err)
	}
	aliasRows, err := q.ListCampaignMemberAliases(ctx, campaignID)
	if err != nil {
		return nil, fmt.Errorf("list member aliases: %w", err)
	}
	aliases := map[uuid.UUID][]Alias{}
	for _, row := range aliasRows {
		aliases[row.UserID] = append(aliases[row.UserID], Alias{ID: row.ID, Address: row.Address})
	}

	members := make([]Member, 0, len(rows))
	for _, row := range rows {
		member := Member{
			MemberSummary: MemberSummary{UserID: row.UserID, DisplayName: row.DisplayName, Role: row.Role},
			Email:         row.Email,
			Active:        row.Active,
			JoinedAt:      row.JoinedAt,
			DeactivatedAt: row.DeactivatedAt,
			Aliases:       aliases[row.UserID],
		}
		if member.Aliases == nil {
			member.Aliases = []Alias{}
		}
		members = append(members, member)
	}
	return members, nil
}

// UpdateMember changes userID's role in m's campaign, or deactivates or
// reactivates them. Deactivating removes the person's access to the campaign
// at once and keeps everything they did: history is never erased.
//
// It returns ErrMemberNotFound if the campaign has no such member,
// ErrOwnMembership if a chair targets themselves, and ErrMembershipDeactivated
// if asked to reactivate someone who is deactivated in the organization,
// which only an admin can undo.
func (s *Service) UpdateMember(ctx context.Context, m Manager, userID uuid.UUID, change MemberChange) (Member, error) {
	if change.Role != nil && *change.Role != "lead" && *change.Role != "chair" {
		return Member{}, &ValidationError{Fields: []FieldError{{"role", "must be lead or chair"}}}
	}
	// An admin keeps their access whatever their membership says, so the
	// lock-out this rule prevents cannot happen to them.
	if userID == m.UserID && !m.Admin {
		return Member{}, ErrOwnMembership
	}

	err := db.InTx(ctx, s.pool, func(q *dbgen.Queries) error {
		current, err := q.LockCampaignMember(ctx, dbgen.LockCampaignMemberParams{
			CampaignID: m.CampaignID,
			UserID:     userID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMemberNotFound
		}
		if err != nil {
			return fmt.Errorf("lock campaign member: %w", err)
		}

		role, deactivatedAt := current.Role, current.DeactivatedAt
		var entries []audit.Entry
		record := func(action string, detail map[string]any) {
			entries = append(entries, audit.Entry{
				OrganizationID: m.OrganizationID,
				CampaignID:     &m.CampaignID,
				ActorUserID:    &m.UserID,
				Action:         action,
				EntityType:     "campaign_member",
				EntityID:       userID.String(),
				Detail:         detail,
			})
		}

		if change.Role != nil && *change.Role != current.Role {
			role = *change.Role
			record("member.role_change", map[string]any{"before": current.Role, "after": role})
		}
		if change.Active != nil {
			wasActive := current.DeactivatedAt == nil
			switch {
			case *change.Active && !wasActive:
				if !current.OrganizationActive {
					return ErrMembershipDeactivated
				}
				deactivatedAt = nil
				record("member.reactivate", nil)
			case !*change.Active && wasActive:
				now := s.now()
				deactivatedAt = &now
				record("member.deactivate", nil)
			}
		}

		if len(entries) == 0 {
			// Nothing differs from what is stored: not a change, not audited.
			return nil
		}
		if err := q.UpdateCampaignMember(ctx, dbgen.UpdateCampaignMemberParams{
			CampaignID:    m.CampaignID,
			UserID:        userID,
			Role:          role,
			DeactivatedAt: deactivatedAt,
		}); err != nil {
			return fmt.Errorf("update campaign member: %w", err)
		}
		for _, entry := range entries {
			if err := audit.Record(ctx, q, entry); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Member{}, err
	}

	members, err := s.ListMembers(ctx, m.CampaignID)
	if err != nil {
		return Member{}, err
	}
	for _, member := range members {
		if member.UserID == userID {
			return member, nil
		}
	}
	return Member{}, ErrMemberNotFound
}
