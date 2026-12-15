# Architecture

Last updated: 2026-12-12 · Status: proposed design, no application code yet

Decision references (`A-01`, `P-06`, `Q-01`) resolve in [DECISIONS.md](DECISIONS.md).
Requirements and metric definitions are in [PROJECT_SPEC.md](PROJECT_SPEC.md).

---

## 1. Overview

One Go binary, one PostgreSQL database, one container.

```
                     Browser (React SPA, same origin)
                                  |
                                  | HTTPS, session cookie
                                  v
+----------------------------------------------------------------+
|  outreach-hq (single Go binary)                                |
|                                                                |
|   HTTP API (chi)                     Sync worker               |
|   - auth, sessions                   - leases due sync sources |
|   - authorization                    - pulls message changes   |
|   - REST handlers                    - runs ingest pipeline    |
|   - serves embedded SPA                                        |
|          \                              /                      |
|           +---- shared domain packages -+                      |
|             campaign, ingest, classify, analytics,             |
|             targets, corrections, audit, crypto                |
|                          |                    |                |
|                   db (sqlc + pgx)      mail.Provider           |
+--------------------------|--------------------|----------------+
                           v                    v
                      PostgreSQL        Microsoft Graph  (or the
                                        fixture-backed fake provider)
```

The API never calls Microsoft Graph during a normal request except in two admin flows:
completing the OAuth connection and listing folders to choose from. Everything else the
API serves comes from PostgreSQL, so a Graph outage degrades freshness, not availability.

## 2. Process model and deployment

The binary has subcommands:

| Command | Purpose |
| --- | --- |
| `outreach-hq start` | Applies pending migrations, then serves. What the container image runs by default, so a single-container deployment needs no separate migration step |
| `outreach-hq serve` | Runs the API and the worker in one process. The default, and the cheapest deployment |
| `outreach-hq serve --mode=api` / `--mode=worker` | Runs one half only, if they ever need to scale or fail independently |
| `outreach-hq migrate` | Applies Goose migrations (embedded in the binary). `serve` never migrates: it logs a warning and `/readyz` returns 503 until the schema is current, so a deployment must run `migrate` before or alongside `serve` |
| `outreach-hq bootstrap -org NAME -admin-email EMAIL` | Creates the organization and prints a one-time admin invitation link to standard output. The link is a secret and never passes through the logger |
| `outreach-hq seed` | Loads the synthetic demo dataset (refuses to run when `APP_ENV=production`) |

Running several instances is safe: sync sources are claimed with a database lease (§5.1),
and the API is stateless apart from the database.

Deployment for V0.1: one Railway service built from the repository's Dockerfile plus one
Railway PostgreSQL instance. TLS terminates at Railway. Nothing in the code is
Railway-specific; any host that runs a container and PostgreSQL works.

The container is a multi-stage build: compile the Go binary, then copy it alone into a
minimal base image with no shell and a non-root user. Migrations, the API contract, and
the time zone database are embedded in the binary. Once the frontend exists, a first stage
will build it and embed it the same way. The image is about 25 MB.

An image run with no configuration behaves as production and refuses to start, naming
every missing setting.

## 3. Repository layout

Target layout. Directories are created when their phase starts, not before
(see [IMPLEMENTATION_PLAN.md](IMPLEMENTATION_PLAN.md)).

```
cmd/outreach-hq/        main.go: flag parsing and wiring only
internal/
  config/               environment parsing and validation
  httpapi/              router, middleware, handlers implementing the generated API interface
  httpapi/apigen/       oapi-codegen output; never edited by hand
  auth/                 OIDC login, sessions, the authorization policy
  campaign/             organizations, campaigns, members, invitations, aliases
  token/                random secrets (session and invitation tokens) and their hashes
  mail/                 email address normalization; later the Provider interface and message types
  mail/msgraph/         Microsoft Graph implementation
  mail/fake/            fixture-backed implementation for demos and tests
  sync/                 worker loop, leasing, backoff, health
  ingest/               normalize, deduplicate, thread, store; apply classification to stored messages
  classify/             pure classification and attribution rules
  analytics/            period resolution and metric queries
  targets/              target rules and resolution
  corrections/          correction requests and their application
  audit/                audit log writer
  crypto/               token encryption
  db/                   connection pool, migration runner, readiness check
  db/dbgen/             sqlc-generated code; never edited by hand
  dbtest/               per-test throwaway databases for integration tests
db/
  migrations/           Goose SQL migrations
  queries/              SQL files that sqlc compiles
api/openapi.yaml        the API contract (source of truth), embedded and served at /api/v1/openapi.yaml
web/                    React app (frontend phase only)
testdata/               synthetic fixtures; never real correspondence
docs/
```

Dependency rules, enforced by review and by a lint check where practical:

- `classify` imports nothing from the project except plain types. It does no I/O.
- `mail` providers never touch the database. They return normalized values.
- Domain packages never import `httpapi`. `httpapi` depends on them, not the reverse.
- SQL lives only in `db/queries/` and `db/migrations/`. Other packages call the
  sqlc-generated methods in `internal/db/dbgen`.
- Every query that reads campaign data takes a `campaign_id` parameter (§7.3).

## 4. Email provider abstraction

The core never sees Graph types. Everything provider-specific sits behind a small interface.

```go
// Package mail
type Provider interface {
    ListFolders(ctx context.Context, creds Credentials) ([]Folder, Credentials, error)
    FetchChanges(ctx context.Context, creds Credentials, folderID, cursor string, since *time.Time) (ChangePage, Credentials, error)
}

type ChangePage struct {
    Messages   []Message   // new or changed
    RemovedIDs []string    // provider message IDs no longer in the folder
    NextCursor string      // opaque; persist it
    More       bool        // false when the folder is up to date
}

type Message struct {
    ProviderID, ProviderThreadID string
    InternetMessageID, InReplyTo string
    References                   []string
    Subject                      string
    From                         Address
    To, Cc                       []Address
    SentAt, ReceivedAt           time.Time
    AutoGenerated                bool // derived from headers; raw headers are discarded
    DeliveryReport               bool // derived from headers
}
```

Every method returns credentials alongside its result, because using a refresh token can
replace it; the caller persists whatever comes back, even when the call failed. Two
sentinel errors cross the boundary: `ErrCursorInvalid` (start again from an empty cursor)
and `ErrReauthRequired` (a person must reconnect the mailbox). Connecting a mailbox
through OAuth is provider-specific and is added with the Microsoft Graph provider.

A cursor is whatever the provider needs to resume: for Graph, the `nextLink` or `deltaLink`
URL. The core treats it as opaque text.

Two implementations exist in V0.1:

- `msgraph` — Microsoft Graph, described in §5.2.
- `fake` — replays a scripted mailbox, built in code or loaded from a JSON fixture. Each
  folder is a log of changes (a message arriving, a message removed) and the cursor is how
  far a caller has read. It pages, resumes, accepts new mail between syncs, refuses
  cursors it never issued, and can be scripted to fail. It powers `make demo`, the seed
  command, and most integration tests.

Adding a provider later means adding one package and one value to the `provider` check
constraint. No core package changes.

## 5. Ingestion

### 5.1 The sync loop

The worker wakes every 30 seconds and claims one due sync source at a time:

```sql
UPDATE sync_sources
SET lease_owner = $1, lease_expires_at = now() + interval '5 minutes'
WHERE id = (
    SELECT id FROM sync_sources
    WHERE status = 'active'
      AND next_sync_at <= now()
      AND (lease_expires_at IS NULL OR lease_expires_at < now())
    ORDER BY next_sync_at
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
RETURNING *;
```

For the claimed source it loops over pages until the provider reports the round complete:

1. Call `FetchChanges` with the stored cursor.
2. In **one transaction**: store the page (§5.3), mark removed sources, save the new
   cursor, save rotated credentials. If the transaction fails, the cursor does not
   advance and the page is fetched again. Storing is idempotent, so replays are harmless.
3. After the last page: recompute classification for the campaign (§6), record success,
   set `next_sync_at = now() + sync interval`, release the lease.

Failure handling:

| Failure | Response |
| --- | --- |
| Network error, 5xx | Record the error, exponential backoff from one minute to one hour |
| 429 | Honor `Retry-After` |
| Cursor rejected (410 or sync-state error) | Clear the cursor; the next run is a full re-enumeration, which is safe because storing is idempotent |
| Refresh token rejected (`invalid_grant`) | Mark the mailbox connection `needs_reauth`, stop syncing its sources, surface it in sync status. An admin reconnects |

Sync health shown to chairs is derived from the row: `healthy`, `delayed` (no success for
more than three intervals), `failing` (consecutive failures), `needs_reauth`, `paused`.

The initial historical import is not special: it is the first run with an empty cursor.
A delta query with no cursor enumerates the whole folder.

### 5.2 Microsoft Graph specifics

Verified against Microsoft's documentation on 2026-12-12 unless marked otherwise.

| Topic | Design |
| --- | --- |
| Endpoint | `GET /me/mailFolders/{id}/messages/delta`. Delta is per folder |
| Permission | `Mail.ReadBasic` is the documented least-privileged delegated permission for this endpoint, for work/school and personal accounts. Requested with `offline_access` (P-02) |
| Fields | `$select=internetMessageId,conversationId,subject,from,sender,toRecipients,ccRecipients,sentDateTime,receivedDateTime,internetMessageHeaders`. Headers are returned only when selected. **Unverified:** whether headers are readable under `Mail.ReadBasic`. Phase 0 tests it |
| Stable IDs | Send `Prefer: IdType="ImmutableId"` so message IDs survive moves between folders |
| Page size | `Prefer: odata.maxpagesize=50` |
| Import cutoff | `$filter=receivedDateTime ge {date}` is supported on the first request, but a filtered delta returns at most 5,000 messages. With a dedicated mailbox no filter is needed; if one is used, the client must detect the cap and report it |
| Removals | Deleted or moved-out messages arrive as `@removed` entries |
| Tokens | Refresh tokens last 90 days and are replaced on every use. The client persists the new token each time. A deployment idle for 90 days (for example over a summer) needs an admin to reconnect |
| Not used | Change notification subscriptions (P-03), the Graph SDK, MSAL (P-04) |

The client is a few hundred lines over `net/http`. It reads `From`, falling back to
`sender`, parses `In-Reply-To`, `References`, `Auto-Submitted`, and `Content-Type` out of
the header list, sets the two derived flags, and drops the rest.

### 5.3 Storing a page

For each message, inside the page transaction:

1. **Normalize.** Lowercase addresses, trim the subject, strip angle brackets from message IDs.
2. **Deduplicate.** `dedupe_key` is the `Message-ID` when present, otherwise
   `h:` plus a SHA-256 of sender, sent time (to the second), subject, and sorted recipients.
   Insert the message on `(campaign_id, dedupe_key)`; if it already exists, keep the existing row.
3. **Record the sighting.** Upsert a `message_sources` row keyed on
   `(sync_source_id, provider_message_id)`. This is how one email seen in two mailboxes
   becomes one message with two sources.
4. **Thread.** Look for existing messages related to this one in three ways: messages it
   answers, whose `Message-ID` appears in its `References` or `In-Reply-To`; messages that
   answer it, which name its `Message-ID`; and messages the provider groups it with, seen
   through the same mailbox connection. No match starts a new thread. One thread found is
   joined. Several threads found were one conversation all along, so they are merged into
   the one holding the earliest message. The second lookup is what keeps a conversation
   together when a reply is imported before its original; a conversation stored in any
   order ends up as one thread. No subject-line matching.
5. **Store recipients.** One row per address; if an address is in both `To` and `Cc`, keep
   `To`. Something that is not an address is dropped. A sender that is not an address is
   kept, lowercased, because the message still happened.

A message with no provider ID or no usable time is skipped and counted, never fatal to
the page. An existing message is left as stored: an email does not change after it is sent.

Classification does not happen here. New messages are inserted as `unclassified` and the
recompute in §6 runs after the round.

## 6. Classification and attribution

### 6.1 Recompute model

Classification is a pure function over a whole campaign (P-19):

```
classify.Campaign(messages, aliases, mailboxAddresses, otherInternalAddresses, internalDomains) -> []Decision
```

It runs after each sync round and after any change to its inputs: an alias added, an
internal domain changed, a correction approved, a manual override. The caller,
`ingest.Service.Reclassify`, loads the inputs, runs the function, and writes back only
the rows whose decision changed, in one transaction. A run that changes nothing writes
nothing. It locks the campaign row first, so two runs for one campaign take turns and an
older run cannot finish last with stale decisions.

Changes made through the API trigger it themselves. After a sender address is added or
removed, an invitation is accepted, or the internal domains change, the campaign service
reclassifies every campaign of the organization, because addresses and domains belong to
the organization. This happens after the change has been committed, in a separate
transaction per campaign. If it fails, the change still stands and the failure is logged:
classifications are derived data, and the campaign's next sync round reclassifies it.

What the inputs are:

- **Aliases** are the registered addresses of the campaign's members, deactivated ones
  included.
- **Other internal addresses** are addresses registered to people in the organization who
  are not members of this campaign. They are the organization's own, so mail from them
  is `internal`, but nobody in this campaign can be credited with it.
- **Mailbox addresses** are those of every mailbox the organization has connected,
  including disconnected ones.
- **Internal domains** are the ones an admin has listed.

Rules for the recompute:

- A message with `classification_source = 'manual'` keeps its classification.
- A message with `attribution_source = 'manual'` keeps its attributed member.
- A message that an earlier run attributed to a member as its sender stays that member's.
  Deleting an alias stops future matches; it does not un-attribute history. The earlier
  attribution is read from the stored row and passed in, so the function stays pure.
- Messages are processed in `(sent_at, id)` order, so "first contact" is stable no matter
  what order mail was imported in.

A campaign holds on the order of ten thousand messages. Recomputing all of them is
cheaper than reasoning about which ones a late-arriving old message might affect.

### 6.2 Rules

Applied in order. The first match wins. The matching rule's name is stored in
`classification_rule` so chairs and developers can see why.

| # | Rule | Condition | Result |
| --- | --- | --- | --- |
| 1 | `manual` | Classification was set by a chair | Unchanged |
| 2 | `delivery_report` | `DeliveryReport` flag set (a `multipart/report` delivery status), or sender local part is `mailer-daemon` or `postmaster`, or subject starts with a known non-delivery prefix | `bounce` |
| 3 | `auto_generated` | `AutoGenerated` flag set (`Auto-Submitted` other than `no`, or auto-reply headers), or subject starts with a known auto-reply prefix | `auto_response` |
| 4 | `member_internal` | Sender is a member alias and every recipient is internal | `internal` |
| 5 | `member_initial` | Sender is a member alias and the message is the first contact for at least one contact address | `initial_outreach`, attributed to the member |
| 6 | `member_reply` | Sender is a member alias, no new contact address, and some recipient (or someone in the thread) has already sent an `inbound_human` message | `outbound_reply`, attributed to the member |
| 7 | `member_follow_up` | Sender is a member alias, otherwise | `follow_up`, attributed to the member |
| 8 | `other_internal` | Sender is internal but not a member alias (for example the tracking mailbox) | `internal` |
| 9 | `matched_inbound` | Sender is external and either the thread contains an earlier outbound message or the sender was a recipient of an earlier outbound message | `inbound_human`, attributed to the member of the most recent such outbound message |
| 10 | `likely_unregistered_alias` | Sender is external and unmatched, and the message has external `To` recipients while a connected mailbox address is only in `Cc` | `unclassified`, review reason `unattributed_sender` |
| 11 | `fallback` | Anything else | `unclassified`, review reason `unmatched_inbound` |

Details the table leaves out:

- **Who a message belongs to.** Mail sent by a member belongs to that member. An answer
  belongs to the member who most recently wrote to the person answering, or in the thread
  being answered, whichever is later. Automatic replies and bounces are attributed the
  same way when they can be matched, so a lead sees a bounce of their own email.
- **Someone who writes in is no longer a new contact.** If a colleague who was never
  written to answers in a thread, replying to them is `outbound_reply`, not first contact.
  It is a conversation, and it must not count toward a target.
- **Only outreach reaches people.** Internal mail, and mail a chair has marked
  `unrelated`, does not make its recipients "contacted".
- **A chair's attribution** means "this message belongs to that member", and it stands on
  every message whatever the rules classify it as. On mail a member sent, it says who
  sent it, overriding the alias table. On mail from an unregistered
  address that answers nothing and is written to outside people, it makes the message that
  member's outreach. On an answer, it overrides whom the answer is credited to.
- **History survives alias removal.** A message an earlier run attributed to a member as
  its sender stays that member's after the alias is gone. New mail from the address gets
  no such treatment.
- **Ties.** Messages sent at the same instant are ordered by ID, so exactly one of two
  simultaneous emails to a new contact is first contact, and always the same one.
- **Subject prefixes** each end in a colon or a second word, so an ordinary subject such
  as "Out of office hours: an evening hackathon" is not mistaken for an automatic reply.

Rule 10 catches the common onboarding mistake: a lead sending from an address nobody
registered. The chair resolves it by adding the alias, and the next recompute reclassifies
every message from that address.

Subject-prefix lists in rules 2 and 3 are English and Outlook-oriented (`Undeliverable:`,
`Delivery Status Notification`, `Automatic reply:`, `Out of Office`). They are a best
effort, kept in one file, and covered by table tests.

Attribution uses the alias table without regard to whether the member is currently
active, so history survives deactivation.

### 6.3 What is deliberately not inferred

Sentiment, interest, declines, meeting scheduling, and anything else that needs reading
the body. V0.2 pipeline stages past "Responded" are set by people (A-18).

## 7. Authentication, sessions, authorization

### 7.1 Sign-in

Standard OIDC authorization code flow with PKCE, `state`, and `nonce`, against one
configured issuer (P-05), using `coreos/go-oidc` for discovery and ID token verification.

The flow is two browser redirects, not API calls:

1. `GET /auth/login` generates a fresh state, nonce, and PKCE verifier, stores them in a
   ten-minute cookie that scripts cannot read and that is sent only to `/auth`, and
   redirects to the provider. An optional `return_to` says where to land afterwards; only
   a path within the application is accepted, so sign-in cannot bounce people elsewhere.
2. `GET /auth/callback` does nothing unless the `state` in the URL matches the cookie. It
   then exchanges the code using the verifier, verifies the ID token (signature, issuer,
   audience, expiry) and its nonce, signs the person in, and redirects. The cookie is
   cleared on every outcome, so an attempt is used once.

Any failure lands the browser on `/sign-in?error=` with a short code (`cancelled`,
`expired`, `invalid`, `failed`, `no_email`, `unavailable`). The provider's own error text
is never shown or reflected. The cause is logged without the code, tokens, or address.

The provider is contacted lazily and failures are not remembered: the application starts
when the provider is unreachable, and sign-in works as soon as it is back.

`/auth/callback` is the one `GET` route that changes state, because a provider can only
redirect. The state check is what makes that safe.

- A user is identified by `(issuer, subject)`. Email is a display attribute and an
  invitation hint, never the identity key. Two accounts that share an address are two users.
- Signing in creates the user on first use and refreshes their email, name, and
  verification status on every later one. It grants nothing: a new user belongs to no
  organization and no campaign, and every route that returns data needs a membership.
  (The original plan was to create no user without an invitation. Creating one is simpler
  and exposes nothing, because a user with no memberships can reach only their own empty
  profile and the invitation acceptance endpoint.)
- Joining anything requires accepting an invitation: the single-use token from the link,
  presented by a signed-in user. If the provider has verified the user's email address, it
  must be the address the invitation was sent to, or acceptance is refused and the
  invitation stays usable. Where the provider has not verified the address, as with dev
  login, possession of the link is the only proof there is.
- In development only (`APP_ENV=development`), a dev login endpoint signs in as any
  seeded user so the demo works without an identity provider. The route is not registered
  in other environments, and startup fails if it is somehow enabled in production.

The mailbox connection is a second, unrelated OAuth flow against Microsoft, available only
to admins, with its own client credentials and scopes.

### 7.2 Sessions

- Opaque 256-bit random token in a cookie: `HttpOnly`, `Secure`, `SameSite=Lax`, `Path=/`.
- Only the SHA-256 of the token is stored (`sessions.token_hash`).
- Idle timeout 7 days, absolute lifetime 30 days. Deactivating a user deletes their sessions.
  The last-seen time is written at most once every five minutes per session.
- Unknown, expired, and idle tokens are indistinguishable to the caller.
- CSRF: the SPA is same-origin (P-06), cookies are `SameSite=Lax`, and state-changing
  requests pass through `http.CrossOriginProtection`, which rejects cross-origin browser
  requests using `Sec-Fetch-Site` and `Origin`. No CSRF token plumbing and no CORS headers.

### 7.3 Authorization

One table, `routePolicy` in `internal/httpapi/policy.go`, says what every route requires.
One middleware, `authorize`, enforces it. Handlers never decide permissions; they read the
authorized caller from the request context.

| Requirement | Who passes | Everyone else gets |
| --- | --- | --- |
| `public` | Anyone | — |
| `signedIn` | Any session. The handler returns only what belongs to the caller | 401 |
| `organizationAdmin` | An active organization admin | 401, or 403 if signed in |
| `campaignLead` | Any active member of the campaign in the path, or an organization admin | 401, or 404 if signed in |
| `campaignChair` | A chair of that campaign, or an organization admin | 401; 403 for a lead of that campaign; 404 for anyone else |

Rules the middleware guarantees:

- **Fail closed.** A route with no entry in the table is refused for everyone with a 500
  and a log line. Nothing becomes reachable by being forgotten.
- **Decide first.** The middleware runs before the router dispatches, so no body or
  parameter has been decoded yet. A caller who is not allowed gets the same answer
  whatever else they sent.
- **Do not reveal other campaigns.** A campaign the caller has no place in, a campaign
  that does not exist, and an ID that is not an ID all return the same 404.
- **Active membership only.** Campaign access needs an active organization membership and
  then either admin rights or an active campaign membership. Deactivating either one
  removes access immediately, on the next request.

Public routes are also marked `security: []` in the contract; the contract declares the
session requirement globally, so an operation is private unless it says otherwise.

**Data scoping** is the second layer, inside the domain services:

- Every sqlc query on campaign data has `campaign_id = $n` in its `WHERE` clause, and the
  campaign ID comes from the authorized access, not from the request a second time.
- Lead-scoped queries additionally filter on `attributed_user_id = actor`. A lead asking
  for another member's data gets 403 for explicit requests (`?user_id=`) and filtered
  results for lists.

**The matrix test** (`TestAuthorizationMatrix`) writes the policy down a second time,
independently of `routePolicy`, and checks every registered route against eight kinds of
caller: anonymous, signed in with no membership, lead of another campaign, removed lead,
deactivated organization member, lead, chair, and admin. A route missing from the test's
table fails the test, as does a route in `routePolicy` that is not registered. Who may use
a route is therefore decided by two edits that must agree.

## 8. Stack evaluation

### Backend

| Choice | Verdict | Notes |
| --- | --- | --- |
| Go | Keep | Single static binary, strong typing, small memory footprint on a cheap host |
| chi | Keep (P-10) | The standard library router now handles methods and path parameters, but chi's route groups with per-group middleware map directly onto the authorization design and it has no dependencies |
| PostgreSQL | Keep | Version 15 or newer is required (`UNIQUE NULLS NOT DISTINCT`). Local development and CI use PostgreSQL 17; the Railway deployment runs 18. Aligning them on 18 is an open task (see DEPLOYMENT.md) |
| pgx + sqlc | Keep | Type-safe queries without an ORM. Optional filters use `sqlc.narg`. sqlc is pinned in the Makefile and run with `go run`, so it is not a module dependency and nobody installs it. Generated types use `uuid.UUID`, `time.Time`, and pointers for nullable columns |
| Goose | Keep | Plain SQL migrations, embedded in the binary |
| `slog` | Keep | JSON output in production |
| OpenAPI | Keep, spec-first (P-09) | `oapi-codegen` for Go, `openapi-typescript` and `openapi-fetch` for the client. One contract, no drift |
| Graph SDK / MSAL | Reject (P-04) | `golang.org/x/oauth2` and `net/http` are enough |
| Background worker | Keep, in-process (P-24) | Database lease; no queue library |
| Added | `coreos/go-oidc`, `golang.org/x/oauth2`, `google/uuid` | The only additions beyond the brief |
| Not added | ORM, DI framework, config library, web framework, cache, queue, mocking framework | Standard library and small hand-written code suffice |

### Frontend

| Choice | Verdict | Notes |
| --- | --- | --- |
| React, TypeScript strict, Vite | Keep | Static build embedded in the binary. No SSR |
| Tailwind, shadcn/ui, Lucide | Keep | shadcn components are copied into the repo, so there is no runtime library to track |
| TanStack Query | Keep | All server state. No Redux, Zustand, or context stores for server data |
| React Router | Keep | Library mode. Filters and date ranges live in the URL |
| Recharts | Keep | shadcn's chart components are built on it |
| TanStack Table | Defer (P-10) | Add with the first table that needs sorting or column control. Pagination and filtering are server-side |
| React Hook Form, Zod | Defer (P-10) | Add with the first non-trivial form. Zod validates form input only |
| Added | `openapi-typescript`, `openapi-fetch` | Typed client generated from the contract |

### Infrastructure

| Choice | Verdict | Notes |
| --- | --- | --- |
| Docker, Compose | Keep | Compose runs PostgreSQL and the app for local development |
| Railway | Keep | One service and one database. Verify current pricing and backup features at deployment time (Q-12, Q-15) |
| GitHub Actions | Keep | Lint, test, generated-code drift check, build, secret scan |
| MIT | Keep | Copyright holder is Q-10 |

## 9. Security and privacy

### 9.1 Assumptions

- One organization per deployment; the operator is trusted with that organization's data.
- TLS is terminated by the host. The app refuses to set session cookies when
  `APP_BASE_URL` is not HTTPS outside development.
- The identity provider is trusted to authenticate users. Multi-factor authentication is
  the provider's job.
- Admins are trusted. Chairs are trusted within their campaigns. Leads are trusted with
  their own data only.
- The source code is public. Security never depends on the code being secret.

### 9.2 Assets

1. The mailbox refresh token: read access to the tracking mailbox.
2. Outreach metadata: sponsor contact names and addresses, subjects, who contacted whom.
3. Volunteer performance data: per-lead activity and target attainment.
4. Session tokens and invitation tokens.
5. Audit history.

### 9.3 Threats and mitigations

| Threat | Mitigation |
| --- | --- |
| Database leak exposes the mailbox token | Refresh token encrypted with AES-256-GCM using a key held only in the environment (`APP_ENCRYPTION_KEY`), with a key ID column for rotation. Access tokens are never persisted |
| A stolen mailbox token is used to read mail | `Mail.ReadBasic` cannot read bodies or attachments (P-02). The mailbox is dedicated, so it contains only outreach traffic (P-01) |
| Lead reads another lead's data, or a member reads another campaign | Two-layer authorization (§7.3) and the route × actor matrix test |
| Cross-organization access | Organization foreign keys and composite keys in the schema; one organization per deployment |
| Session theft | `HttpOnly`, `Secure`, hashed at rest, idle and absolute expiry, revoked on deactivation |
| CSRF | Same-origin SPA, `SameSite=Lax`, `CrossOriginProtection` on unsafe methods |
| OAuth login CSRF or code injection | `state`, `nonce`, PKCE on both OAuth flows; redirect URIs fixed in configuration |
| Account confusion through email claims | Identity is `(issuer, subject)`. Email is never used to match an existing account |
| Leaked or guessed invitation link | 256-bit token, stored hashed, single use, expires in 7 days, bound to an email when the provider verifies it, revocable |
| Injection | sqlc parameterized queries only. Input validated against the OpenAPI schema. React escapes output |
| Forged `From` inflates someone's numbers | Accepted risk; analytics are not a security boundary. Chairs can mark messages `unrelated`; all overrides are audited |
| Sensitive data in logs | Logs carry internal UUIDs, counts, and error classes. Never addresses, subjects, tokens, or cookies. A log-redaction test asserts this for the ingest path |
| Secrets committed to a public repository | `.env` is ignored, `.env.example` holds placeholders, gitleaks runs in CI |
| Real correspondence in fixtures or demos | `testdata/` is synthetic only, with reserved example domains. The seed command refuses to run in production, and nothing exports production data to fixtures |
| Dependency compromise | Few dependencies, Dependabot, GitHub Actions pinned by commit SHA |
| Departed leadership retains access | Handoff checklist: rotate the encryption key and OAuth client secrets, reconnect the mailbox, revoke admin flags, transfer hosting ownership |
| Backups leak PII | Backup destination and access are an open question (Q-15); the procedure will be documented before launch |

### 9.4 Privacy

- **Stored:** addresses, display names, subject lines, timestamps, threading IDs, two derived flags.
- **Not stored:** bodies, body previews, attachments, raw headers.
- **People affected:** sponsor contacts, whose details are stored, and volunteers, whose
  activity is measured. Leads should be told before launch that CC'd mail feeds a tool
  that reports on their activity (Q-08).
- **University policy:** if a university mailbox is ever connected, IT policy on
  third-party mailbox access must be checked first (Q-02). The dedicated mailbox avoids this.
- **Retention and deletion:** see DATABASE.md §8.

## 10. Testing strategy

| Layer | Approach |
| --- | --- |
| `classify` | Table-driven unit tests, one or more cases per rule, plus ordering tests (late-arriving old mail must not change earlier decisions incorrectly) |
| `ingest`, `targets`, `corrections`, `analytics` | Integration tests against a real PostgreSQL: the Compose database locally, a service container in CI. No mocked database |
| `analytics` | A fixture campaign with hand-computed expected values for every metric in PROJECT_SPEC.md §7, including week boundaries, daylight-saving transitions, and immature cohorts |
| `mail/msgraph` | `httptest` server replaying synthetic Graph responses: paging, removals, throttling, cursor reset, token refresh and rotation |
| `httpapi` authorization | The route × actor matrix generated from `openapi.yaml` |
| End to end | One test that seeds the fake provider, runs a sync, and checks the dashboard numbers through the API |
| Frontend | Vitest for logic and data formatting; a small Playwright smoke test against the seeded demo once screens exist |

Every bug fix in classification or analytics adds a fixture case.

## 11. External dependencies and risks

| Dependency | Risk | Mitigation |
| --- | --- | --- |
| Microsoft Graph access to the tracking mailbox | Consent may be blocked. Microsoft documents that users often cannot consent to newly registered multitenant apps from unverified publishers for permissions beyond basic sign-in, and universities commonly restrict user consent further | Phase 0 feasibility test before any Graph code. A personal-account mailbox owned by the organization is expected to avoid the restriction; that is unverified until tested |
| `Mail.ReadBasic` header access | Unverified | Phase 0. Fallbacks in P-02 |
| Refresh token lifetime | 90 days of inactivity or revocation breaks sync | `needs_reauth` status, visible banner, reconnect flow, handoff checklist |
| OIDC provider | Outage blocks sign-in; existing sessions keep working | Accepted |
| Host | Pricing or feature changes | Standard container and database; migration is a redeploy and a restore |
| Leads keeping the CC habit | The data is only as good as the habit | Corrections, visible personal numbers, chair review |

## 12. Configuration

Environment variables only, parsed and validated at startup in `internal/config`. The app
exits with a clear message when a required value is missing or malformed.

| Variable | Purpose |
| --- | --- |
| `APP_ENV` | `development`, `test`, or `production` |
| `APP_BASE_URL` | Public origin with no path. Decides whether cookies are HTTPS-only and will be used for sign-in redirects. Required outside development; must be `https` in production |
| `APP_MODE` | `all`, `api`, or `worker` |
| `DATABASE_URL` | PostgreSQL connection string |
| `APP_ENCRYPTION_KEY` | Base64-encoded 32-byte key for token encryption |
| `OIDC_ISSUER_URL`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` | Sign-in provider. All three or none; required in production. The redirect URI to register with the provider is `APP_BASE_URL` followed by `/auth/callback` |
| `MSGRAPH_CLIENT_ID`, `MSGRAPH_CLIENT_SECRET`, `MSGRAPH_TENANT` | Mailbox connection. Optional; without them only the fake provider is offered |
| `SYNC_INTERVAL` | Default `5m` |

Campaign settings (name, dates, timezone, internal domains, targets) are data, edited
through the API, never environment variables (A-13).
