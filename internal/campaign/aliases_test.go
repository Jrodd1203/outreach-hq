package campaign_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
)

func TestAddAlias(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tm := newTeam(t)

	alias, err := tm.svc.AddAlias(ctx, tm.asChair(), tm.leadOne, "  Lead.One@Personal.Example ")
	if err != nil {
		t.Fatalf("AddAlias() error = %v", err)
	}
	if alias.ID == uuid.Nil || alias.Address != "lead.one@personal.example" {
		t.Errorf("alias = %+v, want the normalized address with an ID", alias)
	}

	t.Run("it appears in the member's details", func(t *testing.T) {
		members, err := tm.svc.ListMembers(ctx, tm.campaignID)
		if err != nil {
			t.Fatalf("ListMembers() error = %v", err)
		}
		for _, m := range members {
			if m.UserID != tm.leadOne {
				continue
			}
			for _, a := range m.Aliases {
				if a.ID == alias.ID && a.Address == "lead.one@personal.example" {
					return
				}
			}
			t.Errorf("aliases = %+v, want the new one included", m.Aliases)
		}
	})

	t.Run("it is audited with the member, the address, and who added it", func(t *testing.T) {
		if n := tm.count(t,
			`SELECT count(*) FROM audit_logs
			 WHERE action = 'alias.add' AND entity_id = $1 AND actor_user_id = $2 AND campaign_id = $3
			   AND detail->>'address' = 'lead.one@personal.example' AND detail->>'user_id' = $4`,
			alias.ID.String(), tm.chair, tm.campaignID, tm.leadOne.String()); n != 1 {
			t.Error("the alias was not audited with its details")
		}
		if n := tm.count(t, `SELECT count(*) FROM email_aliases WHERE id = $1 AND created_by = $2`, alias.ID, tm.chair); n != 1 {
			t.Error("the alias row does not record who created it")
		}
	})

	t.Run("a deactivated member can still be given an address", func(t *testing.T) {
		tm.exec(t, `UPDATE campaign_members SET deactivated_at = now() WHERE user_id = $1`, tm.leadTwo)
		if _, err := tm.svc.AddAlias(ctx, tm.asChair(), tm.leadTwo, "old-address@example.org"); err != nil {
			t.Errorf("AddAlias(deactivated member) error = %v, want nil: this is how past outreach gets attributed", err)
		}
	})
}

func TestAddAliasRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tm := newTeam(t)
	before := tm.count(t, `SELECT count(*) FROM email_aliases`)

	t.Run("an address the member already has", func(t *testing.T) {
		// Written differently, but the same address.
		if _, err := tm.svc.AddAlias(ctx, tm.asChair(), tm.leadOne, "LEAD-ONE@example.org"); !errors.Is(err, campaign.ErrAliasExists) {
			t.Errorf("AddAlias() error = %v, want ErrAliasExists", err)
		}
	})
	t.Run("an address that belongs to another member", func(t *testing.T) {
		if _, err := tm.svc.AddAlias(ctx, tm.asChair(), tm.leadOne, "lead-two@example.org"); !errors.Is(err, campaign.ErrAliasTaken) {
			t.Errorf("AddAlias() error = %v, want ErrAliasTaken", err)
		}
	})
	t.Run("something that is not an address", func(t *testing.T) {
		for _, bad := range []string{"", "nope", "a@example.org, b@example.org", "Name <a@example.org>"} {
			_, err := tm.svc.AddAlias(ctx, tm.asChair(), tm.leadOne, bad)
			var invalid *campaign.ValidationError
			if !errors.As(err, &invalid) || invalid.Fields[0].Field != "address" {
				t.Errorf("AddAlias(%q) error = %v, want a ValidationError on address", bad, err)
			}
		}
	})
	t.Run("someone who is not a member of the campaign", func(t *testing.T) {
		stranger := tm.user(t, "stranger@example.org")
		if _, err := tm.svc.AddAlias(ctx, tm.asChair(), stranger, "stranger-alt@example.org"); !errors.Is(err, campaign.ErrMemberNotFound) {
			t.Errorf("AddAlias(stranger) error = %v, want ErrMemberNotFound", err)
		}
	})

	if after := tm.count(t, `SELECT count(*) FROM email_aliases`); after != before {
		t.Errorf("refused requests created %d aliases", after-before)
	}
	if n := tm.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'alias.add'`); n != 0 {
		t.Errorf("refused requests wrote %d audit entries", n)
	}
}

func TestTheSameAddressAddedTwiceAtOnceIsRegisteredOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tm := newTeam(t)

	const racers = 8
	errs := make(chan error, racers)
	for i := range racers {
		// Half the attempts are for one lead, half for the other.
		target := tm.leadOne
		if i%2 == 1 {
			target = tm.leadTwo
		}
		go func() {
			_, err := tm.svc.AddAlias(ctx, tm.asChair(), target, "contested@example.org")
			errs <- err
		}()
	}

	succeeded := 0
	for range racers {
		switch err := <-errs; {
		case err == nil:
			succeeded++
		case errors.Is(err, campaign.ErrAliasExists), errors.Is(err, campaign.ErrAliasTaken):
		default:
			t.Errorf("AddAlias() error = %v, want nil, ErrAliasExists, or ErrAliasTaken", err)
		}
	}
	if succeeded != 1 {
		t.Errorf("%d attempts succeeded, want exactly 1", succeeded)
	}
	if n := tm.count(t, `SELECT count(*) FROM email_aliases WHERE address = 'contested@example.org'`); n != 1 {
		t.Errorf("the address is registered %d times, want 1", n)
	}
}

func TestRemoveAlias(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tm := newTeam(t)

	alias, err := tm.svc.AddAlias(ctx, tm.asChair(), tm.leadOne, "extra@example.org")
	if err != nil {
		t.Fatalf("AddAlias() error = %v", err)
	}
	leadTwoAlias := tm.scanID(t, `SELECT id FROM email_aliases WHERE user_id = $1`, tm.leadTwo)

	t.Run("an alias that belongs to someone else is not found", func(t *testing.T) {
		if err := tm.svc.RemoveAlias(ctx, tm.asChair(), tm.leadOne, leadTwoAlias); !errors.Is(err, campaign.ErrAliasNotFound) {
			t.Fatalf("RemoveAlias() error = %v, want ErrAliasNotFound", err)
		}
		if n := tm.count(t, `SELECT count(*) FROM email_aliases WHERE id = $1`, leadTwoAlias); n != 1 {
			t.Error("the other member's alias was removed anyway")
		}
	})
	t.Run("an alias that does not exist is not found", func(t *testing.T) {
		if err := tm.svc.RemoveAlias(ctx, tm.asChair(), tm.leadOne, uuid.New()); !errors.Is(err, campaign.ErrAliasNotFound) {
			t.Errorf("RemoveAlias() error = %v, want ErrAliasNotFound", err)
		}
	})
	t.Run("someone who is not a member of the campaign", func(t *testing.T) {
		if err := tm.svc.RemoveAlias(ctx, tm.asChair(), uuid.New(), alias.ID); !errors.Is(err, campaign.ErrMemberNotFound) {
			t.Errorf("RemoveAlias() error = %v, want ErrMemberNotFound", err)
		}
	})

	t.Run("removing it works once and is audited with the address", func(t *testing.T) {
		if err := tm.svc.RemoveAlias(ctx, tm.asChair(), tm.leadOne, alias.ID); err != nil {
			t.Fatalf("RemoveAlias() error = %v", err)
		}
		if n := tm.count(t, `SELECT count(*) FROM email_aliases WHERE id = $1`, alias.ID); n != 0 {
			t.Error("the alias is still there")
		}
		if n := tm.count(t,
			`SELECT count(*) FROM audit_logs WHERE action = 'alias.remove' AND entity_id = $1 AND detail->>'address' = 'extra@example.org'`,
			alias.ID.String()); n != 1 {
			t.Error("the removal was not audited with the address")
		}
		if err := tm.svc.RemoveAlias(ctx, tm.asChair(), tm.leadOne, alias.ID); !errors.Is(err, campaign.ErrAliasNotFound) {
			t.Errorf("second RemoveAlias() error = %v, want ErrAliasNotFound", err)
		}
	})

	t.Run("the freed address can then be given to someone else", func(t *testing.T) {
		if _, err := tm.svc.AddAlias(ctx, tm.asChair(), tm.leadTwo, "extra@example.org"); err != nil {
			t.Errorf("AddAlias() error = %v, want nil", err)
		}
	})
}
