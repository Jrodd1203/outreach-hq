# Implementation Plan

Last updated: 2026-12-12 · Status: Phase 0 not started

How V0.1 gets built, in what order, and how each phase is judged complete. Decision
references resolve in [DECISIONS.md](DECISIONS.md).

Update the status table in §2 as phases start and finish. A phase is complete only when
every acceptance criterion passes; record anything skipped, with the reason, in the notes column.

---

## 1. Schedule reality

The event is 2027-02-20. Outreach that can still produce sponsors happens roughly between
now and the end of January. Three consequences drive the ordering below.

1. **Start collecting mail now, before any code exists.** Create the tracking mailbox,
   have leads CC it, and move the existing CC'd backlog into it. The initial import will
   pick all of it up whenever V0.1 ships. This needs a decision (Q-01), not a developer.
2. **Prove Graph access before building on it.** Phase 0 takes hours and can invalidate
   the mailbox approach. Nothing in Phase 3 starts until it passes.
3. **Backend phases do not wait for the frontend design.** The API contract is written
   first so frontend work can begin against seeded demo data as soon as design input arrives.

Proposed targets (P-30, subject to Q-16): mailbox collecting by 2026-12-16, Phase 0 done
by 2026-12-18, V0.1 deployed in the first half of January 2027.

If V0.1 slips past mid-January, cut the frontend to the lead dashboard, the chair
dashboard, the review queue, and settings, and ship. Analytics on imported history are
still useful for the final weeks and for the post-event handoff.

## 2. Status

| Phase | Title | Status | Notes |
| --- | --- | --- | --- |
| 0 | Graph feasibility and blocking decisions | Not started | |
| 1 | Foundation: scaffold, identity, access | Done 2026-12-14 | Done: Go module, config, HTTP server with `/healthz` and `/readyz`, Makefile, Compose PostgreSQL, `.env.example`, database pool, Goose migrations with the `migrate` command, migrations 00001 (identity and tenancy) and 00002 (campaigns, members, invitations, aliases, audit log), sqlc with user and session queries, OpenAPI contract with generated server code and RFC 9457 error responses, `internal/auth` (sessions, dev login, profile), session cookie with cross-origin request protection, `GET /api/v1/me`, logout, development-only dev login, route-walk test that every route needs a session unless listed, audit writer, invitation lookup and acceptance (logic and endpoints), `bootstrap` command, route policy table with fail-closed authorization and the route-by-role matrix test, campaign create, list and get, campaign invitations (create, list, revoke), campaign members (list, change role, deactivate, reactivate), sender aliases (add, remove), organization member management (admin flag, deactivation that ends sessions, last-admin rule), admin invitations (create, list, revoke), organization settings, campaign settings update, audit log endpoints with cursor pagination, sign-in through an OpenID Connect provider (`/auth/login`, `/auth/callback`, verified-address check on invitation acceptance), tested against a fake provider, with a Google setup guide (SIGN_IN_SETUP.md). container image (Dockerfile, `start` command), CI workflow (lint, tests against PostgreSQL, stale-generated-code check, secret scan, image build) and Dependabot. `LICENSE`. First deployment on Railway, where the first admin was created with `bootstrap` and signed in through Google by hand |
| 2 | Ingestion pipeline on the fake provider | In progress | Done: provider interface and message types (`internal/mail`), fake provider that replays a scripted mailbox (`internal/mail/fake`), migration 00004 (mailbox connections, sync sources, messages, recipients, sources), ingest (`internal/ingest`: normalize, deduplicate, record sources, thread, all per page in one transaction), classification rules as a pure function (`internal/classify`), reclassification of a campaign's stored messages (`ingest.Service.Reclassify`). Remaining: running reclassification when an alias or internal domain changes; sync loop; token encryption; endpoints; synthetic dataset and seed |
| 3 | Microsoft Graph provider | Blocked on Phase 0 | |
| 4 | Targets, analytics, corrections | Not started | |
| 5 | Frontend | Blocked on design input (A-17) | |
| 6 | Deployment, documentation, hardening | Not started | |

Dependencies:

```
Phase 0 ──────────────────────────────> Phase 3 ──┐
Phase 1 ──> Phase 2 ──> Phase 4 ──────────────────┼──> Phase 6
               └──────> Phase 5 (needs design) ───┘
```

Phases 2 and 3 can run in parallel once the provider interface exists. Phase 5 can start
when `api/openapi.yaml` covers the screens being built and `make demo` serves seeded data.

## 3. Phase 0 — Graph feasibility and blocking decisions

**Goal:** know, with evidence, that the application can read the metadata it needs from
the intended mailbox, with the intended permission, without anyone's approval that the
team cannot get.

### 3.1 Decisions needed first

Q-01 (which mailbox) and Q-16 (who builds). Q-03 (sign-in provider) is resolved: Google. Q-04 and Q-11 should be
answered during this phase.

### 3.2 The smallest test

Two steps. The first needs no code.

**Step A — Graph Explorer, about ten minutes.**
Sign in to Microsoft Graph Explorer as the intended tracking mailbox account. Consent to
`Mail.ReadBasic` when prompted. Run:

```
GET https://graph.microsoft.com/v1.0/me/mailFolders
GET https://graph.microsoft.com/v1.0/me/mailFolders/inbox/messages/delta
    ?$select=internetMessageId,conversationId,subject,from,toRecipients,ccRecipients,sentDateTime
```

If consent is refused or needs an administrator, that account type is blocked for
self-service use. Try the alternative mailbox type before writing anything.

Graph Explorer is Microsoft's own application, so passing Step A does not prove that
*our* application registration will be allowed. That is what Step B checks.

**Step B — a throwaway script with our own app registration, about two hours.**
Register an application in the Microsoft Entra admin center (multitenant plus personal
accounts, a `http://localhost` redirect URI, a client secret). Write a single-file Go
program under `tools/graphspike/` that:

1. Runs the authorization code flow with PKCE against a localhost callback, requesting
   `offline_access Mail.ReadBasic`.
2. Lists mail folders and prints IDs and names.
3. Runs a delta query on the chosen folder with the full `$select` list from
   ARCHITECTURE.md §5.2, including `internetMessageHeaders`, and the
   `Prefer: IdType="ImmutableId"` header. Follows `nextLink` until it gets a `deltaLink`.
4. Waits for Enter, then calls the `deltaLink` and prints what changed.
5. Uses the refresh token to get a new access token and repeats one call.

Run it with these manual actions between steps 3 and 4: send a new email from a second
account CC'ing the tracking mailbox; reply-all to it from a third account; move one
message out of the folder.

### 3.3 Questions the test must answer

| # | Question | Pass |
| --- | --- | --- |
| F1 | Can the tracking account consent to our app for `Mail.ReadBasic` and `offline_access` without an administrator? | Consent screen completes |
| F2 | Does folder listing work and can we identify the target folder? | Folder ID printed |
| F3 | Does the delta query return `internetMessageId`, `conversationId`, `from`, `toRecipients`, `ccRecipients`, `sentDateTime`, `subject`? | All present |
| F4 | Are `internetMessageHeaders` returned under `Mail.ReadBasic`, and do they include `In-Reply-To`, `References`, and `Auto-Submitted` when applicable? | Present. If not, repeat with `Mail.Read` and record both results |
| F5 | Does the second delta call return only the new message, the reply, and an `@removed` entry for the moved one? | Exactly those |
| F6 | Is `From` on the CC'd copy the lead's address, and are all original recipients listed? | Yes |
| F7 | Does the same email CC'd to two mailboxes carry the same `internetMessageId` in both? | Identical |
| F8 | Does the refresh token yield a new access token, and a new refresh token? | Yes. Re-check the next day |
| F9 | Does the reply-all carry the tracking address in `Cc`, and the same `conversationId` as the original? | Yes |

### 3.4 Outcomes

| Result | Action |
| --- | --- |
| All pass | Confirm P-01 and P-02. Phase 3 proceeds as designed |
| F1 fails on a university account | Use an organization-owned personal Microsoft account, or request admin consent from university IT. Decide based on how long IT takes |
| F4 fails under `Mail.ReadBasic` only | Choose: request `Mail.Read` and still never fetch bodies, or keep `Mail.ReadBasic` and accept provider-thread-only correlation and subject-only auto-reply detection. Record in DECISIONS.md |
| F7 fails | Fall back to the content-hash dedupe key for cross-mailbox copies; note the reduced reliability |
| Graph is unusable for every account type available | Stop Phase 3. Options to evaluate: a Google mailbox with a Gmail provider, or manual `.eml` upload. Either is a new decision |

### 3.5 Acceptance criteria

- [ ] A results table for F1–F9 is committed as `docs/GRAPH_FEASIBILITY.md`, with the account type tested and the date.
- [ ] Two or three Graph responses are saved under `testdata/msgraph/` **with every address, name, subject, and ID replaced by synthetic values**. These become the Phase 3 client fixtures.
- [ ] P-01 and P-02 are updated in DECISIONS.md to Approved or replaced.
- [ ] The spike program is deleted or clearly marked as throwaway. It is not the start of the production client.
- [ ] No token, secret, or real address appears in the commit.

## 4. Phase 1 — Foundation

**Goal:** a running, tested skeleton where a person can sign in, be invited, and hold a role.

Scope:

- Go module, `cmd/outreach-hq` with `serve`, `migrate`, `bootstrap`, `seed` subcommands; `internal/config`.
- `Makefile`, `docker-compose.yml` (PostgreSQL and the app), `Dockerfile`, `.env.example`.
- `api/openapi.yaml` for §3.1–3.4 and §3.10 of API.md; code generation wired into `make generate`.
- Migrations for identity, tenancy, campaigns, members, invitations, aliases, sessions, audit log.
- OIDC sign-in, dev login, sessions, logout.
- Authorization middleware and the route × actor matrix test.
- Organization bootstrap, campaigns, invitations, members, aliases, audit writer.
- CI: lint, tests against a PostgreSQL service container, generated-code drift check, gitleaks, container build.
- `LICENSE` (copyright holder needs Q-10), and a README with real quick-start steps.

Acceptance criteria:

- [x] Migrations apply cleanly to an empty PostgreSQL and match DATABASE.md; tests confirm the database rejects a cross-organization campaign membership and an update or delete on `audit_logs`. (The duplicate-default-target check moves to Phase 4, where the targets table is created.)
- [x] `make dev` on a fresh clone starts PostgreSQL and the app with no manual steps beyond copying `.env.example`.
- [x] `outreach-hq bootstrap` creates an organization and prints a working one-time admin link.
- [x] An admin can create a campaign and invite a chair; the chair can invite a lead; each can sign in (dev login locally, OIDC against a real provider tested once by hand). *The flow is covered by automated tests. The sign-in by hand was done on 2026-12-14 against Google on the first deployment: the first admin signed in and accepted the bootstrap invitation, which requires the verified address to match.*
- [x] An invitation cannot be used twice, after expiry, or after revocation.
- [x] A deactivated member's next request returns 401 and their sessions are gone. (This is organization-level deactivation. Campaign-level deactivation returns 404 for that campaign and leaves the session.)
- [x] The last active admin cannot be demoted or deactivated.
- [x] The authorization matrix test covers every registered route and fails when a route has no declared policy.
- [x] A lead of campaign A receives 404 for every route under campaign B.
- [x] Every mutating action in this phase writes an audit row, verified by tests. (`TestEveryChangeMadeThroughTheAPIIsAudited` makes one of each kind of change and fails if any is missing from the log, or if the log holds an action the test does not list.)
- [x] CI is green, and fails if generated code is stale or a secret-like string is committed. (First run on `24fef76` passed on GitHub. The stale-code check and the scanner were each shown to fail when they should, locally, with a changed query and a planted token.)
- [x] No frontend code exists yet beyond a placeholder page served at `/`. (There is no placeholder either: `/` returns 404 until Phase 5.)

## 5. Phase 2 — Ingestion pipeline on the fake provider

**Goal:** the complete path from provider page to classified, attributed, deduplicated
messages, proven without touching Microsoft.

Scope:

- `mail` interface and types; `mail/fake` reading fixtures.
- Migrations for mailbox connections, sync sources, messages, recipients, sources.
- `ingest`: normalize, dedupe, source recording, threading.
- `classify`: all rules in ARCHITECTURE.md §6.2 and the whole-campaign recompute.
- `sync`: worker loop, leasing, backoff, health derivation.
- `crypto`: token encryption with key ID.
- Messages, threads, and sync-source read endpoints; message override endpoint.
- Synthetic dataset: one campaign, about eight members, several weeks of mail covering
  every classification and every review reason; the `seed` command.

Acceptance criteria:

- [ ] `make demo` produces a populated campaign from fixtures with no network access.
- [x] Syncing the same fixture pages twice yields identical row counts.
- [x] One message delivered through two sync sources is one `email_messages` row with two `message_sources` rows.
- [x] A message with no `Message-ID` is deduplicated by content hash.
- [x] Importing fixtures in reverse chronological order yields the same classifications as chronological order. (Tested against the database, reclassifying after each late-arriving message.)
- [x] Each rule in the classification table has at least one passing table test, including rule 10 (unregistered alias) and rule 11 (unmatched inbound).
- [ ] Adding an alias reclassifies earlier unattributed messages from that address; removing it leaves their attribution intact. *Both hold whenever reclassification runs, and are tested. Still to do: run it when an alias changes through the API.*
- [x] A manual classification or attribution survives a recompute.
- [x] A removed message keeps its row and gets `removed_at` on its source.
- [ ] Killing the process mid-round and restarting loses and duplicates nothing.
- [ ] Two worker instances against one database never process the same source concurrently.
- [ ] A lead's message list contains only messages attributed to them; a chair sees all.
- [ ] Captured log output from a full sync contains no address or subject from the fixtures.

## 6. Phase 3 — Microsoft Graph provider

**Blocked until Phase 0 passes.**

**Goal:** the same pipeline fed by a real mailbox.

Scope:

- `mail/msgraph`: OAuth authorize and exchange with PKCE, token refresh and rotation,
  folder listing, delta paging, header parsing, removals, throttling, cursor reset.
- Mailbox connection endpoints and callback; sync source management endpoints.
- `needs_reauth` handling end to end.
- `docs/GRAPH_SETUP.md`: registering the application, redirect URIs, scopes, connecting the mailbox, reconnecting.

Acceptance criteria:

- [ ] Client tests pass against an `httptest` server replaying the Phase 0 fixtures: multi-page delta, `@removed`, 429 with `Retry-After`, 410 cursor reset, token refresh with a rotated refresh token.
- [ ] An admin can connect the real tracking mailbox, choose a folder, and see the historical import complete.
- [ ] A new CC'd email appears in the app within two sync intervals.
- [ ] The refresh token is stored encrypted; the database contains no plaintext token; no token appears in logs.
- [ ] Revoking the app's access in the Microsoft account turns the connection to `needs_reauth` within one sync interval, and reconnecting resumes from the stored cursor.
- [ ] Disconnecting deletes the token and keeps all messages.
- [ ] Only the scopes decided in Phase 0 are requested.
- [ ] A contributor with no Microsoft credentials can still run every test and the demo.

## 7. Phase 4 — Targets, analytics, corrections

**Goal:** every number in PROJECT_SPEC.md §7 available through the API, and the data
correction loop closed.

Needs answers to Q-05, Q-06, Q-07, and Q-17 or proceeds with the proposed defaults.

Scope:

- Migrations for weekly targets and correction requests.
- `targets`: rules, resolution, progress, history.
- `analytics`: period resolution, summary, time series, per-member breakdown, cohort, awaiting, attention.
- `corrections`: create, approve, reject, apply.
- `docs/METRICS.md` generated from or kept identical to PROJECT_SPEC.md §7, linked from the UI later.

Acceptance criteria:

- [ ] For the fixture campaign, every metric matches a hand-computed expected value checked into the test.
- [ ] Period resolution is correct for all eight ranges, including a week containing a daylight-saving change and a `today` that straddles UTC midnight.
- [ ] `compare=previous_period` on an in-progress period compares equal elapsed spans.
- [ ] Auto-responses and bounces never increase any response metric.
- [ ] Observed and reported responses are separate in every response; no field is named `response_rate`.
- [ ] A cohort ending inside the maturity window is returned with `mature: false`.
- [ ] Target resolution follows all five precedence steps, with a test for the break-week case.
- [ ] Changing a standing target today leaves last week's resolved target unchanged.
- [ ] A lead requesting another member's analytics or progress gets 403; `scope=team` returns totals with no per-member data.
- [ ] Approving each of the four correction kinds produces the documented effect and an audit row; rejecting changes nothing but the request.
- [ ] Approving a `missing_response` moves the contact from awaiting to responded and appears under `reported`, not `observed`.
- [ ] The slowest analytics query on the fixture campaign scaled to 20,000 messages runs in under 200 ms on a developer laptop.

## 8. Phase 5 — Frontend

**Blocked until design input is supplied** (references, typography, styling preferences).
Do not make visual design decisions before then (A-17).

Functional scope for V0.1, in build order:

1. App shell: sign-in, invitation acceptance, campaign switcher, role-specific navigation.
2. Lead dashboard: personal summary, current target and progress, awaiting responses, recent activity.
3. Chair dashboard: team summary, per-member table, team target progress, attention items.
4. Outreach activity: message list with filters and date range; thread view.
5. Review queue and corrections: chair review, lead submission forms.
6. Weekly targets: rule editing and history.
7. Team management: members, invitations, aliases.
8. Settings: campaign settings, sync status; admin mailbox connection and folder selection.

Acceptance criteria:

- [ ] All server state goes through the generated client and TanStack Query; no hand-written response types.
- [ ] Date range, filters, and selected member live in the URL and survive reload.
- [ ] Every response metric on screen is labelled observed or reported, and the `caveats` from the API are visible near the numbers they qualify.
- [ ] Each metric label links to or shows its definition.
- [ ] Navigation hides what a role cannot use, and a direct URL to a forbidden screen shows a not-authorized state based on the API's answer.
- [ ] Keyboard-operable throughout; form fields labelled; usable at phone width.
- [ ] TypeScript strict mode with no `any` in application code; lint and type-check in CI.
- [ ] A Playwright smoke test signs in as a seeded lead and a seeded chair and loads each dashboard.

## 9. Phase 6 — Deployment, documentation, hardening

Needs answers to Q-10, Q-12, and Q-15.

Scope:

- Railway deployment from the Dockerfile; production configuration; migrations on release.
- `docs/DEPLOYMENT.md`, including backup and restore, tested once by actually restoring.
- `docs/HANDOFF.md`: the leadership transition checklist.
- `SECURITY.md`, `CONTRIBUTING.md`.
- A security pass against the threat table in ARCHITECTURE.md §9.3.
- `purge-campaign` command and the documented address-erasure procedure.

Acceptance criteria:

- [ ] Production runs with real sign-in and the real tracking mailbox, on an account the organization owns.
- [ ] A backup has been restored into a scratch database and the app started against it.
- [ ] The handoff checklist has been walked through by someone who did not write it.
- [ ] Each row of the threat table has a named test, configuration, or documented procedure.
- [ ] The repository contains no production data, and its history has been scanned for secrets.
- [ ] The repository lives under an organization account.
- [ ] Leads have been told what the tool collects and shows.

## 10. After V0.1

Planned at the time, not now. Order of work when V0.2 starts:

1. Contacts and companies, backfilled from recipients; contact-level views.
2. Company assignment and duplicate-outreach warnings.
3. Pipeline stages with human confirmation; sponsorships; fundraising progress.
4. Follow-up tasks.
5. CSV import and export.

Each V0.2 item gets its own section here, with acceptance criteria, before work begins.
V1.0 items are listed in PROJECT_SPEC.md §6 and are not yet planned in detail.

## 11. Top risks

| Risk | Likelihood | Effect | Response |
| --- | --- | --- | --- |
| Consent to read the mailbox is blocked | Medium for a university account, low for an organization-owned personal account | Phase 3 cannot proceed as designed | Phase 0 first; alternatives in §3.4 |
| V0.1 ships too late to matter for this campaign | Medium | Reduced value this cycle | Collect mail now; cut order in §1; the data and tool still serve the next team |
| Leads forget the CC or use unregistered addresses | High | Undercounted outreach | Correction requests, review reason for unregistered senders, alias collection at onboarding (Q-04) |
| Response numbers are misread as complete | Medium | Wrong conclusions about leads or sponsors | Naming, caveats, and maturity flag built into the API |
| Sole maintainer leaves | Medium | Project stalls | Small dependency set, these documents, the handoff guide |
