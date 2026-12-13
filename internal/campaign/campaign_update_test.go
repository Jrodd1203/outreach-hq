package campaign_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
)

func TestUpdateCampaign(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tm := newTeam(t)

	// The fixture campaign was created from validCampaign().
	in := validCampaign()
	in.Name = "  Renamed Hackathon  "
	in.Timezone = "America/Chicago"
	in.EndsOn = nil // cleared
	in.EventStartsOn = ptr(date(2027, time.March, 6))
	in.EventEndsOn = ptr(date(2027, time.March, 7))

	updated, err := tm.svc.UpdateCampaign(ctx, tm.asChair(), in)
	if err != nil {
		t.Fatalf("UpdateCampaign() error = %v", err)
	}
	if updated.ID != tm.campaignID || updated.Name != "Renamed Hackathon" || updated.Timezone != "America/Chicago" {
		t.Errorf("updated = %+v, want the same campaign with the new name and zone", updated)
	}
	if updated.EndsOn != nil {
		t.Errorf("ends_on = %v, want it cleared", updated.EndsOn)
	}
	if updated.EventStartsOn == nil || updated.EventStartsOn.Format(time.DateOnly) != "2027-03-06" {
		t.Errorf("event_starts_on = %v, want 2027-03-06", updated.EventStartsOn)
	}
	if updated.StartsOn.Format(time.DateOnly) != "2026-09-01" {
		t.Errorf("starts_on = %v, want it unchanged", updated.StartsOn)
	}

	t.Run("it is stored", func(t *testing.T) {
		got, err := tm.svc.GetCampaign(ctx, tm.campaignID)
		if err != nil {
			t.Fatalf("GetCampaign() error = %v", err)
		}
		if got.Name != "Renamed Hackathon" || got.EndsOn != nil {
			t.Errorf("stored = %+v", got)
		}
	})

	t.Run("each changed setting is audited with before and after, and unchanged ones are not", func(t *testing.T) {
		if n := tm.count(t,
			`SELECT count(*) FROM audit_logs
			 WHERE action = 'campaign.update' AND campaign_id = $1 AND actor_user_id = $2
			   AND detail->'name'->>'before' = 'Example Hackathon 2027' AND detail->'name'->>'after' = 'Renamed Hackathon'
			   AND detail->'timezone'->>'after' = 'America/Chicago'
			   AND detail->'ends_on'->>'before' = '2027-02-19' AND detail->'ends_on'->>'after' = ''
			   AND detail->'event_starts_on'->>'after' = '2027-03-06'
			   AND NOT detail ? 'starts_on'`,
			tm.campaignID, tm.chair); n != 1 {
			t.Error("the update was not audited with exactly the changed settings")
		}
	})

	t.Run("sending the same settings again changes and audits nothing", func(t *testing.T) {
		if _, err := tm.svc.UpdateCampaign(ctx, tm.asChair(), in); err != nil {
			t.Fatalf("UpdateCampaign() error = %v", err)
		}
		if n := tm.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'campaign.update'`); n != 1 {
			t.Errorf("%d campaign.update audit entries, want 1", n)
		}
	})

	t.Run("members and other campaigns are untouched", func(t *testing.T) {
		if n := tm.count(t, `SELECT count(*) FROM campaign_members WHERE campaign_id = $1 AND deactivated_at IS NULL`, tm.campaignID); n != 3 {
			t.Errorf("%d active members, want 3", n)
		}
	})
}

func TestUpdateCampaignValidationAndConflicts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tm := newTeam(t)
	tm.exec(t, `INSERT INTO campaigns (organization_id, name, timezone, starts_on) VALUES ($1, 'Other Campaign', 'UTC', '2026-09-01')`, tm.org)

	tests := []struct {
		name      string
		change    func(*campaign.CampaignSettings)
		wantField string
	}{
		{"blank name", func(c *campaign.CampaignSettings) { c.Name = " " }, "name"},
		{"a time zone that does not exist", func(c *campaign.CampaignSettings) { c.Timezone = "Mars/Olympus_Mons" }, "timezone"},
		{"no start date", func(c *campaign.CampaignSettings) { c.StartsOn = time.Time{} }, "starts_on"},
		{"ends before it starts", func(c *campaign.CampaignSettings) { c.EndsOn = ptr(date(2026, time.August, 1)) }, "ends_on"},
		{"a name another campaign already has", func(c *campaign.CampaignSettings) { c.Name = "Other Campaign" }, "name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := validCampaign()
			tt.change(&in)
			_, err := tm.svc.UpdateCampaign(ctx, tm.asChair(), in)
			var invalid *campaign.ValidationError
			if !errors.As(err, &invalid) || len(invalid.Fields) != 1 || invalid.Fields[0].Field != tt.wantField {
				t.Fatalf("UpdateCampaign() error = %v, want a ValidationError on %s", err, tt.wantField)
			}
		})
	}

	t.Run("keeping its own name is not a conflict", func(t *testing.T) {
		in := validCampaign()
		in.Timezone = "UTC"
		if _, err := tm.svc.UpdateCampaign(ctx, tm.asChair(), in); err != nil {
			t.Errorf("UpdateCampaign() error = %v, want nil", err)
		}
	})

	t.Run("rejected input changed and audited nothing", func(t *testing.T) {
		got, err := tm.svc.GetCampaign(ctx, tm.campaignID)
		if err != nil {
			t.Fatalf("GetCampaign() error = %v", err)
		}
		if got.Name != "Example Hackathon 2027" {
			t.Errorf("name = %q, want it unchanged", got.Name)
		}
		// One legitimate update happened above, the change of time zone.
		if n := tm.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'campaign.update'`); n != 1 {
			t.Errorf("%d campaign.update audit entries, want 1", n)
		}
	})

	t.Run("a campaign that does not exist", func(t *testing.T) {
		m := tm.asChair()
		m.CampaignID = uuid.New()
		if _, err := tm.svc.UpdateCampaign(ctx, m, validCampaign()); !errors.Is(err, campaign.ErrCampaignNotFound) {
			t.Errorf("UpdateCampaign(unknown) error = %v, want ErrCampaignNotFound", err)
		}
	})
}
