package campaign

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Jrodd1203/outreach-hq/internal/audit"
	"github.com/Jrodd1203/outreach-hq/internal/db"
	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
	"github.com/Jrodd1203/outreach-hq/internal/mail"
)

var (
	// ErrAlreadyBootstrapped means the organization exists and has an active
	// admin. From then on, admins are invited from inside the application.
	ErrAlreadyBootstrapped = errors.New("the organization already has an active admin")

	// ErrOrganizationNameRequired means no name was given for a new organization.
	ErrOrganizationNameRequired = errors.New("organization name is required")
)

// BootstrapResult is the outcome of Bootstrap.
type BootstrapResult struct {
	OrganizationID   uuid.UUID
	OrganizationName string
	// Created is false when the organization already existed and only a new
	// admin invitation was issued.
	Created    bool
	Invitation Invitation
}

// Bootstrap prepares a new deployment: it creates the organization and an
// invitation that makes whoever accepts it an admin. It is run from the
// command line by the operator, so the first admin is established by someone
// with access to the server, not by a claim in a sign-in.
//
// A deployment has one organization. If it already exists but has no active
// admin, for example because the first invitation expired unused, Bootstrap
// issues a fresh admin invitation, cancels the earlier ones, and leaves the
// organization as it is. Once an active admin exists it returns
// ErrAlreadyBootstrapped.
func (s *Service) Bootstrap(ctx context.Context, organizationName, adminEmail string) (BootstrapResult, error) {
	adminEmail, err := mail.NormalizeAddress(adminEmail)
	if err != nil {
		return BootstrapResult{}, err
	}
	organizationName = strings.TrimSpace(organizationName)

	var result BootstrapResult
	err = db.InTx(ctx, s.pool, func(q *dbgen.Queries) error {
		if err := q.LockBootstrap(ctx); err != nil {
			return fmt.Errorf("lock bootstrap: %w", err)
		}

		org, err := q.GetFirstOrganization(ctx)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			if organizationName == "" {
				return ErrOrganizationNameRequired
			}
			if org, err = q.CreateOrganization(ctx, organizationName); err != nil {
				return fmt.Errorf("create organization: %w", err)
			}
			result.Created = true
			if err := audit.Record(ctx, q, audit.Entry{
				OrganizationID: org.ID,
				Action:         "organization.bootstrap",
				EntityType:     "organization",
				EntityID:       org.ID.String(),
				Detail:         map[string]any{"name": org.Name},
			}); err != nil {
				return err
			}
		case err != nil:
			return fmt.Errorf("load organization: %w", err)
		default:
			admins, err := q.CountActiveAdmins(ctx, org.ID)
			if err != nil {
				return fmt.Errorf("count admins: %w", err)
			}
			if admins > 0 {
				return ErrAlreadyBootstrapped
			}
			// An earlier bootstrap link may be lost or in the wrong hands.
			if _, err := q.RevokePendingBootstrapInvitations(ctx, org.ID); err != nil {
				return fmt.Errorf("revoke earlier bootstrap invitations: %w", err)
			}
		}

		result.OrganizationID = org.ID
		result.OrganizationName = org.Name
		result.Invitation, err = s.createInvitation(ctx, q, newInvitation{
			organizationID: org.ID,
			grantsAdmin:    true,
			email:          adminEmail,
		})
		return err
	})
	if err != nil {
		return BootstrapResult{}, err
	}
	return result, nil
}
