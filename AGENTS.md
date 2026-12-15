# AGENTS.md

Instructions for coding agents and new contributors. Keep this file short and current.

## What this is

An open-source outreach tracker for student organizations. It reads metadata from emails
that outreach leads CC to a tracking mailbox, and reports per-lead and team outreach
activity, weekly targets, and observed response data. One Go binary (HTTP API plus sync
worker), PostgreSQL, and a React SPA embedded in the binary.

## Current state

Phase 1 (foundation) is done and deployed. Phase 2 (ingestion on the fake provider) is in
progress. Check the status table in
`docs/IMPLEMENTATION_PLAN.md` §2 to see which phase is active and what is already done,
and work only within it.

## Read before changing anything

| File | Read it when |
| --- | --- |
| `docs/IMPLEMENTATION_PLAN.md` | Always. It says what to build next and how it is judged done |
| `docs/DECISIONS.md` | Always. Approved, proposed, and open decisions |
| `docs/ARCHITECTURE.md` | Touching structure, sync, classification, auth, or security |
| `docs/DATABASE.md` | Touching schema or queries |
| `docs/API.md` and `api/openapi.yaml` | Touching endpoints |
| `docs/PROJECT_SPEC.md` | Touching metrics, roles, or scope |

## Hard constraints

1. **Stay in scope.** Build only what the active phase lists. Do not create V0.2 tables,
   endpoints, or screens early. Do not scaffold directories for later phases.
2. **No new infrastructure.** No Redis, queues, message brokers, caches, microservices,
   or additional services.
3. **No new dependencies without a decision.** Adding a library means adding an entry to
   `docs/DECISIONS.md` explaining why the standard library or existing code is not enough.
4. **No AI or LLM classification.** Classification is deterministic rules only.
5. **The application never sends email.**
6. **Never store or log message bodies, body previews, attachments, or raw headers.**
7. **Never log** email addresses, subjects, tokens, cookies, or secrets. Log internal IDs,
   counts, and error classes.
8. **Never commit** secrets, tokens, `.env` files, or real correspondence. Fixtures are
   synthetic and use reserved domains (`example.com`, `example.org`, `*.example`).
9. **Never hardcode** organization names, campaign names, people, addresses, dates, or
   targets in code. They are data.
10. **Authorization is server-side and lives in one place.** Every route has an entry in
    `routePolicy` (`internal/httpapi/policy.go`) and a matching entry in
    `TestAuthorizationMatrix`; a route missing from either is refused or fails the test.
    Handlers never check permissions: they call `mustActor(ctx)` and use the campaign ID
    from the authorized access, never from the request again. Every campaign route sits
    under `/api/v1/campaigns/{campaign_id}` and every campaign query filters by
    `campaign_id`. A public route must also be marked `security: []` in the contract.
    No `GET` handler may change state: cross-origin `GET` requests are allowed through.
    The one exception is `/auth/callback`, which is protected by the sign-in `state` check.
11. **Response metrics are always labelled observed or reported.** Never add a field or
    label called plain "response rate".
12. **No frontend visual design decisions** until design input has been supplied
    (Phase 5). Do not start the frontend before then.
13. **Phase 3 (Microsoft Graph) is blocked** until Phase 0 results are recorded in
    `docs/GRAPH_FEASIBILITY.md`.

## Decisions

- **Approved** decisions are requirements.
- **Proposed** decisions are the working design. Follow them. If one looks wrong, stop
  and raise it with the maintainer; do not silently build something different.
- **Open** questions that block your phase: ask. If they do not block it, use the
  proposed default and note the assumption in your change description.

## Architecture rules

- Layout and package responsibilities: `docs/ARCHITECTURE.md` §3.
- `internal/classify` is pure: no database, no network, no clock. Pass time in.
- `internal/mail/*` providers never touch the database.
- Domain packages never import `internal/httpapi`.
- SQL lives only in `db/queries/` and `db/migrations/`. Use sqlc. Never build SQL strings.
  After changing either directory run `make generate` and commit the result. Never edit
  `internal/db/dbgen` by hand.
- Network calls never happen inside a database transaction.
- A change that touches several rows goes through `db.InTx`, and its audit entry is
  written with `audit.Record` in the same transaction. Every new kind of change must be
  added to `TestEveryChangeMadeThroughTheAPIIsAudited`, which fails on an unlisted action.
- Paginated lists follow `internal/httpapi/auditlog.go`: fetch one row more than the page
  size to learn whether another page follows, and hand out cursors with `encodeCursor`.
- Secrets given to a person (session tokens, invitation tokens) come from
  `internal/token`. Store only `token.Hash`. Never log them, and never put them in a URL
  path or query string; invitation links carry the token in the fragment.
- Provider cursors and tokens are opaque to everything outside `internal/mail`.
- Timestamps are UTC `timestamptz`. Reporting periods are resolved in Go from the
  campaign timezone, in one place (`internal/analytics`). Clients never compute them.
- `api/openapi.yaml` is the contract. Change the spec first, run `make generate`, then
  implement the new method on `httpapi.Server`. Add an operation only in the change that
  implements it. Never edit `internal/httpapi/apigen` by hand.
- Errors are RFC 9457 problems written with `writeProblem`. Never put internal error text
  or the client's own input into a response.
- Validate input in the domain service and return `*campaign.ValidationError`; the handler
  turns it into a 422 that names each field.

## Conventions

- Go: standard formatting, `golangci-lint` clean, errors wrapped with context, `slog` for
  logging, `context.Context` first parameter on anything that does I/O.
- SQL: plural snake_case tables, `text` plus `CHECK` for enumerations, lowercase email
  addresses, composite foreign keys where a row links two organization-scoped parents.
- Migrations: one concern per file, numbered `00001_name.sql` upward, forward-only with no
  `Down` section. Never edit a merged migration; add a new one.
- TypeScript: strict mode, no `any` in application code, server state through TanStack
  Query and the generated client only.
- Commits: small, one concern each, imperative subject line.

## Commands

Available now. When targets change, update this section in the same commit.

| Command | Does |
| --- | --- |
| `make dev` | Start the local PostgreSQL, apply migrations, and run the server with settings from `.env` |
| `make migrate` | Apply pending migrations to the local database |
| `make bootstrap ORG="Name" ADMIN_EMAIL=you@example.org` | Create the local organization and print a one-time admin link |
| `make db-up` / `make db-down` | Start or stop the local PostgreSQL (host port 54320; data is kept) |
| `make db-reset` | Delete the local database and all its data, then start a fresh one |
| `make test` | Start PostgreSQL and run all Go tests, including integration tests |
| `make test-unit` | Run Go tests without a database; integration tests are skipped |
| `make generate` | Regenerate `internal/db/dbgen` (sqlc) and `internal/httpapi/apigen` (oapi-codegen) |
| `make generate-check` | Fail if generated code is stale |
| `make lint` | Run golangci-lint: formatting, vet, and the linters in `.golangci.yml` |
| `make secrets` | Scan the whole git history for committed secrets |
| `make test-ci` | Run all tests against `TEST_DATABASE_URL`, failing if it is unset. What CI runs |
| `make build` | Compile the binary into `bin/` |
| `make docker-build` | Build the container image as `outreach-hq:dev` |
| `make docker-up` / `make docker-down` | Run the built image with the local PostgreSQL in development mode, or stop it |
| `make check` | What CI checks, run against the local database: generate-check, lint, test, build |

First-time setup: `cp .env.example .env`. Docker must be running for `dev`, `test`, and `check`.

Still to be implemented during Phase 1 and Phase 2:

| Command | Will do |
| --- | --- |
| `make demo` | Start locally with the synthetic dataset loaded and dev login enabled |
| `make seed` | Load synthetic data (refuses in production) |

## Testing requirements

- Run `make check` before declaring work finished. Report failures as failures.
- CI (`.github/workflows/ci.yml`) runs the same Makefile targets, plus a secret scan and
  an image build. Do not silence a linter finding without a reason on the same line.
  Linters, generators, and the scanner are pinned in the Makefile and run with `go run`.
- Integration tests use a real PostgreSQL. Do not mock the database. Get the URL with
  `dbtest.NewPool(t)`, which gives each test its own freshly migrated database and skips
  the test when `TEST_DATABASE_URL` is unset.
- Every classification rule has table tests. Every classification or analytics bug fix
  adds a fixture case that fails without the fix.
- Every metric in `docs/PROJECT_SPEC.md` §7 has a test with a hand-computed expected value.
- Every new API operation appears in the authorization matrix test.
- Ingestion must stay idempotent: syncing the same data twice changes nothing. Threading
  must not depend on the order messages arrive in.
- Tests never need network access or real credentials.

## Documentation duties

A change is not finished until the documents agree with the code:

- Schema change: update `docs/DATABASE.md`.
- Endpoint change: update `api/openapi.yaml` and `docs/API.md`.
- Metric change: update `docs/PROJECT_SPEC.md` §7.
- New dependency, changed approach, or resolved question: update `docs/DECISIONS.md`.
- Phase started or finished: update the status table in `docs/IMPLEMENTATION_PLAN.md`.

## Definition of done

1. The phase's relevant acceptance criteria pass and are checked off.
2. `make check` passes.
3. Documentation duties above are done.
4. No secrets, real data, or hardcoded organization details in the diff.
