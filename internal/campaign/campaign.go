// Package campaign manages organizations, campaigns, and the people in them:
// setup, invitations, and memberships.
package campaign

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
)

// Manager is who is making a change within a campaign. The caller has already
// established that this user may manage the campaign; this package does not
// check permissions again, it records who acted and applies the change.
type Manager struct {
	UserID         uuid.UUID
	OrganizationID uuid.UUID
	CampaignID     uuid.UUID
	// Admin is true for an organization admin, as opposed to a chair.
	Admin bool
}

// Service implements the package's operations on top of the database.
type Service struct {
	pool       *pgxpool.Pool
	now        func() time.Time
	reclassify func(ctx context.Context, campaignID uuid.UUID) error
	logger     *slog.Logger
}

// Options configures a Service.
type Options struct {
	// Now returns the current time. Nil means time.Now.
	Now func() time.Time
	// Reclassify reruns the message classification rules for one campaign.
	// The service calls it after it changes something those rules look at:
	// a sender address or the organization's internal domains. Nil means
	// nothing is reclassified.
	Reclassify func(ctx context.Context, campaignID uuid.UUID) error
	// Logger is told when reclassifying fails. Nil means slog.Default.
	Logger *slog.Logger
}

// NewService returns a Service that stores its state in pool's database.
func NewService(pool *pgxpool.Pool, opts Options) *Service {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{pool: pool, now: now, reclassify: opts.Reclassify, logger: logger}
}

// reclassifyTimeout bounds reclassifying one organization's campaigns.
const reclassifyTimeout = time.Minute

// classificationInputsChanged reruns the classification rules for every
// campaign of an organization. Call it after committing a change to something
// the rules look at. Sender addresses and internal domains belong to the
// organization, so a change to either can alter any of its campaigns.
//
// It never fails the caller. The change itself is already saved, and
// classifications are derived from it: a campaign that could not be
// reclassified now is put right by its next sync round. The failure is logged.
// It also finishes even if the request that caused it is abandoned.
func (s *Service) classificationInputsChanged(ctx context.Context, organizationID uuid.UUID) {
	if s.reclassify == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reclassifyTimeout)
	defer cancel()

	campaigns, err := dbgen.New(s.pool).ListOrganizationCampaigns(ctx, organizationID)
	if err != nil {
		s.logger.ErrorContext(ctx, "could not list campaigns to reclassify",
			"organization_id", organizationID, "error", err)
		return
	}
	for _, c := range campaigns {
		if err := s.reclassify(ctx, c.ID); err != nil {
			s.logger.ErrorContext(ctx, "reclassifying a campaign failed; its next sync round will retry",
				"campaign_id", c.ID, "error", err)
		}
	}
}
