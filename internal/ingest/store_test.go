package ingest_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jrodd1203/outreach-hq/internal/dbtest"
	"github.com/Jrodd1203/outreach-hq/internal/ingest"
	"github.com/Jrodd1203/outreach-hq/internal/mail"
)

var (
	ctx  = context.Background()
	noon = time.Date(2027, time.January, 11, 17, 0, 0, 0, time.UTC)
)

// world is an organization with two campaigns and two connected mailboxes.
// Campaign A is fed by a folder in each mailbox; campaign B by one folder.
type world struct {
	pool *pgxpool.Pool
	svc  *ingest.Service
	// chairInbox and trackingInbox both feed campaign A, from different mailboxes.
	chairInbox, trackingInbox ingest.Source
	// otherCampaign feeds campaign B, from the tracking mailbox.
	otherCampaign ingest.Source
}

func newWorld(t *testing.T) world {
	t.Helper()
	pool := dbtest.NewPool(t)
	w := world{pool: pool, svc: ingest.NewService(pool)}

	id := func(sql string, args ...any) uuid.UUID {
		t.Helper()
		var out uuid.UUID
		if err := pool.QueryRow(ctx, sql, args...).Scan(&out); err != nil {
			t.Fatalf("fixture query failed: %v\n%s", err, sql)
		}
		return out
	}

	org := id(`INSERT INTO organizations (name) VALUES ('Example Org') RETURNING id`)
	const campaign = `INSERT INTO campaigns (organization_id, name, timezone, starts_on)
	                  VALUES ($1, $2, 'America/New_York', '2026-09-01') RETURNING id`
	campaignA, campaignB := id(campaign, org, "Campaign A"), id(campaign, org, "Campaign B")

	const connection = `INSERT INTO mailbox_connections (organization_id, provider, provider_account_id, account_email)
	                    VALUES ($1, 'fake', $2, $3) RETURNING id`
	chairMailbox := id(connection, org, "chair", "chair@example.org")
	trackingMailbox := id(connection, org, "tracking", "tracking@example.org")

	source := func(mailbox, campaign uuid.UUID, folder string) ingest.Source {
		return ingest.Source{
			ID: id(`INSERT INTO sync_sources (organization_id, mailbox_connection_id, campaign_id, provider_folder_id, folder_display_name)
			        VALUES ($1, $2, $3, $4, $4) RETURNING id`, org, mailbox, campaign, folder),
			CampaignID:          campaign,
			MailboxConnectionID: mailbox,
		}
	}
	w.chairInbox = source(chairMailbox, campaignA, "outreach")
	w.trackingInbox = source(trackingMailbox, campaignA, "inbox")
	w.otherCampaign = source(trackingMailbox, campaignB, "campaign-b")
	return w
}

func (w world) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := w.pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
		t.Fatalf("count query failed: %v\n%s", err, sql)
	}
	return n
}

func (w world) store(t *testing.T, source ingest.Source, cursor string, messages ...mail.Message) ingest.Result {
	t.Helper()
	result, err := w.svc.StorePage(ctx, source, mail.ChangePage{Messages: messages, NextCursor: cursor})
	if err != nil {
		t.Fatalf("StorePage() error = %v", err)
	}
	return result
}

// thread returns the thread of the message with the given Message-ID in campaign A.
func (w world) thread(t *testing.T, messageID string) uuid.UUID {
	t.Helper()
	var thread uuid.UUID
	if err := w.pool.QueryRow(ctx,
		`SELECT thread_id FROM email_messages WHERE campaign_id = $1 AND internet_message_id = $2`,
		w.chairInbox.CampaignID, messageID).Scan(&thread); err != nil {
		t.Fatalf("look up thread of %s: %v", messageID, err)
	}
	return thread
}

// outreach builds a lead's email to a sponsor contact.
func outreach(id string, minutes int) mail.Message {
	at := noon.Add(time.Duration(minutes) * time.Minute)
	return mail.Message{
		ProviderID:        "p-" + id,
		InternetMessageID: id + "@mail.example",
		Subject:           "Sponsorship opportunity",
		From:              mail.Address{Email: "lead@example.org", Name: "Sample Lead"},
		To:                []mail.Address{{Email: "contact@sponsor.example", Name: "Sample Contact"}},
		Cc:                []mail.Address{{Email: "tracking@example.org"}},
		SentAt:            at,
		ReceivedAt:        at.Add(3 * time.Second),
	}
}

// replyTo builds an answer to another message.
func replyTo(original mail.Message, id string, minutes int) mail.Message {
	reply := outreach(id, minutes)
	reply.Subject = "RE: " + original.Subject
	reply.From, reply.To = original.To[0], []mail.Address{original.From}
	reply.InReplyTo = "<" + original.InternetMessageID + ">"
	reply.References = []string{"<" + original.InternetMessageID + ">"}
	return reply
}

func TestStorePageStoresNormalizedMetadata(t *testing.T) {
	t.Parallel()
	w := newWorld(t)

	in := outreach("m1", 0)
	in.InternetMessageID = " <m1@mail.example> "
	in.Subject = "  Sponsorship \t opportunity\r\n for  2027 "
	in.From = mail.Address{Email: " Lead@Example.ORG ", Name: " Sample Lead "}
	in.To = []mail.Address{{Email: "Contact@Sponsor.Example", Name: "Sample Contact"}, {Email: "second@sponsor.example"}}
	in.Cc = []mail.Address{{Email: "TRACKING@example.org"}, {Email: "contact@sponsor.example"}, {Email: "not an address"}}
	in.ProviderThreadID = "provider-thread-1"

	result := w.store(t, w.chairInbox, "cursor-1", in)
	if result != (ingest.Result{Stored: 1}) {
		t.Fatalf("result = %+v, want one message stored", result)
	}

	var (
		origin, dedupe, messageID, subject, from, fromName, classification string
		sentAt                                                             time.Time
		hasInReplyTo                                                       bool
	)
	if err := w.pool.QueryRow(ctx,
		`SELECT origin, dedupe_key, internet_message_id, subject, from_address, from_name, classification, sent_at, in_reply_to IS NOT NULL
		 FROM email_messages`).
		Scan(&origin, &dedupe, &messageID, &subject, &from, &fromName, &classification, &sentAt, &hasInReplyTo); err != nil {
		t.Fatalf("read message: %v", err)
	}
	if messageID != "m1@mail.example" || dedupe != "m1@mail.example" {
		t.Errorf("message id = %q, dedupe key = %q; want the Message-ID without brackets or spaces", messageID, dedupe)
	}
	if subject != "Sponsorship opportunity for 2027" {
		t.Errorf("subject = %q, want whitespace collapsed", subject)
	}
	if from != "lead@example.org" || fromName != "Sample Lead" {
		t.Errorf("from = %q %q, want the address lowercased and the name trimmed", from, fromName)
	}
	if origin != "synced" || classification != "unclassified" || hasInReplyTo {
		t.Errorf("origin = %q, classification = %q, in_reply_to set = %v; want synced, unclassified, none", origin, classification, hasInReplyTo)
	}
	if !sentAt.Equal(noon) {
		t.Errorf("sent_at = %v, want %v", sentAt, noon)
	}

	t.Run("recipients are lowercased, listed once, and To wins over Cc", func(t *testing.T) {
		rows, err := w.pool.Query(ctx, `SELECT address, kind, is_internal FROM message_recipients ORDER BY address`)
		if err != nil {
			t.Fatalf("read recipients: %v", err)
		}
		defer rows.Close()
		var got []string
		for rows.Next() {
			var address, kind string
			var internal bool
			if err := rows.Scan(&address, &kind, &internal); err != nil {
				t.Fatalf("scan: %v", err)
			}
			if internal {
				t.Errorf("%s is marked internal at ingest; that is classification's decision", address)
			}
			got = append(got, address+":"+kind)
		}
		want := "contact@sponsor.example:to second@sponsor.example:to tracking@example.org:cc"
		if strings.Join(got, " ") != want {
			t.Errorf("recipients = %v, want %s", got, want)
		}
	})

	t.Run("where it was seen is recorded, and the cursor is saved", func(t *testing.T) {
		if n := w.count(t,
			`SELECT count(*) FROM message_sources
			 WHERE sync_source_id = $1 AND provider_message_id = 'p-m1' AND provider_thread_id = 'provider-thread-1'
			   AND removed_at IS NULL AND received_at IS NOT NULL`, w.chairInbox.ID); n != 1 {
			t.Error("the copy was not recorded against its folder")
		}
		if n := w.count(t, `SELECT count(*) FROM sync_sources WHERE id = $1 AND sync_cursor = 'cursor-1'`, w.chairInbox.ID); n != 1 {
			t.Error("the cursor was not saved")
		}
	})
}

func TestStoringTheSamePageAgainChangesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	page := []mail.Message{outreach("m1", 0), outreach("m2", 5), replyTo(outreach("m1", 0), "m3", 9)}

	first := w.store(t, w.chairInbox, "cursor-1", page...)
	if first != (ingest.Result{Stored: 3}) {
		t.Fatalf("first result = %+v, want three stored", first)
	}
	snapshot := func() [3]int {
		return [3]int{
			w.count(t, `SELECT count(*) FROM email_messages`),
			w.count(t, `SELECT count(*) FROM message_recipients`),
			w.count(t, `SELECT count(*) FROM message_sources`),
		}
	}
	before := snapshot()
	threads := w.count(t, `SELECT count(DISTINCT thread_id) FROM email_messages`)

	for range 3 {
		again := w.store(t, w.chairInbox, "cursor-1", page...)
		if again != (ingest.Result{AlreadyKnown: 3}) {
			t.Fatalf("replay result = %+v, want three already known", again)
		}
	}
	if after := snapshot(); after != before {
		t.Errorf("rows (messages, recipients, sources) went from %v to %v on replay", before, after)
	}
	if after := w.count(t, `SELECT count(DISTINCT thread_id) FROM email_messages`); after != threads {
		t.Errorf("thread count went from %d to %d on replay", threads, after)
	}
}

func TestOneEmailSeenInTwoMailboxesIsOneMessage(t *testing.T) {
	t.Parallel()
	w := newWorld(t)

	// The same email, as it sits in each chair's mailbox: one Message-ID, two
	// different provider IDs.
	inChair, inTracking := outreach("m1", 0), outreach("m1", 0)
	inChair.ProviderID, inTracking.ProviderID = "chair-copy", "tracking-copy"

	if got := w.store(t, w.chairInbox, "c1", inChair); got.Stored != 1 {
		t.Fatalf("first copy: %+v, want stored", got)
	}
	if got := w.store(t, w.trackingInbox, "t1", inTracking); got != (ingest.Result{AlreadyKnown: 1}) {
		t.Fatalf("second copy: %+v, want already known", got)
	}

	if n := w.count(t, `SELECT count(*) FROM email_messages`); n != 1 {
		t.Errorf("%d messages, want 1", n)
	}
	if n := w.count(t, `SELECT count(DISTINCT sync_source_id) FROM message_sources`); n != 2 {
		t.Errorf("seen in %d places, want 2: neither sighting may be lost", n)
	}
	if n := w.count(t, `SELECT count(*) FROM message_recipients`); n != 2 {
		t.Errorf("%d recipient rows, want 2: the second copy must not add them again", n)
	}

	t.Run("the same email in another campaign is that campaign's own message", func(t *testing.T) {
		if got := w.store(t, w.otherCampaign, "b1", outreach("m1", 0)); got.Stored != 1 {
			t.Fatalf("other campaign: %+v, want stored", got)
		}
		if n := w.count(t, `SELECT count(DISTINCT campaign_id) FROM email_messages`); n != 2 {
			t.Errorf("messages span %d campaigns, want 2", n)
		}
	})
}

func TestEmailsWithoutAMessageIDAreMatchedByContent(t *testing.T) {
	t.Parallel()
	w := newWorld(t)

	noID := func(providerID string) mail.Message {
		m := outreach("x", 0)
		m.ProviderID, m.InternetMessageID = providerID, ""
		return m
	}

	w.store(t, w.chairInbox, "c1", noID("chair-copy"))
	// The other mailbox's copy: recipients in a different order, and a
	// timestamp that differs below the second.
	other := noID("tracking-copy")
	other.SentAt = other.SentAt.Add(400 * time.Millisecond)
	other.To, other.Cc = other.Cc, other.To
	if got := w.store(t, w.trackingInbox, "t1", other); got != (ingest.Result{AlreadyKnown: 1}) {
		t.Fatalf("second copy: %+v, want it matched to the first", got)
	}
	if n := w.count(t, `SELECT count(*) FROM email_messages WHERE dedupe_key LIKE 'h:%' AND internet_message_id IS NULL`); n != 1 {
		t.Errorf("%d hash-keyed messages, want 1", n)
	}

	different := map[string]func(*mail.Message){
		"a different subject":   func(m *mail.Message) { m.Subject = "Another subject" },
		"a different sender":    func(m *mail.Message) { m.From.Email = "other-lead@example.org" },
		"a different recipient": func(m *mail.Message) { m.To = []mail.Address{{Email: "someone-else@sponsor.example"}} },
		"a later time":          func(m *mail.Message) { m.SentAt = m.SentAt.Add(2 * time.Second) },
	}
	for name, change := range different {
		t.Run(name+" is a different email", func(t *testing.T) {
			m := noID("p-" + name)
			change(&m)
			if got := w.store(t, w.chairInbox, "c2", m); got.Stored != 1 {
				t.Errorf("result = %+v, want a new message", got)
			}
		})
	}
}

func TestThreading(t *testing.T) {
	t.Parallel()

	t.Run("a reply joins the thread of what it answers", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		first := outreach("m1", 0)
		w.store(t, w.chairInbox, "c1", first)
		w.store(t, w.chairInbox, "c2", replyTo(first, "m2", 30))
		if w.thread(t, "m1@mail.example") != w.thread(t, "m2@mail.example") {
			t.Error("the reply is in a different thread from the message it answers")
		}
	})

	t.Run("In-Reply-To alone is enough", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		first := outreach("m1", 0)
		reply := replyTo(first, "m2", 30)
		reply.References = nil
		w.store(t, w.chairInbox, "c1", first, reply)
		if w.thread(t, "m1@mail.example") != w.thread(t, "m2@mail.example") {
			t.Error("a reply with only In-Reply-To was not threaded")
		}
	})

	t.Run("unrelated messages with the same subject stay apart", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		w.store(t, w.chairInbox, "c1", outreach("m1", 0), outreach("m2", 5))
		if w.thread(t, "m1@mail.example") == w.thread(t, "m2@mail.example") {
			t.Error("two unrelated emails were threaded together because their subjects match")
		}
	})

	t.Run("a reply stored before its original still ends up with it", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		first := outreach("m1", 0)
		w.store(t, w.chairInbox, "c1", replyTo(first, "m2", 30))
		w.store(t, w.chairInbox, "c2", first)
		if w.thread(t, "m1@mail.example") != w.thread(t, "m2@mail.example") {
			t.Error("importing the reply first split the conversation")
		}
	})

	t.Run("a long conversation, stored in every order, is always one thread", func(t *testing.T) {
		t.Parallel()
		m1 := outreach("m1", 0)
		m2 := replyTo(m1, "m2", 10)
		m3 := replyTo(m2, "m3", 20)
		m3.References = []string{"<m1@mail.example>", "<m2@mail.example>"}
		m4 := replyTo(m3, "m4", 30)
		m4.References = []string{"<m3@mail.example>"} // a client that keeps only the last reference
		conversation := []mail.Message{m1, m2, m3, m4}

		for _, order := range [][]int{{0, 1, 2, 3}, {3, 2, 1, 0}, {3, 0, 2, 1}, {1, 3, 0, 2}, {2, 0, 3, 1}} {
			w := newWorld(t)
			for i, index := range order {
				// One message per page, so each is threaded against only what came before.
				w.store(t, w.chairInbox, "c"+string(rune('0'+i)), conversation[index])
			}
			if n := w.count(t, `SELECT count(DISTINCT thread_id) FROM email_messages`); n != 1 {
				t.Errorf("stored in order %v: %d threads, want 1", order, n)
			}
		}
	})

	t.Run("the provider's grouping is the fallback when headers say nothing", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		a, b, c := outreach("m1", 0), outreach("m2", 10), outreach("m3", 20)
		a.ProviderThreadID, b.ProviderThreadID, c.ProviderThreadID = "pt-1", "pt-1", "pt-2"
		w.store(t, w.chairInbox, "c1", a, b, c)
		if w.thread(t, "m1@mail.example") != w.thread(t, "m2@mail.example") {
			t.Error("two messages the provider groups together are in different threads")
		}
		if w.thread(t, "m1@mail.example") == w.thread(t, "m3@mail.example") {
			t.Error("a message from another provider thread was pulled in")
		}
	})

	t.Run("a provider's thread ID means nothing in another mailbox", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		a, b := outreach("m1", 0), outreach("m2", 10)
		a.ProviderThreadID, b.ProviderThreadID = "same-id", "same-id"
		w.store(t, w.chairInbox, "c1", a)
		w.store(t, w.trackingInbox, "t1", b)
		if w.thread(t, "m1@mail.example") == w.thread(t, "m2@mail.example") {
			t.Error("messages from different mailboxes were threaded by a coincidental provider thread ID")
		}
	})

	t.Run("a conversation in one campaign does not capture another campaign's message", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		first := outreach("m1", 0)
		w.store(t, w.chairInbox, "c1", first)
		w.store(t, w.otherCampaign, "b1", replyTo(first, "m2", 30))
		if n := w.count(t, `SELECT count(DISTINCT thread_id) FROM email_messages`); n != 2 {
			t.Errorf("%d threads across the two campaigns, want 2: threads never cross campaigns", n)
		}
	})
}

func TestRemovedCopiesAreMarkedAndTheMessageIsKept(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.store(t, w.chairInbox, "c1", outreach("m1", 0), outreach("m2", 5))

	result, err := w.svc.StorePage(ctx, w.chairInbox, mail.ChangePage{
		RemovedIDs: []string{"p-m1", "never-seen"}, NextCursor: "c2",
	})
	if err != nil {
		t.Fatalf("StorePage() error = %v", err)
	}
	if result != (ingest.Result{Removed: 1}) {
		t.Errorf("result = %+v, want one copy marked removed", result)
	}
	if n := w.count(t, `SELECT count(*) FROM email_messages`); n != 2 {
		t.Errorf("%d messages remain, want 2: removal from a folder never deletes history", n)
	}
	if n := w.count(t, `SELECT count(*) FROM message_sources WHERE removed_at IS NOT NULL AND provider_message_id = 'p-m1'`); n != 1 {
		t.Error("the removed copy was not marked")
	}

	t.Run("reporting the removal again changes nothing", func(t *testing.T) {
		again, err := w.svc.StorePage(ctx, w.chairInbox, mail.ChangePage{RemovedIDs: []string{"p-m1"}, NextCursor: "c2"})
		if err != nil || again.Removed != 0 {
			t.Errorf("result = %+v, %v; want nothing newly removed", again, err)
		}
	})
	t.Run("a removal in one folder does not touch another folder's copy", func(t *testing.T) {
		copyElsewhere := outreach("m2", 5)
		w.store(t, w.trackingInbox, "t1", copyElsewhere)
		if _, err := w.svc.StorePage(ctx, w.chairInbox, mail.ChangePage{RemovedIDs: []string{"p-m2"}, NextCursor: "c3"}); err != nil {
			t.Fatalf("StorePage() error = %v", err)
		}
		if n := w.count(t,
			`SELECT count(*) FROM message_sources WHERE sync_source_id = $1 AND removed_at IS NULL`, w.trackingInbox.ID); n != 1 {
			t.Error("the other folder's copy was marked removed too")
		}
	})
	t.Run("a copy that comes back is no longer marked removed", func(t *testing.T) {
		if got := w.store(t, w.chairInbox, "c4", outreach("m1", 0)); got != (ingest.Result{AlreadyKnown: 1}) {
			t.Fatalf("result = %+v, want the message recognized", got)
		}
		if n := w.count(t, `SELECT count(*) FROM message_sources WHERE provider_message_id = 'p-m1' AND removed_at IS NULL`); n != 1 {
			t.Error("the returned copy is still marked removed")
		}
	})
}

func TestMessagesThatCannotBeStoredAreSkippedNotFatal(t *testing.T) {
	t.Parallel()
	w := newWorld(t)

	noProviderID := outreach("m1", 0)
	noProviderID.ProviderID = ""
	noTime := outreach("m2", 0)
	noTime.SentAt, noTime.ReceivedAt = time.Time{}, time.Time{}
	onlyReceived := outreach("m3", 0)
	onlyReceived.SentAt = time.Time{}
	oddSender := outreach("m4", 0)
	oddSender.From.Email = "MAILER-DAEMON"

	result := w.store(t, w.chairInbox, "c1", noProviderID, noTime, onlyReceived, oddSender, outreach("m5", 1))
	if result != (ingest.Result{Stored: 3, Skipped: 2}) {
		t.Fatalf("result = %+v, want three stored and two skipped", result)
	}
	if n := w.count(t, `SELECT count(*) FROM email_messages WHERE internet_message_id = 'm3@mail.example' AND sent_at IS NOT NULL`); n != 1 {
		t.Error("a message with only a received time was not stored using it")
	}
	if n := w.count(t, `SELECT count(*) FROM email_messages WHERE from_address = 'mailer-daemon'`); n != 1 {
		t.Error("a message from a sender that is not an address was dropped instead of kept")
	}
}

func TestAPageIsStoredCompletelyOrNotAtAll(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.store(t, w.chairInbox, "good-cursor", outreach("m1", 0))

	// A source that does not exist makes the page fail partway: the messages
	// can be inserted, but recording where they were seen cannot.
	missing := w.chairInbox
	missing.ID = uuid.New()
	_, err := w.svc.StorePage(ctx, missing, mail.ChangePage{
		Messages:   []mail.Message{outreach("m2", 5), outreach("m3", 6)},
		NextCursor: "bad-cursor",
	})
	if err == nil {
		t.Fatal("StorePage() error = nil, want the page to fail")
	}

	if n := w.count(t, `SELECT count(*) FROM email_messages`); n != 1 {
		t.Errorf("%d messages after a failed page, want 1: nothing from the failed page may remain", n)
	}
	if n := w.count(t, `SELECT count(*) FROM message_recipients`); n != 2 {
		t.Errorf("%d recipient rows after a failed page, want 2", n)
	}
	if n := w.count(t, `SELECT count(*) FROM sync_sources WHERE sync_cursor = 'bad-cursor'`); n != 0 {
		t.Error("the cursor advanced although the page was not stored")
	}
	if n := w.count(t, `SELECT count(*) FROM sync_sources WHERE id = $1 AND sync_cursor = 'good-cursor'`, w.chairInbox.ID); n != 1 {
		t.Error("the earlier cursor was disturbed by the failed page")
	}
}

func TestAnEmptyPageStillAdvancesTheCursor(t *testing.T) {
	t.Parallel()
	w := newWorld(t)

	result, err := w.svc.StorePage(ctx, w.chairInbox, mail.ChangePage{NextCursor: "caught-up"})
	if err != nil {
		t.Fatalf("StorePage() error = %v", err)
	}
	if result != (ingest.Result{}) {
		t.Errorf("result = %+v, want nothing done", result)
	}
	if n := w.count(t, `SELECT count(*) FROM sync_sources WHERE id = $1 AND sync_cursor = 'caught-up'`, w.chairInbox.ID); n != 1 {
		t.Error("the cursor of an empty page was not saved")
	}
}

func TestTheSameEmailArrivingInTwoMailboxesAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)

	const rounds = 20
	for round := range rounds {
		id := "race-" + string(rune('a'+round))
		errs := make(chan error, 2)
		for _, source := range []ingest.Source{w.chairInbox, w.trackingInbox} {
			go func() {
				copyOfEmail := outreach(id, round)
				copyOfEmail.ProviderID = source.ID.String() + id
				_, err := w.svc.StorePage(ctx, source, mail.ChangePage{Messages: []mail.Message{copyOfEmail}, NextCursor: id})
				errs <- err
			}()
		}
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatalf("round %d: StorePage() error = %v", round, err)
			}
		}
	}

	if n := w.count(t, `SELECT count(*) FROM email_messages`); n != rounds {
		t.Errorf("%d messages, want %d: each email exactly once", n, rounds)
	}
	if n := w.count(t, `SELECT count(*) FROM message_sources`); n != 2*rounds {
		t.Errorf("%d sightings, want %d: both copies of each", n, 2*rounds)
	}
}
