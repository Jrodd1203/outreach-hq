package db_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// mailFixture extends the tenancy fixture with a connected mailbox and a
// synced folder in each organization, and a lead in campaign A.
type mailFixture struct {
	tenancyFixture
	connectionA, connectionB string
	sourceA                  string
}

func newMailFixture(t *testing.T, pool *pgxpool.Pool) mailFixture {
	t.Helper()
	f := mailFixture{tenancyFixture: newTenancyFixture(t, pool)}

	const insertConnection = `INSERT INTO mailbox_connections (organization_id, provider, provider_account_id, account_email)
	                          VALUES ($1, 'fake', $2, $3) RETURNING id`
	f.connectionA = mustScan(t, pool, insertConnection, f.orgA, "account-a", "tracking-a@example.org")
	f.connectionB = mustScan(t, pool, insertConnection, f.orgB, "account-b", "tracking-b@example.org")

	f.sourceA = mustScan(t, pool,
		`INSERT INTO sync_sources (organization_id, mailbox_connection_id, campaign_id, provider_folder_id, folder_display_name)
		 VALUES ($1, $2, $3, 'inbox', 'Inbox') RETURNING id`, f.orgA, f.connectionA, f.campaignA)

	mustExec(t, pool, `INSERT INTO campaign_members (campaign_id, organization_id, user_id, role) VALUES ($1, $2, $3, 'lead')`,
		f.campaignA, f.orgA, f.userA)
	return f
}

// insertMessage adds a minimal message to a campaign and returns its ID.
func insertMessage(t *testing.T, pool *pgxpool.Pool, campaign, dedupeKey string) string {
	t.Helper()
	return mustScan(t, pool,
		`INSERT INTO email_messages (campaign_id, thread_id, origin, dedupe_key, sent_at, from_address)
		 VALUES ($1, gen_random_uuid(), 'synced', $2, now(), 'lead@example.org') RETURNING id`, campaign, dedupeKey)
}

func TestMailboxConnectionConstraints(t *testing.T) {
	t.Parallel()
	pool := openMigrated(t)
	f := newMailFixture(t, pool)

	const insert = `INSERT INTO mailbox_connections (organization_id, provider, provider_account_id, account_email)
	                VALUES ($1, $2, $3, $4)`

	t.Run("the same mailbox connected twice", func(t *testing.T) {
		expectRejected(t, pool, uniqueViolation, insert, f.orgA, "fake", "account-a", "tracking-a@example.org")
	})
	t.Run("the same account under another organization is allowed", func(t *testing.T) {
		mustExec(t, pool, insert, f.orgB, "fake", "account-a", "tracking-a@example.org")
	})
	t.Run("an unknown provider", func(t *testing.T) {
		expectRejected(t, pool, checkViolation, insert, f.orgA, "carrier-pigeon", "x", "x@example.org")
	})
	t.Run("an address that is not lowercase", func(t *testing.T) {
		expectRejected(t, pool, checkViolation, insert, f.orgA, "fake", "y", "Tracking@Example.org")
	})
	t.Run("an unknown status", func(t *testing.T) {
		expectRejected(t, pool, checkViolation,
			`UPDATE mailbox_connections SET status = 'broken' WHERE id = $1`, f.connectionA)
	})
	t.Run("a token without the key that encrypted it", func(t *testing.T) {
		expectRejected(t, pool, checkViolation,
			`UPDATE mailbox_connections SET encrypted_refresh_token = '\x01' WHERE id = $1`, f.connectionA)
	})
	t.Run("a token with its key is accepted, and both can be cleared together", func(t *testing.T) {
		mustExec(t, pool,
			`UPDATE mailbox_connections SET encrypted_refresh_token = '\x01', encryption_key_id = 'k1' WHERE id = $1`, f.connectionA)
		mustExec(t, pool,
			`UPDATE mailbox_connections SET encrypted_refresh_token = NULL, encryption_key_id = NULL, status = 'disconnected' WHERE id = $1`,
			f.connectionA)
	})
}

func TestSyncSourceCannotCrossOrganizations(t *testing.T) {
	t.Parallel()
	pool := openMigrated(t)
	f := newMailFixture(t, pool)

	const insert = `INSERT INTO sync_sources (organization_id, mailbox_connection_id, campaign_id, provider_folder_id, folder_display_name)
	                VALUES ($1, $2, $3, $4, 'Folder')`

	t.Run("one organization's mailbox feeding another's campaign", func(t *testing.T) {
		// Whichever organization the row claims, one of the two keys has no match.
		expectRejected(t, pool, foreignKeyViolation, insert, f.orgA, f.connectionA, f.campaignB, "f1")
		expectRejected(t, pool, foreignKeyViolation, insert, f.orgB, f.connectionA, f.campaignB, "f2")
		expectRejected(t, pool, foreignKeyViolation, insert, f.orgA, f.connectionB, f.campaignA, "f3")
	})
	t.Run("the same folder mapped twice", func(t *testing.T) {
		expectRejected(t, pool, uniqueViolation, insert, f.orgA, f.connectionA, f.campaignA, "inbox")
	})
	t.Run("another folder of the same mailbox is allowed", func(t *testing.T) {
		mustExec(t, pool, insert, f.orgA, f.connectionA, f.campaignA, "sent")
	})
	t.Run("an unknown status", func(t *testing.T) {
		expectRejected(t, pool, checkViolation, `UPDATE sync_sources SET status = 'stuck' WHERE id = $1`, f.sourceA)
	})
	t.Run("a lease owner without an expiry", func(t *testing.T) {
		expectRejected(t, pool, checkViolation, `UPDATE sync_sources SET lease_owner = 'worker-1' WHERE id = $1`, f.sourceA)
	})
	t.Run("a negative failure count", func(t *testing.T) {
		expectRejected(t, pool, checkViolation, `UPDATE sync_sources SET consecutive_failures = -1 WHERE id = $1`, f.sourceA)
	})
	t.Run("a new source is due immediately, active, with no cursor", func(t *testing.T) {
		var due, active, noCursor bool
		if err := pool.QueryRow(context.Background(),
			`SELECT next_sync_at <= now(), status = 'active', sync_cursor IS NULL FROM sync_sources WHERE id = $1`, f.sourceA).
			Scan(&due, &active, &noCursor); err != nil {
			t.Fatalf("read source: %v", err)
		}
		if !due || !active || !noCursor {
			t.Errorf("due = %v, active = %v, no cursor = %v; want all true", due, active, noCursor)
		}
	})
}

func TestEmailMessageConstraints(t *testing.T) {
	t.Parallel()
	pool := openMigrated(t)
	f := newMailFixture(t, pool)
	message := insertMessage(t, pool, f.campaignA, "m1@mail.example")

	t.Run("a new message starts unclassified, decided by rule, with nothing to review", func(t *testing.T) {
		var classification, source, attribution string
		var noReview, noMember bool
		if err := pool.QueryRow(context.Background(),
			`SELECT classification, classification_source, attribution_source, review_reason IS NULL, attributed_user_id IS NULL
			 FROM email_messages WHERE id = $1`, message).
			Scan(&classification, &source, &attribution, &noReview, &noMember); err != nil {
			t.Fatalf("read message: %v", err)
		}
		if classification != "unclassified" || source != "rule" || attribution != "rule" || !noReview || !noMember {
			t.Errorf("defaults = (%s, %s, %s, no review %v, no member %v)", classification, source, attribution, noReview, noMember)
		}
	})

	const insert = `INSERT INTO email_messages (campaign_id, thread_id, origin, dedupe_key, sent_at, from_address)
	                VALUES ($1, gen_random_uuid(), $2, $3, now(), $4)`

	t.Run("the same email stored twice in a campaign", func(t *testing.T) {
		expectRejected(t, pool, uniqueViolation, insert, f.campaignA, "synced", "m1@mail.example", "lead@example.org")
	})
	t.Run("the same email in another campaign is allowed", func(t *testing.T) {
		mustExec(t, pool, insert, f.campaignB, "synced", "m1@mail.example", "lead@example.org")
	})
	t.Run("an unknown origin", func(t *testing.T) {
		expectRejected(t, pool, checkViolation, insert, f.campaignA, "imported", "m2", "lead@example.org")
	})
	t.Run("a sender address that is not lowercase", func(t *testing.T) {
		expectRejected(t, pool, checkViolation, insert, f.campaignA, "synced", "m3", "Lead@Example.org")
	})

	for column, value := range map[string]string{
		"classification":        "spam",
		"classification_source": "guess",
		"attribution_source":    "guess",
		"review_reason":         "looks odd",
	} {
		t.Run("an unknown "+column, func(t *testing.T) {
			expectRejected(t, pool, checkViolation, `UPDATE email_messages SET `+column+` = $1 WHERE id = $2`, value, message)
		})
	}

	t.Run("every documented classification is accepted", func(t *testing.T) {
		for _, c := range []string{
			"initial_outreach", "follow_up", "outbound_reply", "inbound_human",
			"auto_response", "bounce", "internal", "unrelated", "unclassified",
		} {
			mustExec(t, pool, `UPDATE email_messages SET classification = $1 WHERE id = $2`, c, message)
		}
	})

	t.Run("attribution to a member of the campaign is accepted", func(t *testing.T) {
		mustExec(t, pool, `UPDATE email_messages SET attributed_user_id = $1 WHERE id = $2`, f.userA, message)
	})
	t.Run("attribution to someone who is not a member of the campaign", func(t *testing.T) {
		// userB belongs to the other organization entirely.
		expectRejected(t, pool, foreignKeyViolation,
			`UPDATE email_messages SET attributed_user_id = $1 WHERE id = $2`, f.userB, message)
	})
}

func TestMessageRecipientConstraints(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := openMigrated(t)
	f := newMailFixture(t, pool)
	message := insertMessage(t, pool, f.campaignA, "m1@mail.example")

	const insert = `INSERT INTO message_recipients (message_id, address, kind, is_internal) VALUES ($1, $2, $3, false)`
	mustExec(t, pool, insert, message, "contact@sponsor.example", "to")

	t.Run("the same address twice on one message", func(t *testing.T) {
		expectRejected(t, pool, uniqueViolation, insert, message, "contact@sponsor.example", "cc")
	})
	t.Run("blind copies cannot be recorded", func(t *testing.T) {
		expectRejected(t, pool, checkViolation, insert, message, "hidden@sponsor.example", "bcc")
	})
	t.Run("an address that is not lowercase", func(t *testing.T) {
		expectRejected(t, pool, checkViolation, insert, message, "Contact2@Sponsor.example", "to")
	})
	t.Run("a recipient of a message that does not exist", func(t *testing.T) {
		expectRejected(t, pool, foreignKeyViolation, insert, "00000000-0000-0000-0000-000000000000", "x@example.org", "to")
	})

	t.Run("recipients and sources go when their message goes", func(t *testing.T) {
		mustExec(t, pool,
			`INSERT INTO message_sources (message_id, sync_source_id, provider_message_id) VALUES ($1, $2, 'p1')`, message, f.sourceA)
		mustExec(t, pool, `DELETE FROM email_messages WHERE id = $1`, message)

		var left int
		if err := pool.QueryRow(ctx,
			`SELECT (SELECT count(*) FROM message_recipients) + (SELECT count(*) FROM message_sources)`).Scan(&left); err != nil {
			t.Fatalf("count rows: %v", err)
		}
		if left != 0 {
			t.Errorf("%d recipient or source rows outlived their message", left)
		}
	})
}

func TestOneMessageCanBeSeenInSeveralPlaces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := openMigrated(t)
	f := newMailFixture(t, pool)
	message := insertMessage(t, pool, f.campaignA, "m1@mail.example")

	// A second folder of the same mailbox, also feeding campaign A.
	sourceTwo := mustScan(t, pool,
		`INSERT INTO sync_sources (organization_id, mailbox_connection_id, campaign_id, provider_folder_id, folder_display_name)
		 VALUES ($1, $2, $3, 'sent', 'Sent') RETURNING id`, f.orgA, f.connectionA, f.campaignA)

	const insert = `INSERT INTO message_sources (message_id, sync_source_id, provider_message_id) VALUES ($1, $2, $3)`
	mustExec(t, pool, insert, message, f.sourceA, "copy-in-inbox")
	mustExec(t, pool, insert, message, sourceTwo, "copy-in-sent")

	var sources int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM message_sources WHERE message_id = $1`, message).Scan(&sources); err != nil {
		t.Fatalf("count sources: %v", err)
	}
	if sources != 2 {
		t.Errorf("%d sources for the message, want 2: one message, seen twice", sources)
	}

	t.Run("the same copy recorded twice", func(t *testing.T) {
		expectRejected(t, pool, uniqueViolation, insert, message, f.sourceA, "copy-in-inbox")
	})
	t.Run("the same provider ID under a different source is a different copy", func(t *testing.T) {
		other := insertMessage(t, pool, f.campaignA, "m2@mail.example")
		mustExec(t, pool, insert, other, sourceTwo, "copy-in-inbox")
	})
	t.Run("a copy can be marked removed while the message stays", func(t *testing.T) {
		mustExec(t, pool, `UPDATE message_sources SET removed_at = now() WHERE provider_message_id = 'copy-in-inbox' AND sync_source_id = $1`, f.sourceA)
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM email_messages WHERE id = $1)`, message).Scan(&exists); err != nil {
			t.Fatalf("look up message: %v", err)
		}
		if !exists {
			t.Error("the message disappeared when one copy was marked removed")
		}
	})
	t.Run("a source with messages cannot be deleted out from under them", func(t *testing.T) {
		expectRejected(t, pool, foreignKeyViolation, `DELETE FROM sync_sources WHERE id = $1`, f.sourceA)
	})
}
