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

// ErrLastAdmin means the change would leave the organization with no active
// admin, and nobody able to manage it from inside the application. Hand
// admin to someone else first.
var ErrLastAdmin = errors.New("the organization must keep at least one active admin")

// OrganizationMember is someone in the organization, as an admin sees them.
type OrganizationMember struct {
	UserID        uuid.UUID
	DisplayName   string
	Email         string
	IsAdmin       bool
	Active        bool
	JoinedAt      time.Time
	DeactivatedAt *time.Time
}

// OrganizationMemberChange says what to change. Nil fields are left alone.
type OrganizationMemberChange struct {
	IsAdmin *bool
	Active  *bool
}

// ListOrganizationMembers returns everyone who has ever been in the
// organization. Only for organization admins.
func (s *Service) ListOrganizationMembers(ctx context.Context, organizationID uuid.UUID) ([]OrganizationMember, error) {
	rows, err := dbgen.New(s.pool).ListOrganizationMembers(ctx, organizationID)
	if err != nil {
		return nil, fmt.Errorf("list organization members: %w", err)
	}
	members := make([]OrganizationMember, 0, len(rows))
	for _, row := range rows {
		members = append(members, OrganizationMember{
			UserID:        row.UserID,
			DisplayName:   row.DisplayName,
			Email:         row.Email,
			IsAdmin:       row.IsAdmin,
			Active:        row.DeactivatedAt == nil,
			JoinedAt:      row.CreatedAt,
			DeactivatedAt: row.DeactivatedAt,
		})
	}
	return members, nil
}

// UpdateOrganizationMember grants or revokes admin for userID, or deactivates
// or reactivates them, on behalf of the admin actorID.
//
// Deactivating someone removes all their access at once: every campaign in
// the organization, and every device they are signed in on. Their history,
// campaign memberships, and aliases are kept, so reactivating restores them
// to where they were.
//
// It returns ErrMemberNotFound if userID is not in the organization and
// ErrLastAdmin if the change would leave no active admin. An admin may change
// their own membership, subject to that rule: this is how ownership is handed
// to the next leadership team.
func (s *Service) UpdateOrganizationMember(ctx context.Context, actorID, organizationID, userID uuid.UUID, change OrganizationMemberChange) (OrganizationMember, error) {
	err := db.InTx(ctx, s.pool, func(q *dbgen.Queries) error {
		// Taken before reading the member, so the admin count below cannot
		// change under us.
		admins, err := q.LockActiveAdmins(ctx, organizationID)
		if err != nil {
			return fmt.Errorf("lock admins: %w", err)
		}

		current, err := q.LockOrganizationMember(ctx, dbgen.LockOrganizationMemberParams{
			OrganizationID: organizationID,
			UserID:         userID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMemberNotFound
		}
		if err != nil {
			return fmt.Errorf("lock organization member: %w", err)
		}

		isAdmin, deactivatedAt := current.IsAdmin, current.DeactivatedAt
		var actions []string
		if change.IsAdmin != nil && *change.IsAdmin != current.IsAdmin {
			isAdmin = *change.IsAdmin
			if isAdmin {
				actions = append(actions, "organization_member.grant_admin")
			} else {
				actions = append(actions, "organization_member.revoke_admin")
			}
		}
		if change.Active != nil {
			wasActive := current.DeactivatedAt == nil
			switch {
			case *change.Active && !wasActive:
				deactivatedAt = nil
				actions = append(actions, "organization_member.reactivate")
			case !*change.Active && wasActive:
				now := s.now()
				deactivatedAt = &now
				actions = append(actions, "organization_member.deactivate")
			}
		}
		if len(actions) == 0 {
			// Nothing differs from what is stored: not a change, not audited.
			return nil
		}

		wasActiveAdmin := current.IsAdmin && current.DeactivatedAt == nil
		staysActiveAdmin := isAdmin && deactivatedAt == nil
		if wasActiveAdmin && !staysActiveAdmin && len(admins) <= 1 {
			return ErrLastAdmin
		}

		if err := q.UpdateOrganizationMember(ctx, dbgen.UpdateOrganizationMemberParams{
			OrganizationID: organizationID,
			UserID:         userID,
			IsAdmin:        isAdmin,
			DeactivatedAt:  deactivatedAt,
		}); err != nil {
			return fmt.Errorf("update organization member: %w", err)
		}

		if current.DeactivatedAt == nil && deactivatedAt != nil {
			// Sign them out everywhere. Without this their sessions would stay
			// valid and only individual permission checks would stop them.
			if _, err := q.DeleteUserSessions(ctx, userID); err != nil {
				return fmt.Errorf("end sessions of deactivated member: %w", err)
			}
		}

		for _, action := range actions {
			if err := audit.Record(ctx, q, audit.Entry{
				OrganizationID: organizationID,
				ActorUserID:    &actorID,
				Action:         action,
				EntityType:     "organization_member",
				EntityID:       userID.String(),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return OrganizationMember{}, err
	}

	members, err := s.ListOrganizationMembers(ctx, organizationID)
	if err != nil {
		return OrganizationMember{}, err
	}
	for _, member := range members {
		if member.UserID == userID {
			return member, nil
		}
	}
	return OrganizationMember{}, ErrMemberNotFound
}
