package campaign

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Jrodd1203/outreach-hq/internal/audit"
	"github.com/Jrodd1203/outreach-hq/internal/db"
	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
	"github.com/Jrodd1203/outreach-hq/internal/mail"
)

var (
	// ErrAliasExists means the member already has this address.
	ErrAliasExists = errors.New("the member already has this address")

	// ErrAliasTaken means the address is registered to a different member.
	// An address identifies one sender, so it cannot belong to two people.
	ErrAliasTaken = errors.New("the address is registered to another member")

	// ErrAliasNotFound means the member has no alias with that ID.
	ErrAliasNotFound = errors.New("alias not found")
)

// AddAlias registers address as one that userID sends outreach from, so that
// email from it is attributed to them. The member may be active or not:
// registering an old address is how past outreach gets attributed.
//
// It returns ErrMemberNotFound if userID is not a member of m's campaign,
// ErrAliasExists if they already have the address, and ErrAliasTaken if
// another member of the organization does.
func (s *Service) AddAlias(ctx context.Context, m Manager, userID uuid.UUID, address string) (Alias, error) {
	address, err := mail.NormalizeAddress(address)
	if err != nil {
		return Alias{}, &ValidationError{Fields: []FieldError{{"address", "must be a single email address"}}}
	}

	var created dbgen.EmailAlias
	err = db.InTx(ctx, s.pool, func(q *dbgen.Queries) error {
		if err := requireCampaignMember(ctx, q, m.CampaignID, userID); err != nil {
			return err
		}

		owner, err := q.GetEmailAliasOwner(ctx, dbgen.GetEmailAliasOwnerParams{
			OrganizationID: m.OrganizationID,
			Address:        address,
		})
		switch {
		case err == nil && owner == userID:
			return ErrAliasExists
		case err == nil:
			return ErrAliasTaken
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("look up alias owner: %w", err)
		}

		created, err = q.CreateEmailAlias(ctx, dbgen.CreateEmailAliasParams{
			OrganizationID: m.OrganizationID,
			UserID:         userID,
			Address:        address,
			CreatedBy:      uuid.NullUUID{UUID: m.UserID, Valid: true},
		})
		if isUniqueViolation(err) {
			// Someone registered the address between the check and the insert.
			return ErrAliasTaken
		}
		if err != nil {
			return fmt.Errorf("create alias: %w", err)
		}

		return audit.Record(ctx, q, audit.Entry{
			OrganizationID: m.OrganizationID,
			CampaignID:     &m.CampaignID,
			ActorUserID:    &m.UserID,
			Action:         "alias.add",
			EntityType:     "email_alias",
			EntityID:       created.ID.String(),
			Detail:         map[string]any{"user_id": userID.String(), "address": address},
		})
	})
	if err != nil {
		return Alias{}, err
	}
	s.classificationInputsChanged(ctx, m.OrganizationID)
	return Alias{ID: created.ID, Address: created.Address}, nil
}

// RemoveAlias unregisters one of userID's addresses. Outreach already
// attributed through it stays attributed; only future matching stops.
//
// It returns ErrMemberNotFound if userID is not a member of m's campaign and
// ErrAliasNotFound if the alias is not theirs.
func (s *Service) RemoveAlias(ctx context.Context, m Manager, userID, aliasID uuid.UUID) error {
	err := db.InTx(ctx, s.pool, func(q *dbgen.Queries) error {
		if err := requireCampaignMember(ctx, q, m.CampaignID, userID); err != nil {
			return err
		}

		address, err := q.DeleteEmailAlias(ctx, dbgen.DeleteEmailAliasParams{
			ID:             aliasID,
			OrganizationID: m.OrganizationID,
			UserID:         userID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAliasNotFound
		}
		if err != nil {
			return fmt.Errorf("delete alias: %w", err)
		}

		return audit.Record(ctx, q, audit.Entry{
			OrganizationID: m.OrganizationID,
			CampaignID:     &m.CampaignID,
			ActorUserID:    &m.UserID,
			Action:         "alias.remove",
			EntityType:     "email_alias",
			EntityID:       aliasID.String(),
			Detail:         map[string]any{"user_id": userID.String(), "address": address},
		})
	})
	if err != nil {
		return err
	}
	// Mail already attributed through the address stays attributed. What
	// changes is mail that was only ever internal because of it.
	s.classificationInputsChanged(ctx, m.OrganizationID)
	return nil
}

// requireCampaignMember returns ErrMemberNotFound unless userID has a
// membership of campaignID, active or not.
func requireCampaignMember(ctx context.Context, q *dbgen.Queries, campaignID, userID uuid.UUID) error {
	_, err := q.GetCampaignMember(ctx, dbgen.GetCampaignMemberParams{CampaignID: campaignID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrMemberNotFound
	}
	if err != nil {
		return fmt.Errorf("load campaign member: %w", err)
	}
	return nil
}
