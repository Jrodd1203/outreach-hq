package campaign_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
)

// reclassified records which campaigns a service asked to have reclassified.
type reclassified struct {
	mu        sync.Mutex
	campaigns []uuid.UUID
	// fail makes every request fail, as a database outage would.
	fail bool
}

func (r *reclassified) record(_ context.Context, campaignID uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.campaigns = append(r.campaigns, campaignID)
	if r.fail {
		return errors.New("database unavailable")
	}
	return nil
}

// take returns the campaigns recorded since the last call, sorted.
func (r *reclassified) take() []uuid.UUID {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.campaigns
	r.campaigns = nil
	slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return out
}

// watchedTeam is a team whose organization has a second campaign, next to
// another organization with a campaign of its own, with a service that
// records what it asks to have reclassified.
type watchedTeam struct {
	team
	svc  *campaign.Service
	seen *reclassified
	logs *bytes.Buffer
	// both is the organization's two campaigns, sorted.
	both []uuid.UUID
}

func newWatchedTeam(t *testing.T) watchedTeam {
	t.Helper()
	w := watchedTeam{team: newTeam(t), seen: &reclassified{}, logs: &bytes.Buffer{}}
	w.svc = campaign.NewService(w.pool, campaign.Options{
		Reclassify: w.seen.record,
		Logger:     slog.New(slog.NewJSONHandler(w.logs, nil)),
	})

	const insertCampaign = `INSERT INTO campaigns (organization_id, name, timezone, starts_on)
	                        VALUES ($1, $2, 'America/New_York', '2025-09-01') RETURNING id`
	second := w.scanID(t, insertCampaign, w.org, "Last Year's Campaign")
	elsewhere := w.scanID(t, `INSERT INTO organizations (name) VALUES ('Another Org') RETURNING id`)
	w.scanID(t, insertCampaign, elsewhere, "Someone Else's Campaign")

	w.both = []uuid.UUID{w.campaignID, second}
	slices.SortFunc(w.both, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return w
}

// expect checks that exactly the organization's campaigns were reclassified,
// or that none were.
func (w watchedTeam) expect(t *testing.T, after string, reclassified bool) {
	t.Helper()
	got := w.seen.take()
	switch {
	case reclassified && !slices.Equal(got, w.both):
		t.Errorf("after %s: %d campaigns reclassified, want exactly the organization's two", after, len(got))
	case !reclassified && len(got) != 0:
		t.Errorf("after %s: %d campaigns reclassified, want none", after, len(got))
	}
}

func TestSenderAddressChangesReclassifyTheOrganizationsCampaigns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWatchedTeam(t)

	alias, err := w.svc.AddAlias(ctx, w.asChair(), w.leadOne, "lead.one@personal.example")
	if err != nil {
		t.Fatalf("AddAlias() error = %v", err)
	}
	w.expect(t, "adding an address", true)

	if err := w.svc.RemoveAlias(ctx, w.asChair(), w.leadOne, alias.ID); err != nil {
		t.Fatalf("RemoveAlias() error = %v", err)
	}
	w.expect(t, "removing an address", true)

	// A change that was refused changed nothing, so nothing is reclassified.
	if _, err := w.svc.AddAlias(ctx, w.asChair(), w.leadOne, "lead-two@example.org"); !errors.Is(err, campaign.ErrAliasTaken) {
		t.Fatalf("AddAlias(taken) error = %v, want ErrAliasTaken", err)
	}
	w.expect(t, "a refused addition", false)
	if err := w.svc.RemoveAlias(ctx, w.asChair(), w.leadOne, uuid.New()); !errors.Is(err, campaign.ErrAliasNotFound) {
		t.Fatalf("RemoveAlias(unknown) error = %v, want ErrAliasNotFound", err)
	}
	w.expect(t, "a refused removal", false)
}

func TestInternalDomainChangesReclassifyTheOrganizationsCampaigns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWatchedTeam(t)
	domains := []string{"advisors.example"}
	name := "Renamed Org"

	if _, err := w.svc.UpdateOrganization(ctx, w.chair, w.org, campaign.OrganizationChange{InternalDomains: &domains}); err != nil {
		t.Fatalf("UpdateOrganization(domains) error = %v", err)
	}
	w.expect(t, "listing a domain", true)

	// Sending the same list again is not a change.
	if _, err := w.svc.UpdateOrganization(ctx, w.chair, w.org, campaign.OrganizationChange{InternalDomains: &domains}); err != nil {
		t.Fatalf("UpdateOrganization(same domains) error = %v", err)
	}
	w.expect(t, "sending the same domains", false)

	// The name is not something the rules look at.
	if _, err := w.svc.UpdateOrganization(ctx, w.chair, w.org, campaign.OrganizationChange{Name: &name}); err != nil {
		t.Fatalf("UpdateOrganization(name) error = %v", err)
	}
	w.expect(t, "renaming the organization", false)
}

func TestAcceptingAnInvitationReclassifiesTheOrganizationsCampaigns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWatchedTeam(t)
	_, inviteToken := w.campaignInvitation(t, w.org, "lead")
	newcomer := w.user(t, "invited@example.org")

	if err := w.svc.AcceptInvitation(ctx, "not-a-token", newcomer); !errors.Is(err, campaign.ErrInvitationInvalid) {
		t.Fatalf("AcceptInvitation(bad token) error = %v, want ErrInvitationInvalid", err)
	}
	w.expect(t, "a refused invitation", false)

	if err := w.svc.AcceptInvitation(ctx, inviteToken, newcomer); err != nil {
		t.Fatalf("AcceptInvitation() error = %v", err)
	}
	got := w.seen.take()
	for _, id := range w.both {
		if !slices.Contains(got, id) {
			t.Errorf("after accepting an invitation: a campaign of the organization was not reclassified")
		}
	}
}

func TestAFailedReclassificationDoesNotUndoTheChange(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWatchedTeam(t)
	w.seen.fail = true

	alias, err := w.svc.AddAlias(ctx, w.asChair(), w.leadOne, "lead.one@personal.example")
	if err != nil {
		t.Fatalf("AddAlias() error = %v, want nil: the address is saved whether or not reclassifying worked", err)
	}
	if n := w.count(t, `SELECT count(*) FROM email_aliases WHERE id = $1`, alias.ID); n != 1 {
		t.Error("the address was not saved")
	}
	// Every campaign is still attempted, and each failure is logged by ID.
	w.expect(t, "adding an address while reclassifying fails", true)
	logged := w.logs.String()
	for _, id := range w.both {
		if !strings.Contains(logged, id.String()) {
			t.Errorf("the failure for campaign %s was not logged", id)
		}
	}
	if strings.Contains(logged, "personal.example") {
		t.Error("the log contains the address that was added")
	}
}

func TestAServiceWithNoReclassifierStillWorks(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	if _, err := tm.svc.AddAlias(context.Background(), tm.asChair(), tm.leadOne, "lead.one@personal.example"); err != nil {
		t.Errorf("AddAlias() error = %v", err)
	}
}
