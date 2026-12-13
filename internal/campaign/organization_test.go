package campaign_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
)

func TestGetOrganization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, _ := e.admin(t)

	got, err := e.svc.GetOrganization(ctx, org)
	if err != nil {
		t.Fatalf("GetOrganization() error = %v", err)
	}
	if got.ID != org || got.Name != "Example Org" {
		t.Errorf("organization = %+v, want Example Org", got)
	}
	if got.InternalDomains == nil || len(got.InternalDomains) != 0 {
		t.Errorf("internal domains = %#v, want an empty, non-nil list", got.InternalDomains)
	}

	if _, err := e.svc.GetOrganization(ctx, uuid.New()); !errors.Is(err, campaign.ErrOrganizationNotFound) {
		t.Errorf("GetOrganization(unknown) error = %v, want ErrOrganizationNotFound", err)
	}
}

func TestUpdateOrganization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, admin := e.admin(t)

	name := "  Renamed Org  "
	domains := []string{" GDG.Example.org ", "@club.example.org", "gdg.example.org"}
	updated, err := e.svc.UpdateOrganization(ctx, admin, org, campaign.OrganizationChange{Name: &name, InternalDomains: &domains})
	if err != nil {
		t.Fatalf("UpdateOrganization() error = %v", err)
	}
	if updated.Name != "Renamed Org" {
		t.Errorf("name = %q, want it trimmed", updated.Name)
	}
	// Lowercased, the leading @ dropped, duplicates removed, sorted.
	if want := []string{"club.example.org", "gdg.example.org"}; !slices.Equal(updated.InternalDomains, want) {
		t.Errorf("internal domains = %v, want %v", updated.InternalDomains, want)
	}

	t.Run("it is stored", func(t *testing.T) {
		got, err := e.svc.GetOrganization(ctx, org)
		if err != nil {
			t.Fatalf("GetOrganization() error = %v", err)
		}
		if got.Name != "Renamed Org" || !slices.Equal(got.InternalDomains, []string{"club.example.org", "gdg.example.org"}) {
			t.Errorf("stored = %+v", got)
		}
	})

	t.Run("it is audited once, with before and after for each field", func(t *testing.T) {
		if n := e.count(t,
			`SELECT count(*) FROM audit_logs
			 WHERE action = 'organization.update' AND actor_user_id = $1
			   AND detail->'name'->>'before' = 'Example Org' AND detail->'name'->>'after' = 'Renamed Org'
			   AND detail->'internal_domains'->'after' = '["club.example.org", "gdg.example.org"]'::jsonb`,
			admin); n != 1 {
			t.Error("the update was not audited with before and after values")
		}
	})

	t.Run("a field that is left out is not changed", func(t *testing.T) {
		only := "Only The Name"
		updated, err := e.svc.UpdateOrganization(ctx, admin, org, campaign.OrganizationChange{Name: &only})
		if err != nil {
			t.Fatalf("UpdateOrganization() error = %v", err)
		}
		if len(updated.InternalDomains) != 2 {
			t.Errorf("internal domains = %v, want them untouched", updated.InternalDomains)
		}
	})

	t.Run("an empty list clears the domains", func(t *testing.T) {
		none := []string{}
		updated, err := e.svc.UpdateOrganization(ctx, admin, org, campaign.OrganizationChange{InternalDomains: &none})
		if err != nil {
			t.Fatalf("UpdateOrganization() error = %v", err)
		}
		if updated.InternalDomains == nil || len(updated.InternalDomains) != 0 {
			t.Errorf("internal domains = %#v, want an empty, non-nil list", updated.InternalDomains)
		}
	})

	t.Run("sending what is already stored changes and audits nothing", func(t *testing.T) {
		before := e.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'organization.update'`)
		same, none := "Only The Name", []string{}
		if _, err := e.svc.UpdateOrganization(ctx, admin, org, campaign.OrganizationChange{Name: &same, InternalDomains: &none}); err != nil {
			t.Fatalf("UpdateOrganization() error = %v", err)
		}
		if _, err := e.svc.UpdateOrganization(ctx, admin, org, campaign.OrganizationChange{}); err != nil {
			t.Fatalf("UpdateOrganization(empty) error = %v", err)
		}
		if after := e.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'organization.update'`); after != before {
			t.Errorf("%d audit entries were written for requests that changed nothing", after-before)
		}
	})
}

func TestUpdateOrganizationValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, admin := e.admin(t)

	strPtr := func(s string) *string { return &s }
	listPtr := func(s ...string) *[]string { return &s }
	// 51 distinct, valid domains: one more than is allowed.
	tooMany := make([]string, 51)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("d%02d.example.org", i)
	}

	tests := []struct {
		name      string
		change    campaign.OrganizationChange
		wantField string
	}{
		{"blank name", campaign.OrganizationChange{Name: strPtr("   ")}, "name"},
		{"name too long", campaign.OrganizationChange{Name: strPtr(strings.Repeat("x", 121))}, "name"},
		{"an email address, not a domain", campaign.OrganizationChange{InternalDomains: listPtr("someone@example.org")}, "internal_domains"},
		{"a URL, not a domain", campaign.OrganizationChange{InternalDomains: listPtr("https://example.org")}, "internal_domains"},
		{"a single label", campaign.OrganizationChange{InternalDomains: listPtr("localhost")}, "internal_domains"},
		{"an empty entry", campaign.OrganizationChange{InternalDomains: listPtr("example.org", "")}, "internal_domains"},
		{"a wildcard", campaign.OrganizationChange{InternalDomains: listPtr("*.example.org")}, "internal_domains"},
		{"a label starting with a hyphen", campaign.OrganizationChange{InternalDomains: listPtr("-bad.example.org")}, "internal_domains"},
		{"a trailing dot", campaign.OrganizationChange{InternalDomains: listPtr("example.org.")}, "internal_domains"},
		{"spaces inside", campaign.OrganizationChange{InternalDomains: listPtr("exa mple.org")}, "internal_domains"},
		{"too many domains", campaign.OrganizationChange{InternalDomains: &tooMany}, "internal_domains"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := e.svc.UpdateOrganization(ctx, admin, org, tt.change)
			var invalid *campaign.ValidationError
			if !errors.As(err, &invalid) {
				t.Fatalf("UpdateOrganization() error = %v, want a ValidationError", err)
			}
			if len(invalid.Fields) != 1 || invalid.Fields[0].Field != tt.wantField {
				t.Errorf("fields = %+v, want exactly %q", invalid.Fields, tt.wantField)
			}
		})
	}

	t.Run("the limit is on distinct domains, and the message says so", func(t *testing.T) {
		_, err := e.svc.UpdateOrganization(ctx, admin, org, campaign.OrganizationChange{InternalDomains: &tooMany})
		if err == nil || !strings.Contains(err.Error(), "at most 50") {
			t.Errorf("error = %v, want it to state the limit", err)
		}
		// The same 50 domains listed twice is 50 domains, which is allowed.
		doubled := append(slices.Clone(tooMany[:50]), tooMany[:50]...)
		if _, err := e.svc.UpdateOrganization(ctx, admin, org, campaign.OrganizationChange{InternalDomains: &doubled}); err != nil {
			t.Errorf("50 distinct domains listed twice were refused: %v", err)
		}
		none := []string{}
		if _, err := e.svc.UpdateOrganization(ctx, admin, org, campaign.OrganizationChange{InternalDomains: &none}); err != nil {
			t.Fatalf("clear domains: %v", err)
		}
	})

	t.Run("both problems are reported at once", func(t *testing.T) {
		_, err := e.svc.UpdateOrganization(ctx, admin, org, campaign.OrganizationChange{Name: strPtr(""), InternalDomains: listPtr("nope")})
		var invalid *campaign.ValidationError
		if !errors.As(err, &invalid) || len(invalid.Fields) != 2 {
			t.Errorf("error = %v, want a ValidationError naming both fields", err)
		}
	})

	got, err := e.svc.GetOrganization(ctx, org)
	if err != nil {
		t.Fatalf("GetOrganization() error = %v", err)
	}
	if got.Name != "Example Org" || len(got.InternalDomains) != 0 {
		t.Errorf("rejected input changed the organization: %+v", got)
	}
	// Two legitimate updates happened above: setting 50 domains and clearing them.
	if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'organization.update'`); n != 2 {
		t.Errorf("%d organization.update audit entries, want 2: rejected input must not be audited", n)
	}
}
