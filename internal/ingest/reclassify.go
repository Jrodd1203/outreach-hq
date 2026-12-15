package ingest

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Jrodd1203/outreach-hq/internal/classify"
	"github.com/Jrodd1203/outreach-hq/internal/db"
	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
)

// ErrCampaignNotFound is returned when the campaign to reclassify does not exist.
var ErrCampaignNotFound = errors.New("campaign not found")

const (
	// sourceManual marks a classification or an attribution set by a chair.
	sourceManual = "manual"
	// kindTo marks a direct recipient, as opposed to a copied one.
	kindTo = "to"
)

// Reclassification says what reclassifying a campaign did.
type Reclassification struct {
	// Messages is the number of messages in the campaign.
	Messages int
	// Changed is the number whose stored decision was different from what
	// the rules now say, and was updated.
	Changed int
	// RecipientsChanged is the number of recipients whose internal flag was updated.
	RecipientsChanged int
}

// Reclassify runs the classification rules over every message of a campaign
// and stores the decisions that changed, in one transaction.
//
// It is the only thing that writes rule-made decisions. Run it after a sync
// round and after anything the rules look at changes: an alias, a listed
// internal domain, a connected mailbox, a chair's override. Running it again
// with nothing changed writes nothing.
//
// A chair's classification and a chair's attribution are never overwritten.
// Two runs for one campaign do not overlap: the second waits for the first.
func (s *Service) Reclassify(ctx context.Context, campaignID uuid.UUID) (Reclassification, error) {
	var result Reclassification
	err := db.InTx(ctx, s.pool, func(q *dbgen.Queries) error {
		result = Reclassification{}

		// The lock makes concurrent runs for one campaign take turns, so an
		// older run cannot finish last and store stale decisions.
		campaign, err := q.LockCampaign(ctx, campaignID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCampaignNotFound
		}
		if err != nil {
			return fmt.Errorf("lock campaign: %w", err)
		}

		in, stored, err := loadClassificationInput(ctx, q, campaign)
		if err != nil {
			return err
		}
		result.Messages = len(in.Messages)

		messages, recipients := changes(classify.Campaign(in), stored, campaignID)
		if len(messages.Ids) > 0 {
			if _, err := q.ApplyClassifications(ctx, messages); err != nil {
				return fmt.Errorf("store classifications: %w", err)
			}
		}
		if len(recipients.MessageIds) > 0 {
			if _, err := q.SetRecipientsInternal(ctx, recipients); err != nil {
				return fmt.Errorf("store internal recipients: %w", err)
			}
		}
		result.Changed, result.RecipientsChanged = len(messages.Ids), len(recipients.MessageIds)
		return nil
	})
	if err != nil {
		return Reclassification{}, err
	}
	return result, nil
}

// storedDecisions is what the database holds before a run, to compare the
// rules' decisions against.
type storedDecisions struct {
	messages map[uuid.UUID]dbgen.ListMessagesForClassificationRow
	// internal holds each recipient's stored flag, by message and address.
	internal map[uuid.UUID]map[string]bool
}

// loadClassificationInput reads everything the rules look at for a campaign.
func loadClassificationInput(ctx context.Context, q *dbgen.Queries, campaign dbgen.Campaign) (classify.Input, storedDecisions, error) {
	fail := func(what string, err error) (classify.Input, storedDecisions, error) {
		return classify.Input{}, storedDecisions{}, fmt.Errorf("load %s: %w", what, err)
	}

	organization, err := q.GetOrganization(ctx, campaign.OrganizationID)
	if err != nil {
		return fail("organization", err)
	}
	aliases, err := q.ListAliasesForClassification(ctx, campaign.ID)
	if err != nil {
		return fail("aliases", err)
	}
	mailboxes, err := q.ListMailboxAddressesForClassification(ctx, campaign.ID)
	if err != nil {
		return fail("mailbox addresses", err)
	}
	messages, err := q.ListMessagesForClassification(ctx, campaign.ID)
	if err != nil {
		return fail("messages", err)
	}
	recipients, err := q.ListRecipientsForClassification(ctx, campaign.ID)
	if err != nil {
		return fail("recipients", err)
	}

	in := classify.Input{
		Messages:         make([]classify.Message, 0, len(messages)),
		Aliases:          map[string]uuid.UUID{},
		MailboxAddresses: mailboxes,
		InternalDomains:  organization.InternalDomains,
	}
	// An address registered to someone outside this campaign is still the
	// organization's own, but its owner cannot be credited here.
	for _, alias := range aliases {
		if alias.CampaignMember {
			in.Aliases[alias.Address] = alias.UserID
		} else {
			in.OtherInternalAddresses = append(in.OtherInternalAddresses, alias.Address)
		}
	}

	stored := storedDecisions{
		messages: make(map[uuid.UUID]dbgen.ListMessagesForClassificationRow, len(messages)),
		internal: map[uuid.UUID]map[string]bool{},
	}
	byMessage := map[uuid.UUID][]classify.Recipient{}
	for _, r := range recipients {
		byMessage[r.MessageID] = append(byMessage[r.MessageID], classify.Recipient{Address: r.Address, Direct: r.Kind == kindTo})
		if stored.internal[r.MessageID] == nil {
			stored.internal[r.MessageID] = map[string]bool{}
		}
		stored.internal[r.MessageID][r.Address] = r.IsInternal
	}

	for _, row := range messages {
		stored.messages[row.ID] = row
		m := classify.Message{
			ID:             row.ID,
			ThreadID:       row.ThreadID,
			SentAt:         row.SentAt,
			From:           row.FromAddress,
			Recipients:     byMessage[row.ID],
			Subject:        row.Subject,
			AutoGenerated:  row.AutoGenerated,
			DeliveryReport: row.DeliveryReport,
		}
		was := classify.Classification(row.Classification)
		if row.ClassificationSource == sourceManual {
			m.ManualClassification = &was
		}
		if row.AttributedUserID.Valid {
			member := row.AttributedUserID.UUID
			switch {
			case row.AttributionSource == sourceManual:
				m.ManualMember = &member
			case was.Outbound() || was == classify.Internal:
				// An earlier run decided this member sent the message.
				m.PriorSender = &member
			}
		}
		in.Messages = append(in.Messages, m)
	}
	return in, stored, nil
}

// changes compares the rules' decisions with what is stored and returns the
// writes needed to make the database agree.
func changes(decisions []classify.Decision, stored storedDecisions, campaignID uuid.UUID) (dbgen.ApplyClassificationsParams, dbgen.SetRecipientsInternalParams) {
	messages := dbgen.ApplyClassificationsParams{CampaignID: campaignID}
	recipients := dbgen.SetRecipientsInternalParams{CampaignID: campaignID}

	for _, d := range decisions {
		row := stored.messages[d.MessageID]

		// What should be stored. A chair's classification and a chair's
		// attribution stand, whatever the rules concluded.
		classification, member, review := string(d.Classification), uuid.Nil, d.ReviewReason
		if d.Member != nil {
			member = *d.Member
		}
		if row.ClassificationSource == sourceManual {
			classification = row.Classification
		}
		if row.AttributionSource == sourceManual {
			member = row.AttributedUserID.UUID // the nil UUID when a chair set nobody
		}

		was := ""
		if row.ReviewReason != nil {
			was = *row.ReviewReason
		}
		if classification != row.Classification || d.Rule != row.ClassificationRule ||
			member != row.AttributedUserID.UUID || review != was {
			messages.Ids = append(messages.Ids, d.MessageID)
			messages.Classifications = append(messages.Classifications, classification)
			messages.ClassificationRules = append(messages.ClassificationRules, d.Rule)
			messages.AttributedUserIds = append(messages.AttributedUserIds, member)
			messages.ReviewReasons = append(messages.ReviewReasons, review)
		}

		internal := map[string]bool{}
		for _, address := range d.InternalRecipients {
			internal[address] = true
		}
		for address, wasInternal := range stored.internal[d.MessageID] {
			if internal[address] != wasInternal {
				recipients.MessageIds = append(recipients.MessageIds, d.MessageID)
				recipients.Addresses = append(recipients.Addresses, address)
				recipients.Internal = append(recipients.Internal, internal[address])
			}
		}
	}
	return messages, recipients
}
