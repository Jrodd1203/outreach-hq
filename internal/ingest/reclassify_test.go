package ingest_test

import (
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/ingest"
	"github.com/Jrodd1203/outreach-hq/internal/mail"
)

// Addresses used by these tests. The lead's registered address and the
// tracking mailbox match what outreach() in store_test.go builds.
const (
	leadAddress     = "lead@example.org"
	personalAddress = "lead.personal@mail.example"
	trackingAddress = "tracking@example.org"
	contactAddress  = "contact@sponsor.example"
)

// member adds a person to a campaign, registering any sender addresses given.
// Tests refer to whom a message is attributed to by this name.
func (w world) member(t *testing.T, campaign uuid.UUID, name string, addresses ...string) uuid.UUID {
	t.Helper()
	var org, user uuid.UUID
	if err := w.pool.QueryRow(ctx, `SELECT organization_id FROM campaigns WHERE id = $1`, campaign).Scan(&org); err != nil {
		t.Fatalf("look up organization: %v", err)
	}
	if err := w.pool.QueryRow(ctx,
		`INSERT INTO users (oidc_issuer, oidc_subject, email, display_name)
		 VALUES ('https://issuer.example', $1, $1 || '@people.example', $1) RETURNING id`, name).Scan(&user); err != nil {
		t.Fatalf("create user: %v", err)
	}
	w.exec(t, `INSERT INTO organization_members (organization_id, user_id) VALUES ($1, $2)`, org, user)
	w.exec(t, `INSERT INTO campaign_members (campaign_id, organization_id, user_id, role) VALUES ($1, $2, $3, 'lead')`, campaign, org, user)
	for _, address := range addresses {
		w.exec(t, `INSERT INTO email_aliases (organization_id, user_id, address) VALUES ($1, $2, $3)`, org, user, address)
	}
	return user
}

func (w world) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := w.pool.Exec(ctx, sql, args...); err != nil {
		t.Fatalf("fixture statement failed: %v\n%s", err, sql)
	}
}

func (w world) reclassify(t *testing.T, campaign uuid.UUID) ingest.Reclassification {
	t.Helper()
	result, err := w.svc.Reclassify(ctx, campaign)
	if err != nil {
		t.Fatalf("Reclassify() error = %v", err)
	}
	return result
}

// decision is what is stored for one message. member is the name of the
// person it is attributed to, or empty for nobody.
type decision struct {
	classification, rule, member, review string
}

// decisions returns what is stored for every message of a campaign, by the
// name the message was built with.
func (w world) decisions(t *testing.T, campaign uuid.UUID) map[string]decision {
	t.Helper()
	rows, err := w.pool.Query(ctx,
		`SELECT split_part(m.internet_message_id, '@', 1), m.classification, m.classification_rule,
		        coalesce(u.display_name, ''), coalesce(m.review_reason, '')
		 FROM email_messages m LEFT JOIN users u ON u.id = m.attributed_user_id
		 WHERE m.campaign_id = $1`, campaign)
	if err != nil {
		t.Fatalf("read decisions: %v", err)
	}
	defer rows.Close()
	out := map[string]decision{}
	for rows.Next() {
		var name string
		var d decision
		if err := rows.Scan(&name, &d.classification, &d.rule, &d.member, &d.review); err != nil {
			t.Fatalf("read decisions: %v", err)
		}
		out[name] = d
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read decisions: %v", err)
	}
	return out
}

func expectDecisions(t *testing.T, got, want map[string]decision) {
	t.Helper()
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if got[name] != want[name] {
			t.Errorf("%s:\n  got  %+v\n  want %+v", name, got[name], want[name])
		}
	}
	if len(got) != len(want) {
		t.Errorf("%d messages stored, want %d", len(got), len(want))
	}
}

// from returns a copy of a message sent from another address.
func from(m mail.Message, address string) mail.Message {
	m.From = mail.Address{Email: address}
	return m
}

// to returns a copy of a message written to other addresses, with the
// tracking mailbox still copied.
func to(m mail.Message, addresses ...string) mail.Message {
	m.To = nil
	for _, address := range addresses {
		m.To = append(m.To, mail.Address{Email: address})
	}
	return m
}

// conversation is a short history covering outreach, a follow-up, an answer,
// a reply to the answer, and mail that answers nothing.
func conversation() []mail.Message {
	first := outreach("first", 0)
	unsolicited := from(to(outreach("unsolicited", 150), leadAddress), "stranger@elsewhere.example")
	unsolicited.Cc = nil
	return []mail.Message{
		first,
		outreach("again", 60),
		replyTo(first, "answer", 90),
		outreach("back", 120),
		unsolicited,
	}
}

var conversationDecisions = map[string]decision{
	"first":       {"initial_outreach", "member_initial", "lead", ""},
	"again":       {"follow_up", "member_follow_up", "lead", ""},
	"answer":      {"inbound_human", "matched_inbound", "lead", ""},
	"back":        {"outbound_reply", "member_reply", "lead", ""},
	"unsolicited": {"unclassified", "fallback", "", "unmatched_inbound"},
}

func TestReclassifyStoresTheRulesDecisions(t *testing.T) {
	w := newWorld(t)
	campaign := w.chairInbox.CampaignID
	w.member(t, campaign, "lead", leadAddress)
	w.store(t, w.trackingInbox, "c1", conversation()...)

	// Until the rules run, a stored message is unclassified with no rule.
	for name, d := range w.decisions(t, campaign) {
		if d != (decision{classification: "unclassified"}) {
			t.Fatalf("%s before reclassifying = %+v, want unclassified with nothing else set", name, d)
		}
	}

	result := w.reclassify(t, campaign)
	if result.Messages != 5 || result.Changed != 5 {
		t.Errorf("result = %+v, want 5 messages, 5 changed", result)
	}
	expectDecisions(t, w.decisions(t, campaign), conversationDecisions)

	// The organization's own addresses are marked on each message; the
	// contact's is not.
	internal := func(address string) int {
		return w.count(t, `SELECT count(*) FROM message_recipients r JOIN email_messages m ON m.id = r.message_id
		                   WHERE m.campaign_id = $1 AND r.address = $2 AND r.is_internal`, campaign, address)
	}
	if got := internal(trackingAddress); got != 4 {
		t.Errorf("tracking mailbox marked internal on %d messages, want 4", got)
	}
	if got := internal(leadAddress); got != 2 {
		t.Errorf("lead marked internal as a recipient on %d messages, want 2", got)
	}
	if got := internal(contactAddress); got != 0 {
		t.Errorf("contact marked internal on %d messages, want 0", got)
	}
}

func TestReclassifyingAgainWritesNothing(t *testing.T) {
	w := newWorld(t)
	campaign := w.chairInbox.CampaignID
	w.member(t, campaign, "lead", leadAddress)
	w.store(t, w.trackingInbox, "c1", conversation()...)
	w.reclassify(t, campaign)

	lastWrite := func() time.Time {
		var at time.Time
		if err := w.pool.QueryRow(ctx, `SELECT max(updated_at) FROM email_messages WHERE campaign_id = $1`, campaign).Scan(&at); err != nil {
			t.Fatalf("read last write: %v", err)
		}
		return at
	}
	before := lastWrite()

	result := w.reclassify(t, campaign)
	if result.Messages != 5 || result.Changed != 0 || result.RecipientsChanged != 0 {
		t.Errorf("second run = %+v, want 5 messages and nothing changed", result)
	}
	if after := lastWrite(); !after.Equal(before) {
		t.Error("a run that changed nothing still rewrote messages")
	}
	expectDecisions(t, w.decisions(t, campaign), conversationDecisions)
}

func TestImportOrderDoesNotChangeClassifications(t *testing.T) {
	messages := conversation()

	// Imported oldest first, in one page.
	inOrder := newWorld(t)
	inOrder.member(t, inOrder.chairInbox.CampaignID, "lead", leadAddress)
	inOrder.store(t, inOrder.trackingInbox, "c1", messages...)
	inOrder.reclassify(t, inOrder.chairInbox.CampaignID)

	// Imported newest first, one message at a time, reclassifying after each:
	// every message but the first arrives as old mail turning up late.
	reversed := newWorld(t)
	reversed.member(t, reversed.chairInbox.CampaignID, "lead", leadAddress)
	for i := len(messages) - 1; i >= 0; i-- {
		reversed.store(t, reversed.trackingInbox, "c", messages[i])
		reversed.reclassify(t, reversed.chairInbox.CampaignID)
	}

	expectDecisions(t, inOrder.decisions(t, inOrder.chairInbox.CampaignID), conversationDecisions)
	expectDecisions(t, reversed.decisions(t, reversed.chairInbox.CampaignID), conversationDecisions)
}

func TestAddingAnAliasReclassifiesAndRemovingItKeepsHistory(t *testing.T) {
	w := newWorld(t)
	campaign := w.chairInbox.CampaignID
	lead := w.member(t, campaign, "lead", leadAddress)

	// The lead sends from an address nobody has registered.
	w.store(t, w.trackingInbox, "c1", from(outreach("early", 0), personalAddress))
	w.reclassify(t, campaign)
	expectDecisions(t, w.decisions(t, campaign), map[string]decision{
		"early": {"unclassified", "likely_unregistered_alias", "", "unattributed_sender"},
	})

	// A chair registers it. The earlier message becomes the lead's outreach.
	w.exec(t, `INSERT INTO email_aliases (organization_id, user_id, address)
	           SELECT organization_id, $2, $3 FROM campaigns WHERE id = $1`, campaign, lead, personalAddress)
	w.reclassify(t, campaign)
	expectDecisions(t, w.decisions(t, campaign), map[string]decision{
		"early": {"initial_outreach", "member_initial", "lead", ""},
	})

	// The alias is removed. History stays as it was.
	w.exec(t, `DELETE FROM email_aliases WHERE address = $1`, personalAddress)
	if result := w.reclassify(t, campaign); result.Changed != 0 {
		t.Errorf("removing the alias changed %d messages, want 0", result.Changed)
	}

	// Mail sent from the address after that is not the lead's.
	w.store(t, w.trackingInbox, "c2", from(to(outreach("late", 60), "someone@another-sponsor.example"), personalAddress))
	w.reclassify(t, campaign)
	expectDecisions(t, w.decisions(t, campaign), map[string]decision{
		"early": {"initial_outreach", "member_initial", "lead", ""},
		"late":  {"unclassified", "likely_unregistered_alias", "", "unattributed_sender"},
	})
}

func TestAChairsDecisionsSurviveReclassification(t *testing.T) {
	w := newWorld(t)
	campaign := w.chairInbox.CampaignID
	w.member(t, campaign, "lead", leadAddress)
	other := w.member(t, campaign, "other-lead", "other-lead@example.org")

	first := outreach("first", 0)
	w.store(t, w.trackingInbox, "c1", first, replyTo(first, "answer", 60))
	w.reclassify(t, campaign)

	// A chair credits the answer to someone else.
	w.exec(t, `UPDATE email_messages SET attributed_user_id = $2, attribution_source = 'manual'
	           WHERE campaign_id = $1 AND internet_message_id = 'answer@mail.example'`, campaign, other)
	w.reclassify(t, campaign)
	expectDecisions(t, w.decisions(t, campaign), map[string]decision{
		"first":  {"initial_outreach", "member_initial", "lead", ""},
		"answer": {"inbound_human", "matched_inbound", "other-lead", ""},
	})

	// A chair then marks the outreach as unrelated. That stands, and with no
	// outreach left the answer matches nothing: but it is still credited to
	// the person the chair chose.
	w.exec(t, `UPDATE email_messages SET classification = 'unrelated', classification_source = 'manual'
	           WHERE campaign_id = $1 AND internet_message_id = 'first@mail.example'`, campaign)
	w.reclassify(t, campaign)
	w.reclassify(t, campaign)
	expectDecisions(t, w.decisions(t, campaign), map[string]decision{
		"first":  {"unrelated", "manual", "", ""},
		"answer": {"unclassified", "fallback", "other-lead", "unmatched_inbound"},
	})

	if got := w.count(t, `SELECT count(*) FROM email_messages WHERE campaign_id = $1
	                      AND (classification_source = 'manual' OR attribution_source = 'manual')`, campaign); got != 2 {
		t.Errorf("%d messages still marked as decided by a chair, want 2", got)
	}
}

func TestADeactivatedMembersMailIsStillTheirs(t *testing.T) {
	w := newWorld(t)
	campaign := w.chairInbox.CampaignID
	lead := w.member(t, campaign, "lead", leadAddress)
	w.exec(t, `UPDATE campaign_members SET deactivated_at = now() WHERE campaign_id = $1 AND user_id = $2`, campaign, lead)

	w.store(t, w.trackingInbox, "c1", outreach("first", 0))
	w.reclassify(t, campaign)
	expectDecisions(t, w.decisions(t, campaign), map[string]decision{
		"first": {"initial_outreach", "member_initial", "lead", ""},
	})
}

func TestReclassifyKeepsCampaignsApart(t *testing.T) {
	w := newWorld(t)
	campaignA, campaignB := w.chairInbox.CampaignID, w.otherCampaign.CampaignID
	w.member(t, campaignA, "lead", leadAddress)
	// In the organization, but a member of campaign B only.
	w.member(t, campaignB, "volunteer", "volunteer@example.org")

	w.store(t, w.trackingInbox, "a1",
		outreach("from-lead", 0),
		from(to(outreach("from-volunteer", 10), "someone@another-sponsor.example"), "volunteer@example.org"))
	w.store(t, w.otherCampaign, "b1",
		outreach("from-lead", 0),
		from(to(outreach("from-volunteer", 10), "someone@another-sponsor.example"), "volunteer@example.org"))

	// Reclassifying A leaves B exactly as it was.
	w.reclassify(t, campaignA)
	for name, d := range w.decisions(t, campaignB) {
		if d != (decision{classification: "unclassified"}) {
			t.Errorf("campaign B's %s = %+v after reclassifying campaign A, want it untouched", name, d)
		}
	}

	// In each campaign, the person who is not a member of it is one of the
	// organization's own, but is credited with nothing there.
	expectDecisions(t, w.decisions(t, campaignA), map[string]decision{
		"from-lead":      {"initial_outreach", "member_initial", "lead", ""},
		"from-volunteer": {"internal", "other_internal", "", ""},
	})
	w.reclassify(t, campaignB)
	expectDecisions(t, w.decisions(t, campaignB), map[string]decision{
		"from-lead":      {"internal", "other_internal", "", ""},
		"from-volunteer": {"initial_outreach", "member_initial", "volunteer", ""},
	})
}

func TestListingAnInternalDomainReclassifiesMailToIt(t *testing.T) {
	w := newWorld(t)
	campaign := w.chairInbox.CampaignID
	w.member(t, campaign, "lead", leadAddress)
	w.store(t, w.trackingInbox, "c1", to(outreach("to-advisor", 0), "advisor@advisors.example"))

	w.reclassify(t, campaign)
	expectDecisions(t, w.decisions(t, campaign), map[string]decision{
		"to-advisor": {"initial_outreach", "member_initial", "lead", ""},
	})

	w.exec(t, `UPDATE organizations SET internal_domains = '{advisors.example}'`)
	result := w.reclassify(t, campaign)
	if result.Changed != 1 || result.RecipientsChanged != 1 {
		t.Errorf("result = %+v, want 1 message and 1 recipient changed", result)
	}
	expectDecisions(t, w.decisions(t, campaign), map[string]decision{
		"to-advisor": {"internal", "member_internal", "lead", ""},
	})

	// Unlisting it turns the flag back off.
	w.exec(t, `UPDATE organizations SET internal_domains = '{}'`)
	if result := w.reclassify(t, campaign); result.RecipientsChanged != 1 {
		t.Errorf("unlisting the domain changed %d recipients, want 1", result.RecipientsChanged)
	}
	if got := w.count(t, `SELECT count(*) FROM message_recipients WHERE address = 'advisor@advisors.example' AND is_internal`); got != 0 {
		t.Error("the advisor is still marked internal after the domain was unlisted")
	}
}

func TestReclassifyingAnUnknownCampaignFails(t *testing.T) {
	w := newWorld(t)
	if _, err := w.svc.Reclassify(ctx, uuid.New()); !errors.Is(err, ingest.ErrCampaignNotFound) {
		t.Errorf("Reclassify() error = %v, want ErrCampaignNotFound", err)
	}
}

func TestReclassifyingAnEmptyCampaignDoesNothing(t *testing.T) {
	w := newWorld(t)
	if result := w.reclassify(t, w.chairInbox.CampaignID); result != (ingest.Reclassification{}) {
		t.Errorf("result = %+v, want nothing", result)
	}
}
