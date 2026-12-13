package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Profile is what a signed-in user is and belongs to.
type Profile struct {
	UserID      uuid.UUID
	Email       string
	DisplayName string
	// Organization is nil for a user with no active organization membership,
	// such as someone who has signed in but not yet accepted an invitation.
	Organization *OrganizationMembership
	// Campaigns lists active memberships only. It is empty, never nil.
	Campaigns []CampaignMembership
}

// OrganizationMembership is the user's place in their organization.
type OrganizationMembership struct {
	OrganizationID uuid.UUID
	Name           string
	IsAdmin        bool
}

// CampaignMembership is the user's role in one campaign.
type CampaignMembership struct {
	CampaignID uuid.UUID
	Name       string
	Role       string
	Archived   bool
}

// Profile returns the user's own details and active memberships.
func (s *Service) Profile(ctx context.Context, userID uuid.UUID) (Profile, error) {
	user, err := s.q.GetUser(ctx, userID)
	if err != nil {
		return Profile{}, fmt.Errorf("load user: %w", err)
	}
	profile := Profile{
		UserID:      user.ID,
		Email:       user.Email,
		DisplayName: user.DisplayName,
		Campaigns:   []CampaignMembership{},
	}

	org, err := s.q.GetActiveOrganizationMembership(ctx, userID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// No organization: the profile is complete as it stands.
		return profile, nil
	case err != nil:
		return Profile{}, fmt.Errorf("load organization membership: %w", err)
	}
	profile.Organization = &OrganizationMembership{
		OrganizationID: org.ID,
		Name:           org.Name,
		IsAdmin:        org.IsAdmin,
	}

	campaigns, err := s.q.ListActiveCampaignMemberships(ctx, userID)
	if err != nil {
		return Profile{}, fmt.Errorf("load campaign memberships: %w", err)
	}
	for _, c := range campaigns {
		profile.Campaigns = append(profile.Campaigns, CampaignMembership{
			CampaignID: c.ID,
			Name:       c.Name,
			Role:       c.Role,
			Archived:   c.Archived,
		})
	}
	return profile, nil
}
