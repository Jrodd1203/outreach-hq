package campaign_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
)

func date(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

func ptr[T any](v T) *T { return &v }

// admin bootstraps the organization and returns it with an admin user.
func (e env) admin(t *testing.T) (org, user uuid.UUID) {
	t.Helper()
	org, inviteToken := e.bootstrap(t)
	user = e.user(t, "admin@example.org")
	if err := e.svc.AcceptInvitation(context.Background(), inviteToken, user); err != nil {
		t.Fatalf("AcceptInvitation() error = %v", err)
	}
	return org, user
}

func validCampaign() campaign.CampaignSettings {
	return campaign.CampaignSettings{
		Name:          "Example Hackathon 2027",
		Timezone:      "America/New_York",
		StartsOn:      date(2026, time.September, 1),
		EndsOn:        ptr(date(2027, time.February, 19)),
		EventStartsOn: ptr(date(2027, time.February, 20)),
		EventEndsOn:   ptr(date(2027, time.February, 21)),
	}
}

func TestCreateCampaign(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, admin := e.admin(t)

	in := validCampaign()
	in.Name = "  Example Hackathon 2027  "
	created, err := e.svc.CreateCampaign(ctx, admin, org, in)
	if err != nil {
		t.Fatalf("CreateCampaign() error = %v", err)
	}
	if created.Name != "Example Hackathon 2027" || created.Timezone != "America/New_York" ||
		created.OrganizationID != org || created.Archived {
		t.Errorf("created = %+v, want the trimmed name, the zone, the organization, not archived", created)
	}

	t.Run("dates round-trip as calendar dates", func(t *testing.T) {
		got, err := e.svc.GetCampaign(ctx, created.ID)
		if err != nil {
			t.Fatalf("GetCampaign() error = %v", err)
		}
		if got.StartsOn.Format(time.DateOnly) != "2026-09-01" ||
			got.EndsOn == nil || got.EndsOn.Format(time.DateOnly) != "2027-02-19" ||
			got.EventStartsOn == nil || got.EventStartsOn.Format(time.DateOnly) != "2027-02-20" ||
			got.EventEndsOn == nil || got.EventEndsOn.Format(time.DateOnly) != "2027-02-21" {
			t.Errorf("dates = %+v, want the dates that were given", got)
		}
	})

	t.Run("the creator is not made a campaign member", func(t *testing.T) {
		if n := e.count(t, `SELECT count(*) FROM campaign_members WHERE campaign_id = $1`, created.ID); n != 0 {
			t.Errorf("%d campaign members after creation, want 0", n)
		}
	})

	t.Run("creation is audited against the campaign and the actor", func(t *testing.T) {
		if n := e.count(t,
			`SELECT count(*) FROM audit_logs WHERE action = 'campaign.create' AND campaign_id = $1 AND actor_user_id = $2`,
			created.ID, admin); n != 1 {
			t.Errorf("%d campaign.create audit entries, want 1", n)
		}
	})

	t.Run("optional dates may be left out", func(t *testing.T) {
		minimal, err := e.svc.CreateCampaign(ctx, admin, org, campaign.CampaignSettings{
			Name: "Minimal", Timezone: "UTC", StartsOn: date(2026, time.September, 1),
		})
		if err != nil {
			t.Fatalf("CreateCampaign() error = %v", err)
		}
		if minimal.EndsOn != nil || minimal.EventStartsOn != nil || minimal.EventEndsOn != nil {
			t.Errorf("minimal = %+v, want no optional dates", minimal)
		}
	})
}

func TestCreateCampaignValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, admin := e.admin(t)

	tests := []struct {
		name      string
		change    func(*campaign.CampaignSettings)
		wantField string
	}{
		{"blank name", func(c *campaign.CampaignSettings) { c.Name = "   " }, "name"},
		{"name too long", func(c *campaign.CampaignSettings) { c.Name = strings.Repeat("x", 121) }, "name"},
		{"empty time zone", func(c *campaign.CampaignSettings) { c.Timezone = "" }, "timezone"},
		{"the server's local zone", func(c *campaign.CampaignSettings) { c.Timezone = "Local" }, "timezone"},
		{"a zone that does not exist", func(c *campaign.CampaignSettings) { c.Timezone = "Mars/Olympus_Mons" }, "timezone"},
		{"an abbreviation, not a zone name", func(c *campaign.CampaignSettings) { c.Timezone = "Eastern" }, "timezone"},
		{"no start date", func(c *campaign.CampaignSettings) { c.StartsOn = time.Time{} }, "starts_on"},
		{"ends before it starts", func(c *campaign.CampaignSettings) { c.EndsOn = ptr(date(2026, time.August, 31)) }, "ends_on"},
		{"event ends before it starts", func(c *campaign.CampaignSettings) { c.EventEndsOn = ptr(date(2027, time.February, 19)) }, "event_ends_on"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := validCampaign()
			tt.change(&in)

			_, err := e.svc.CreateCampaign(ctx, admin, org, in)
			var invalid *campaign.ValidationError
			if !errors.As(err, &invalid) {
				t.Fatalf("CreateCampaign() error = %v, want a ValidationError", err)
			}
			if len(invalid.Fields) != 1 || invalid.Fields[0].Field != tt.wantField {
				t.Errorf("fields = %+v, want exactly %q", invalid.Fields, tt.wantField)
			}
		})
	}

	t.Run("every problem is reported at once", func(t *testing.T) {
		_, err := e.svc.CreateCampaign(ctx, admin, org, campaign.CampaignSettings{})
		var invalid *campaign.ValidationError
		if !errors.As(err, &invalid) {
			t.Fatalf("CreateCampaign() error = %v, want a ValidationError", err)
		}
		if len(invalid.Fields) != 3 {
			t.Errorf("fields = %+v, want name, timezone, and starts_on", invalid.Fields)
		}
	})

	if n := e.count(t, `SELECT count(*) FROM campaigns`); n != 0 {
		t.Errorf("rejected input created %d campaigns", n)
	}
}

func TestCampaignNamesAreUniqueWithinAnOrganization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, admin := e.admin(t)

	if _, err := e.svc.CreateCampaign(ctx, admin, org, validCampaign()); err != nil {
		t.Fatalf("CreateCampaign() error = %v", err)
	}
	_, err := e.svc.CreateCampaign(ctx, admin, org, validCampaign())
	var invalid *campaign.ValidationError
	if !errors.As(err, &invalid) || len(invalid.Fields) != 1 || invalid.Fields[0].Field != "name" {
		t.Fatalf("second CreateCampaign() error = %v, want a ValidationError on name", err)
	}
	if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'campaign.create'`); n != 1 {
		t.Errorf("%d campaign.create audit entries, want 1: the refused attempt must not be audited", n)
	}
}

func TestGetCampaignNotFound(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if _, err := e.svc.GetCampaign(context.Background(), uuid.New()); !errors.Is(err, campaign.ErrCampaignNotFound) {
		t.Errorf("GetCampaign(unknown) error = %v, want ErrCampaignNotFound", err)
	}
}

func TestListCampaigns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	org, admin := e.admin(t)

	older := validCampaign()
	older.Name, older.StartsOn, older.EndsOn = "Older", date(2025, time.September, 1), nil
	newer := validCampaign()
	newer.Name = "Newer"
	olderCampaign, err := e.svc.CreateCampaign(ctx, admin, org, older)
	if err != nil {
		t.Fatalf("CreateCampaign(older) error = %v", err)
	}
	newerCampaign, err := e.svc.CreateCampaign(ctx, admin, org, newer)
	if err != nil {
		t.Fatalf("CreateCampaign(newer) error = %v", err)
	}

	names := func(list []campaign.CampaignForUser) string {
		parts := make([]string, len(list))
		for i, c := range list {
			parts[i] = c.Name + ":" + c.Access
		}
		return strings.Join(parts, ", ")
	}

	t.Run("an admin sees every campaign, newest first", func(t *testing.T) {
		list, err := e.svc.ListCampaigns(ctx, admin)
		if err != nil {
			t.Fatalf("ListCampaigns() error = %v", err)
		}
		if got, want := names(list), "Newer:admin, Older:admin"; got != want {
			t.Errorf("campaigns = %s, want %s", got, want)
		}
	})

	lead := e.user(t, "lead@example.org")
	e.exec(t, `INSERT INTO organization_members (organization_id, user_id) VALUES ($1, $2)`, org, lead)
	e.exec(t, `INSERT INTO campaign_members (campaign_id, organization_id, user_id, role) VALUES ($1, $2, $3, 'lead')`,
		olderCampaign.ID, org, lead)

	t.Run("a member sees only their campaigns, with their role", func(t *testing.T) {
		list, err := e.svc.ListCampaigns(ctx, lead)
		if err != nil {
			t.Fatalf("ListCampaigns() error = %v", err)
		}
		if got, want := names(list), "Older:lead"; got != want {
			t.Errorf("campaigns = %s, want %s", got, want)
		}
	})

	t.Run("a deactivated campaign membership hides the campaign", func(t *testing.T) {
		e.exec(t, `INSERT INTO campaign_members (campaign_id, organization_id, user_id, role, deactivated_at)
		           VALUES ($1, $2, $3, 'chair', now())`, newerCampaign.ID, org, lead)
		list, err := e.svc.ListCampaigns(ctx, lead)
		if err != nil {
			t.Fatalf("ListCampaigns() error = %v", err)
		}
		if got, want := names(list), "Older:lead"; got != want {
			t.Errorf("campaigns = %s, want %s", got, want)
		}
	})

	t.Run("someone who belongs to nothing gets an empty list, not nil", func(t *testing.T) {
		list, err := e.svc.ListCampaigns(ctx, e.user(t, "outsider@example.org"))
		if err != nil {
			t.Fatalf("ListCampaigns() error = %v", err)
		}
		if list == nil || len(list) != 0 {
			t.Errorf("campaigns = %#v, want an empty, non-nil list", list)
		}
	})

	t.Run("a deactivated organization member sees nothing", func(t *testing.T) {
		e.exec(t, `UPDATE organization_members SET deactivated_at = now() WHERE user_id = $1`, lead)
		list, err := e.svc.ListCampaigns(ctx, lead)
		if err != nil {
			t.Fatalf("ListCampaigns() error = %v", err)
		}
		if len(list) != 0 {
			t.Errorf("campaigns = %s, want none", names(list))
		}
	})
}
