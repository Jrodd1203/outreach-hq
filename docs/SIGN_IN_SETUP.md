# Sign-in setup

Last updated: 2026-12-12

How to connect a deployment to the identity provider people sign in with, and how to
bring a new person onto a campaign. This deployment uses **Google** (decision P-05).

The application works with any OpenID Connect provider; only the three settings in
step 3 are provider-specific. The design is in [ARCHITECTURE.md](ARCHITECTURE.md) §7.1.

---

## What sign-in is, and is not

Signing in proves who someone is, and nothing more. It is separate from email tracking.

| | Sign-in | Outreach tracking |
| --- | --- | --- |
| What it uses | The person's Google account | The address an email was sent from |
| Who sets it up | An admin, once per deployment | A chair, once per member |
| What a lead does | Clicks "Sign in with Google" | Keeps sending from their usual address and CCs the tracking mailbox |

So a lead can sign in with a personal Gmail account and still send every outreach email
from a university Outlook address. The two are linked by registering the Outlook address
as a sender alias (see "Bringing someone onto a campaign" below).

## One-time setup (admin)

You need a Google account that the organization controls, not a personal one, so the
configuration survives leadership changes. Console labels change over time; the settings
that matter are named below.

### 1. Create a project and configure the consent screen

In the [Google Cloud console](https://console.cloud.google.com/), create a project for
the deployment, then open **Google Auth Platform** (formerly "OAuth consent screen").

| Setting | Value |
| --- | --- |
| App name | What people should see when signing in, such as the organization's name |
| User support email | An address the organization monitors |
| Audience / user type | **External** (people sign in with any Google account) |
| Scopes | Only the basic identity ones: `openid`, `email`, `profile`. Add nothing else |
| Developer contact email | An address the organization monitors. Required |
| Home page, privacy policy, and terms of service links | `https` addresses on the deployment's domain. The console refused to save the Branding page without them when the first deployment was set up, and the app cannot be published until that page is saved. Google shows these links on its sign-in screen, so the privacy link should lead to a real notice before anyone is invited (Q-08) |
| Logo | Leave empty. A logo brings Google's brand verification into play; without one, the first deployment was published with no review |

**Publishing status.** A new app starts in **Testing**, which is limited to at most 100
listed test users. Publish the app so it is **In production**, which makes it available
to any Google account. That is safe here: signing in grants nothing, and only someone
holding an invitation link can join anything.

Because the app requests only basic identity scopes, it should not need Google's
verification review. If the console says otherwise, or shows people an "unverified app"
warning, check the current rules on Google's side before changing any scopes.

### 2. Create the OAuth client

Under **Clients**, create a client of type **Web application**.

Add one **authorized redirect URI**: the deployment's public address followed by
`/auth/callback`.

| Deployment | Redirect URI |
| --- | --- |
| Production | `https://<your-domain>/auth/callback` |
| Local testing | `http://localhost:8080/auth/callback` |

It must match exactly, including `https` and with no trailing slash. Google requires
`https` except for `localhost`. Use a separate client for local testing so the
production secret never sits on a laptop. Changes can take a few minutes to apply.

Copy the **client ID** and **client secret**. The secret is shown once.

### 3. Configure the deployment

Set these in the host's environment (never in the repository):

```
APP_BASE_URL=https://<your-domain>
OIDC_ISSUER_URL=https://accounts.google.com
OIDC_CLIENT_ID=<client ID>
OIDC_CLIENT_SECRET=<client secret>
```

`APP_BASE_URL` plus `/auth/callback` must equal the redirect URI from step 2. In
production the application refuses to start if any of the three `OIDC_` values is missing.

### 4. Check it

1. Open `https://<your-domain>/api/v1/sign-in-options`. It should report
   `"identity_provider": true`. In production `"dev_login"` must be `false`.
2. Open `https://<your-domain>/auth/login`. You should reach Google's sign-in page and
   come back signed in.

If you land on `/sign-in?error=…` instead:

| Code | Meaning | Usual cause |
| --- | --- | --- |
| `unavailable` | The provider could not be reached | A wrong `OIDC_ISSUER_URL`, or a network problem |
| `failed` | Google's answer could not be verified | A wrong client secret, or a client ID from another project |
| `expired` | No sign-in was in progress in this browser | More than ten minutes at Google's page, cookies blocked, or the link opened in a different browser |
| `invalid` | The answer did not belong to this sign-in attempt | Two sign-in tabs at once; try again in one |
| `cancelled` | The person declined at Google's page | — |
| `no_email` | The account shared no email address | The `email` scope is missing from the consent screen |

A `redirect_uri_mismatch` page from Google itself means the redirect URI in step 2 does
not exactly equal `APP_BASE_URL` plus `/auth/callback`.

The server log records why a sign-in failed, without the person's address or any token.

## Bringing someone onto a campaign (chair)

1. **Ask for the address of the Google account they will sign in with.** This may be a
   personal Gmail address. It is often not their university address.
2. **Invite that address** from the campaign's invitations. Send them the link privately;
   it works once and expires after seven days.
3. They open the link, sign in with Google, and accept.
4. **Register the address they send outreach from** as a sender alias on their member
   entry, for example their university Outlook address. From then on, outreach sent from
   it is attributed to them. Add every address they send from.

Why the invitation must match: Google verifies each account's email address, and the
application only lets a verified address accept an invitation that was sent to it. If a
link is forwarded or leaks, nobody else can use it. If someone accepts with the wrong
account, they are told the invitation was sent to a different address; invite the right
one, or have them sign in with the account you invited.

## Things to know

- **Leaving does not happen automatically.** A personal Google account still exists after
  someone graduates or leaves the team. An admin must deactivate them in the application,
  which signs them out everywhere. This is a step in the leadership handoff checklist.
- **Do not change provider mid-campaign.** People are identified by the provider's own ID
  for their account, so after a switch everyone would be a new user with no memberships
  and would need inviting again.
- **Rotating the client secret:** create a new secret in the Google console, update
  `OIDC_CLIENT_SECRET`, restart, then delete the old secret. Existing sessions are not
  affected. Do this at every leadership handoff.
- **Local development needs none of this.** With `APP_ENV=development` and no `OIDC_`
  settings, dev login signs you in as any address.
