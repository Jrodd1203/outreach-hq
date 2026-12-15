# Deployment

Last updated: 2026-12-14 · Status: first deployment in progress

How the application is deployed on Railway, and how to reproduce it. Nothing in the code
is Railway-specific: any host that runs a container next to a PostgreSQL database works,
with the same settings.

Sections marked *pending* are completed during Phase 6.

---

## What runs

| Piece | What it is |
| --- | --- |
| Application | One service built from the repository's `Dockerfile`. Its default command, `start`, applies pending database migrations and then serves |
| Database | One PostgreSQL service with a persistent volume |
| Build trigger | A push to `main` builds and deploys automatically |

The application and the database should be in the same region.

## Setting it up from scratch

1. **Create a project** and add a service from the GitHub repository, following `main`.
2. **Add a PostgreSQL database** to the same project and region.
3. **Give the application a public address** (a generated Railway domain, or your own).
4. **Set the application's variables** (see the table below).
5. **Set the health check** to `/readyz` with a timeout of about two minutes. The first
   start applies every migration before the check can pass.
6. **Configure Google sign-in** by following [SIGN_IN_SETUP.md](SIGN_IN_SETUP.md). The
   redirect address to register with Google is the public address followed by
   `/auth/callback`.
7. **Deploy.** The application refuses to start until every required variable is set,
   and its log names each one that is missing.
8. **Create the first admin** *(pending: the exact procedure on Railway is written down
   once it has been done for the first time)*.

## Variables

Set on the application service. Never commit real values.

| Variable | Value | Secret |
| --- | --- | --- |
| `APP_ENV` | `production` | No |
| `APP_BASE_URL` | The public address, with `https://` and no trailing slash | No |
| `DATABASE_URL` | A reference to the database's own connection string, such as `${{Postgres.DATABASE_URL}}`, so it follows the database if its password changes | Yes |
| `OIDC_ISSUER_URL` | `https://accounts.google.com` | No |
| `OIDC_CLIENT_ID` | From the Google OAuth client | No |
| `OIDC_CLIENT_SECRET` | From the Google OAuth client | **Yes** |

`PORT` is provided by Railway; do not set it.

Variables arriving later in Phase 2 and Phase 3 (`APP_ENCRYPTION_KEY`, the Microsoft Graph
client settings) are added to this table when they exist.

## Things that are easy to get wrong

- **Railway rejects BuildKit cache mounts that have no id.** A `RUN --mount=type=cache,…`
  line without a service-specific `id=` fails the build with "The Dockerfile failed
  validation" before anything runs. The `Dockerfile` deliberately uses plain layers.
- **`APP_BASE_URL` must match the address people actually use.** It decides the sign-in
  redirect and whether cookies are HTTPS-only. If the public address changes, update it
  here and in the Google OAuth client.
- **Production needs HTTPS.** The application refuses to start in production with an
  `APP_BASE_URL` that is not `https`.
- **Do not point local development at the production database.** Tests create and drop
  databases on whatever server they are given.

## PostgreSQL version

Railway's PostgreSQL template currently provides version 18. Local development and CI use
version 17. The schema needs 15 or newer and uses nothing specific to either, so both
work, but they should be the same: aligning local development and CI to 18 is an open
task. It requires recreating the local database volume (`make db-reset`), because the
official image changed where it keeps its data in version 18.

## Backups and restore

*Pending (Q-15).* On Railway's Hobby plan, built-in database backups may not be available;
check the plan. Until this section is written and a restore has been tested, treat the
database as having no backup.

## Ownership

The first deployment lives in a personal Railway account (Q-12). Moving the project to an
account the organization owns, and rotating every secret when that happens, is part of
the leadership handoff.
