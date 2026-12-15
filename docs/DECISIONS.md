# Decisions

Last updated: 2026-12-12

This is the decision log. Every entry has one of three statuses:

- **Approved** — stated as a requirement in the original project brief. Follow it.
- **Proposed** — recommended during architecture planning and not yet confirmed by the
  chairs or maintainers. Coding agents treat proposed decisions as the working design.
  If a proposed decision is rejected, update this file and every document it references
  before changing code.
- **Open** — needs an answer from a human. Each one names what it blocks.

When a decision changes status, edit its entry in place and add a dated note. Do not
delete entries; mark them **Superseded** and point to the replacement.

---

## Approved

| ID | Decision |
| --- | --- |
| A-01 | Modular monolith in one Go codebase. The HTTP API and the sync worker share domain code and can run in one process or separately |
| A-02 | Backend: Go, PostgreSQL, pgx, sqlc, Goose migrations, `slog` logging |
| A-03 | Frontend: React, TypeScript in strict mode, Vite, Tailwind CSS, shadcn/ui, TanStack Query, Recharts, React Router, Lucide |
| A-04 | No microservices, Kubernetes, Kafka, Redis, RabbitMQ, or similar infrastructure without a concrete requirement |
| A-05 | Microsoft Outlook through Microsoft Graph is the first email provider, behind a provider abstraction |
| A-06 | Classification uses deterministic rules. No AI or LLM classification in the MVP |
| A-07 | The application never sends outreach email |
| A-08 | Authorization is enforced on the server. Roles: Lead, Chair, Administrator |
| A-09 | Response data is presented as observed, never as complete or guaranteed |
| A-10 | Message bodies and attachments are not stored unless later explicitly required and authorized |
| A-11 | OAuth credentials are encrypted at rest. No credentials, tokens, or production data in the repository. Tests and demos use synthetic data |
| A-12 | Timestamps are stored in UTC. Reporting periods use the campaign timezone. Weeks default to Monday through Sunday |
| A-13 | Organization, campaign, people, dates, and goals are configuration, never code constants |
| A-14 | Docker and Docker Compose, Railway as first deployment target, GitHub Actions, MIT license |
| A-15 | A new contributor can run a working local demo without access to a real mailbox |
| A-16 | Release order: V0.1 tracker, then V0.2 CRM, then V1.0 reusable platform |
| A-17 | No frontend implementation or visual design decisions until the frontend phase; design input is supplied separately |
| A-18 | Positive interest, confirmed sponsorships, and amounts always require human confirmation |

---

## Proposed

### Mailbox and Microsoft Graph

**P-01 — Use a dedicated, organization-owned tracking mailbox from the start.**
Do not connect a chair's personal university mailbox, even temporarily.
Reasons: Graph mail permissions are mailbox-wide and cannot be limited to a folder, so
connecting a personal mailbox gives a student-run app read access to all of that person's
university email. A dedicated mailbox also removes the handoff problem, makes "everything
in the Inbox is outreach traffic" true by construction (no fragile Outlook rule), and is
likely the only option that avoids university admin consent.
Alternative rejected: chair mailbox plus Outlook rule now, migrate later.
Depends on Q-01. Blocks Phase 3.

**P-02 — Request `Mail.ReadBasic` plus `offline_access`.**
`Mail.ReadBasic` is the documented least-privileged permission for message delta queries
and cannot read bodies or attachments, so a compromised deployment cannot leak
correspondence content. Unverified: whether `internetMessageHeaders` is readable under this
scope. The Phase 0 test settles it. If headers are unavailable, choose between `Mail.Read`
(headers available, body readable but never requested) and degraded threading and
auto-reply detection.

**P-03 — Sync by polling delta queries; no Graph change notifications.**
Webhooks need a public endpoint, a validation handshake, and subscription renewal at least
weekly. A five-minute poll is indistinguishable for this use.

**P-04 — Hand-written Graph REST client; no Microsoft Graph Go SDK and no MSAL.**
The app needs folder listing, message delta, and token exchange and refresh.
`golang.org/x/oauth2` plus `net/http` covers it. The generated SDK is very large and slows
builds for no benefit here.

**P-11 — One sync source is one folder feeding one campaign; messages are campaign-scoped.**
A new campaign gets a new folder or mailbox mapping. Avoids cross-campaign message sharing rules.

**P-12 — Deduplicate on the RFC 5322 `Message-ID`, falling back to a content hash.**
The hash covers sender, sent time, subject, and sorted recipients. Each sighting is kept as
a `message_sources` row so no information about where a copy was seen is lost.

**P-28 — Store the subject line; do not store body previews.**
The subject is needed for chair review and for recognizing auto-replies. See Q-08.

**P-29 — Messages removed from the tracked folder are retained.**
The source row is marked removed. A chair can mark the message `unrelated` if it should not count.

### Identity, access, tenancy

**P-05 — Sign-in through one configured OpenID Connect issuer per deployment, separate from the mailbox OAuth connection. *Approved 2026-12-12, with Google.***
Google is suggested for GDG USF: every member has a Google account, basic sign-in scopes
need no verification, and Google's issuer works with standard OIDC discovery. The mailbox
connection stays Microsoft. No password storage, no account linking, no second provider.
Q-03 was answered on 2026-12-12: Google, with each person's own Google account, which may
be a personal Gmail address. Leads keep sending outreach from their university Outlook
addresses, registered as sender aliases. Microsoft sign-in with university accounts was
rejected because the university may block it, it needs tenant-specific setup, and
Microsoft usually does not say whether an address is verified, which would disable the
invitation address check. Two accepted costs: someone who leaves must be deactivated by
an admin, since their Google account lives on; and changing provider later makes everyone
a new user who must be invited again. Setup is in SIGN_IN_SETUP.md.
Implemented with `coreos/go-oidc` and `golang.org/x/oauth2`, the two additions the
architecture planned for; tests run against a fake provider in `internal/auth/oidctest`.
Signing in creates a user with no memberships; only accepting an invitation grants
anything. A chair must therefore invite the address the person signs in with: when the
provider has verified a user's address, it has to match the invitation's.

**P-06 — Server-side sessions in PostgreSQL with an opaque cookie; the SPA is embedded in the Go binary and served from the same origin.**
Same origin means no CORS configuration at all. CSRF is handled by `SameSite=Lax` cookies
plus `net/http`'s `CrossOriginProtection` on state-changing requests. No JWTs in the
browser, no token refresh logic in the frontend.

**P-07 — One organization per deployment in V0.1.**
Other organizations reuse the project by deploying their own instance. The schema keeps an
`organizations` table and organization foreign keys so isolation is declared in the
database, but there is no organization sign-up, switcher, or cross-organization admin.

**P-08 — Organization-level `is_admin` flag plus campaign-level `chair` / `lead` role.**
Admins have chair access to all campaigns in their organization. The last active admin
cannot be removed. There is no separate "owner" concept; transferring ownership means
granting admin to a successor and revoking your own.
Two kinds of deactivation exist and behave differently. Deactivating someone in a campaign
removes that campaign only and leaves them signed in. Deactivating someone in the
organization removes everything and ends all their sessions. Neither deletes history, and
a campaign cannot reactivate someone the organization has deactivated.

**P-21 — The application sends no email at all in V0.1.**
Invitations are single-use links that the inviter copies and delivers. This removes a mail
provider dependency and keeps A-07 trivially true.
The token sits in the URL fragment (`/invite#token=…`), which browsers never send to a
server, so it cannot leak through access logs, proxy logs, or `Referer` headers. The
frontend reads it and posts it to the API in a request body. An invitation never
reactivates a deactivated member; reactivation is a separate, deliberate action.

**P-22 — Leads see their own data plus team totals without a per-lead breakdown.**
No leaderboard unless chairs ask for one. See Q-05.

**P-23 — "Internal" means known addresses and explicitly configured domains only.**
Member aliases, connected mailbox addresses, and domains an admin lists. The leads' own
email domain is never assumed internal, because university departments can be sponsors.

**P-26 — Bootstrap through a CLI command.**
`outreach-hq bootstrap` creates the organization and prints a one-time admin invitation
link. No environment variable grants admin based on an email claim.
While the organization has no active admin, running it again issues a fresh link and
cancels earlier ones, which covers an expired first link and recovery after the only admin
is deactivated. Once an active admin exists it refuses.

### Data model and analytics

**P-13 — Initial versus follow-up is decided by campaign-wide first contact per address.**
An outbound message is `initial_outreach` if it is the earliest outbound message in the
campaign for at least one of its contact addresses. Otherwise it is `follow_up`, or
`outbound_reply` if a recipient has already responded.

**P-14 — Targets count `initial_outreach` messages per member per week. No follow-up target and no separately stored team target in V0.1.**
The team target is the sum of active members' effective targets. See Q-06.

**P-15 — Target precedence: single-week rows beat standing rows; within each, a member-specific row beats the campaign default.**
So a break week set for the whole campaign applies to everyone, including members with a
standing override. Details in DATABASE.md §5.

**P-16 — V0.1 has no company or contact tables.**
A contact is a contact address. "Recipient domains" is offered as a labelled proxy.
V0.2 adds the real model and backfills contacts from recipients.

**P-17 — Response rates are cohort-based, split into observed and reported, and carry a maturity flag.**
Definitions in PROJECT_SPEC.md §7.

**P-18 — Cut from V0.1:** positive response rate; bounce rate as a headline metric;
follow-up targets; stored team target; configurable week start; analytics export;
administrative notes; multiple login providers; companies, contacts, pipeline, follow-ups.

**P-19 — Classification is a pure function re-run over the whole campaign whenever inputs change.**
Manual overrides are inputs and are never overwritten. At this data size a full recompute
takes milliseconds and removes every incremental-update bug.

**P-20 — Analytics are computed on read with SQL. No rollup tables, materialized views, or caches.**

**P-25 — UUID primary keys; `text` with `CHECK` constraints for enumerations; lowercase-normalized `text` for email addresses.**
No PostgreSQL enum types (painful to migrate) and no `citext` extension.

### Tooling and process

**P-09 — Spec-first OpenAPI.**
`api/openapi.yaml` is the source of truth. `oapi-codegen` generates the chi server
interface and Go types; `openapi-typescript` with `openapi-fetch` generates the frontend
client. CI fails when generated code is stale.
The server implements the generated strict interface, so an operation in the contract
without a handler does not compile. The contract grows with each slice instead of being
written in full up front. The generated code checks types but not schema constraints
(lengths, ranges, cross-field rules), so those are validated in the domain services, which
return a validation error the handler turns into a 422 naming each field. No
schema-validation middleware is used.

**P-10 — Keep chi. Defer TanStack Table, React Hook Form, and Zod until the first screen that needs them.**
chi earns its place through route groups with per-group middleware, which is how
authorization is applied. The three frontend libraries are reasonable and pair with
shadcn/ui, but are added with their first real use, not at scaffold time. Zod is for form
input only; response types come from the OpenAPI spec.

**P-24 — Scheduling uses lease columns on `sync_sources` with `FOR UPDATE SKIP LOCKED`.**
Safe for one process or several. No job queue library.

**P-27 — Tooling: Makefile, npm, golangci-lint, gitleaks in CI; integration tests run against a real PostgreSQL, never a mocked database.**
Code generators (sqlc, oapi-codegen), the linter (golangci-lint), and the secret scanner
(gitleaks) are pinned by version in the Makefile and run with `go run`, so they add
nothing to `go.mod` and need no installation. `make generate-check` fails when generated
code is stale. CI runs the same Makefile targets a developer runs, so the two cannot
drift apart. GitHub Actions are pinned by commit and Dependabot proposes updates.

**P-30 — Target dates.**
Tracking mailbox collecting mail by 2026-12-16. Phase 0 complete by 2026-12-18. V0.1 live
in the first half of January 2027. These depend on Q-16.

---

## Open questions

Ordered by urgency.

| ID | Question | Why it matters | Blocks |
| --- | --- | --- | --- |
| Q-01 | Who creates the tracking mailbox, and of what kind: a university-issued organization mailbox, or an organization-owned outlook.com account? Will leads CC it in addition to both chairs, or in place of them? | Determines whether university admin consent is needed and where credentials live. Every day without it is outreach that has to be reported manually later | Phase 0, Phase 3 |
| Q-16 | Who is building this, and how many hours per week are available through January? | Sets whether the proposed dates are realistic | Schedule |
| Q-11 | When did HackUSF 2027 outreach start, and where are the existing CC'd emails? Is there an existing tracker or spreadsheet? | Sets the campaign start date and whether a backlog can be imported by moving mail into the tracking mailbox | Phase 3 |
| Q-04 | Which addresses do leads send outreach from: university accounts, personal Gmail, a shared GDG address? | Each must be registered as an alias or its mail is unattributed | Phase 2 testing, launch |
| Q-03 | ~~Which identity provider for sign-in: Google (suggested) or Microsoft with university accounts?~~ | **Resolved 2026-12-12: Google.** See P-05 | — |
| Q-02 | Only if P-01 is rejected: does university IT policy allow a third-party app to read a student's university mailbox, and will IT grant admin consent? | Likely a hard stop for the chair-mailbox approach | Phase 3 |
| Q-08 | Is storing subject lines acceptable? Have leads been told that CC'd emails are processed by a tool that reports on their activity? Google's sign-in screen for the first deployment links to a privacy policy and terms of service that do not exist yet; a real notice is needed before leads are invited | Privacy expectations of volunteers and sponsors | Launch |
| Q-05 | May leads see team totals? A leaderboard? Who contacted a given address? | Drives lead-facing API scoping | Phase 4 |
| Q-06 | Should targets count messages or new contacts? Do chairs still want a follow-up target? | Changes one definition and possibly one column | Phase 4 |
| Q-07 | Do chairs do outreach themselves and carry targets? | Whether the default target applies to chairs | Phase 4 |
| Q-10 | When does the repository move to an organization-owned GitHub account? ~~Who is the MIT copyright holder?~~ | **Copyright holder resolved 2026-12-12: "GDG on Campus USF contributors"**, as in `LICENSE`. The repository is still under a personal account. The Go module path follows the repository URL, so a transfer also means a find-and-replace of the module path | Launch |
| Q-12 | Who owns the hosting account, billing, and domain in the long run? | **Partly resolved 2026-12-12:** the first deployment goes into the current maintainer's personal Railway Hobby account. That gets the campaign running, but it does not outlive current leadership. Moving the project to an account the organization owns is a handoff item | Handoff |
| Q-15 | Where do database backups go, and who can read them? | Backups contain contact PII | Phase 6 |
| Q-09 | How long is data kept after a campaign? Who handles a sponsor's request to delete their details? | Retention and deletion tooling | V0.2 |
| Q-17 | Defaults for the cohort maturity window (suggested 14 days) and follow-up interval (V0.2) | Tunable configuration | Phase 4 |
| Q-13 | What does the "Closed" pipeline stage mean relative to "Declined" and "Confirmed"? | Pipeline model | V0.2 |
| Q-14 | Does in-kind sponsorship count toward the cash fundraising target, and how is it valued? | Fundraising analytics | V0.2 |

---

## Change log

| Date | Change |
| --- | --- |
| 2026-12-12 | Initial log created during architecture planning. Approved entries taken from the project brief; proposed entries and open questions from the requirements analysis |
| 2026-12-12 | Q-03 resolved: sign-in uses Google with each person's own Google account. P-05 approved |
| 2026-12-12 | Q-10: MIT copyright holder is "GDG on Campus USF contributors". Q-12: first deployment in the maintainer's personal Railway Hobby account; organization ownership deferred to handoff |
| 2026-12-14 | First deployment is live on Railway and Phase 1 is done: the first admin was created with `bootstrap` and signed in through Google. The Google OAuth client lives in a personal Google Cloud project, which joins the Railway project on the Q-12 handoff list. Q-08 now also covers the missing privacy notice that Google's sign-in screen links to |
