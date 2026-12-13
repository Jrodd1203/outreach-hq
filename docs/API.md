# API

Last updated: 2026-12-12 · Status: proposed V0.1 surface, not yet implemented

This document describes the planned V0.1 REST API. `api/openapi.yaml` is the contract and
the source of truth for request and response schemas (P-09). It grows one slice at a time:
an operation is added to the contract in the same change that implements it, so the
contract never lists something the server cannot do. This file is the overview: the full
planned surface, conventions, the authorization matrix, and the reasoning. Update both in
the same change.

`GET /auth/login` and `GET /auth/callback` are also outside the contract: they are browser
redirects, not API operations. Invitation tokens never travel through them. The frontend
keeps the token from the invitation link, sends the person to `/auth/login?return_to=/invite`,
and posts the token to the accept endpoint once they are back and signed in.

In the contract today: `GET /healthz`, `GET /readyz`, `GET /api/v1/openapi.yaml`,
`GET /api/v1/sign-in-options`,
`POST /auth/logout`, `GET /api/v1/me`, `POST /api/v1/invitations/lookup`,
`POST /api/v1/invitations/accept`, `GET` and `PATCH /api/v1/organization`,
`GET /api/v1/organization/audit-log`, `GET …/audit-log`,
`GET /api/v1/organization/members`,
`PATCH /api/v1/organization/members/{user_id}`, `GET` and
`POST /api/v1/organization/invitations`,
`DELETE /api/v1/organization/invitations/{invitation_id}`, `GET` and
`POST /api/v1/campaigns`,
`GET` and `PUT /api/v1/campaigns/{campaign_id}`, `GET` and `POST …/invitations`,
`DELETE …/invitations/{invitation_id}`, `GET …/members`, `PATCH …/members/{user_id}`,
`POST …/members/{user_id}/aliases`, `DELETE …/members/{user_id}/aliases/{alias_id}`, the
`sessionCookie` security scheme, and the shared `Problem` error schema and error responses.

`POST /auth/dev-login` is deliberately **not** in the contract. It exists only when the
server runs with `APP_ENV=development`, takes `{"email": "...", "display_name": "..."}`,
and signs in as that address with no proof of identity.

Decision references resolve in [DECISIONS.md](DECISIONS.md). Metric names and meanings are
defined in [PROJECT_SPEC.md](PROJECT_SPEC.md) §7.

---

## 1. Conventions

| Topic | Rule |
| --- | --- |
| Base path | `/api/v1` for the JSON API. `/auth` for browser redirects. `/healthz` and `/readyz` for probes |
| Format | JSON, `snake_case` field names |
| Authentication | A cookie named `session`, set by the sign-in flow: `HttpOnly`, `SameSite=Lax`, and `Secure` over HTTPS. No bearer tokens in V0.1. Every operation requires it unless the contract marks it `security: []` |
| CSRF | State-changing requests must be same-origin; cross-origin browser requests are rejected with 403 |
| IDs | UUID strings |
| Timestamps | RFC 3339 in UTC, for example `2027-01-11T15:04:05Z` |
| Dates | `YYYY-MM-DD`, interpreted in the campaign timezone |
| Errors | `application/problem+json` (RFC 9457) with `type`, `title`, `status`, `detail`, and for validation failures an `errors` array of `{field, message}` |
| Pagination | Cursor-based: `?limit=` (default 50, from 1 to 200) and `?cursor=`. Responses carry `next_cursor`, null on the last page. The cursor is opaque: pass back what you were given. A limit out of range is a 422; a cursor the server never issued is a 400. Paging is stable: an item added while you page never shifts later pages. Lists that are small by nature (campaigns, members, invitations) are returned whole |
| Scoping | All campaign data lives under `/campaigns/{campaign_id}`. A campaign the caller cannot access returns 404, not 403, so its existence is not revealed |
| Lead scoping | Where a route accepts `user_id`, a lead may pass only their own ID or omit it. Passing another member's ID returns 403 |
| Request size | Bodies over 1 MB are refused |
| Validation | Input that is well formed but not acceptable returns 422 with an `errors` list naming each field. Input that cannot be decoded returns 400 |
| Order of checks | Authorization is decided before anything in the request is decoded, so a caller who is not allowed gets 401, 403, or 404 whatever else they sent |
| Idempotency | `PUT` and `DELETE` are idempotent. Approving or rejecting an already-decided correction returns 409 |

Status codes used: 200, 201, 204, 400 (malformed), 401 (not signed in), 403 (signed in, not
allowed), 404, 409 (conflict), 422 (validation), 429, 500.

### Time ranges

Analytics and list endpoints accept the same range parameters:

| Parameter | Values |
| --- | --- |
| `range` | `today`, `yesterday`, `this_week`, `last_week`, `last_7_days`, `last_30_days`, `campaign`, `custom` |
| `from`, `to` | Dates, inclusive, required when `range=custom` |
| `compare` | `previous_period` or omitted |

The server resolves the range in the campaign timezone and echoes what it used:

```json
"period": {
  "range": "this_week",
  "from": "2027-01-11",
  "to": "2027-01-17",
  "start": "2027-01-11T05:00:00Z",
  "end": "2027-01-18T05:00:00Z",
  "timezone": "America/New_York",
  "in_progress": true
}
```

Clients never compute period boundaries themselves.

## 2. Authorization matrix

`Lead` and `Chair` mean an active member of the campaign in the path with that role.
`Admin` means an active organization admin, who also has chair access to every campaign
in the organization. "Own" means limited to records attributed to or created by the caller.

| Area | Lead | Chair | Admin |
| --- | --- | --- | --- |
| Session, own profile | Yes | Yes | Yes |
| Campaign: read settings | Yes | Yes | Yes |
| Campaign: update settings | No | Yes | Yes |
| Campaign: create, archive | No | No | Yes |
| Members: list | Names and roles only | Full | Full |
| Members: invite, change role, deactivate, aliases | No | Yes | Yes |
| Messages and threads: read | Own | All | All |
| Messages: reclassify, reattribute | No | Yes | Yes |
| Corrections: create, list | Own | All | All |
| Corrections: approve, reject | No | Yes | Yes |
| Targets: read rules | No | Yes | Yes |
| Targets: read progress | Own plus team totals | All | All |
| Targets: write | No | Yes | Yes |
| Analytics: summary, time series, cohort | Own plus team totals | All | All |
| Analytics: per-member breakdown | No | Yes | Yes |
| Attention items, sync status | No | Yes | Yes |
| Sync sources: create, pause, trigger, delete | No | No | Yes |
| Mailbox connections | No | No | Yes |
| Organization settings, admin flags | No | No | Yes |
| Audit log: campaign | No | Yes | Yes |
| Audit log: organization | No | No | Yes |

Whether leads may see team totals is proposed, not confirmed (P-22, Q-05).

## 3. Endpoints

### 3.1 Authentication

| Method and path | Purpose |
| --- | --- |
| `GET /auth/login` | Starts sign-in by redirecting to the identity provider. Optional `?return_to=` names a path within the application to land on afterwards. Exists only when an identity provider is configured |
| `GET /auth/callback` | Where the provider sends the browser back. Verifies the answer, sets the session cookie, and redirects to `return_to` or `/`. On failure redirects to `/sign-in?error=` with a short code |
| `GET /api/v1/sign-in-options` | Public. Which ways of signing in the sign-in page should offer: `{identity_provider, dev_login}` |
| `POST /auth/logout` | Deletes the session |
| `POST /auth/dev-login` | Development only. Signs in as a seeded user. Not registered outside `APP_ENV=development` |
| `GET /api/v1/me` | The signed-in user, organization membership, admin flag, and campaign memberships with roles |
| `POST /api/v1/invitations/lookup` | Public. Body `{token}`. Returns the organization name, campaign name, and role for the acceptance screen, or 404 if the invitation cannot be used. A `POST` so the token never appears in a URL |
| `POST /api/v1/invitations/accept` | Signed-in user accepts `{token}` |

### 3.2 Organization (admin)

| Method and path | Purpose |
| --- | --- |
| `GET /api/v1/organization` | Name and internal domains |
| `PATCH /api/v1/organization` | `{name?, internal_domains?}`. `internal_domains` replaces the whole list; entries are lowercased, de-duplicated and sorted, and anything that is not a plain domain name (an address, a URL, a wildcard) is a 422 |
| `GET /api/v1/organization/members` | Everyone who has ever been in the organization, with admin flag, active state, and join and deactivation times |
| `PATCH /api/v1/organization/members/{user_id}` | `{is_admin?, active?}`. Grant or revoke admin, deactivate, reactivate. Deactivating ends all of the person's sessions and removes their access to every campaign, and keeps their history. An admin may change their own membership. Refuses to leave the organization without an active admin (409) |
| `GET /api/v1/organization/invitations` | The invitations that are not for a campaign: the bootstrap invitation and admin invitations, each with a status |
| `POST /api/v1/organization/invitations` | `{email}`. Invite someone who is not yet in the organization to be an admin. Returns `{invitation, link}`; the link is shown only once |
| `DELETE /api/v1/organization/invitations/{invitation_id}` | Revoke. Already revoked: still 204. Already accepted: 409. A campaign invitation's ID: 404 |
| `GET /api/v1/organization/audit-log` | Every recorded change in the organization, including those inside campaigns, newest first. Paginated; filter with `action` and `actor_user_id` |

### 3.3 Campaigns

| Method and path | Role | Purpose |
| --- | --- | --- |
| `GET /api/v1/campaigns` | Any | Campaigns the caller belongs to; all campaigns for admins |
| `POST /api/v1/campaigns` | Admin | Create a campaign |
| `GET /api/v1/campaigns/{campaign_id}` | Lead | Settings: name, timezone, dates |
| `PUT /api/v1/campaigns/{campaign_id}` | Chair | Replace the campaign's settings: name, timezone, and dates. Every setting is replaced, so a date that is null or left out is cleared. Each changed setting is audited with its old and new value |

Settings are replaced with `PUT`, not patched: a partial update could not tell "leave this date alone" from "clear this date". Archiving a campaign is not available yet; it arrives when archived campaigns become read-only (V1.0, historical campaign management).

### 3.4 Members, invitations, aliases

| Method and path | Role | Purpose |
| --- | --- | --- |
| `GET …/members` | Lead | Leads receive the active members as `user_id`, `display_name`, `role`. Chairs and admins receive everyone who has ever been a member, each with a `details` object: email, active, join and deactivation times, aliases |
| `PATCH …/members/{user_id}` | Chair | `{role?, active?}`. Change role, deactivate, reactivate. A chair cannot change their own membership (409). Someone deactivated in the organization cannot be reactivated here (409). Not a member of this campaign: 404 |
| `POST …/members/{user_id}/aliases` | Chair | `{address}`. Register a sender address. 409 if the member already has it or another member of the organization does; the response does not say who. Works for deactivated members too, so past outreach can be attributed. Will trigger a classification recompute once messages exist |
| `DELETE …/members/{user_id}/aliases/{alias_id}` | Chair | Remove an alias. 404 unless it belongs to that member. Existing attribution is kept |

A member's aliases are listed in `details.aliases` of `GET …/members`; there is no separate list endpoint.
| `GET …/invitations` | Chair | Every invitation for the campaign, newest first, each with a status: pending, accepted, expired, or revoked. Returned whole, not paginated: a campaign has tens of these at most |
| `POST …/invitations` | Chair | `{email, role}`. Returns `{invitation, link}`. The link is shown only in this response and is never retrievable again |
| `DELETE …/invitations/{invitation_id}` | Chair | Revoke. Already revoked: still 204. Already accepted: 409. Not in this campaign: 404 |

`…` stands for `/api/v1/campaigns/{campaign_id}` from here on.

### 3.5 Messages and threads

| Method and path | Role | Purpose |
| --- | --- | --- |
| `GET …/messages` | Lead (own) | Filters: range parameters, `user_id`, `classification` (repeatable), `needs_review`, `origin`, `q` (matches subject and addresses). Sorted by `sent_at` descending |
| `GET …/messages/{message_id}` | Lead (own) | One message with recipients, sources, and classification details |
| `PATCH …/messages/{message_id}` | Chair | Set `classification` and/or `attributed_user_id`. Marks them manual, clears the review reason, writes an audit row, triggers a recompute |
| `GET …/threads/{thread_id}` | Lead (own) | Messages in a thread, oldest first. A lead sees only messages attributed to them |

Message representation:

```json
{
  "id": "…",
  "thread_id": "…",
  "origin": "synced",
  "sent_at": "2027-01-12T14:31:00Z",
  "subject": "Sponsorship opportunity",
  "from": {"address": "lead@example.org", "name": "Sample Lead"},
  "recipients": [
    {"address": "contact@sponsor.example", "name": "Sample Contact", "kind": "to", "is_internal": false}
  ],
  "classification": "initial_outreach",
  "classification_source": "rule",
  "classification_rule": "member_initial",
  "attributed_user_id": "…",
  "attribution_source": "rule",
  "review_reason": null,
  "source_count": 1
}
```

The chair review queue is `GET …/messages?needs_review=true`; there is no separate endpoint.

### 3.6 Corrections

| Method and path | Role | Purpose |
| --- | --- | --- |
| `GET …/corrections` | Lead (own) | Filter by `status` and `kind` |
| `POST …/corrections` | Lead | Create a request |
| `POST …/corrections/{correction_id}/approve` | Chair | Apply the change. Optional `{note}` |
| `POST …/corrections/{correction_id}/reject` | Chair | Requires `{note}` |

Request bodies by kind:

| `kind` | Fields |
| --- | --- |
| `missing_outreach` | `sent_at`, `recipients[]` (addresses), `subject` (optional), `reason` |
| `missing_response` | `received_at`, `from_address`, optional `thread_id` or `message_id` being answered, `reason` |
| `reclassify` | `message_id`, `classification`, `reason` |
| `reattribute` | `message_id`, `user_id`, `reason` |

Approving a `missing_*` request creates an `email_messages` row with `origin = "manual"`
attributed to the requester. A chair can make the same changes directly with
`PATCH …/messages/{id}` or by creating and approving a correction; both paths are audited.

### 3.7 Targets

| Method and path | Role | Purpose |
| --- | --- | --- |
| `GET …/targets` | Chair | All target rules for the campaign |
| `PUT …/targets` | Chair | Upsert one rule: `{user_id or null, week_start, single_week, initial_target}`. `week_start` must be a Monday |
| `DELETE …/targets/{target_id}` | Chair | Remove a rule |
| `GET …/targets/progress` | Lead (own) | Resolved targets and attainment. Parameters: `week` (any date in the week; default current), `weeks` (history length, default 1, maximum 52), `user_id` |

Progress response:

```json
{
  "weeks": [
    {
      "week_start": "2027-01-11",
      "week_end": "2027-01-17",
      "in_progress": true,
      "members": [
        {"user_id": "…", "target": 15, "attained": 9, "attainment": 0.6, "remaining": 6}
      ],
      "team": {"target": 90, "attained": 51, "attainment": 0.567, "remaining": 39}
    }
  ]
}
```

For a lead, `members` contains only their own entry. Resolution rules are in DATABASE.md §5.

### 3.8 Analytics

| Method and path | Role | Purpose |
| --- | --- | --- |
| `GET …/analytics/summary` | Lead (own) | Activity metrics and the response cohort for the period. Parameters: range parameters, `user_id`, `scope=me|team` |
| `GET …/analytics/timeseries` | Lead (own) | One activity metric bucketed over the period. Parameters: range parameters, `metric`, `interval=day|week`, `user_id`, `scope` |
| `GET …/analytics/members` | Chair | The summary metrics broken down per member for the period |
| `GET …/analytics/awaiting` | Lead (own) | Snapshot of contact addresses awaiting a response, with days since last outbound message. Paginated |
| `GET …/attention` | Chair | Counts needing action: messages to review, pending corrections, sync problems, members behind target this week |

`scope=team` returns totals over all members. For leads it is allowed only on `summary`
and `timeseries`, and never includes a per-member breakdown.

Summary response:

```json
{
  "period": {"range": "last_week", "from": "2027-01-04", "to": "2027-01-10", "…": "…"},
  "activity": {
    "outbound_total":     {"value": 62, "previous": 48},
    "initial_outreach":   {"value": 41, "previous": 35},
    "follow_ups":         {"value": 15, "previous": 10},
    "outbound_replies":   {"value": 6,  "previous": 3},
    "contacts_reached":   {"value": 58, "previous": 44},
    "new_contacts":       {"value": 43, "previous": 36},
    "recipient_domains":  {"value": 37, "previous": 30},
    "responses_received": {"observed": 7, "reported": 2, "previous_observed": 5, "previous_reported": 1},
    "bounces":            {"observed": 0, "reported": 1}
  },
  "response_cohort": {
    "cohort_size": 43,
    "observed_responded": 6,
    "reported_responded": 2,
    "observed_contact_response_rate": 0.14,
    "known_contact_response_rate": 0.186,
    "time_to_first_response": {"n": 8, "mean_hours": 31.5, "median_hours": 22.0},
    "mature": false
  },
  "caveats": ["responses_are_observed_only", "cohort_immature"]
}
```

Rules the response shape encodes:

- `previous` values appear only when `compare=previous_period` is requested.
- Response fields are always split into observed and reported. There is no field named
  plain `response_rate`.
- `caveats` is a machine-readable list the UI must surface. `responses_are_observed_only`
  is always present.
- Rates are null, not zero, when the denominator is zero.

### 3.9 Mailbox connections and sync

| Method and path | Role | Purpose |
| --- | --- | --- |
| `GET /api/v1/mailbox-connections` | Admin | Connections with provider, account email, status. Never token material |
| `POST /api/v1/mailbox-connections/{provider}/authorize` | Admin | Returns the provider authorization URL for the browser to visit |
| `GET /auth/mailbox/{provider}/callback` | Admin session | Completes the OAuth exchange, stores the encrypted token, redirects to settings |
| `GET /api/v1/mailbox-connections/{connection_id}/folders` | Admin | Live folder list from the provider, for choosing what to sync |
| `DELETE /api/v1/mailbox-connections/{connection_id}` | Admin | Disconnect: delete the token, pause its sync sources. Messages are kept |
| `GET …/sync-sources` | Chair | Sources for the campaign with health: status, last success, last error class, next run |
| `POST …/sync-sources` | Admin | `{mailbox_connection_id, provider_folder_id, import_since}` |
| `PATCH …/sync-sources/{source_id}` | Admin | Pause or resume |
| `POST …/sync-sources/{source_id}/sync` | Admin | Request an immediate run by setting `next_sync_at` to now. Returns 202 |
| `DELETE …/sync-sources/{source_id}` | Admin | Stop syncing the folder. Messages are kept |

### 3.10 Audit and health

| Method and path | Role | Purpose |
| --- | --- | --- |
| `GET …/audit-log` | Chair | Every recorded change within the campaign, newest first. Changes to the organization itself are not included. Paginated; filter with `action` and `actor_user_id` |
| `GET /healthz` | Public | Process is up |
| `GET /readyz` | Public | Database reachable and migrations current |
| `GET /api/v1/openapi.yaml` | Public | The API contract |

## 4. Deliberately absent from V0.1

| Not present | Reason |
| --- | --- |
| Companies, contacts, pipeline, follow-ups, sponsorships | V0.2 |
| CSV import and export, analytics export | V0.2 |
| Webhook receivers | Sync is polled (P-03) |
| Any endpoint that sends email | A-07, P-21 |
| A bespoke "dashboard" endpoint | Dashboards compose `summary`, `timeseries`, `targets/progress`, `awaiting`, and `attention`. A dashboard-shaped endpoint would couple the API to one screen layout before the design exists |
| Bulk message edits | Adding an alias already fixes the common bulk case |
| API keys or personal access tokens | No machine clients yet |
| Message deletion | History is preserved; use `unrelated` or the admin purge command |
