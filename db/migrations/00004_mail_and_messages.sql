-- +goose Up

-- Mailbox connections, the folders synced from them, and the messages found
-- there. See docs/DATABASE.md sections 3.3 and 3.4.

CREATE TABLE mailbox_connections (
    id                      uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id         uuid NOT NULL REFERENCES organizations (id),
    provider                text NOT NULL CHECK (provider IN ('microsoft', 'fake')),
    -- The provider's own identifier for the mailbox account.
    provider_account_id     text NOT NULL,
    account_email           text NOT NULL CHECK (account_email = lower(account_email)),
    -- AES-256-GCM ciphertext. NULL once the mailbox is disconnected.
    encrypted_refresh_token bytea,
    -- Which encryption key produced the ciphertext, for key rotation.
    encryption_key_id       text,
    scopes                  text[] NOT NULL DEFAULT '{}',
    status                  text NOT NULL DEFAULT 'active'
                            CHECK (status IN ('active', 'needs_reauth', 'disconnected')),
    -- An error class only. Never a provider's response body.
    last_error              text,
    connected_by            uuid REFERENCES users (id),
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now(),
    UNIQUE (organization_id, provider, provider_account_id),
    -- Target for composite foreign keys that pin a row to the connection's organization.
    UNIQUE (id, organization_id),
    -- A stored token always records which key encrypted it.
    CHECK ((encrypted_refresh_token IS NULL) = (encryption_key_id IS NULL))
);

-- One folder of one connected mailbox, feeding one campaign. The sync cursor,
-- the worker's lease, and the health of the sync all live on this row.
CREATE TABLE sync_sources (
    id                     uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id        uuid NOT NULL,
    mailbox_connection_id  uuid NOT NULL,
    campaign_id            uuid NOT NULL,
    provider_folder_id     text NOT NULL,
    folder_display_name    text NOT NULL,
    -- Optional cutoff for the first import: skip mail received before this.
    import_since           timestamptz,
    -- Opaque position from the provider. NULL means start from the beginning.
    sync_cursor            text,
    status                 text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused')),
    next_sync_at           timestamptz NOT NULL DEFAULT now(),
    -- Which worker is syncing this source right now, and until when it may.
    lease_owner            text,
    lease_expires_at       timestamptz,
    last_sync_started_at   timestamptz,
    last_sync_succeeded_at timestamptz,
    last_error_at          timestamptz,
    last_error             text,
    consecutive_failures   integer NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0),
    created_at             timestamptz NOT NULL DEFAULT now(),
    -- A folder feeds exactly one campaign.
    UNIQUE (mailbox_connection_id, provider_folder_id),
    -- Together these make a source that links a mailbox of one organization to
    -- a campaign of another impossible.
    FOREIGN KEY (mailbox_connection_id, organization_id) REFERENCES mailbox_connections (id, organization_id),
    FOREIGN KEY (campaign_id, organization_id) REFERENCES campaigns (id, organization_id),
    CHECK ((lease_owner IS NULL) = (lease_expires_at IS NULL))
);

CREATE INDEX sync_sources_due_idx ON sync_sources (next_sync_at) WHERE status = 'active';
CREATE INDEX sync_sources_campaign_idx ON sync_sources (campaign_id);

-- One email, stored once per campaign however many copies of it are seen.
-- Metadata only: there is no column for a body, a preview, or raw headers.
CREATE TABLE email_messages (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    campaign_id           uuid NOT NULL REFERENCES campaigns (id),
    -- Groups the messages of one conversation.
    thread_id             uuid NOT NULL,
    -- 'synced' was read from a mailbox. 'manual' was entered through an
    -- approved correction and is reported separately as "reported".
    origin                text NOT NULL CHECK (origin IN ('synced', 'manual')),
    -- The Message-ID, or 'h:<hash>' when there is none, or 'manual:<uuid>'.
    dedupe_key            text NOT NULL,
    internet_message_id   text,
    in_reply_to           text,
    reference_ids         text[] NOT NULL DEFAULT '{}',
    subject               text NOT NULL DEFAULT '',
    sent_at               timestamptz NOT NULL,
    from_address          text NOT NULL CHECK (from_address = lower(from_address)),
    from_name             text NOT NULL DEFAULT '',
    -- Derived from the headers when the message was read; the headers are not kept.
    auto_generated        boolean NOT NULL DEFAULT false,
    delivery_report       boolean NOT NULL DEFAULT false,
    -- The member this message belongs to: the sender of outbound mail, or the
    -- member whose outreach an inbound message answers.
    attributed_user_id    uuid,
    attribution_source    text NOT NULL DEFAULT 'rule' CHECK (attribution_source IN ('rule', 'manual')),
    classification        text NOT NULL DEFAULT 'unclassified' CHECK (classification IN (
                              'initial_outreach', 'follow_up', 'outbound_reply',
                              'inbound_human', 'auto_response', 'bounce',
                              'internal', 'unrelated', 'unclassified')),
    classification_source text NOT NULL DEFAULT 'rule' CHECK (classification_source IN ('rule', 'manual')),
    -- Which rule decided the classification, so the decision can be explained.
    classification_rule   text NOT NULL DEFAULT '',
    -- Why a chair should look at this message. NULL when there is no reason to.
    review_reason         text CHECK (review_reason IN ('unattributed_sender', 'unmatched_inbound', 'ambiguous')),
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    UNIQUE (campaign_id, dedupe_key),
    -- The attributed user is a member of the same campaign.
    FOREIGN KEY (campaign_id, attributed_user_id) REFERENCES campaign_members (campaign_id, user_id)
);

CREATE INDEX email_messages_sent_idx ON email_messages (campaign_id, sent_at);
CREATE INDEX email_messages_member_sent_idx ON email_messages (campaign_id, attributed_user_id, sent_at);
CREATE INDEX email_messages_thread_idx ON email_messages (campaign_id, thread_id);
CREATE INDEX email_messages_message_id_idx ON email_messages (campaign_id, internet_message_id)
    WHERE internet_message_id IS NOT NULL;
CREATE INDEX email_messages_review_idx ON email_messages (campaign_id) WHERE review_reason IS NOT NULL;

CREATE TABLE message_recipients (
    message_id   uuid NOT NULL REFERENCES email_messages (id) ON DELETE CASCADE,
    address      text NOT NULL CHECK (address = lower(address)),
    -- No 'bcc': a copy received through Cc never shows who was blind-copied.
    kind         text NOT NULL CHECK (kind IN ('to', 'cc')),
    display_name text NOT NULL DEFAULT '',
    -- Derived, and refreshed whenever classification is recomputed.
    is_internal  boolean NOT NULL,
    PRIMARY KEY (message_id, address)
);

CREATE INDEX message_recipients_address_idx ON message_recipients (address);

-- Each place a message was seen. One email copied to two mailboxes is one
-- email_messages row with two rows here.
CREATE TABLE message_sources (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    message_id          uuid NOT NULL REFERENCES email_messages (id) ON DELETE CASCADE,
    sync_source_id      uuid NOT NULL REFERENCES sync_sources (id),
    provider_message_id text NOT NULL,
    provider_thread_id  text,
    received_at         timestamptz,
    first_seen_at       timestamptz NOT NULL DEFAULT now(),
    -- Set when the provider reports the copy gone. The message itself is kept.
    removed_at          timestamptz,
    UNIQUE (sync_source_id, provider_message_id)
);

CREATE INDEX message_sources_message_idx ON message_sources (message_id);
