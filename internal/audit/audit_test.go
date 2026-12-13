package audit_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/audit"
	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
	"github.com/Jrodd1203/outreach-hq/internal/dbtest"
)

func TestRecord(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := dbtest.NewPool(t)
	q := dbgen.New(pool)

	org, err := q.CreateOrganization(ctx, "Example Org")
	if err != nil {
		t.Fatalf("CreateOrganization() error = %v", err)
	}
	actor, err := q.CreateUser(ctx, dbgen.CreateUserParams{
		OidcIssuer: "https://issuer.example", OidcSubject: "s", Email: "chair@example.org", DisplayName: "Chair",
	})
	if err != nil {
		t.Fatalf("CreateUser() error = %v", err)
	}

	t.Run("an action by a person, with detail", func(t *testing.T) {
		err := audit.Record(ctx, q, audit.Entry{
			OrganizationID: org.ID,
			ActorUserID:    &actor.ID,
			Action:         "target.set",
			EntityType:     "weekly_target",
			EntityID:       "example-id",
			Detail:         map[string]any{"before": 10, "after": 15},
		})
		if err != nil {
			t.Fatalf("Record() error = %v", err)
		}

		var gotActor uuid.NullUUID
		var gotCampaign uuid.NullUUID
		var entityType, entityID string
		var rawDetail []byte
		if err := pool.QueryRow(ctx,
			`SELECT actor_user_id, campaign_id, entity_type, entity_id, detail FROM audit_logs WHERE action = 'target.set'`).
			Scan(&gotActor, &gotCampaign, &entityType, &entityID, &rawDetail); err != nil {
			t.Fatalf("read audit entry: %v", err)
		}
		if !gotActor.Valid || gotActor.UUID != actor.ID {
			t.Errorf("actor = %v, want %s", gotActor, actor.ID)
		}
		if gotCampaign.Valid {
			t.Errorf("campaign = %v, want NULL", gotCampaign.UUID)
		}
		if entityType != "weekly_target" || entityID != "example-id" {
			t.Errorf("entity = (%q, %q), want (weekly_target, example-id)", entityType, entityID)
		}
		var detail map[string]float64
		if err := json.Unmarshal(rawDetail, &detail); err != nil {
			t.Fatalf("detail is not JSON: %v", err)
		}
		if detail["before"] != 10 || detail["after"] != 15 {
			t.Errorf("detail = %v, want before 10 and after 15", detail)
		}
	})

	t.Run("a system action, with no actor and no detail", func(t *testing.T) {
		err := audit.Record(ctx, q, audit.Entry{
			OrganizationID: org.ID,
			Action:         "organization.bootstrap",
			EntityType:     "organization",
			EntityID:       org.ID.String(),
		})
		if err != nil {
			t.Fatalf("Record() error = %v", err)
		}

		var hasActor bool
		var detail string
		if err := pool.QueryRow(ctx,
			`SELECT actor_user_id IS NOT NULL, detail::text FROM audit_logs WHERE action = 'organization.bootstrap'`).
			Scan(&hasActor, &detail); err != nil {
			t.Fatalf("read audit entry: %v", err)
		}
		if hasActor {
			t.Error("a system action has an actor")
		}
		if detail != "{}" {
			t.Errorf("detail = %s, want {}", detail)
		}
	})

	t.Run("detail that cannot be encoded is an error, not a silent gap", func(t *testing.T) {
		err := audit.Record(ctx, q, audit.Entry{
			OrganizationID: org.ID,
			Action:         "example.unencodable",
			EntityType:     "example",
			EntityID:       "x",
			Detail:         map[string]any{"bad": make(chan int)},
		})
		if err == nil {
			t.Fatal("Record() error = nil, want an encoding error")
		}
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'example.unencodable'`).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		if n != 0 {
			t.Error("an entry was written despite the encoding error")
		}
	})
}
