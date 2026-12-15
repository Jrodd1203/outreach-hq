package campaign

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Jrodd1203/outreach-hq/internal/audit"
	"github.com/Jrodd1203/outreach-hq/internal/db"
	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
)

const (
	maxOrganizationNameLength = 120
	maxInternalDomains        = 50
)

// ErrOrganizationNotFound means no organization has the given ID.
var ErrOrganizationNotFound = errors.New("organization not found")

// Organization is the group that owns a deployment.
type Organization struct {
	ID   uuid.UUID
	Name string
	// InternalDomains are the domains whose addresses belong to the
	// organization itself, so email to them is not outreach. Only domains an
	// admin has listed are internal; nothing is inferred. In particular the
	// domain members send from is not assumed internal, because a university
	// department can be a sponsor. Sorted, never nil.
	InternalDomains []string
}

// OrganizationChange says what to change. Nil fields are left alone. A
// non-nil InternalDomains replaces the whole list, so an empty list clears it.
type OrganizationChange struct {
	Name            *string
	InternalDomains *[]string
}

// GetOrganization returns one organization.
func (s *Service) GetOrganization(ctx context.Context, organizationID uuid.UUID) (Organization, error) {
	row, err := dbgen.New(s.pool).GetOrganization(ctx, organizationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Organization{}, ErrOrganizationNotFound
	}
	if err != nil {
		return Organization{}, fmt.Errorf("load organization: %w", err)
	}
	return organizationFromRow(row), nil
}

// UpdateOrganization changes the organization's settings on behalf of the
// admin actorID.
func (s *Service) UpdateOrganization(ctx context.Context, actorID, organizationID uuid.UUID, change OrganizationChange) (Organization, error) {
	var fields []FieldError
	if change.Name != nil {
		name := strings.TrimSpace(*change.Name)
		switch {
		case name == "":
			fields = append(fields, FieldError{"name", "is required"})
		case utf8.RuneCountInString(name) > maxOrganizationNameLength:
			fields = append(fields, FieldError{"name", fmt.Sprintf("must be at most %d characters", maxOrganizationNameLength)})
		}
		change.Name = &name
	}
	if change.InternalDomains != nil {
		domains, err := normalizeDomains(*change.InternalDomains)
		if err != nil {
			fields = append(fields, FieldError{"internal_domains", err.Error()})
		}
		change.InternalDomains = &domains
	}
	if len(fields) > 0 {
		return Organization{}, &ValidationError{Fields: fields}
	}

	var updated dbgen.Organization
	var domainsChanged bool
	err := db.InTx(ctx, s.pool, func(q *dbgen.Queries) error {
		domainsChanged = false
		current, err := q.LockOrganization(ctx, organizationID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrOrganizationNotFound
		}
		if err != nil {
			return fmt.Errorf("lock organization: %w", err)
		}
		updated = current

		detail := map[string]any{}
		name, domains := current.Name, current.InternalDomains
		if change.Name != nil && *change.Name != current.Name {
			name = *change.Name
			detail["name"] = map[string]any{"before": current.Name, "after": name}
		}
		if change.InternalDomains != nil && !slices.Equal(*change.InternalDomains, current.InternalDomains) {
			domains = *change.InternalDomains
			domainsChanged = true
			detail["internal_domains"] = map[string]any{"before": current.InternalDomains, "after": domains}
		}
		if len(detail) == 0 {
			// Nothing differs from what is stored: not a change, not audited.
			return nil
		}

		updated, err = q.UpdateOrganization(ctx, dbgen.UpdateOrganizationParams{
			ID:              organizationID,
			Name:            name,
			InternalDomains: domains,
		})
		if err != nil {
			return fmt.Errorf("update organization: %w", err)
		}
		return audit.Record(ctx, q, audit.Entry{
			OrganizationID: organizationID,
			ActorUserID:    &actorID,
			Action:         "organization.update",
			EntityType:     "organization",
			EntityID:       organizationID.String(),
			Detail:         detail,
		})
	})
	if err != nil {
		return Organization{}, err
	}
	if domainsChanged {
		s.classificationInputsChanged(ctx, organizationID)
	}
	return organizationFromRow(updated), nil
}

func organizationFromRow(row dbgen.Organization) Organization {
	domains := row.InternalDomains
	if domains == nil {
		domains = []string{}
	}
	return Organization{ID: row.ID, Name: row.Name, InternalDomains: domains}
}

// normalizeDomains returns the list lowercased, trimmed, de-duplicated, and
// sorted, or an error describing the first entry that is not a domain name.
// The returned message is written for the person who typed the list.
func normalizeDomains(raw []string) ([]string, error) {
	seen := map[string]bool{}
	domains := make([]string, 0, len(raw))
	for _, entry := range raw {
		domain := strings.ToLower(strings.TrimSpace(entry))
		// People paste "@example.org" as readily as "example.org".
		domain = strings.TrimPrefix(domain, "@")
		if !validDomain(domain) {
			return []string{}, fmt.Errorf("%q is not a domain name such as example.org", entry)
		}
		if !seen[domain] {
			seen[domain] = true
			domains = append(domains, domain)
		}
	}
	if len(domains) > maxInternalDomains {
		return []string{}, fmt.Errorf("must list at most %d domains", maxInternalDomains)
	}
	slices.Sort(domains)
	return domains, nil
}

// validDomain reports whether s is a plain host name with at least two
// labels: letters, digits, and inner hyphens, separated by dots. It is
// deliberately stricter than DNS allows, to catch pasted addresses and URLs.
func validDomain(s string) bool {
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	labels := strings.Split(s, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}
