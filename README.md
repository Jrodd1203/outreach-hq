# outreach-hq

An open-source outreach tracker for student organizations. It reads metadata from the
emails that outreach leads CC to a tracking mailbox and turns it into per-lead and team
analytics, weekly targets, and observed response data.

**Status: early development.** The architecture is documented and the server skeleton
runs; no user-facing features exist yet.

## Documentation

| Document | Contents |
| --- | --- |
| [docs/PROJECT_SPEC.md](docs/PROJECT_SPEC.md) | Requirements by release, roles, metric definitions, requirements analysis |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | System design, stack evaluation, security and threat model |
| [docs/DATABASE.md](docs/DATABASE.md) | PostgreSQL schema for V0.1 |
| [docs/API.md](docs/API.md) | HTTP API surface for V0.1 |
| [docs/IMPLEMENTATION_PLAN.md](docs/IMPLEMENTATION_PLAN.md) | Phases, acceptance criteria, Microsoft Graph feasibility test |
| [docs/DECISIONS.md](docs/DECISIONS.md) | Approved decisions, proposed decisions, open questions |
| [docs/SIGN_IN_SETUP.md](docs/SIGN_IN_SETUP.md) | Connecting Google sign-in, and bringing a person onto a campaign |
| [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) | Deploying on Railway: services, variables, and pitfalls |
| [AGENTS.md](AGENTS.md) | Instructions for coding agents and new contributors |

Start with the open questions in [docs/DECISIONS.md](docs/DECISIONS.md) and Phase 0 in
[docs/IMPLEMENTATION_PLAN.md](docs/IMPLEMENTATION_PLAN.md).

## Local development

Requires Go 1.27 or newer and Docker.

```sh
cp .env.example .env
make dev      # starts PostgreSQL in Docker, then the server on http://localhost:8080
make test     # runs all tests, including database integration tests
```

`make help` lists every target. The local database listens on host port 54320.

## License

[MIT](LICENSE). Copyright (c) 2026 GDG on Campus USF contributors.
