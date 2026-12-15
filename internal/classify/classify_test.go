package classify_test

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/classify"
)

// The cast. Addresses are already normalized, as they are when stored.
const (
	leadAddress      = "lead@example.edu"
	leadOtherAddress = "lead.personal@mail.example"
	otherLeadAddress = "other-lead@example.edu"
	chairAddress     = "chair@example.edu"
	tracking         = "tracking@gdg.example"
	contact          = "contact@sponsor.example"
	colleague        = "colleague@sponsor.example"
	secondContact    = "someone@another-sponsor.example"
	stranger         = "stranger@elsewhere.example"
)

var (
	lead      = named("lead")
	otherLead = named("other-lead")
	chair     = named("chair")

	start = time.Date(2027, time.January, 11, 14, 0, 0, 0, time.UTC)
)

// named returns a stable ID for a name, so tests can refer to things by name.
func named(name string) uuid.UUID {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(name))
}

// world is the standing configuration of a campaign.
func world(messages ...classify.Message) classify.Input {
	return classify.Input{
		Messages: messages,
		Aliases: map[string]uuid.UUID{
			leadAddress:      lead,
			otherLeadAddress: otherLead,
			chairAddress:     chair,
		},
		MailboxAddresses: []string{tracking},
		InternalDomains:  []string{"gdg.example"},
	}
}

// email builds a message sent `minute` minutes after the start, from one
// address to others. Its thread is its own unless inThread says otherwise.
func email(name string, minute int, from string, to ...string) classify.Message {
	m := classify.Message{
		ID:       named(name),
		ThreadID: named("thread-of-" + name),
		SentAt:   start.Add(time.Duration(minute) * time.Minute),
		From:     from,
		Subject:  "Sponsorship opportunity",
	}
	for _, address := range to {
		m.Recipients = append(m.Recipients, classify.Recipient{Address: address, Direct: true})
	}
	return m
}

// The options below adjust a message built by email.

func cc(m classify.Message, addresses ...string) classify.Message {
	for _, address := range addresses {
		m.Recipients = append(m.Recipients, classify.Recipient{Address: address})
	}
	return m
}

func inThread(m classify.Message, of string) classify.Message {
	m.ThreadID = named("thread-of-" + of)
	return m
}

func subject(m classify.Message, s string) classify.Message {
	m.Subject = s
	return m
}

// outreach is a member's email to outside people with the tracking mailbox copied.
func outreach(name string, minute int, from string, to ...string) classify.Message {
	return cc(email(name, minute, from, to...), tracking)
}

// decide classifies the input and returns the decisions by message name.
func decide(t *testing.T, in classify.Input, names ...string) map[string]classify.Decision {
	t.Helper()
	byID := map[uuid.UUID]classify.Decision{}
	for _, d := range classify.Campaign(in) {
		byID[d.MessageID] = d
	}
	if len(byID) != len(in.Messages) {
		t.Fatalf("%d decisions for %d messages", len(byID), len(in.Messages))
	}
	out := map[string]classify.Decision{}
	for _, name := range names {
		d, ok := byID[named(name)]
		if !ok {
			t.Fatalf("no decision for message %q", name)
		}
		out[name] = d
	}
	return out
}

// expect checks one decision. member is nil for "nobody".
func expect(t *testing.T, d classify.Decision, name string, want classify.Classification, rule string, member *uuid.UUID) {
	t.Helper()
	if d.Classification != want || d.Rule != rule {
		t.Errorf("%s: %s by rule %s, want %s by rule %s", name, d.Classification, d.Rule, want, rule)
	}
	switch {
	case member == nil && d.Member != nil:
		t.Errorf("%s: attributed to someone, want nobody", name)
	case member != nil && d.Member == nil:
		t.Errorf("%s: attributed to nobody, want a member", name)
	case member != nil && *d.Member != *member:
		t.Errorf("%s: attributed to the wrong member", name)
	}
}

func TestFirstContactIsInitialOutreach(t *testing.T) {
	d := decide(t, world(outreach("m1", 0, leadAddress, contact)), "m1")["m1"]

	expect(t, d, "m1", classify.InitialOutreach, classify.RuleMemberInitial, &lead)
	if d.ReviewReason != "" {
		t.Errorf("review reason = %q, want none", d.ReviewReason)
	}
	if !slices.Equal(d.InternalRecipients, []string{tracking}) {
		t.Errorf("internal recipients = %v, want only the tracking mailbox", d.InternalRecipients)
	}
}

func TestWritingAgainWithoutAnAnswerIsAFollowUp(t *testing.T) {
	d := decide(t, world(
		outreach("m1", 0, leadAddress, contact),
		outreach("m2", 60, leadAddress, contact),
		inThread(outreach("m3", 120, leadAddress, contact), "m1"),
	), "m1", "m2", "m3")

	expect(t, d["m1"], "m1", classify.InitialOutreach, classify.RuleMemberInitial, &lead)
	expect(t, d["m2"], "m2", classify.FollowUp, classify.RuleMemberFollowUp, &lead)
	expect(t, d["m3"], "m3", classify.FollowUp, classify.RuleMemberFollowUp, &lead)
}

func TestFirstContactIsCampaignWideNotPerMember(t *testing.T) {
	// A second lead writing to someone the first lead already reached is not
	// first contact. Duplicate outreach must not count toward anyone's target.
	d := decide(t, world(
		outreach("m1", 0, leadAddress, contact),
		outreach("m2", 30, otherLeadAddress, contact),
	), "m1", "m2")

	expect(t, d["m1"], "m1", classify.InitialOutreach, classify.RuleMemberInitial, &lead)
	expect(t, d["m2"], "m2", classify.FollowUp, classify.RuleMemberFollowUp, &otherLead)
}

func TestOneNewAddressAmongKnownOnesMakesItInitial(t *testing.T) {
	d := decide(t, world(
		outreach("m1", 0, leadAddress, contact),
		outreach("m2", 30, leadAddress, contact, colleague),
		outreach("m3", 60, leadAddress, contact, colleague),
	), "m2", "m3")

	expect(t, d["m2"], "m2", classify.InitialOutreach, classify.RuleMemberInitial, &lead)
	expect(t, d["m3"], "m3", classify.FollowUp, classify.RuleMemberFollowUp, &lead)
}

func TestACopiedOutsideAddressIsAContactToo(t *testing.T) {
	d := decide(t, world(
		cc(email("m1", 0, leadAddress, contact), colleague, tracking),
		outreach("m2", 30, leadAddress, colleague),
	), "m2")
	expect(t, d["m2"], "m2", classify.FollowUp, classify.RuleMemberFollowUp, &lead)
}

func TestAnswers(t *testing.T) {
	t.Run("in the same thread", func(t *testing.T) {
		d := decide(t, world(
			outreach("m1", 0, leadAddress, contact),
			inThread(cc(email("m2", 60, contact, leadAddress), tracking), "m1"),
		), "m2")
		expect(t, d["m2"], "m2", classify.InboundHuman, classify.RuleMatchedInbound, &lead)
	})

	t.Run("in a new thread, from an address that was written to", func(t *testing.T) {
		d := decide(t, world(
			outreach("m1", 0, leadAddress, contact),
			cc(email("m2", 60, contact, leadAddress), tracking),
		), "m2")
		expect(t, d["m2"], "m2", classify.InboundHuman, classify.RuleMatchedInbound, &lead)
	})

	t.Run("from a colleague nobody wrote to, in the thread", func(t *testing.T) {
		d := decide(t, world(
			outreach("m1", 0, leadAddress, contact),
			inThread(cc(email("m2", 60, colleague, leadAddress), tracking), "m1"),
		), "m2")
		expect(t, d["m2"], "m2", classify.InboundHuman, classify.RuleMatchedInbound, &lead)
	})

	t.Run("credited to whoever wrote most recently", func(t *testing.T) {
		d := decide(t, world(
			outreach("m1", 0, leadAddress, contact),
			outreach("m2", 30, otherLeadAddress, contact),
			// Answers in the first lead's thread, after the second lead's later email.
			inThread(cc(email("m3", 60, contact, leadAddress), tracking), "m1"),
		), "m3")
		expect(t, d["m3"], "m3", classify.InboundHuman, classify.RuleMatchedInbound, &otherLead)
	})

	t.Run("credited to the thread's sender when that is the most recent", func(t *testing.T) {
		d := decide(t, world(
			outreach("m1", 0, otherLeadAddress, contact),
			outreach("m2", 30, leadAddress, contact),
			inThread(cc(email("m3", 60, contact, leadAddress), tracking), "m2"),
		), "m3")
		expect(t, d["m3"], "m3", classify.InboundHuman, classify.RuleMatchedInbound, &lead)
	})

	t.Run("a message sent before any outreach answers nothing", func(t *testing.T) {
		d := decide(t, world(
			cc(email("m0", 0, contact, leadAddress), tracking),
			outreach("m1", 30, leadAddress, contact),
		), "m0")
		expect(t, d["m0"], "m0", classify.Unclassified, classify.RuleFallback, nil)
	})
}

func TestWritingToSomeoneWhoAnsweredIsAReply(t *testing.T) {
	d := decide(t, world(
		outreach("m1", 0, leadAddress, contact),
		inThread(cc(email("m2", 60, contact, leadAddress), tracking), "m1"),
		inThread(outreach("m3", 90, leadAddress, contact), "m1"),
		// A new thread to the same person is still a reply: they have answered.
		outreach("m4", 120, leadAddress, contact),
	), "m3", "m4")

	expect(t, d["m3"], "m3", classify.OutboundReply, classify.RuleMemberReply, &lead)
	expect(t, d["m4"], "m4", classify.OutboundReply, classify.RuleMemberReply, &lead)
}

func TestReplyingToAColleagueWhoAnsweredIsNotFirstContact(t *testing.T) {
	// The colleague was never written to, but wrote in. Answering them is a
	// conversation, not cold outreach, and must not count toward a target.
	d := decide(t, world(
		outreach("m1", 0, leadAddress, contact),
		inThread(cc(email("m2", 60, colleague, leadAddress), tracking), "m1"),
		inThread(outreach("m3", 90, leadAddress, colleague), "m1"),
	), "m3")
	expect(t, d["m3"], "m3", classify.OutboundReply, classify.RuleMemberReply, &lead)
}

func TestOnePersonAnsweringDoesNotMakeEveryoneAnswered(t *testing.T) {
	d := decide(t, world(
		outreach("m1", 0, leadAddress, contact),
		outreach("m2", 10, leadAddress, secondContact),
		inThread(cc(email("m3", 60, contact, leadAddress), tracking), "m1"),
		inThread(outreach("m4", 90, leadAddress, secondContact), "m2"),
	), "m4")
	expect(t, d["m4"], "m4", classify.FollowUp, classify.RuleMemberFollowUp, &lead)
}

func TestBounces(t *testing.T) {
	flagged := inThread(email("b1", 5, "mailer@sponsor.example", leadAddress), "m1")
	flagged.DeliveryReport = true

	d := decide(t, world(
		outreach("m1", 0, leadAddress, contact),
		flagged,
		email("b2", 6, "mailer-daemon@mail.example", leadAddress),
		email("b3", 7, "postmaster@sponsor.example", leadAddress),
		subject(email("b4", 8, stranger, leadAddress), "Undeliverable: Sponsorship opportunity"),
		subject(email("b5", 9, stranger, leadAddress), "  delivery status notification (Failure)"),
		inThread(outreach("m2", 60, leadAddress, contact), "m1"),
	), "b1", "b2", "b3", "b4", "b5", "m2")

	// The one in the lead's thread is attributed to the lead; the rest to nobody.
	expect(t, d["b1"], "b1", classify.Bounce, classify.RuleDeliveryReport, &lead)
	for _, name := range []string{"b2", "b3", "b4", "b5"} {
		expect(t, d[name], name, classify.Bounce, classify.RuleDeliveryReport, nil)
	}
	// A bounce is not an answer: writing again is a follow-up, not a reply.
	expect(t, d["m2"], "m2", classify.FollowUp, classify.RuleMemberFollowUp, &lead)
}

func TestAutomaticReplies(t *testing.T) {
	flagged := inThread(email("a1", 5, contact, leadAddress), "m1")
	flagged.AutoGenerated = true

	d := decide(t, world(
		outreach("m1", 0, leadAddress, contact),
		flagged,
		inThread(subject(email("a2", 6, contact, leadAddress), "Automatic reply: Sponsorship opportunity"), "m1"),
		inThread(subject(email("a3", 7, contact, leadAddress), "OUT OF OFFICE: back Monday"), "m1"),
		inThread(outreach("m2", 60, leadAddress, contact), "m1"),
	), "a1", "a2", "a3", "m2")

	for _, name := range []string{"a1", "a2", "a3"} {
		expect(t, d[name], name, classify.AutoResponse, classify.RuleAutoGenerated, &lead)
	}
	// An automatic reply is not a human answer.
	expect(t, d["m2"], "m2", classify.FollowUp, classify.RuleMemberFollowUp, &lead)
}

func TestAnOrdinarySubjectIsNotMistakenForAnAutomaticOne(t *testing.T) {
	d := decide(t, world(
		subject(outreach("m1", 0, leadAddress, contact), "Out of office hours: an evening hackathon"),
		subject(outreach("m2", 1, leadAddress, secondContact), "Delivery of swag for the hackathon"),
	), "m1", "m2")
	expect(t, d["m1"], "m1", classify.InitialOutreach, classify.RuleMemberInitial, &lead)
	expect(t, d["m2"], "m2", classify.InitialOutreach, classify.RuleMemberInitial, &lead)
}

func TestInternalMail(t *testing.T) {
	d := decide(t, world(
		email("i1", 0, leadAddress, chairAddress, tracking),
		email("i2", 1, leadAddress, "advisor@gdg.example"),
		email("i3", 2, tracking, leadAddress),
		email("i4", 3, "advisor@gdg.example", contact),
		email("i5", 4, leadAddress),
	), "i1", "i2", "i3", "i4", "i5")

	expect(t, d["i1"], "i1", classify.Internal, classify.RuleMemberInternal, &lead)
	expect(t, d["i2"], "i2", classify.Internal, classify.RuleMemberInternal, &lead)
	// From the organization, but not from a member.
	expect(t, d["i3"], "i3", classify.Internal, classify.RuleOtherInternal, nil)
	expect(t, d["i4"], "i4", classify.Internal, classify.RuleOtherInternal, nil)
	// No visible recipients at all.
	expect(t, d["i5"], "i5", classify.Internal, classify.RuleMemberInternal, &lead)
}

func TestInternalMailDoesNotCountAsContact(t *testing.T) {
	d := decide(t, world(
		// A chair forwarding a sponsor's address around internally...
		email("i1", 0, chairAddress, leadAddress),
		// ...does not make the lead's later email to that sponsor a follow-up.
		outreach("m1", 30, leadAddress, contact),
	), "m1")
	expect(t, d["m1"], "m1", classify.InitialOutreach, classify.RuleMemberInitial, &lead)
}

func TestTheMembersOwnDomainIsNotAssumedInternal(t *testing.T) {
	// The lead sends from example.edu. A department at example.edu can be a
	// sponsor, so an address there is an outside contact unless listed.
	d := decide(t, world(outreach("m1", 0, leadAddress, "engineering-dean@example.edu")), "m1")["m1"]
	expect(t, d, "m1", classify.InitialOutreach, classify.RuleMemberInitial, &lead)
	if slices.Contains(d.InternalRecipients, "engineering-dean@example.edu") {
		t.Error("an address on the member's own domain was treated as internal")
	}
}

func TestOutreachFromAnUnregisteredAddress(t *testing.T) {
	message := outreach("m1", 0, leadOtherAddress, contact)

	t.Run("is flagged for review, not counted", func(t *testing.T) {
		d := decide(t, world(message), "m1")["m1"]
		expect(t, d, "m1", classify.Unclassified, classify.RuleLikelyUnregisteredAlias, nil)
		if d.ReviewReason != classify.ReviewUnattributedSender {
			t.Errorf("review reason = %q, want %q", d.ReviewReason, classify.ReviewUnattributedSender)
		}
	})

	t.Run("becomes the member's outreach once the address is registered", func(t *testing.T) {
		in := world(message, outreach("m2", 30, leadOtherAddress, contact))
		in.Aliases[leadOtherAddress] = lead
		d := decide(t, in, "m1", "m2")
		expect(t, d["m1"], "m1", classify.InitialOutreach, classify.RuleMemberInitial, &lead)
		expect(t, d["m2"], "m2", classify.FollowUp, classify.RuleMemberFollowUp, &lead)
		if d["m1"].ReviewReason != "" {
			t.Errorf("review reason = %q, want none once attributed", d["m1"].ReviewReason)
		}
	})

	t.Run("or once a chair says whose it is", func(t *testing.T) {
		attributed := message
		attributed.ManualMember = &lead
		d := decide(t, world(attributed), "m1")["m1"]
		expect(t, d, "m1", classify.InitialOutreach, classify.RuleMemberInitial, &lead)
	})
}

func TestMailThatAnswersNothingIsFlagged(t *testing.T) {
	d := decide(t, world(
		// Written to the tracking mailbox directly, not copied to it.
		email("u1", 0, stranger, tracking),
		// Written to outside people with the tracking mailbox as a direct recipient.
		email("u2", 1, stranger, contact, tracking),
		// No tracking mailbox in sight at all.
		email("u3", 2, stranger, leadAddress),
	), "u1", "u2", "u3")

	for _, name := range []string{"u1", "u2", "u3"} {
		expect(t, d[name], name, classify.Unclassified, classify.RuleFallback, nil)
		if d[name].ReviewReason != classify.ReviewUnmatchedInbound {
			t.Errorf("%s: review reason = %q, want %q", name, d[name].ReviewReason, classify.ReviewUnmatchedInbound)
		}
	}
}

func TestAChairsClassificationIsKept(t *testing.T) {
	unrelated := classify.Unrelated
	marked := outreach("m1", 0, leadAddress, contact)
	marked.ManualClassification = &unrelated

	d := decide(t, world(marked, outreach("m2", 30, leadAddress, contact)), "m1", "m2")

	expect(t, d["m1"], "m1", classify.Unrelated, classify.RuleManual, nil)
	if d["m1"].ReviewReason != "" {
		t.Errorf("review reason = %q, want none: a chair has already looked", d["m1"].ReviewReason)
	}
	// Mail marked unrelated reached nobody, as far as outreach is concerned.
	expect(t, d["m2"], "m2", classify.InitialOutreach, classify.RuleMemberInitial, &lead)
}

func TestAChairCanSayAnUnmatchedMessageIsAnAnswer(t *testing.T) {
	answer := classify.InboundHuman
	marked := email("m1", 0, contact, leadAddress)
	marked.ManualClassification, marked.ManualMember = &answer, &lead

	d := decide(t, world(marked, outreach("m2", 30, leadAddress, contact)), "m1", "m2")

	expect(t, d["m1"], "m1", classify.InboundHuman, classify.RuleManual, &lead)
	// And from then on that person counts as having answered.
	expect(t, d["m2"], "m2", classify.OutboundReply, classify.RuleMemberReply, &lead)
}

func TestAChairCanChangeWhoAnAnswerIsCreditedTo(t *testing.T) {
	answer := inThread(cc(email("m2", 60, contact, leadAddress), tracking), "m1")
	answer.ManualMember = &otherLead

	d := decide(t, world(outreach("m1", 0, leadAddress, contact), answer), "m2")
	expect(t, d["m2"], "m2", classify.InboundHuman, classify.RuleMatchedInbound, &otherLead)
}

func TestAChairCanChangeWhoSentAMessage(t *testing.T) {
	// Sent from the lead's registered address, but really the other lead's work.
	message := outreach("m1", 0, leadAddress, contact)
	message.ManualMember = &otherLead

	d := decide(t, world(
		message,
		inThread(cc(email("m2", 60, contact, leadAddress), tracking), "m1"),
	), "m1", "m2")

	expect(t, d["m1"], "m1", classify.InitialOutreach, classify.RuleMemberInitial, &otherLead)
	// The answer follows the corrected sender.
	expect(t, d["m2"], "m2", classify.InboundHuman, classify.RuleMatchedInbound, &otherLead)
}

func TestAChairsAttributionStandsOnAnyMessage(t *testing.T) {
	// Mail from the tracking mailbox is internal and has no member as its
	// sender. A chair saying whose it is must still be kept.
	fromMailbox := email("m1", 0, tracking, contact)
	fromMailbox.ManualMember = &lead
	// A bounce that matches no outreach, which a chair has assigned.
	bounce := email("m2", 1, "mailer-daemon@mail.example", leadAddress)
	bounce.ManualMember = &otherLead

	d := decide(t, world(fromMailbox, bounce), "m1", "m2")
	expect(t, d["m1"], "m1", classify.Internal, classify.RuleOtherInternal, &lead)
	expect(t, d["m2"], "m2", classify.Bounce, classify.RuleDeliveryReport, &otherLead)
}

func TestTheOrganizationsOtherPeopleAreInternalButNotMembers(t *testing.T) {
	const outsider = "volunteer@example.edu" // in the organization, not in this campaign
	in := world(
		// Mail from them is internal and belongs to nobody.
		email("m1", 0, outsider, contact),
		// Mail to them alone is internal mail.
		email("m2", 1, leadAddress, outsider),
		// They are not a contact: copying them on outreach does not make them one.
		cc(outreach("m3", 2, leadAddress, contact), outsider),
	)
	in.OtherInternalAddresses = []string{outsider}

	d := decide(t, in, "m1", "m2", "m3")
	expect(t, d["m1"], "m1", classify.Internal, classify.RuleOtherInternal, nil)
	expect(t, d["m2"], "m2", classify.Internal, classify.RuleMemberInternal, &lead)
	expect(t, d["m3"], "m3", classify.InitialOutreach, classify.RuleMemberInitial, &lead)
	if !slices.Contains(d["m3"].InternalRecipients, outsider) {
		t.Errorf("internal recipients = %v, want them to include the organization's own person", d["m3"].InternalRecipients)
	}
}

func TestRemovingAnAliasDoesNotRewriteHistory(t *testing.T) {
	// The address is no longer registered, but an earlier run attributed
	// these messages to the lead as their sender.
	first := outreach("m1", 0, leadOtherAddress, contact)
	first.PriorSender = &lead
	second := outreach("m2", 30, leadOtherAddress, contact)
	second.PriorSender = &lead

	d := decide(t, world(
		first, second,
		// A new message from the same address, after the removal, has no such history.
		outreach("m3", 60, leadOtherAddress, secondContact),
	), "m1", "m2", "m3")

	expect(t, d["m1"], "m1", classify.InitialOutreach, classify.RuleMemberInitial, &lead)
	expect(t, d["m2"], "m2", classify.FollowUp, classify.RuleMemberFollowUp, &lead)
	expect(t, d["m3"], "m3", classify.Unclassified, classify.RuleLikelyUnregisteredAlias, nil)
}

func TestOutreachWithNoKnownSenderStillReachesPeople(t *testing.T) {
	// A chair classified this as outreach without saying whose it is.
	initial := classify.InitialOutreach
	anonymous := outreach("m1", 0, leadOtherAddress, contact)
	anonymous.ManualClassification = &initial

	d := decide(t, world(anonymous, outreach("m2", 30, leadAddress, contact)), "m1", "m2")

	expect(t, d["m1"], "m1", classify.InitialOutreach, classify.RuleManual, nil)
	// The contact has been reached, so the lead's email is not first contact.
	expect(t, d["m2"], "m2", classify.FollowUp, classify.RuleMemberFollowUp, &lead)
}

// conversation is a realistic mixed history used by the property tests below.
func conversation() []classify.Message {
	bounce := email("bounce", 12, "mailer-daemon@mail.example", leadAddress)
	return []classify.Message{
		outreach("a1", 0, leadAddress, contact),
		outreach("b1", 5, otherLeadAddress, secondContact),
		outreach("a2", 10, leadAddress, contact, colleague),
		bounce,
		inThread(cc(email("a3", 40, colleague, leadAddress), tracking), "a2"),
		inThread(outreach("a4", 50, leadAddress, colleague), "a2"),
		outreach("b2", 60, otherLeadAddress, contact),
		inThread(cc(email("a5", 70, contact, leadAddress), tracking), "a1"),
		email("internal", 80, chairAddress, leadAddress, otherLeadAddress),
		outreach("unknown", 90, leadOtherAddress, stranger),
		outreach("b3", 100, otherLeadAddress, secondContact),
	}
}

func TestTheOrderMessagesAreGivenInDoesNotMatter(t *testing.T) {
	messages := conversation()
	byID := func(in []classify.Message) map[uuid.UUID]classify.Decision {
		out := map[uuid.UUID]classify.Decision{}
		for _, d := range classify.Campaign(world(in...)) {
			out[d.MessageID] = d
		}
		return out
	}
	want := byID(messages)

	// A late import of old mail, a reversed import, and many shuffles.
	rng := rand.New(rand.NewPCG(1, 2))
	for trial := range 200 {
		shuffled := slices.Clone(messages)
		if trial == 0 {
			slices.Reverse(shuffled)
		} else {
			rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		}
		if got := byID(shuffled); !reflect.DeepEqual(got, want) {
			t.Fatalf("trial %d: decisions changed with the order of the input", trial)
		}
	}
}

func TestDecisionsComeBackInTheOrderMessagesWereSent(t *testing.T) {
	messages := conversation()
	slices.Reverse(messages)
	sentAt := map[uuid.UUID]time.Time{}
	for _, m := range messages {
		sentAt[m.ID] = m.SentAt
	}

	decisions := classify.Campaign(world(messages...))
	for i := 1; i < len(decisions); i++ {
		if sentAt[decisions[i].MessageID].Before(sentAt[decisions[i-1].MessageID]) {
			t.Fatalf("decision %d is for an earlier message than decision %d", i, i-1)
		}
	}
}

func TestClassifyingDoesNotChangeItsInput(t *testing.T) {
	messages := conversation()
	slices.Reverse(messages)
	before := slices.Clone(messages)

	in := world(messages...)
	first := classify.Campaign(in)
	second := classify.Campaign(in)

	if !reflect.DeepEqual(messages, before) {
		t.Error("the caller's messages were reordered or modified")
	}
	if !reflect.DeepEqual(first, second) {
		t.Error("classifying the same input twice gave different decisions")
	}
}

func TestMessagesSentAtTheSameInstantAreOrderedConsistently(t *testing.T) {
	// Two members reach the same new contact at the same moment. Exactly one
	// of them made first contact, and it is the same one every time.
	a := outreach("simultaneous-a", 0, leadAddress, contact)
	b := outreach("simultaneous-b", 0, otherLeadAddress, contact)

	var firstWinner uuid.UUID
	for trial, in := range [][]classify.Message{{a, b}, {b, a}} {
		initial := 0
		var winner uuid.UUID
		for _, d := range classify.Campaign(world(in...)) {
			if d.Classification == classify.InitialOutreach {
				initial++
				winner = d.MessageID
			}
		}
		if initial != 1 {
			t.Fatalf("order %d: %d messages are first contact, want exactly 1", trial, initial)
		}
		if trial == 0 {
			firstWinner = winner
		} else if winner != firstWinner {
			t.Error("which message counts as first contact depends on the order of the input")
		}
	}
}

func TestEveryMessageGetsExactlyOneDecisionWithARule(t *testing.T) {
	messages := conversation()
	decisions := classify.Campaign(world(messages...))
	if len(decisions) != len(messages) {
		t.Fatalf("%d decisions for %d messages", len(decisions), len(messages))
	}
	seen := map[uuid.UUID]bool{}
	for _, d := range decisions {
		if seen[d.MessageID] {
			t.Errorf("two decisions for one message")
		}
		seen[d.MessageID] = true
		if d.Rule == "" || d.Classification == "" {
			t.Errorf("a decision has no rule or no classification: %+v", d)
		}
		// Only what the rules could not place is flagged for review.
		if (d.ReviewReason != "") != (d.Classification == classify.Unclassified) {
			t.Errorf("review reason %q on a message classified %s", d.ReviewReason, d.Classification)
		}
	}
}

func TestTheWholeConversation(t *testing.T) {
	names := []string{"a1", "b1", "a2", "bounce", "a3", "a4", "b2", "a5", "internal", "unknown", "b3"}
	d := decide(t, world(conversation()...), names...)

	want := map[string]struct {
		classification classify.Classification
		member         *uuid.UUID
	}{
		"a1":       {classify.InitialOutreach, &lead},      // lead reaches the contact
		"b1":       {classify.InitialOutreach, &otherLead}, // other lead reaches a second contact
		"a2":       {classify.InitialOutreach, &lead},      // adds the colleague, who is new
		"bounce":   {classify.Bounce, nil},                 // matches no outreach
		"a3":       {classify.InboundHuman, &lead},         // the colleague answers
		"a4":       {classify.OutboundReply, &lead},        // lead answers back
		"b2":       {classify.FollowUp, &otherLead},        // other lead writes to an already-reached contact
		"a5":       {classify.InboundHuman, &otherLead},    // contact answers; the other lead wrote last
		"internal": {classify.Internal, &chair},            // chair to the team
		"unknown":  {classify.Unclassified, nil},           // unregistered address
		"b3":       {classify.FollowUp, &otherLead},        // no answer yet from the second contact
	}
	for _, name := range names {
		w := want[name]
		got := d[name]
		member := "nobody"
		if got.Member != nil {
			member = fmt.Sprint(*got.Member == lead, *got.Member == otherLead, *got.Member == chair)
		}
		if got.Classification != w.classification {
			t.Errorf("%s: %s, want %s", name, got.Classification, w.classification)
		}
		if (got.Member == nil) != (w.member == nil) || (got.Member != nil && *got.Member != *w.member) {
			t.Errorf("%s: attributed to %s (lead, other lead, chair), which is wrong", name, member)
		}
	}
}
