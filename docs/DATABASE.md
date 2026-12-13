# Database

Last updated: 2026-12-12 · Status: proposed V0.1 schema, not yet migrated

PostgreSQL 15 or newer. Decision references resolve in [DECISIONS.md](DECISIONS.md).

Once migrations exist in `db/migrations/`, they are the source of truth for column-level
detail. This document then remains the explanation of why the schema looks the way it
does, and must be updated in the same change as any migration.

---

## 1. Conventions

- **Keys:** `uuid` primary keys, default `gen_random_uuid()`. `audit_logs` uses a
  `bigint` identity because it is append-only and ordered.
- **Time:** every timestamp is `timestamptz`, stored in UTC. Reporting periods are computed
  in Go from the campaign's IANA timezone and passed to queries as UTC bounds. Calendar
  dates (`starts_on`, `week_start`) are `date` values in the campaign timezone.
- **Enumerations:** `text` with a `CHECK` constraint, not PostgreSQL enum types.
- **Email addresses:** `text`, lowercased by the application, with `CHECK (x = lower(x))`.
- **Deletion:** people, memberships, and messages are never hard-deleted in normal
  operation. They are deactivated, flagged, or reclassified. Hard deletion happens only
  through the retention procedures in §8.
- **Naming:** plural snake_case tables, `_at` for timestamps, `_on` for dates.
- **Access:** all SQL lives in `db/queries/` and is compiled by sqlc. No string-built SQL.
- **Migrations:** numbered Goose SQL files in `db/migrations/`, embedded in the binary and
  applied with `outreach-hq migrate`. They are forward-only and have no `Down` sections: a
  mistake is fixed by a new migration, and a local database is reset with `make db-reset`.
  A test fails if a file is misnumbered or contains a `Down` section.

## 2. Entity overview

V0.1 has 16 tables.

```
organizations ──< organization_members >── users ──< sessions
      │                    │
      │                    ├──< email_aliases
      │                    │
      ├──< campaigns ──< campaign_members
      │        │
      │        ├──< invitations
      │        ├──< weekly_targets
      │        ├──< correction_requests
      │        └──< email_messages ──< message_recipients
      │                   │
      │                   └──< message_sources >── sync_sources
      │                                                 │
      └──< mailbox_connections ─────────────────────────┘

audit_logs  (references organization, optionally campaign and actor)
```

| Group | Tables |
| --- | --- |
| Identity and tenancy | `organizations`, `users`, `organization_members`, `sessions` |
| Campaigns and people | `campaigns`, `campaign_members`, `invitations`, `email_aliases` |
| Mail connection | `mailbox_connections`, `sync_sources` |
| Messages | `email_messages`, `message_recipients`, `message_sources` |
| Operations | `weekly_targets`, `correction_requests`, `audit_logs` |

## 3. Schema

This is the intended content of the first migrations. Split it into a few migration files
by group when implementing.

**Partly executed.** These parts exist as migrations and are covered by integration tests:

| Migration | Covers |
| --- | --- |
| `00001_identity_and_tenancy.sql` | Section 3.1 |
| `00002_campaigns_and_people.sql` | Section 3.2, and `audit_logs` with its trigger from section 3.5 |
| `00003_user_email_verified.sql` | `users.email_verified` in section 3.1 |
| `00004_mail_and_messages.sql` | Sections 3.3 and 3.4 |

The rest of section 3.5 (`weekly_targets`, `correction_requests`) was reviewed by hand
during planning but has not yet been run against a PostgreSQL server. When it becomes a
migration, fix any error here in the same change.

### 3.1 Identity and tenancy

```sql
CREATE TABLE organizations (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name             text NOT NULL,
    internal_domains text[] NOT NULL DEFAULT '{}',   -- explicitly configured; see P-23
    created_at       timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE users (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    oidc_issuer   text NOT NULL,
    oidc_subject  text NOT NULL,
    email         text NOT NULL CHECK (email = lower(email)),   -- display and invitation hint only
    email_verified boolean NOT NULL DEFAULT false,              -- what the provider said at the last sign-in
    display_name  text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz,
    UNIQUE (oidc_issuer, oidc_subject)
);

CREATE TABLE organization_members (
    organization_id uuid NOT NULL REFERENCES organizations (id),
    user_id         uuid NOT NULL REFERENCES users (id),
    is_admin        boolean NOT NULL DEFAULT false,
    created_at      timestamptz NOT NULL DEFAULT now(),
    deactivated_at  timestamptz,
    PRIMARY KEY (organization_id, user_id)
);

CREATE TABLE sessions (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    token_hash   bytea NOT NULL UNIQUE,               -- SHA-256 of the cookie value
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL
);
```

The "last active admin cannot be removed" rule is enforced in the service layer inside
the transaction that changes the flag, with `SELECT … FOR UPDATE` on the organization's
admin rows.

### 3.2 Campaigns and people

```sql
CREATE TABLE campaigns (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    name            text NOT NULL,
    timezone        text NOT NULL,                    -- IANA name, validated by the application
    starts_on       date NOT NULL,                    -- first day of outreach
    ends_on         date,                             -- outreach deadline
    event_starts_on date,
    event_ends_on   date,
    archived_at     timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (organization_id, name),
    UNIQUE (id, organization_id),                     -- target for composite foreign keys
    CHECK (ends_on IS NULL OR ends_on >= starts_on)
);

CREATE TABLE campaign_members (
    campaign_id     uuid NOT NULL,
    organization_id uuid NOT NULL,
    user_id         uuid NOT NULL,
    role            text NOT NULL CHECK (role IN ('chair', 'lead')),
    joined_at       timestamptz NOT NULL DEFAULT now(),
    deactivated_at  timestamptz,
    PRIMARY KEY (campaign_id, user_id),
    FOREIGN KEY (campaign_id, organization_id) REFERENCES campaigns (id, organization_id),
    FOREIGN KEY (organization_id, user_id) REFERENCES organization_members (organization_id, user_id)
);

CREATE TABLE invitations (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    campaign_id     uuid,                             -- NULL for an organization-level (admin) invitation
    campaign_role   text CHECK (campaign_role IN ('chair', 'lead')),
    grants_admin    boolean NOT NULL DEFAULT false,
    email           text NOT NULL CHECK (email = lower(email)),
    token_hash      bytea NOT NULL UNIQUE,            -- SHA-256 of the link token
    invited_by      uuid REFERENCES users (id),       -- NULL for the bootstrap invitation
    expires_at      timestamptz NOT NULL,
    accepted_at     timestamptz,
    accepted_by     uuid REFERENCES users (id),
    revoked_at      timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (campaign_id, organization_id) REFERENCES campaigns (id, organization_id),
    CHECK ((campaign_id IS NULL) = (campaign_role IS NULL)),
    CHECK (campaign_id IS NOT NULL OR grants_admin),
    CHECK ((accepted_at IS NULL) = (accepted_by IS NULL))
);

CREATE TABLE email_aliases (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL,
    user_id         uuid NOT NULL,
    address         text NOT NULL CHECK (address = lower(address)),
    created_by      uuid REFERENCES users (id),
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (organization_id, address),
    FOREIGN KEY (organization_id, user_id) REFERENCES organization_members (organization_id, user_id)
);
```

Notes:

- The composite foreign keys on `campaign_members` make it impossible for a campaign
  membership to point at a user outside the campaign's organization.
- A user's sign-in email is added to `email_aliases` automatically when they accept an
  invitation. Chairs add further aliases.
- An alias belongs to exactly one member per organization. Aliases are kept when a member
  is deactivated so attribution of old mail still works.

### 3.3 Mail connection

```sql
CREATE TABLE mailbox_connections (
    id                      uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id         uuid NOT NULL REFERENCES organizations (id),
    provider                text NOT NULL CHECK (provider IN ('microsoft', 'fake')),
    provider_account_id     text NOT NULL,
    account_email           text NOT NULL CHECK (account_email = lower(account_email)),
    encrypted_refresh_token bytea,                    -- AES-256-GCM; NULL once disconnected
    encryption_key_id       text,
    scopes                  text[] NOT NULL DEFAULT '{}',
    status                  text NOT NULL DEFAULT 'active'
                            CHECK (status IN ('active', 'needs_reauth', 'disconnected')),
    last_error              text,                     -- error class only, never response bodies
    connected_by            uuid REFERENCES users (id),
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now(),
    UNIQUE (organization_id, provider, provider_account_id),
    UNIQUE (id, organization_id),
    CHECK ((encrypted_refresh_token IS NULL) = (encryption_key_id IS NULL))
);

CREATE TABLE sync_sources (
    id                     uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id        uuid NOT NULL,
    mailbox_connection_id  uuid NOT NULL,
    campaign_id            uuid NOT NULL,
    provider_folder_id     text NOT NULL,
    folder_display_name    text NOT NULL,
    import_since           timestamptz,               -- optional cutoff for the initial import
    sync_cursor            text,                      -- opaque provider cursor; NULL means start over
    status                 text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused')),
    next_sync_at           timestamptz NOT NULL DEFAULT now(),
    lease_owner            text,
    lease_expires_at       timestamptz,
    last_sync_started_at   timestamptz,
    last_sync_succeeded_at timestamptz,
    last_error_at          timestamptz,
    last_error             text,
    consecutive_failures   integer NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0),
    created_at             timestamptz NOT NULL DEFAULT now(),
    UNIQUE (mailbox_connection_id, provider_folder_id),
    FOREIGN KEY (mailbox_connection_id, organization_id) REFERENCES mailbox_connections (id, organization_id),
    FOREIGN KEY (campaign_id, organization_id) REFERENCES campaigns (id, organization_id),
    CHECK ((lease_owner IS NULL) = (lease_expires_at IS NULL))
);
```

`sync_sources` absorbs the brief's `sync_state` entity: cursor, lease, and health live on
the row they describe. One folder feeds exactly one campaign (P-11).

### 3.4 Messages

```sql
CREATE TABLE email_messages (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    campaign_id           uuid NOT NULL REFERENCES campaigns (id),
    thread_id             uuid NOT NULL,              -- grouping key; no separate table in V0.1
    origin                text NOT NULL CHECK (origin IN ('synced', 'manual')),
    dedupe_key            text NOT NULL,              -- Message-ID, or 'h:<hash>', or 'manual:<uuid>'
    internet_message_id   text,
    in_reply_to           text,
    reference_ids         text[] NOT NULL DEFAULT '{}',
    subject               text NOT NULL DEFAULT '',
    sent_at               timestamptz NOT NULL,
    from_address          text NOT NULL CHECK (from_address = lower(from_address)),
    from_name             text NOT NULL DEFAULT '',
    auto_generated        boolean NOT NULL DEFAULT false,   -- derived from headers at ingest
    delivery_report       boolean NOT NULL DEFAULT false,   -- derived from headers at ingest
    attributed_user_id    uuid,
    attribution_source    text NOT NULL DEFAULT 'rule' CHECK (attribution_source IN ('rule', 'manual')),
    classification        text NOT NULL DEFAULT 'unclassified' CHECK (classification IN (
                              'initial_outreach', 'follow_up', 'outbound_reply',
                              'inbound_human', 'auto_response', 'bounce',
                              'internal', 'unrelated', 'unclassified')),
    classification_source text NOT NULL DEFAULT 'rule' CHECK (classification_source IN ('rule', 'manual')),
    classification_rule   text NOT NULL DEFAULT '',
    review_reason         text CHECK (review_reason IN ('unattributed_sender', 'unmatched_inbound', 'ambiguous')),
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    UNIQUE (campaign_id, dedupe_key),
    FOREIGN KEY (campaign_id, attributed_user_id) REFERENCES campaign_members (campaign_id, user_id)
);

CREATE TABLE message_recipients (
    message_id   uuid NOT NULL REFERENCES email_messages (id) ON DELETE CASCADE,
    address      text NOT NULL CHECK (address = lower(address)),
    kind         text NOT NULL CHECK (kind IN ('to', 'cc')),
    display_name text NOT NULL DEFAULT '',
    is_internal  boolean NOT NULL,                    -- derived; refreshed by the classification recompute
    PRIMARY KEY (message_id, address)
);

CREATE TABLE message_sources (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    message_id          uuid NOT NULL REFERENCES email_messages (id) ON DELETE CASCADE,
    sync_source_id      uuid NOT NULL REFERENCES sync_sources (id),
    provider_message_id text NOT NULL,
    provider_thread_id  text,
    received_at         timestamptz,
    first_seen_at       timestamptz NOT NULL DEFAULT now(),
    removed_at          timestamptz,                  -- set when the provider reports the copy gone
    UNIQUE (sync_source_id, provider_message_id)
);
```

Notes:

- **`attributed_user_id` means "the member this message belongs to".** For outbound mail
  that is the sender. For `inbound_human` it is the member whose outreach the message
  answers. This one column drives both per-member analytics and lead visibility.
- The composite foreign key guarantees the attributed user is a member of the same
  campaign. Members are never deleted, so it cannot dangle.
- `origin = 'manual'` rows come from approved correction requests. They have no
  `message_sources` rows. Analytics report them as "reported", separate from "observed".
- `review_reason IS NOT NULL` is the chair review queue. A manual classification clears it.
- `thread_id` is a bare grouping key. A `conversations` table would hold nothing but an ID
  in V0.1; V0.2 promotes it to a table when follow-up tasks need to reference threads.
- No `bcc` kind: copies received through CC never expose BCC recipients.
- Known limitation: if a lead reports a missing email manually and the real email later
  arrives through sync, both rows exist. A chair marks the manual one `unrelated`.

### 3.5 Operations

```sql
CREATE TABLE weekly_targets (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    campaign_id    uuid NOT NULL REFERENCES campaigns (id),
    user_id        uuid,                              -- NULL means the campaign default
    week_start     date NOT NULL CHECK (EXTRACT(ISODOW FROM week_start) = 1),
    single_week    boolean NOT NULL DEFAULT false,    -- true: only that week; false: that week onward
    initial_target integer NOT NULL CHECK (initial_target >= 0),
    created_by     uuid NOT NULL REFERENCES users (id),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE NULLS NOT DISTINCT (campaign_id, user_id, week_start, single_week),
    FOREIGN KEY (campaign_id, user_id) REFERENCES campaign_members (campaign_id, user_id)
);

CREATE TABLE correction_requests (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    campaign_id          uuid NOT NULL REFERENCES campaigns (id),
    requested_by         uuid NOT NULL,
    kind                 text NOT NULL CHECK (kind IN (
                             'missing_outreach', 'missing_response', 'reclassify', 'reattribute')),
    message_id           uuid REFERENCES email_messages (id),   -- required for reclassify and reattribute
    payload              jsonb NOT NULL,              -- proposed values; shape validated per kind in Go
    reason               text NOT NULL DEFAULT '',
    status               text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected')),
    reviewed_by          uuid REFERENCES users (id),
    reviewed_at          timestamptz,
    review_note          text NOT NULL DEFAULT '',
    resulting_message_id uuid REFERENCES email_messages (id),   -- the manual message an approval created
    created_at           timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (campaign_id, requested_by) REFERENCES campaign_members (campaign_id, user_id),
    CHECK ((status = 'pending') = (reviewed_at IS NULL)),
    CHECK (kind NOT IN ('reclassify', 'reattribute') OR message_id IS NOT NULL)
);

CREATE TABLE audit_logs (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    organization_id uuid NOT NULL REFERENCES organizations (id),
    campaign_id     uuid REFERENCES campaigns (id),
    actor_user_id   uuid REFERENCES users (id),       -- NULL for system actions
    action          text NOT NULL,                    -- e.g. 'target.set', 'message.reclassify'
    entity_type     text NOT NULL,
    entity_id       text NOT NULL,
    detail          jsonb NOT NULL DEFAULT '{}',      -- before/after values; never message content
    created_at      timestamptz NOT NULL DEFAULT now()
);
```

`audit_logs` is append-only. No update or delete query exists for it, and a
`BEFORE UPDATE OR DELETE` trigger raises an exception (SQLSTATE `23001`) as a backstop.
The retention purge in section 8 must therefore drop or disable the trigger deliberately.

Audited actions in V0.1: invitation created, accepted, revoked; member role, activation,
or admin flag changed; alias added or removed; campaign settings changed; target set or
removed; message reclassified or reattributed; correction approved or rejected; mailbox
connected, reconnected, or disconnected; sync source created, paused, resumed, or removed.

## 4. Indexes

Beyond those created by primary keys and unique constraints:

```sql
CREATE INDEX ON email_messages (campaign_id, sent_at);
CREATE INDEX ON email_messages (campaign_id, attributed_user_id, sent_at);
CREATE INDEX ON email_messages (campaign_id, thread_id);
CREATE INDEX ON email_messages (campaign_id, internet_message_id) WHERE internet_message_id IS NOT NULL;
CREATE INDEX ON email_messages (campaign_id) WHERE review_reason IS NOT NULL;
CREATE INDEX ON message_recipients (address);
CREATE INDEX ON message_sources (message_id);
CREATE INDEX ON sync_sources (next_sync_at) WHERE status = 'active';
CREATE INDEX ON sync_sources (campaign_id);
CREATE INDEX ON sessions (user_id);
CREATE INDEX ON sessions (expires_at);
CREATE INDEX ON invitations (campaign_id);
CREATE INDEX ON email_aliases (organization_id, user_id);
CREATE INDEX ON correction_requests (campaign_id, status);
CREATE INDEX ON audit_logs (organization_id, created_at);
CREATE INDEX ON audit_logs (campaign_id, created_at) WHERE campaign_id IS NOT NULL;
```

Do not add more until a query plan on realistic data shows a need.

The central analytical building block is the first-contact event per contact address:

```sql
SELECT DISTINCT ON (r.address)
       r.address, m.id AS message_id, m.sent_at, m.attributed_user_id
FROM email_messages m
JOIN message_recipients r ON r.message_id = m.id AND NOT r.is_internal
WHERE m.campaign_id = $1
  AND m.classification IN ('initial_outreach', 'follow_up', 'outbound_reply')
ORDER BY r.address, m.sent_at, m.id;
```

Cohort metrics join this to the earliest `inbound_human` message per address. All of it
runs on read (P-20).

## 5. Weekly target resolution

A target row applies either to one week (`single_week = true`) or from its week onward
until a later standing row replaces it (`single_week = false`). `user_id IS NULL` is the
campaign default.

The effective target for member `U` in week `W` is the first row found in this order (P-15):

1. `user_id = U`, `week_start = W`, `single_week = true`
2. `user_id IS NULL`, `week_start = W`, `single_week = true`
3. `user_id = U`, `single_week = false`, latest `week_start <= W`
4. `user_id IS NULL`, `single_week = false`, latest `week_start <= W`
5. No target

Why single-week rows win over member-specific standing rows: a chair who sets "zero for
everyone during break week" expects it to apply to members with their own standing target too.

Other rules:

- The campaign default (steps 2 and 4) applies to members with role `lead` only. Chairs
  have a target only when given a member-specific row (Q-07).
- A member has a target only for weeks that overlap their active membership.
- History is stable: changing the standing target from this week onward inserts a new row
  and leaves earlier weeks resolving to the old one. Editing a past week's row is allowed
  and audited.
- The team target for a week is the sum of effective targets of members active that week.

## 6. Isolation rules

- Every table except `users` and `sessions` carries, or reaches through one foreign key,
  an `organization_id`.
- Rows that connect two organization-scoped parents use composite foreign keys so the
  database rejects cross-organization links (`campaign_members`, `invitations`,
  `email_aliases`, `sync_sources`).
- Every query on campaign data filters by `campaign_id`. This is a review rule and is
  checked by the authorization matrix test described in ARCHITECTURE.md §7.3.
- `users` is deliberately global: a person is one identity regardless of membership.
  A user row grants nothing by itself.

Row-level security is not used. With one organization per deployment and a single
application role, it would add operational complexity without changing who can read what.

## 7. Transaction boundaries

| Operation | One transaction contains |
| --- | --- |
| Accept invitation | Create or load user, organization membership, campaign membership, alias, mark invitation accepted, audit row |
| Store a sync page | All messages, recipients, sources, and removals for the page; the new cursor; rotated credentials |
| Classification recompute | All changed classification, attribution, and `is_internal` values for the campaign |
| Approve correction | Status change, the resulting manual message or override, audit row. The recompute runs immediately after, in its own transaction |
| Change target, role, alias, settings | The change and its audit row |
| Claim a sync source | The single `UPDATE … FOR UPDATE SKIP LOCKED` statement |

Network calls to the mail provider never happen inside a database transaction.

## 8. Retention and deletion

Proposed defaults, pending Q-09:

| Data | Retention |
| --- | --- |
| Sessions | Deleted on expiry by a periodic cleanup in the worker |
| Invitations | Kept for audit; tokens are useless after expiry or acceptance |
| Message metadata | Kept while the organization uses the deployment; it is the institutional memory the project exists to preserve |
| Refresh tokens | Deleted when a mailbox is disconnected |
| Audit logs | Kept for the life of the deployment |

Deletion tooling:

- **V0.1:** an admin CLI command, `outreach-hq purge-campaign`, hard-deletes a campaign's
  messages, recipients, sources, targets, and corrections after typed confirmation, and
  writes an audit row. A documented SQL procedure covers erasing one external address on request.
- **V0.2:** erasing a contact becomes an admin action in the product, replacing the
  address and name with an irreversible placeholder so aggregate history survives.

Backups contain everything above, including contact details. Backup and restore
procedures are written in the deployment guide during Phase 6 (Q-15).

## 9. V0.2 outline

Not to be created until V0.2 work starts. Listed so V0.1 does not paint itself into a corner.

| Table | Purpose | Key points |
| --- | --- | --- |
| `companies` | Organization-wide company directory | Name, website, notes |
| `company_domains` | Domains associated with a company | A hint for matching, never an identity; one domain may map to several companies |
| `contacts` | Organization-wide people | Unique email per organization, optional company, name, title, opt-out flag. Backfilled from `message_recipients` |
| `campaign_companies` | A company's state within one campaign | Owner member, pipeline stage, stage source (`inferred` or `confirmed`) |
| `sponsorships` | Confirmed support | Cash or in-kind, amount, description, confirmed by and when |
| `follow_up_tasks` | Follow-up work | Assignee, contact, thread, due date, completion, reschedule history |
| `threads` | Promoted from `email_messages.thread_id` | Only if follow-ups need thread-level state |

Additions to existing tables in V0.2: `campaigns.fundraising_target_cents`,
`campaigns.follow_up_interval_days`, member notes.

V0.1 choices that keep this cheap: messages reference addresses, not contact IDs, so
contacts can be introduced by joining on address; classification is recomputable, so
pipeline inference can be added as another derived value.

## 10. Disposition of the brief's candidate entities

| Candidate | V0.1 |
| --- | --- |
| organizations, users, organization_members, campaigns, campaign_members, invitations, email_aliases | Included |
| email_messages, message_recipients, message_sources | Included |
| weekly_targets, correction_requests, audit_logs, mailbox_connections | Included |
| sync_state | Merged into `sync_sources` |
| conversations | Reduced to `email_messages.thread_id` |
| companies, contacts, campaign_companies, follow_up_tasks, sponsorships | V0.2 |
| sessions | Added; not in the brief's list |
