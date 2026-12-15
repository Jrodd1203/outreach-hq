# Project Specification

Last updated: 2026-12-12 · Status: planning complete, no application code yet

This document states what the platform must do, release by release, and records the
requirements analysis that shaped the scope. It is the entry point for anyone (human or
agent) joining the project. Companion documents:

| Document | Answers |
| --- | --- |
| [ARCHITECTURE.md](ARCHITECTURE.md) | How the system is built, stack evaluation, security model |
| [DATABASE.md](DATABASE.md) | The V0.1 PostgreSQL schema |
| [API.md](API.md) | The V0.1 HTTP API surface |
| [IMPLEMENTATION_PLAN.md](IMPLEMENTATION_PLAN.md) | Phases, acceptance criteria, the Graph feasibility test |
| [DECISIONS.md](DECISIONS.md) | Approved decisions, proposed decisions, open questions |

Decision references look like `A-05` (approved), `P-13` (proposed), `Q-01` (open question) and
resolve in DECISIONS.md.

---

## 1. Purpose

An open-source, lightweight outreach operations platform for student organizations. It
tracks sponsorship outreach automatically by reading the email copies that outreach leads
already CC to their chairs, then turns that into per-lead and team analytics, weekly
targets, and (later) a small sponsorship CRM.

It is **not** an enterprise CRM, a mail client, or an email-sending tool.

### First deployment

| Setting | Initial value (configuration, never a code constant) |
| --- | --- |
| Organization | GDG on Campus, University of South Florida |
| Campaign | HackUSF 2027 |
| Event dates | 2027-02-20 to 2027-02-21 |
| Fundraising target | $20,000 |
| Team | 2 outreach chairs, about 6 outreach leads |
| Timezone | America/New_York |

### Users

- **Lead** — contacts sponsors, follows up, wants to see their own numbers and targets.
- **Chair** — runs a campaign: manages leads, sets targets, reviews data quality, watches team performance.
- **Administrator** — owns the organization's deployment: mailbox connection, admin rights, leadership handoff.

## 2. Goals and non-goals

Goals, in priority order:

1. Track outreach from email automatically; leads do not log emails by hand.
2. Show honest individual and team analytics with documented definitions.
3. Support weekly outreach targets and attainment.
4. Let chairs manage the team and correct the data.
5. Survive leadership transitions: nothing is tied to a specific person's account.
6. Stay cheap to run and easy for student developers to maintain.

Non-goals for every release currently planned:

- Sending email of any kind on behalf of users (A-07).
- AI/LLM classification, predictive models, relationship graphs (A-06).
- Storing message bodies or attachments (A-10).
- Multi-tenant SaaS hosting. Each organization runs its own deployment (P-07).
- Real-time sync. A few minutes of delay is acceptable (P-03).

## 3. Two constraints that shape everything

### 3.1 The calendar

Today is 2026-12-12. HackUSF 2027 is exactly ten weeks away, and sponsor commitments have
to land well before the event. The realistic window in which this tool can influence
HackUSF 2027 outreach closes around the end of January.

Consequences:

- **V0.1 must be small enough to be live in early January**, or it will not matter for this
  campaign. Section 8 lists what was cut to make that possible.
- **Data collection does not have to wait for software.** Historical import means any email
  that reaches the tracking mailbox today is counted whenever V0.1 ships. Creating the
  tracking mailbox and having leads CC it is the most time-sensitive action in the whole
  project and needs no code (Q-01).
- V0.2 (CRM, pipeline, follow-ups) will most likely arrive too late for HackUSF 2027.
  Whatever the team uses today for pipeline tracking should stay in use this cycle.

### 3.2 What CC-based tracking can and cannot see

The whole product rests on copies of emails arriving in a tracked mailbox. That gives
reliable visibility into outbound activity and only partial visibility into everything else.

| Event | Visible to the platform? |
| --- | --- |
| Lead sends outreach and CCs the tracking address | Yes |
| Lead forgets the CC | No. Fixed by a correction request |
| Sponsor replies with reply-all | Yes |
| Sponsor replies only to the lead | No. Lead reports it manually |
| Lead continues the thread and keeps the CC | Yes |
| Bounce / non-delivery report for a lead's email | **No.** Bounces go to the sender only |
| Out-of-office auto-reply | **Usually no.** Auto-replies go to the sender only |
| Phone, LinkedIn, in-person contact | No |

Two requirements from the brief are affected:

- "Delivery failures" cannot be a trustworthy automatic metric. The classifier still
  recognizes bounces and auto-replies so that the few that do arrive are never counted as
  human responses, but bounce counts are shown as "observed or reported", not as a rate (P-18).
- Every response number is a lower bound. The product never shows an unqualified
  "response rate" (A-09, P-17).

## 4. Glossary

| Term | Meaning |
| --- | --- |
| Tracking mailbox | The mailbox whose folder the platform reads. Recommended: a dedicated, organization-owned mailbox (P-01) |
| Sync source | One folder of one connected mailbox, feeding one campaign |
| Member | A user with a role in a campaign (chair or lead) |
| Alias | A sender address registered to a member. Attribution works by matching `From` to aliases |
| Internal address | A member alias, a connected mailbox address, or an address on an explicitly configured internal domain. Never inferred from the leads' email domain, because the university itself can be a sponsor (P-23) |
| Contact address | An external (non-internal) address that appears in `To` or `Cc` of an outbound message. V0.1's stand-in for a contact |
| First contact | The earliest outbound message in a campaign that includes a given contact address |
| Thread | Messages correlated as one conversation |
| Observed | Evidenced by a synced email |
| Reported | Attested by a lead through a correction request and approved by a chair |

## 5. Roles and permissions

Roles live at two levels (P-08): `admin` is an organization-level flag; `chair` and `lead`
are per-campaign roles. A person can be an admin and a chair at once (the two current
chairs will be). Admins have chair-level access to every campaign in their organization.

| Capability | Lead | Chair | Admin |
| --- | --- | --- | --- |
| Own outreach activity, analytics, targets | Yes | Yes | Yes |
| Team totals without a per-lead breakdown (P-22) | Yes | Yes | Yes |
| Other members' activity and analytics | No | Yes | Yes |
| Submit correction requests for own records | Yes | Yes | Yes |
| Review corrections; reclassify and reattribute messages | No | Yes | Yes |
| Invite, deactivate, reactivate members; manage aliases | No | Yes | Yes |
| Set targets; edit campaign settings | No | Yes | Yes |
| View sync status | No | Yes | Yes |
| Connect mailboxes, choose folders, create campaigns | No | No | Yes |
| Grant and revoke admin; view organization audit log | No | No | Yes |

All of this is enforced on the server (A-08). The API authorization matrix is in API.md.

## 6. Requirements by release

### V0.1 — Functional outreach tracker (the immediate priority)

**Identity and access**

- R1.1 Sign in through an external OpenID Connect provider (P-05). The app stores no passwords.
- R1.2 Access is by invitation only. Invitations are single-use links that a chair or admin copies and sends themselves; the app sends no email (P-21).
- R1.3 Organization admin flag plus per-campaign chair/lead roles, enforced server-side on every request.
- R1.4 Deactivating a member blocks their access and stops their targets but preserves all history and attribution.
- R1.5 The last active admin cannot be removed or deactivated. Ownership transfer is "grant admin to the successor, then revoke your own".

**Email ingestion**

- R2.1 An admin connects a mailbox through Microsoft OAuth and maps one of its folders to a campaign.
- R2.2 Initial import of everything already in the folder, optionally limited to messages received after a chosen date.
- R2.3 Incremental sync by polling, at a configurable interval (default five minutes).
- R2.4 Metadata only: addresses, names, subject, timestamps, threading identifiers, and two derived header flags. No bodies, previews, or attachments.
- R2.5 Deduplication: one message appearing in several folders or mailboxes is stored once, with every sighting recorded.
- R2.6 Messages removed from the folder are kept and flagged, not deleted.
- R2.7 Sync health is visible to chairs: last success, last error, whether re-authorization is needed.
- R2.8 A fixture-backed fake provider lets anyone run a full local demo without a mailbox (A-15).

**Attribution and classification**

- R3.1 Outbound messages are attributed to members by matching `From` against registered aliases.
- R3.2 Deterministic, ordered rules classify each message as `initial_outreach`, `follow_up`, `outbound_reply`, `inbound_human`, `auto_response`, `bounce`, `internal`, `unrelated`, or `unclassified`. Rules are specified in ARCHITECTURE.md §6.
- R3.3 Anything the rules cannot place confidently is flagged for chair review with a reason.
- R3.4 Chairs can override classification and attribution. Overrides survive re-classification and are audited.
- R3.5 Classification is recomputed deterministically whenever its inputs change (new messages, new aliases, approved corrections).

**Corrections**

- R4.1 Leads can request: add a missing outreach email, add a missing response, reclassify a message, reattribute a message.
- R4.2 Chairs approve or reject with a note. Approval applies the change; both outcomes are audited.
- R4.3 Records created this way are marked `manual` and reported separately from observed data.

**Targets**

- R5.1 Chairs set a default weekly initial-outreach target, per-member overrides, and single-week exceptions (for example a break week).
- R5.2 Weeks run Monday to Sunday in the campaign timezone.
- R5.3 Only `initial_outreach` messages count toward targets (P-14).
- R5.4 Leads see their current target, progress, remaining count, and week-by-week history.
- R5.5 The team target is the sum of active members' effective targets.
- R5.6 Target changes are audited, and past weeks keep the target that applied to them.

**Analytics**

- R6.1 Time ranges: today, yesterday, this week, last week, last 7 days, last 30 days, entire campaign, custom. Resolved on the server in the campaign timezone.
- R6.2 Optional comparison with the previous equivalent period.
- R6.3 Metrics as defined in section 7, for one member or the whole team.
- R6.4 A chair dashboard and a lead dashboard, composed from the same analytics endpoints.

**Operations and open source**

- R7.1 One container runs API and worker together; the two can also run separately (A-01).
- R7.2 Audit log for administrative and data-correcting actions.
- R7.3 Repository deliverables: README, AGENTS.md, LICENSE, CONTRIBUTING, SECURITY, `.env.example`, Compose file, CI, synthetic demo data, and guides for Graph setup, deployment, and maintainer handoff.

### V0.2 — Outreach CRM (after V0.1 is in use)

- Company and contact directories, reusable across campaigns; contact addresses from V0.1 are backfilled into contacts.
- Campaign-specific company assignment and ownership.
- Duplicate-outreach warnings.
- Sponsorship pipeline with the stages from the brief; some transitions inferred from email, but interest, confirmation, and amounts always require a human.
- Cash and in-kind sponsorships; progress toward the fundraising target.
- Follow-up tasks: assignment, due dates, rescheduling, configurable intervals; none for declined, closed, or opted-out contacts.
- Positive response rate, company-level metrics, fundraising analytics.
- CSV import and export, analytics export.
- Administrative notes on members; explicit follow-up targets if chairs still want them (Q-06).

### V1.0 — Reusable platform (after HackUSF needs are met)

- Organization onboarding and leadership handoff workflows.
- Historical campaign management and archiving.
- Additional email providers.
- Discord integration.
- Public demo environment.
- Full contributor documentation.

## 7. Metric definitions

These definitions are normative. The API returns exactly these quantities under these
names, and the UI must label them with the same qualifiers.

**Common terms.** A period `P` is a half-open interval `[start, end)` computed in the
campaign timezone and converted to UTC. An *outbound message* is one classified
`initial_outreach`, `follow_up`, or `outbound_reply`. Its timestamp is `sent_at`. All metrics
can be scoped to one member (messages attributed to that member) or to the team.

### 7.1 Activity metrics — counted by when the event happened

| Metric | Definition |
| --- | --- |
| `outbound_total` | Outbound messages with `sent_at` in `P` |
| `initial_outreach` | Messages in `P` classified `initial_outreach`: the first contact for at least one contact address in the campaign. An address that wrote to the campaign first is not a new contact, so replying to it is not initial outreach |
| `follow_ups` | Messages in `P` classified `follow_up`: outbound, no new contact address, and no recipient has yet sent a human response |
| `outbound_replies` | Messages in `P` classified `outbound_reply`: outbound to a contact who has already responded |
| `contacts_reached` | Distinct contact addresses on outbound messages in `P` |
| `new_contacts` | Contact addresses whose first contact falls in `P` |
| `recipient_domains` | Distinct domains among `contacts_reached`, excluding common free-mail domains. A rough proxy only; company metrics arrive in V0.2 (P-16) |
| `responses_received` | Messages classified `inbound_human` with `sent_at` in `P`. Split into `observed` and `reported` |
| `bounces` | Messages classified `bounce` in `P`, observed or reported. A count, never a rate |

"First contact" is campaign-wide, not per member (P-13). If one lead emails an address that
another lead already contacted, the second email is a follow-up. This is deliberate: it
keeps targets from rewarding duplicate outreach.

### 7.2 Response cohort metrics — counted by when the outreach began

Activity counts answer "what happened this week". Response rates need a cohort, because a
reply this week usually answers outreach from an earlier week.

The cohort for `P` is the set of contact addresses whose first contact falls in `P`.

| Metric | Definition |
| --- | --- |
| `cohort_size` | Number of contact addresses in the cohort |
| `observed_responded` | Cohort addresses with at least one synced `inbound_human` message after first contact, as of now |
| `reported_responded` | Cohort addresses with no observed response but at least one approved reported response |
| `observed_contact_response_rate` | `observed_responded / cohort_size` |
| `known_contact_response_rate` | `(observed_responded + reported_responded) / cohort_size` |
| `time_to_first_response` | For responding cohort addresses: first response time minus first contact time. Reported as mean, median, and `n`, labelled "among contacts who responded" |
| `mature` | `false` when `end` is less than the maturity window (default 14 days) before now. Immature cohorts are still filling in; the UI must say so and must not draw trend arrows from them |

A response is credited to the member attributed on the most recent outbound message, sent
before the response, that either included the responder's address or sits in the same thread.

`auto_response`, `bounce`, `internal`, `unrelated`, and `unclassified` messages never count
as responses.

### 7.3 Snapshot metrics — current state, not period-based

| Metric | Definition |
| --- | --- |
| `awaiting_response` | Contact addresses with at least one outbound message, no human response, and no bounce. Bucketed by days since the latest outbound message. (The brief says "conversations awaiting responses"; V0.1 counts contact addresses, which is what a lead acts on.) |
| `needs_review` | Messages flagged for chair review |
| `pending_corrections` | Correction requests awaiting a decision |

### 7.4 Target metrics — per week

| Metric | Definition |
| --- | --- |
| `target` | The effective initial-outreach target for a member and week, by the precedence in DATABASE.md §5 |
| `attained` | `initial_outreach` messages attributed to the member with `sent_at` in that week |
| `attainment` | `attained / target`; null when the target is zero or unset |
| `remaining` | `max(0, target - attained)` |
| Team values | Sums over members who were active during that week |

### 7.5 Comparisons

The comparison period is the immediately preceding period of equal length. For a period
still in progress (today, this week), the comparison covers the same elapsed span of the
previous period, so a Wednesday is compared with last week through Wednesday, not with a
full week.

### 7.6 Deferred metrics

Positive response rate, company response rate, and all sponsorship metrics (interested,
meetings, negotiations, confirmed, declined, cash, in-kind, fundraising progress) depend on
the V0.2 company and pipeline model and on human confirmation. They are not in V0.1.

## 8. Requirements analysis

### 8.1 Contradictions

| # | Issue in the brief | Resolution |
| --- | --- | --- |
| C1 | V0.1 analytics ask for unique contacts, unique companies, and company response rate, but companies and contacts are V0.2 | V0.1 uses contact addresses and a clearly labelled domain proxy. Company metrics wait for V0.2 (P-16) |
| C2 | "Use least-privilege Graph permissions" versus reading one folder of a chair's university mailbox. Graph mail permissions cover the whole mailbox; they cannot be limited to a folder | Use a dedicated tracking mailbox from day one, so whole-mailbox scope exposes nothing else (P-01). Request `Mail.ReadBasic`, which cannot read bodies (P-02) |
| C3 | "Track delivery failures" and auto-responses versus CC tracking, where bounces and auto-replies go only to the sender | Classify them when seen, count them as observed or reported, never present a rate (P-18) |
| C4 | The dedicated mailbox is "eventual", but the platform "must not be tied to current chairs" | Same resolution as C2. Starting on a personal mailbox creates the migration and privacy problem the brief wants to avoid |
| C5 | Positive response rate is listed for V0.1, but positive interest "requires human confirmation" and AI is excluded | Moves to V0.2, where the pipeline stage records a human judgment |
| C6 | "Organization-owned GitHub repository" versus the current remote, which is a personal account | Open question Q-10. Transfer before the first public announcement |
| C7 | "Company reuse across campaigns" and "do not assume a shared domain means the same company" versus domain-based metrics | The V0.1 proxy is labelled as domains, not companies. V0.2 models companies explicitly and links domains as hints only |

### 8.2 Ambiguities resolved by proposal

| # | Ambiguity | Proposed reading |
| --- | --- | --- |
| U1 | What makes an email "initial" versus "follow-up" | Campaign-wide first contact per address (P-13) |
| U2 | Whether a lead's reply in an active conversation is a "follow-up" | No. It is `outbound_reply`, so follow-up counts mean nudges only |
| U3 | What a target counts | Initial outreach messages, not recipients and not follow-ups (P-14, Q-06) |
| U4 | "Team-wide target" as a separate number or a sum | Sum of individual effective targets (P-14) |
| U5 | How Administrator relates to Chair | Org-level flag versus campaign role (P-08) |
| U6 | Multi-organization: one shared service or one deployment each | One organization per deployment; schema keeps the organization boundary (P-07) |
| U7 | What leads may see about the team | Team totals only, no per-lead breakdown (P-22, Q-05) |
| U8 | What "internal" means when leads use university addresses | Explicit addresses and configured domains only (P-23) |
| U9 | Which identity provider users sign in with | One configured OIDC issuer per deployment. Decided: Google, with each person's own Google account (P-05) |
| U10 | Whether chairs do outreach and have targets | Targets can be set for any member; the campaign default applies to leads only (Q-07) |
| U11 | The "Closed" pipeline stage versus "Declined" and "Confirmed" | Deferred to V0.2 (Q-13) |

### 8.3 Complexity removed from V0.1

| Removed or simplified | Why |
| --- | --- |
| Companies, contacts, pipeline, follow-ups, CSV, sponsorship metrics | Already V0.2 in the brief; V0.1 must not pre-build their tables |
| Follow-up targets | Follow-ups are driven by who has not replied, not by a quota. A quota invites low-value nudging (Q-06) |
| Explicit team target | Derived value; a second number that can disagree with the sum adds confusion |
| Configurable week start | The brief's default (Monday) is enough; fixed in V0.1 |
| Graph webhooks | Need a public endpoint, renewal every few days, and a validation handshake. Polling gives the same result minutes later (P-03) |
| Multiple login providers and account linking | One issuer per deployment (P-05) |
| Outbound email (invites, reminders) | Needs a mail-sending dependency and sender reputation. Copy-link invites are enough (P-21) |
| Rollup tables and caches for analytics | A campaign is on the order of ten thousand messages. Plain SQL on read is fast and always correct (P-20) |
| Job queue or scheduler library | A lease column on the sync source row does the job (P-24) |
| Microsoft Graph SDK | The app calls about four endpoints (P-04) |
| Analytics CSV export, admin notes | Low value for the first weeks; V0.2 |

### 8.4 Risks to analytics reliability

- **Response numbers are lower bounds.** Addressed by labelling, by reported responses, and by never hiding `cohort_size`.
- **Recent cohorts look bad.** Addressed by the `mature` flag.
- **Forgotten CCs undercount outreach.** Addressed by correction requests; chairs should expect a steady trickle.
- **Unregistered sender addresses.** A lead sending from an address nobody registered shows up as unattributed and is routed to review; adding the alias fixes all past and future messages (Q-04).
- **`From` headers are not proof of identity.** Anyone who can email the tracking mailbox could inflate a lead's numbers. This is accepted: the numbers motivate a volunteer team and are not a security boundary. Chairs can mark messages `unrelated`.
- **Mass mailings.** One email to many new addresses is one initial outreach message. If chairs would rather count contacts, that is a one-line change in the target definition (Q-06).

## 9. Non-functional requirements

| Area | Requirement |
| --- | --- |
| Security | See ARCHITECTURE.md §9: encrypted OAuth tokens, server-side sessions, strict campaign scoping, audit log, no sensitive data in logs |
| Privacy | Metadata only. Production data never enters the repository, CI, or demo environments |
| Cost | One small container and one small PostgreSQL instance |
| Scale | Tens of users, tens of thousands of messages per campaign. No design effort is spent beyond that |
| Availability | Best effort. A sync outage loses nothing, because the next successful sync catches up |
| Maintainability | A student who knows Go and React basics can run the app locally with one command and find any feature's code by package name |
| Portability | Standard container plus PostgreSQL; nothing Railway-specific in the code |
| Accessibility | Keyboard-operable, labelled, sufficient contrast. Detailed visual design comes with the frontend phase (A-17) |
