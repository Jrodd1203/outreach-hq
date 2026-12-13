package audit_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jrodd1203/outreach-hq/internal/audit"
	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
	"github.com/Jrodd1203/outreach-hq/internal/dbtest"
)

// history is a database with a known set of audit entries across two
// organizations and two campaigns.
type history struct {
	pool                 *pgxpool.Pool
	log                  *audit.Log
	org, otherOrg        uuid.UUID
	campaignA, campaignB uuid.UUID
	chair, lead          uuid.UUID
}

func newHistory(t *testing.T) history {
	t.Helper()
	ctx := context.Background()
	pool := dbtest.NewPool(t)
	q := dbgen.New(pool)
	h := history{pool: pool, log: audit.NewLog(pool)}

	mustOrg := func(name string) uuid.UUID {
		org, err := q.CreateOrganization(ctx, name)
		if err != nil {
			t.Fatalf("CreateOrganization() error = %v", err)
		}
		return org.ID
	}
	mustUser := func(name string) uuid.UUID {
		user, err := q.CreateUser(ctx, dbgen.CreateUserParams{
			OidcIssuer: "https://issuer.example", OidcSubject: name, Email: name + "@example.org", DisplayName: name,
		})
		if err != nil {
			t.Fatalf("CreateUser() error = %v", err)
		}
		return user.ID
	}
	mustCampaign := func(org uuid.UUID, name string) uuid.UUID {
		var id uuid.UUID
		if err := pool.QueryRow(ctx,
			`INSERT INTO campaigns (organization_id, name, timezone, starts_on)
			 VALUES ($1, $2, 'UTC', '2026-09-01') RETURNING id`, org, name).Scan(&id); err != nil {
			t.Fatalf("insert campaign: %v", err)
		}
		return id
	}

	h.org, h.otherOrg = mustOrg("Example Org"), mustOrg("Other Org")
	h.chair, h.lead = mustUser("chair"), mustUser("lead")
	h.campaignA, h.campaignB = mustCampaign(h.org, "Campaign A"), mustCampaign(h.org, "Campaign B")

	record := func(org uuid.UUID, campaign, actor *uuid.UUID, action string) {
		t.Helper()
		if err := audit.Record(ctx, q, audit.Entry{
			OrganizationID: org, CampaignID: campaign, ActorUserID: actor,
			Action: action, EntityType: "example", EntityID: action,
			Detail: map[string]any{"note": action},
		}); err != nil {
			t.Fatalf("Record(%s) error = %v", action, err)
		}
	}
	// Oldest first. The numbers make the expected order easy to read.
	record(h.org, nil, nil, "1.organization.bootstrap")
	record(h.org, &h.campaignA, &h.chair, "2.campaign-a.by-chair")
	record(h.org, &h.campaignB, &h.chair, "3.campaign-b.by-chair")
	record(h.org, &h.campaignA, &h.lead, "4.campaign-a.by-lead")
	record(h.otherOrg, nil, &h.chair, "5.other-organization")
	record(h.org, nil, &h.chair, "6.organization.by-chair")
	record(h.org, &h.campaignA, &h.chair, "7.campaign-a.by-chair")
	return h
}

func actions(items []audit.Item) string {
	out := ""
	for i, item := range items {
		if i > 0 {
			out += " "
		}
		out += item.Action[:1]
	}
	return out
}

func TestListFilters(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHistory(t)
	action := "4.campaign-a.by-lead"

	tests := []struct {
		name   string
		filter audit.Filter
		want   string // first character of each action, newest first
	}{
		{"a whole organization, newest first", audit.Filter{OrganizationID: h.org}, "7 6 4 3 2 1"},
		{"never another organization's entries", audit.Filter{OrganizationID: h.otherOrg}, "5"},
		{"one campaign, without organization-level entries", audit.Filter{OrganizationID: h.org, CampaignID: &h.campaignA}, "7 4 2"},
		{"the other campaign", audit.Filter{OrganizationID: h.org, CampaignID: &h.campaignB}, "3"},
		{"one actor", audit.Filter{OrganizationID: h.org, ActorUserID: &h.lead}, "4"},
		{"one actor within one campaign", audit.Filter{OrganizationID: h.org, CampaignID: &h.campaignA, ActorUserID: &h.chair}, "7 2"},
		{"one action", audit.Filter{OrganizationID: h.org, Action: &action}, "4"},
		{"a campaign of a different organization matches nothing", audit.Filter{OrganizationID: h.otherOrg, CampaignID: &h.campaignA}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page, err := h.log.List(ctx, tt.filter)
			if err != nil {
				t.Fatalf("List() error = %v", err)
			}
			if got := actions(page.Items); got != tt.want {
				t.Errorf("entries = %q, want %q", got, tt.want)
			}
			if page.Next != nil {
				t.Errorf("Next = %d, want nil: everything fits on one page", *page.Next)
			}
			if page.Items == nil {
				t.Error("Items is nil, want an empty list")
			}
		})
	}
}

func TestListItemContents(t *testing.T) {
	t.Parallel()
	h := newHistory(t)

	page, err := h.log.List(context.Background(), audit.Filter{OrganizationID: h.org})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}

	newest, oldest := page.Items[0], page.Items[len(page.Items)-1]
	if newest.ActorUserID == nil || *newest.ActorUserID != h.chair || newest.ActorName == nil || *newest.ActorName != "chair" {
		t.Errorf("newest actor = %v / %v, want the chair with their name", newest.ActorUserID, newest.ActorName)
	}
	if newest.CampaignID == nil || *newest.CampaignID != h.campaignA {
		t.Errorf("newest campaign = %v, want campaign A", newest.CampaignID)
	}
	if newest.EntityType != "example" || newest.Detail["note"] != "7.campaign-a.by-chair" || newest.CreatedAt.IsZero() {
		t.Errorf("newest = %+v, want its entity, detail, and time", newest)
	}
	// The bootstrap entry: no actor, no campaign.
	if oldest.ActorUserID != nil || oldest.ActorName != nil || oldest.CampaignID != nil {
		t.Errorf("oldest = %+v, want no actor and no campaign", oldest)
	}
}

func TestListPaginatesWithoutGapsOrRepeats(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHistory(t)

	for _, size := range []int{1, 2, 3, 5, 6, 7} {
		t.Run(fmt.Sprintf("page size %d", size), func(t *testing.T) {
			var seen []audit.Item
			filter := audit.Filter{OrganizationID: h.org, Limit: size}
			for pages := 0; ; pages++ {
				if pages > 10 {
					t.Fatal("pagination did not end")
				}
				page, err := h.log.List(ctx, filter)
				if err != nil {
					t.Fatalf("List() error = %v", err)
				}
				if len(page.Items) > size {
					t.Fatalf("page has %d items, want at most %d", len(page.Items), size)
				}
				seen = append(seen, page.Items...)
				if page.Next == nil {
					break
				}
				if len(page.Items) != size {
					t.Fatalf("a page that is not the last has %d items, want %d", len(page.Items), size)
				}
				filter.Before = page.Next
			}
			if got, want := actions(seen), "7 6 4 3 2 1"; got != want {
				t.Errorf("all pages together = %q, want %q", got, want)
			}
		})
	}

	t.Run("an entry written while paging does not shift later pages", func(t *testing.T) {
		first, err := h.log.List(ctx, audit.Filter{OrganizationID: h.org, Limit: 2})
		if err != nil {
			t.Fatalf("List() error = %v", err)
		}
		if err := audit.Record(ctx, dbgen.New(h.pool), audit.Entry{
			OrganizationID: h.org, Action: "8.written-during-paging", EntityType: "example", EntityID: "x",
		}); err != nil {
			t.Fatalf("Record() error = %v", err)
		}
		second, err := h.log.List(ctx, audit.Filter{OrganizationID: h.org, Limit: 2, Before: first.Next})
		if err != nil {
			t.Fatalf("List() error = %v", err)
		}
		if got, want := actions(second.Items), "4 3"; got != want {
			t.Errorf("second page = %q, want %q: the new entry must not push older ones onto it", got, want)
		}
	})
}

func TestListPageSizeLimits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHistory(t)

	for _, bad := range []int{-1, audit.MaxPageSize + 1} {
		if _, err := h.log.List(ctx, audit.Filter{OrganizationID: h.org, Limit: bad}); err == nil {
			t.Errorf("List(limit %d) error = nil, want an error", bad)
		}
	}
	for _, ok := range []int{0, 1, audit.MaxPageSize} {
		if _, err := h.log.List(ctx, audit.Filter{OrganizationID: h.org, Limit: ok}); err != nil {
			t.Errorf("List(limit %d) error = %v, want nil", ok, err)
		}
	}
}
