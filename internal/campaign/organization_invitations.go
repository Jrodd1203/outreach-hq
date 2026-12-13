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
	"github.com/Jrodd1203/outreach-hq/internal/mail"
)

// OrganizationInvitation is an invitation to the organization itself, as an
// admin sees it in the organization's list.
type OrganizationInvitation struct {
	ID          uuid.UUID
	Email       string
	GrantsAdmin bool
	// Status is "pending", "accepted", "expired", or "revoked".
	Status string
	// InvitedByName is nil for an invitation created by the bootstrap command.
	InvitedByName *string
	CreatedAt     time.Time
	ExpiresAt     time.Time
	AcceptedAt    *time.Time
}

// InviteAdmin creates an invitation that makes whoever accepts it an admin of
// organizationID, on behalf of the admin actorID.
//
// This is how admin is given to someone who is not yet in the organization.
// For someone who already is, change their membership instead.
func (s *Service) InviteAdmin(ctx context.Context, actorID, organizationID uuid.UUID, email string) (Invitation, error) {
	email, err := mail.NormalizeAddress(email)
	if err != nil {
		return Invitation{}, &ValidationError{Fields: []FieldError{{"email", "must be a single email address"}}}
	}

	var created Invitation
	err = db.InTx(ctx, s.pool, func(q *dbgen.Queries) error {
		var err error
		created, err = s.createInvitation(ctx, q, newInvitation{
			organizationID: organizationID,
			grantsAdmin:    true,
			email:          email,
			invitedBy:      &actorID,
		})
		return err
	})
	if err != nil {
		return Invitation{}, err
	}
	return created, nil
}

// ListOrganizationInvitations returns the organization-level invitations,
// newest first. Campaign invitations are listed per campaign instead.
func (s *Service) ListOrganizationInvitations(ctx context.Context, organizationID uuid.UUID) ([]OrganizationInvitation, error) {
	rows, err := dbgen.New(s.pool).ListOrganizationInvitations(ctx, organizationID)
	if err != nil {
		return nil, fmt.Errorf("list organization invitations: %w", err)
	}
	invitations := make([]OrganizationInvitation, 0, len(rows))
	for _, row := range rows {
		invitations = append(invitations, OrganizationInvitation{
			ID:            row.ID,
			Email:         row.Email,
			GrantsAdmin:   row.GrantsAdmin,
			Status:        row.Status,
			InvitedByName: row.InvitedByName,
			CreatedAt:     row.CreatedAt,
			ExpiresAt:     row.ExpiresAt,
			AcceptedAt:    row.AcceptedAt,
		})
	}
	return invitations, nil
}

// RevokeOrganizationInvitation cancels an organization-level invitation so
// its link stops working. Revoking one that is already revoked is not an error.
//
// It returns ErrInvitationNotFound if the organization has no such
// invitation, including when the ID belongs to a campaign invitation, and
// ErrInvitationAccepted if the invitation has already been used.
func (s *Service) RevokeOrganizationInvitation(ctx context.Context, actorID, organizationID, invitationID uuid.UUID) error {
	return db.InTx(ctx, s.pool, func(q *dbgen.Queries) error {
		inv, err := q.LockOrganizationInvitation(ctx, dbgen.LockOrganizationInvitationParams{
			ID:             invitationID,
			OrganizationID: organizationID,
		})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrInvitationNotFound
		case err != nil:
			return fmt.Errorf("lock invitation: %w", err)
		case inv.AcceptedAt != nil:
			return ErrInvitationAccepted
		case inv.RevokedAt != nil:
			return nil
		}

		if err := q.RevokeInvitation(ctx, inv.ID); err != nil {
			return fmt.Errorf("revoke invitation: %w", err)
		}
		return audit.Record(ctx, q, audit.Entry{
			OrganizationID: organizationID,
			ActorUserID:    &actorID,
			Action:         "invitation.revoke",
			EntityType:     "invitation",
			EntityID:       inv.ID.String(),
			Detail:         map[string]any{"email": inv.Email, "grants_admin": inv.GrantsAdmin},
		})
	})
}
