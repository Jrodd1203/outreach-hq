package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
	"github.com/Jrodd1203/outreach-hq/internal/ingest"
	"github.com/Jrodd1203/outreach-hq/internal/mail"
)

// storeMail puts messages into campaign A, as a sync of a connected tracking
// mailbox would, and classifies them.
func (o org) storeMail(t *testing.T, messages ...mail.Message) {
	t.Helper()
	ctx := context.Background()
	var mailbox, source uuid.UUID
	if err := o.pool.QueryRow(ctx,
		`INSERT INTO mailbox_connections (organization_id, provider, provider_account_id, account_email)
		 VALUES ($1, 'fake', 'tracking', 'tracking@example.org')
		 ON CONFLICT (organization_id, provider, provider_account_id) DO UPDATE SET account_email = EXCLUDED.account_email
		 RETURNING id`, o.orgID).Scan(&mailbox); err != nil {
		t.Fatalf("insert mailbox connection: %v", err)
	}
	if err := o.pool.QueryRow(ctx,
		`INSERT INTO sync_sources (organization_id, mailbox_connection_id, campaign_id, provider_folder_id, folder_display_name)
		 VALUES ($1, $2, $3, 'inbox', 'Inbox')
		 ON CONFLICT (mailbox_connection_id, provider_folder_id) DO UPDATE SET folder_display_name = EXCLUDED.folder_display_name
		 RETURNING id`, o.orgID, mailbox, o.campaignA).Scan(&source); err != nil {
		t.Fatalf("insert sync source: %v", err)
	}

	svc := ingest.NewService(o.pool)
	if _, err := svc.StorePage(ctx,
		ingest.Source{ID: source, CampaignID: o.campaignA, MailboxConnectionID: mailbox},
		mail.ChangePage{Messages: messages, NextCursor: "next"}); err != nil {
		t.Fatalf("StorePage() error = %v", err)
	}
	if _, err := svc.Reclassify(ctx, o.campaignA); err != nil {
		t.Fatalf("Reclassify() error = %v", err)
	}
}

// outreachFrom builds an email to a sponsor contact with the tracking mailbox copied.
func outreachFrom(id, from, to string) mail.Message {
	at := time.Date(2027, time.January, 11, 17, 0, 0, 0, time.UTC)
	return mail.Message{
		ProviderID:        "p-" + id,
		InternetMessageID: id + "@mail.example",
		Subject:           "Sponsorship opportunity",
		From:              mail.Address{Email: from},
		To:                []mail.Address{{Email: to}},
		Cc:                []mail.Address{{Email: "tracking@example.org"}},
		SentAt:            at,
		ReceivedAt:        at,
	}
}

// classified returns how a message in campaign A is classified and whom it
// is attributed to, if anyone.
func (o org) classified(t *testing.T, id string) (classification string, member uuid.NullUUID) {
	t.Helper()
	if err := o.pool.QueryRow(context.Background(),
		`SELECT classification, attributed_user_id FROM email_messages
		 WHERE campaign_id = $1 AND internet_message_id = $2`, o.campaignA, id+"@mail.example").
		Scan(&classification, &member); err != nil {
		t.Fatalf("read message %s: %v", id, err)
	}
	return classification, member
}

func TestRegisteringASenderAddressAttributesEarlierMail(t *testing.T) {
	t.Parallel()
	o := newOrg(t)
	const personal = "lead.a@personal.example"

	// The lead has been sending from an address nobody registered.
	o.storeMail(t, outreachFrom("early", personal, "contact@sponsor.example"))
	if got, member := o.classified(t, "early"); got != "unclassified" || member.Valid {
		t.Fatalf("before registering: %s, attributed = %v; want unclassified and nobody", got, member.Valid)
	}

	// The chair registers it. The earlier email is now the lead's outreach.
	rec := o.do(t, http.MethodPost, o.aliasesPath(o.leadAID), `{"address":"`+personal+`"}`, nil, o.chairA)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add status = %d, want %d; body: %s", rec.Code, http.StatusCreated, rec.Body.String())
	}
	alias := decode[apigen.EmailAlias](t, rec)
	if got, member := o.classified(t, "early"); got != "initial_outreach" || member.UUID != o.leadAID {
		t.Errorf("after registering: %s, attributed to the lead = %v; want initial_outreach and the lead", got, member.UUID == o.leadAID)
	}

	// The chair removes it again. The email stays the lead's.
	path := o.aliasesPath(o.leadAID) + "/" + alias.Id.String()
	if rec := o.do(t, http.MethodDelete, path, "", nil, o.chairA); rec.Code != http.StatusNoContent {
		t.Fatalf("remove status = %d, want %d; body: %s", rec.Code, http.StatusNoContent, rec.Body.String())
	}
	if got, member := o.classified(t, "early"); got != "initial_outreach" || member.UUID != o.leadAID {
		t.Errorf("after removing: %s, attributed to the lead = %v; want it unchanged", got, member.UUID == o.leadAID)
	}
}

func TestListingAnInternalDomainReclassifiesStoredMail(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	const sender = "lead.a@university.example"
	if rec := o.do(t, http.MethodPost, o.aliasesPath(o.leadAID), `{"address":"`+sender+`"}`, nil, o.chairA); rec.Code != http.StatusCreated {
		t.Fatalf("add status = %d, want %d; body: %s", rec.Code, http.StatusCreated, rec.Body.String())
	}
	o.storeMail(t, outreachFrom("to-advisor", sender, "advisor@advisors.example"))
	if got, _ := o.classified(t, "to-advisor"); got != "initial_outreach" {
		t.Fatalf("before listing the domain: %s, want initial_outreach", got)
	}

	rec := o.do(t, http.MethodPatch, "/api/v1/organization", `{"internal_domains":["advisors.example"]}`, nil, o.admin)
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if got, _ := o.classified(t, "to-advisor"); got != "internal" {
		t.Errorf("after listing the domain: %s, want internal", got)
	}
}
