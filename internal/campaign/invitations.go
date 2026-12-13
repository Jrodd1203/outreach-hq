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
	"github.com/Jrodd1203/outreach-hq/internal/token"
)

// InvitationLifetime is how long an invitation link works.
const InvitationLifetime = 7 * 24 * time.Hour

var (
	// ErrInvitationInvalid means the token does not identify an invitation
	// that can still be used. It deliberately does not say why: unknown,
	// expired, revoked, and already accepted look the same.
	ErrInvitationInvalid = errors.New("invitation is not valid")

	// ErrMembershipDeactivated means the user was a member and has been
	// deactivated. An invitation does not undo that; an admin or chair must
	// reactivate the member deliberately.
	ErrMembershipDeactivated = errors.New("membership is deactivated")
)

// Invitation is a newly created invitation.
type Invitation struct {
	ID uuid.UUID
	// Token is the secret in the invitation link. It exists only here and in
	// the link: the database stores its hash. Never log it.
	Token     string
	ExpiresAt time.Time
}

// InvitationPreview is what someone holding an invitation link may see before
// signing in: enough to recognize the invitation, and nothing about who else
// is involved.
type InvitationPreview struct {
	OrganizationName string
	// CampaignName and CampaignRole are nil for an organization-level invitation.
	CampaignName *string
	CampaignRole *string
	GrantsAdmin  bool
	ExpiresAt    time.Time
}

// newInvitation describes an invitation to create.
type newInvitation struct {
	organizationID uuid.UUID
	campaignID     *uuid.UUID
	campaignRole   *string
	grantsAdmin    bool
	email          string // already normalized
	invitedBy      *uuid.UUID
}

// createInvitation stores an invitation and its audit entry using q, which
// must belong to a transaction.
func (s *Service) createInvitation(ctx context.Context, q *dbgen.Queries, in newInvitation) (Invitation, error) {
	inviteToken, err := token.New()
	if err != nil {
		return Invitation{}, err
	}
	expiresAt := s.now().Add(InvitationLifetime)

	row, err := q.CreateInvitation(ctx, dbgen.CreateInvitationParams{
		OrganizationID: in.organizationID,
		CampaignID:     toNullUUID(in.campaignID),
		CampaignRole:   in.campaignRole,
		GrantsAdmin:    in.grantsAdmin,
		Email:          in.email,
		TokenHash:      token.Hash(inviteToken),
		InvitedBy:      toNullUUID(in.invitedBy),
		ExpiresAt:      expiresAt,
	})
	if err != nil {
		return Invitation{}, fmt.Errorf("store invitation: %w", err)
	}

	detail := map[string]any{"email": in.email, "grants_admin": in.grantsAdmin}
	if in.campaignRole != nil {
		detail["campaign_role"] = *in.campaignRole
	}
	if err := audit.Record(ctx, q, audit.Entry{
		OrganizationID: in.organizationID,
		CampaignID:     in.campaignID,
		ActorUserID:    in.invitedBy,
		Action:         "invitation.create",
		EntityType:     "invitation",
		EntityID:       row.ID.String(),
		Detail:         detail,
	}); err != nil {
		return Invitation{}, err
	}

	return Invitation{ID: row.ID, Token: inviteToken, ExpiresAt: expiresAt}, nil
}

// LookupInvitation describes the invitation behind inviteToken, or returns
// ErrInvitationInvalid. It changes nothing.
func (s *Service) LookupInvitation(ctx context.Context, inviteToken string) (InvitationPreview, error) {
	if !token.WellFormed(inviteToken) {
		return InvitationPreview{}, ErrInvitationInvalid
	}

	row, err := dbgen.New(s.pool).GetUsableInvitationPreview(ctx, token.Hash(inviteToken))
	if errors.Is(err, pgx.ErrNoRows) {
		return InvitationPreview{}, ErrInvitationInvalid
	}
	if err != nil {
		return InvitationPreview{}, fmt.Errorf("look up invitation: %w", err)
	}
	return InvitationPreview{
		OrganizationName: row.OrganizationName,
		CampaignName:     row.CampaignName,
		CampaignRole:     row.CampaignRole,
		GrantsAdmin:      row.GrantsAdmin,
		ExpiresAt:        row.ExpiresAt,
	}, nil
}

// AcceptInvitation gives userID whatever the invitation behind inviteToken
// grants, and uses the invitation up. Everything happens in one transaction:
// the memberships, the email alias, the invitation's new state, and the audit
// entry are all written, or none are.
//
// An invitation is single-use. Accepting it twice, even at the same moment,
// succeeds once and returns ErrInvitationInvalid the other time.
func (s *Service) AcceptInvitation(ctx context.Context, inviteToken string, userID uuid.UUID) error {
	if !token.WellFormed(inviteToken) {
		return ErrInvitationInvalid
	}

	return db.InTx(ctx, s.pool, func(q *dbgen.Queries) error {
		inv, err := q.LockUsableInvitation(ctx, token.Hash(inviteToken))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvitationInvalid
		}
		if err != nil {
			return fmt.Errorf("lock invitation: %w", err)
		}

		user, err := q.GetUser(ctx, userID)
		if err != nil {
			return fmt.Errorf("load accepting user: %w", err)
		}

		if err := joinOrganization(ctx, q, inv.OrganizationID, userID, inv.GrantsAdmin); err != nil {
			return err
		}
		if inv.CampaignID.Valid {
			if err := joinCampaign(ctx, q, inv.CampaignID.UUID, inv.OrganizationID, userID, *inv.CampaignRole); err != nil {
				return err
			}
		}

		// The address the member signs in with is the first one outreach is
		// attributed by. If another member already holds it, leave it alone:
		// a chair resolves that, and the invitation still succeeds.
		if _, err := q.AddEmailAliasIfFree(ctx, dbgen.AddEmailAliasIfFreeParams{
			OrganizationID: inv.OrganizationID,
			UserID:         userID,
			Address:        user.Email,
			CreatedBy:      uuid.NullUUID{UUID: userID, Valid: true},
		}); err != nil {
			return fmt.Errorf("register sign-in address as alias: %w", err)
		}

		if err := q.MarkInvitationAccepted(ctx, dbgen.MarkInvitationAcceptedParams{
			ID:         inv.ID,
			AcceptedBy: uuid.NullUUID{UUID: userID, Valid: true},
		}); err != nil {
			return fmt.Errorf("mark invitation accepted: %w", err)
		}

		var campaignID *uuid.UUID
		if inv.CampaignID.Valid {
			campaignID = &inv.CampaignID.UUID
		}
		return audit.Record(ctx, q, audit.Entry{
			OrganizationID: inv.OrganizationID,
			CampaignID:     campaignID,
			ActorUserID:    &userID,
			Action:         "invitation.accept",
			EntityType:     "invitation",
			EntityID:       inv.ID.String(),
		})
	})
}

// joinOrganization makes userID an active member of the organization, with
// admin rights if grantAdmin. An existing active membership is kept and can
// only gain admin, never lose it.
func joinOrganization(ctx context.Context, q *dbgen.Queries, organizationID, userID uuid.UUID, grantAdmin bool) error {
	member, err := q.GetOrganizationMember(ctx, dbgen.GetOrganizationMemberParams{
		OrganizationID: organizationID,
		UserID:         userID,
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if err := q.CreateOrganizationMember(ctx, dbgen.CreateOrganizationMemberParams{
			OrganizationID: organizationID,
			UserID:         userID,
			IsAdmin:        grantAdmin,
		}); err != nil {
			return fmt.Errorf("create organization membership: %w", err)
		}
		return nil
	case err != nil:
		return fmt.Errorf("load organization membership: %w", err)
	case member.DeactivatedAt != nil:
		return ErrMembershipDeactivated
	case grantAdmin && !member.IsAdmin:
		if err := q.GrantOrganizationAdmin(ctx, dbgen.GrantOrganizationAdminParams{
			OrganizationID: organizationID,
			UserID:         userID,
		}); err != nil {
			return fmt.Errorf("grant organization admin: %w", err)
		}
	}
	return nil
}

// joinCampaign makes userID an active member of the campaign with role. An
// existing active membership is left exactly as it is: changing someone's
// role is a separate, deliberate action.
func joinCampaign(ctx context.Context, q *dbgen.Queries, campaignID, organizationID, userID uuid.UUID, role string) error {
	member, err := q.GetCampaignMember(ctx, dbgen.GetCampaignMemberParams{
		CampaignID: campaignID,
		UserID:     userID,
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if err := q.CreateCampaignMember(ctx, dbgen.CreateCampaignMemberParams{
			CampaignID:     campaignID,
			OrganizationID: organizationID,
			UserID:         userID,
			Role:           role,
		}); err != nil {
			return fmt.Errorf("create campaign membership: %w", err)
		}
		return nil
	case err != nil:
		return fmt.Errorf("load campaign membership: %w", err)
	case member.DeactivatedAt != nil:
		return ErrMembershipDeactivated
	}
	return nil
}

func toNullUUID(id *uuid.UUID) uuid.NullUUID {
	if id == nil {
		return uuid.NullUUID{}
	}
	return uuid.NullUUID{UUID: *id, Valid: true}
}
