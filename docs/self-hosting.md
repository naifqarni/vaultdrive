# Self-hosting

This guide runs vaultdrive on one machine with Docker, behind [Caddy](https://caddyserver.com),
which gets and renews a TLS certificate by itself. It also covers running the plain binary,
every setting, creating accounts, Proton's web apps (Drive, sign-up, Calendar and Docs) on your
own domain, backups and upgrades.

This page is the setup and the background behind it. Every setting is in [configuration.md](configuration.md).

vaultdrive is early software. Proton's web apps are tested against it with a headless browser
(`e2e/`), but treat a deployment as a test install and keep backups.

## What you need

- A Linux machine with Docker and the Compose plugin (`docker compose version`).
- A host name, such as `drive.example.com`, whose DNS A/AAAA record points at the machine.
- Ports 80 and 443 reachable from the internet. Caddy needs port 80 for the certificate
  challenge and to redirect http to https.

## Quick start with Docker Compose

```sh
git clone https://github.com/naifqarni/vaultdrive.git
cd vaultdrive/deploy
cp vaultdrive.env.example vaultdrive.env
$EDITOR vaultdrive.env          # set VAULTDRIVE_HOST and VAULTDRIVE_PUBLIC_URL
(umask 077; echo "PGPASSWORD=$(openssl rand -hex 32)" > postgres.env)   # the database password
docker compose up -d --build
```

The stack in [`deploy/compose.yaml`](../deploy/compose.yaml) has three containers:

| Service | What it does | Storage |
|---|---|---|
| `vaultdrive` | The API server, listening on port 8080 inside the compose network only. Runs as a non-root user in a distroless image. | volume `vaultdrive-data` at `/data` (encrypted blocks and the keys), volume `vaultdrive-backups` at `/backups` (the daily backup set) |
| `postgres` | The database (accounts, folders, sharing, events), on a network only `vaultdrive` joins. The server signs in as an ordinary database user with the password in `postgres.env`. | volume `postgres-data` |
| `caddy` | TLS, http to https redirect, compression, the reverse proxy, and the web client if you add one. Publishes ports 80 and 443. | volumes `caddy-data` (certificates) and `caddy-config`, plus `./web` for the web client |

Check it is up:

```sh
docker compose ps                                   # vaultdrive should say (healthy)
curl https://drive.example.com/tests/ping           # {"Code":1000}
```

Opening `https://drive.example.com/` in a browser shows a one-line page until you add the
web apps (see "Proton's web apps" below).

## Create an account

Accounts are created on the server's command line unless you turn on sign-up. The password
is read from standard input:

```sh
docker compose exec vaultdrive vaultdrive user add -name alice -email alice@example.com
```

Or non-interactively, for scripts:

```sh
docker compose exec -e VAULTDRIVE_PASSWORD='a long passphrase' \
  vaultdrive vaultdrive user add -name alice -email alice@example.com -quota-gb 200
```

The keys are generated the way a client generates them at sign-up, and only the locked keys
and the SRP verifier are stored. The password does pass through this one process, so for
accounts whose password the admin should never see, set `VAULTDRIVE_ALLOW_SIGNUP=true` for a
while and let people sign up from a client.

There is no admin user in the server itself: whoever can run `docker compose exec` on the
machine is the admin. `vaultdrive user delete -name alice` removes an account (see
[Commands](#commands)). The optional [admin panel](admin.md) does the same from a browser:
it lists accounts and organizations with their storage, suspends, deletes and resizes
accounts, and switches sign-up between open, invite only and closed.

People can also delete their own account under Settings → Delete account, after entering
their password. That works for an account that is not part of an organization with other
members. A member of such an organization is told to ask the organization's administrators,
and is named who they are.

## Settings

Every setting can be given in three ways. The first one that is set wins:

1. a command-line flag, such as `vaultdrive serve -listen 0.0.0.0:8080`;
2. an environment variable, such as `VAULTDRIVE_LISTEN=0.0.0.0:8080`;
3. a config file of `KEY=VALUE` lines using the environment variable names, passed with
   `-config FILE` or `VAULTDRIVE_CONFIG=FILE`. Blank lines, `# comments`, `export` and
   quotes around values are accepted. An unknown key is an error, so typos do not pass
   silently.

The compose stack passes `deploy/vaultdrive.env` to both containers as an environment file.
The same file also works as a config file for the plain binary.

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `VAULTDRIVE_HOST` | | | Host name Caddy serves and gets a certificate for. Only Caddy reads it. |
| `VAULTDRIVE_PUBLIC_URL` | `-public-url` | taken from each request | The external address, such as `https://drive.example.com`. Block upload and download URLs and public share links are built from it. Set it whenever there is a proxy in front. |
| `VAULTDRIVE_CUSTOMER_DOMAIN` | | the public host without its first label | The parent of organizations' web addresses: `acme.<it>`. Set it to make addresses such as `acme.drive.example.com`. |
| `VAULTDRIVE_DATA` | `-data` | `./data` (`/data` in the image) | Directory for `drive.db` and `blocks/`. |
| `VAULTDRIVE_LISTEN` | `-listen` | `127.0.0.1:8080` (`0.0.0.0:8080` in the image) | Address and port the server listens on. |
| `VAULTDRIVE_ALLOW_SIGNUP` | `-allow-signup` | `false` | Let anyone who can reach the server create an account from a client. The [admin panel](admin.md) can override it at run time (open, invite only or closed). |
| `VAULTDRIVE_ADMIN_ADDR` | `-admin-addr` | off | Serve the operator's [admin panel](admin.md) on this address, such as `127.0.0.1:8081`. Never on the public API listener. |
| `VAULTDRIVE_ADMIN_TOKEN` | | | Older installs only: the shared token that sets up the first operator account of the admin panel, at least 24 characters, and then stops working (docs/admin.md, "Upgrading from the shared token"). Environment or config file only. |
| `VAULTDRIVE_SIGNUP_QUOTA_GB` | `-signup-quota-gb` | `5` | Storage quota of an account created by sign-up, in GiB. |
| `VAULTDRIVE_CRYPTO_PROFILE` | `-crypto-profile` | `standard` | Post-quantum algorithms of every new key the web client makes: `standard` (Proton's ML-KEM-768 + X25519, ML-DSA-65 + Ed25519) or `cnsa` (ML-KEM-1024 + P-521, ML-DSA-87 + P-521). An organization admin can override it for their organization. See [crypto-cnsa.md](crypto-cnsa.md). |
| `VAULTDRIVE_DOMAIN` | `-domain` | the host name | Domain of new accounts' addresses (`alice@DOMAIN`). |
| `VAULTDRIVE_MAX_FOLDER_CHILDREN` | `-max-folder-children` | `100000` | Most items one folder may hold. |
| `VAULTDRIVE_MAX_FOLDER_DEPTH` | `-max-folder-depth` | `100` | Deepest a file or folder may be nested. |
| `VAULTDRIVE_DRAFT_TTL` | `-draft-ttl` | `3h` | Delete an unfinished upload after this long without block activity (Go duration: `30m`, `24h`). |
| `VAULTDRIVE_AUDIT_RETENTION` | `-audit-retention` | `8760h` | Keep audit events (the operator panel's Audit log) this long, unless an organization chose otherwise ([retention.md](retention.md)). Negative keeps them forever. Trimmed by the clean-up run, so not with `-gc-interval 0`. |
| `VAULTDRIVE_SECRETS_KEY`, `VAULTDRIVE_SECRETS_KEY_FILE` | | `DATA/secrets.key` | The key that seals the server's secrets in the database ([security/cryptography.md](security/cryptography.md)). Made on first start (mode 0600); a server whose database holds sealed secrets but has no key refuses to start. Back it up apart from database backups, like the audit key. Servers sharing one database must share it. |
| `VAULTDRIVE_AUDIT_SIGNING_KEY` | `-audit-signing-key` | `DATA/audit-signing.key` | Ed25519 key (PEM PKCS #8) that signs the audit log's hash chains ([audit-integrity.md](audit-integrity.md)). Made on first start when it is the default; a named file that is missing stops the server. Back it up apart from database backups. Servers sharing one database must share it. |
| `VAULTDRIVE_AUDIT_TRUSTED_KEYS` | `-audit-trusted-keys` | | More base64 public keys whose audit signatures verify, such as the key before a rotation. |
| `VAULTDRIVE_AUDIT_ACCEPT_NEW_KEY` | `-audit-accept-new-key` | off | Start with a new audit key although the database's chains are signed with another one (the old key was lost). |
| `VAULTDRIVE_AUDIT_ACCEPT_ROLLBACK` | | | `TENANT:SEQ:HASH,...`: accept, once, that these organizations' audit chains went back from the head this server saw signed, after a restored backup or a crash (the server logs the setting when it refuses a chain); recorded in their logs. |
| `VAULTDRIVE_AUDIT_ADOPT` | `-audit-adopt` | off | Adopt audit chains whose start is not signed (retention from before signing) on this start, for a database restored from before the upgrade. |
| `VAULTDRIVE_AUDIT_CHECKPOINT_INTERVAL` | `-audit-checkpoint-interval` | `1h` | How often each organization's signed audit head is kept as a checkpoint. |
| `VAULTDRIVE_ACTIVITY_RETENTION` | `-activity-retention` | `8760h` | Keep Activity entries this long. Negative keeps them forever. |
| `VAULTDRIVE_EVENT_RETENTION` | `-event-retention` | `2160h` | Keep sync events this long; a client further behind reloads everything once. Negative keeps them forever. See [retention.md](retention.md). |
| `VAULTDRIVE_OIDC_ALLOW_PRIVATE` | `-oidc-allow-private` | `false` | Let an organization admin set a single sign-on provider at a private-network or local address. A provider the operator sets in the admin panel may always be there. |
| `VAULTDRIVE_CALENDAR_FETCH_PRIVATE` | `-calendar-fetch-private` | `false` | Let calendars subscribed by URL be fetched from a private-network address. |
| `VAULTDRIVE_GC_INTERVAL` | `-gc-interval` | `10m` | How often abandoned upload drafts and orphan blocks are cleaned up. `0` turns it off. |
| `VAULTDRIVE_TRUSTED_PROXIES` | `-trusted-proxies` | `default` (`caddy` in the compose stack) | Comma-separated addresses, networks or host names of reverse proxies whose `X-Forwarded-For` header names the client. `default` is loopback only, `private` the private networks, `none` trusts no proxy; the compose stack names its Caddy container. The per-address limits below use the client address found this way. See [deploy-behind-proxy.md](deploy-behind-proxy.md#client-addresses). |
| `VAULTDRIVE_RATE_LIMIT` | `-rate-limit` | `120` | Requests per minute one client address may send to routes that need no session (sign-in, public-link info, sign-up, session forks). Past it the server answers 422 with code 2028. `-1` turns it off. |
| `VAULTDRIVE_SESSION_MAX_AGE` | `-session-max-age` | `4320h` (180 days) | A session ends this long after its sign-in, however often it is refreshed; the app then asks to sign in again. |
| `VAULTDRIVE_TWO_FACTOR_GRACE` | `-two-factor-grace` | `336h` (14 days) | When an organization requires two-factor authentication, how long the members it covers may go on without a second factor, counted from when the requirement was set or from when they joined. After it their sessions can only set up a factor. `0` enforces it at once. An organization can set its own grace period in place of this one. See [two-factor-and-recovery.md](two-factor-and-recovery.md). |
| `VAULTDRIVE_MAX_LINKS` | `-max-links` | `1000000` | Most files and folders (trash and unfinished uploads included) one account may have. Past it, creating one answers the "storage full" code. |
| `VAULTDRIVE_PLAN` | `-plan` | `bundlepro2024` | Plan every account is subscribed to. There are no payments: the apps simply see a paid plan with every feature this server supports switched on, so they show no upgrade prompts, and each account can enable multi-user support (an organization with sub-users). `free` turns plans and organizations off. Any Proton plan name works; the apps decide some wording from it (`visionary2022` and `family2022` show family wording). |
| `VAULTDRIVE_MEMBER_ADDRESSES` | `-member-addresses` | `email` | How organization admins name new users: `email`, any email address such as a work address, or `domain`, a new address on the server's domain, which also lets admins make users private. See [Multi-user organizations](#multi-user-organizations). |
| `VAULTDRIVE_INVITED_USERS` | `-invited-users` | `private` | Users an organization admin invites by email: `private`, their keys stay their own and admins cannot read their files, or `managed`, the organization gets a copy of their key unless the admin made them private. See [Multi-user organizations](#multi-user-organizations). |
| `VAULTDRIVE_PLAN_MAX_MEMBERS` | `-plan-max-members` | `100` | Most users one organization may have, its admin included. |
| `VAULTDRIVE_ORG_QUOTA_GB` | `-org-quota-gb` | `10240` | Storage in GiB an organization admin can share out among the organization's users. Each user's own quota, the admin's included, is set from this pool in the app. |
| `VAULTDRIVE_QUOTA_GB` | `-quota-gb` (on `user add`) | `100` | Default quota for `vaultdrive user add`, in GiB. |
| `VAULTDRIVE_CONFIG` | `-config` | | Path of a config file as described above. |
| `VAULTDRIVE_KEYCLOAK_URL`, `VAULTDRIVE_KEYCLOAK_CLIENT_ID`, `VAULTDRIVE_KEYCLOAK_CLIENT_SECRET` | | | Our own single sign-on service for hosted customers: the Keycloak where the admin panel makes one realm per organization, and a master-realm service account (client credentials, Keycloak's `admin` role) to do it with. All three are needed; unset, the panel offers no realms. The realms send their emails (such as "choose your password") through the server's `VAULTDRIVE_SMTP_*` settings. Environment or config file only ([admin.md, "Our single sign-on"](admin.md#our-single-sign-on)). |
| `VAULTDRIVE_KEYCLOAK_PUBLIC_URL` | | `VAULTDRIVE_KEYCLOAK_URL` | The https address browsers and issuers use, when the server reaches Keycloak at another one (such as `http://keycloak:8080` in the same Docker network). |
| `VAULTDRIVE_KEYCLOAK_LOGIN_THEME` | | | Login theme given to each new realm. |
| `VAULTDRIVE_SMTP_HOST` | | | SMTP server for invitation emails (sent when someone shares a file or folder with a person) and the activity emails people turn on in Drive's Activity page ([docs/activity.md](activity.md)), invitations to an organization, sign-up verification codes, the sign-in page's "Forgot username?" (the usernames that use a recovery email address) and the security notice after a password reset with the recovery phrase ([two-factor-and-recovery.md](two-factor-and-recovery.md#recovery-phrase)). Mail the server could not hand over is kept and tried again for about nine hours (after 1, 5 and 30 minutes, then 2 and 6 hours) before it is given up; `vaultdrive_mail_total` counts both. Unset: no mail is sent. |
| `VAULTDRIVE_SMTP_PORT` | | `587` | SMTP port. |
| `VAULTDRIVE_SMTP_SECURITY` | | `starttls` (`tls` on port 465) | `starttls`, `tls` or `none`. |
| `VAULTDRIVE_SMTP_USERNAME`, `VAULTDRIVE_SMTP_PASSWORD` | | | SMTP sign-in. Environment or config file only. |
| `VAULTDRIVE_SMTP_FROM` | | | Sender, such as `vaultdrive <noreply@example.com>`. Required with a host. |
| `VAULTDRIVE_BRAND_NAME` | | `FSS` | Product name used in emails and passkey prompts. |
| `VAULTDRIVE_PASSWORD` | | | Password for `user add`. When unset, it is read from standard input. Not accepted in a config file. |

### Multi-user organizations

With a paid plan (the default), any account can open **Settings → Users and addresses → Set up organization** (Proton's unbranded build: "Enable multi-user support") in the Proton web app. The app makes the organization key in the browser, and the server only stores it, like every other key. The admin then adds users with their own email address (a work address such as `ali@company.com`), a password and a storage quota taken from the organization pool; the Settings page is then called **Users**. Those users sign in with that email address and password, and the admin can rename them, change their quota, make them admins, sign out their sessions, disable them or delete them. A disabled user is signed out everywhere and cannot sign in again by any route (password, single sign-on, recovery phrase, invitation link or another app's sign-in) until an admin enables them; the sign-in answers that the organization's administrator disabled the account.

To bring in someone who already has an account on this server, use **Invite user** with one of their addresses. Nothing is emailed: they see the invitation under their own account settings and accept or decline it. They join with their own keys as a private user (admins cannot read their data), unless they later accept the admin's request to let the organization manage their keys. Accounts that already have other users in their organization cannot be invited. The "login link" option for new users is refused, and so are reminder emails (two-factor, recovery method).

**Invite by email** (the default in **Add user**, with [email](#email) set up) emails the new user a link to `https://account.<your domain>/join`. There they choose their own password, which the admin never sees, and their keys are made in their browser. The link works for 7 days, and **Resend invite link** sends a new one that replaces it. Invited users are private by default: the organization gets no copy of their keys, so admins cannot read their files. They still cannot recover them if the user forgets their password. With `-invited-users managed`, the organization gets a copy of the key of every invited user the admin did not make private, as Proton's business plans do. A user created with **Create password instead** gets the password the admin typed and is managed by the organization, because the admin knows their password anyway.

When a user is created with a password, nobody proves they own the email address, so an admin could name a user after someone else's address. An invitation proves it: only someone who can read that mailbox can join. With `-member-addresses domain` admins instead give each new user an address on the server's own domain (`-domain`), and the app then also offers to make users private, so that admins cannot read their data. The Proton apps tie both choices to one plan feature, so a server offers one or the other.

Admins can also sign in as a user whose keys the organization manages, require two-factor authentication (the apps then ask members to set it up; the server itself does not lock anyone out), and upload an organization logo. Deleting a user the admin created signs them out, frees their address and stops their sign-in. Removing an invited user only takes them out of the organization: their account stays. Their encrypted files stay in the data directory, unreadable without their keys, until the account's data is removed by hand.

The server logs to standard error (`docker compose logs vaultdrive`) and stops cleanly on
`SIGTERM`, letting in-flight requests finish for up to 30 seconds.

### Email

With `VAULTDRIVE_SMTP_HOST` set, sharing a file or folder emails the person: a link to the
Drive app when they have an account, or a sign-up link on the Account app when they do not.
Mail is sent after the request is answered; a delivery failure is logged and never fails the
share. Addresses on the server's own domain (`VAULTDRIVE_DOMAIN`) receive no mail. Check the
settings with `vaultdrive mail-test -to you@example.com`.

The same mail setting lets people verify their recovery email address: saving one in the
Account app offers "Verify with email", which mails a link that works for 24 hours. Without
mail, that button says the server cannot send email and the address stays unverified.

To run behind a reverse proxy you already have instead of this Caddy, see
[deploy-behind-proxy.md](deploy-behind-proxy.md).

## Pointing clients at the server

All Proton clients reach the API at a base URL. The server answers both at the root
(`https://drive.example.com/core/v4/...`, what the SDK, CLI and native apps use) and under
`/api` (`https://drive.example.com/api/core/v4/...`, what the web client uses). Caddy forwards
both; `deploy/caddyfile_test.go` checks that every route the server registers or a client is
known to call goes through.

- **SDK and CLI:** set `PROTON_DRIVE_BASE_URL=https://drive.example.com`.
- **Web apps:** see "Proton's web apps" below.
- **Mobile and desktop apps:** their API host is compiled in; pointing them elsewhere needs a
  rebuild of the app. Not covered here yet.

## Proton's web apps

`web/Dockerfile` builds **vaultdrive-web**: Caddy plus production builds of Proton's open-source
Drive, Account (sign-in, sign-up, settings), Calendar and Docs web apps, from the WebClients commits pinned
in `e2e/webclients.lock` and `e2e/docs-webclients.lock`. `web/build.sh` does the work and lists
every change it makes to Proton's code: packages come from the public npm registry (lockfile
hashes still verified), Drive's search engine is replaced by the drop-in from
`e2e/packages/proton-foundation-search`, the Docs-only private packages are stubbed, error
reporting to Sentry is switched off, and Drive, Calendar and Docs get an Arabic translation
(below). These are the same production bundles Proton serves, signing in through the Account
app.

The apps find each other by host name, the way they do on proton.me, so they need a domain of
their own (here `example.com`) with these DNS records pointing at the machine:

| Host | Serves |
|---|---|
| `drive.example.com` | Drive, and the API for every client (`/api/...` for the web apps, the root for the SDK, CLI and native apps) |
| `account.example.com` | sign-in, sign-up (`/drive/signup`), account settings |
| `calendar.example.com` | Calendar, and its booking pages (`/bookings/...`) |
| `verify.example.com` | the email check the native apps open at sign-up (Proton's `verify` app; only its two API routes, never framed) |
| `docs.example.com`, `docs-editor.example.com` | Docs and its editor |
| `docs-rts.example.com` | Docs' real-time relay (websocket) |
| `office.example.com` | the office editor, framed by Drive, on a host of its own so it shares no storage with Drive ([web/office/README.md](../web/office/README.md#security)) |
| `drive-api.example.com`, `account-api.example.com`, `calendar-api.example.com`, `docs-api.example.com` | API hosts the apps load the anti-abuse frame from |

A wildcard record (`*.example.com`) covers them all. Caddy gets a certificate for each host.
Calendar's API (`/calendar/...`) is part of the server; Calendar calls it under `/api` on its
own host, like the other apps.

In `deploy/vaultdrive.env`:

```sh
VAULTDRIVE_APPS_DOMAIN=example.com
VAULTDRIVE_HOST=drive.example.com
VAULTDRIVE_PUBLIC_URL=https://drive.example.com
VAULTDRIVE_DOMAIN=example.com          # addresses are alice@example.com
VAULTDRIVE_ALLOW_SIGNUP=true           # if people should sign up from account.example.com
```

Then build the image and start the stack with the web override:

```sh
cd deploy
docker compose -f compose.yaml -f compose.web.yaml build caddy    # 10-40 minutes, about 8 GB RAM
docker compose -f compose.yaml -f compose.web.yaml up -d
```

The first build downloads Proton's code and its packages and keeps them in a Docker layer of their
own (`drive-deps` in `web/Dockerfile`), so later builds on the same machine, for example after
pulling a change to the web apps, skip that part and only apply the patches and compile the apps.

To replace Proton's names, logos and links with your own, build with
`BRAND_DOMAIN=example.com BRAND_NAME=MyDrive docker compose -f compose.yaml -f compose.web.yaml build caddy`
(see `e2e/scripts/brand.mjs`). The sign-in and sign-up pages link to your terms of service and
privacy policy when you add `BRAND_TERMS_URL=https://example.com/terms` and
`BRAND_PRIVACY_URL=https://example.com/privacy` to that command; without them they show no such
links and no "you agree to our terms" line.

Open `https://account.example.com/drive` to sign in, or `https://account.example.com/drive/signup`
to create an account; you land in Drive at `https://drive.example.com`. Docs opens from Drive's
**New → New document**, and Calendar is at `https://calendar.example.com`.

The build machine needs `github.com` and `registry.npmjs.org`; nothing from Proton's private
registry. Without Docker: `web/build.sh OUT_DIR` (Node versions as in the lock files; `drive` or
`docs` as a second argument builds one half; `WEB_APPS=calendar` only Calendar), then serve `OUT_DIR/<app>` with `web/Caddyfile`.
To try it on one machine, `VAULTDRIVE_APPS_DOMAIN=vaultdrive.localhost` with Caddy's
`local_certs` added to the global options block at the top of `web/Caddyfile` works in
Chromium, which resolves `*.localhost` to the machine.

What to know:

- **https only.** Proton's apps build their API and websocket URLs with `https://`/`wss://`. The
  e2e rig patches that for plain http; the production build does not.
- **Languages and right-to-left.** Every language Proton ships is included. The interface flips
  to right-to-left for Arabic, Persian, Hebrew and Urdu by itself. At the pinned commits Proton
  ships Arabic only for the Account app, so `web/scripts/add-arabic.mjs` gives Drive, Calendar and
  Docs an Arabic translation made from Account's: shared parts (menus, dialogs, settings, about
  60% of Drive's text) are Arabic, and texts that exist only in Drive, Calendar or Docs stay
  English. A user picks
  the language on the sign-in page or in Settings.
- **Files page look.** Drive opens on My files, in the FSS look: one top bar across the page
  (logo, a wide search field, settings, the app switcher and the account menu), "New" at the top
  of the sidebar, then My files, Recent, Starred, Shared and Shared with me, a divider, Photos,
  Computers, Shared drives, Activity and Trash, and the storage meter at the bottom. The list has
  Name (the extension dimmed, a gold star on starred items), Sharing ("Only you", "Link" or
  "Shared"), Modified (relative while recent) and Size, with Share, Download and the item menu
  shown when a row is hovered. "Recent" lists the files you opened or that changed lately, and
  "Starred" what you starred with "Add to Starred" in an item's menu; both read vaultdrive's own
  `/drive/v2/recent` and `/drive/v2/favorites`. It is placed by `web/scripts/files-look.mjs`
  from `web/files-look` (a stylesheet and a few small components); it follows the theme picker
  (light and dark) and right-to-left text.
  Phones get a layout of their own, like the mobile apps: one top bar with search under it,
  bottom tabs (Files, Recent, Shared, Photos) and a + button for New
  (`web/scripts/phone-layout.mjs`, `web/files-look/files-look-phone.scss`).
- **Outside requests.** Drive asks `proton.me` for the latest desktop app versions (to offer the
  download); nothing else in the tested flows leaves your server.
- **Upgrading the apps:** bump the commits in the lock files, rebuild, and run the e2e rig.

`deploy/compose.yaml` alone (without `compose.web.yaml`) keeps serving the API on
`VAULTDRIVE_HOST` for the SDK, CLI and native apps, with an optional single-host web build in
`deploy/web` (the e2e rig's development build; see `e2e/README.md`).

## Landing page for organizations

`web/landing` is a one-page site for organizations evaluating vaultdrive: security and data
sovereignty, administration (single sign-on, SCIM, sharing policy, watermarks, audit log),
the workspace apps, deployment options, what is available and what is coming, and a demo
request. It has English and Arabic (with right-to-left layout, and a language toggle) and is
light, whatever the visitor's device prefers. It loads nothing from other hosts and sends nothing: the
demo request opens an email in the visitor's own mail app.

The vaultdrive-web image serves it from `/srv/apps/landing` on the hosts in
`VAULTDRIVE_LANDING_HOSTS`, usually the bare domain and `www`:

```sh
VAULTDRIVE_LANDING_HOSTS=example.com, www.example.com   # each needs a DNS record pointing here
VAULTDRIVE_CONTACT_EMAIL=sales@example.com             # where "Request a demo" writes to
```

Leave `VAULTDRIVE_LANDING_HOSTS` out, or commented, rather than empty: unset, the page
answers only on `http://landing.localhost`, so Caddy asks for no certificate, while an empty
value leaves Caddy with a site that has no address and it refuses to start. "Sign in" goes to
`https://account.<VAULTDRIVE_APPS_DOMAIN>/drive`. Without a contact address, the form says
that none is set.

Claims on the page follow what the server does today; anything still being built is marked
**Coming**. Keep it that way when features or the roadmap change. `deploy/landing_test.go`
checks that the page loads only its own files and that every text has an Arabic version.

## Drive and Account on sibling hosts (sign-in and sign-up, as Proton deploys)

Proton runs each web app on its own host: Drive on `drive.proton.me` and sign-in and sign-up
(the Account app) on `account.proton.me`. Drive built in **SSO mode** has no sign-in page.
When there is no session, Drive sends the browser to `account.<its parent domain>/authorize`.
The Account app signs in or signs up there, then hands the session back by forking it through
the API:

1. The Account app calls `POST /api/auth/v4/sessions/forks`. The payload is Drive's key
   password, encrypted.
2. It redirects to `drive.<domain>/login#selector=...&sk=...`.
3. Drive pulls the fork with `GET /api/auth/v4/sessions/forks/{selector}` and moves the new
   session into its own cookies (`POST /api/auth/v4/cookies`).

Each host keeps its own cookies (`Path=/api/`). No cookie is shared across the domain and no
CORS is involved, because every call is same-origin.

The app hosts are found from the page's own host name: everything after its first label is
the parent domain. `drive.ranlab.dev` therefore pairs with `account.ranlab.dev`, and
`drive.vaultdrive.localhost:4173` with `account.vaultdrive.localhost:4173`, the port kept.
The Account app also loads its anti-abuse frames (`/challenge/v4/html`, `/challenge/v5/html`)
from `account-api.<domain>`, so that host must reach the server too.

Build both apps in SSO mode. Use the same version and network requirements as above:

```sh
cd e2e
E2E_APP_MODE=sso E2E_BUILD_ACCOUNT=1 npm run build:client
# Drive:   .cache/WebClients/applications/drive/dist-sso
# Account: .cache/WebClients/applications/account/dist
```

Example with nginx in front, for `ranlab.dev`:

- **DNS:** point `drive`, `account` and `account-api` at the host. Add `docs`, `docs-editor`
  and `docs-rts` if you serve Docs, `calendar` and `calendar-api` if you serve Calendar, and
  `office` for the office editor: serve the Drive build's
  `/assets/office/` there, with the headers of `office_headers` in `web/Caddyfile`, and forward
  `/api/drive/v2/office/ws` to the server ([web/office/README.md](../web/office/README.md#security)).
- **TLS:** one certificate for those names, or a wildcard `*.ranlab.dev`.
- **Server settings:**
  - `VAULTDRIVE_DOMAIN=ranlab.dev`, so new accounts get `name@ranlab.dev`.
  - `VAULTDRIVE_PUBLIC_URL=https://drive.ranlab.dev`.
  - `VAULTDRIVE_ALLOW_SIGNUP=1`, if people may sign up themselves.

```nginx
# Hybrid post-quantum key exchange first (needs OpenSSL 3.5+, see `nginx -V`).
ssl_ecdh_curve X25519MLKEM768:X25519:prime256v1:secp384r1;
# The API, on every app host. The server keeps the Host header to build its links.
map $http_upgrade $connection_upgrade { default upgrade; '' close; }
upstream vaultdrive { server 127.0.0.1:8080; }

server {
    listen 443 ssl; http2 on;
    server_name drive.ranlab.dev;
    ssl_certificate     /etc/ssl/ranlab.dev/fullchain.pem;
    ssl_certificate_key /etc/ssl/ranlab.dev/privkey.pem;
    client_max_body_size 0;               # file blocks
    client_body_buffer_size 2m;           # HTTP/2 upload window; nginx's default
    http2_body_preread_size 1m;           # makes uploads 15x slower (performance.md)

    location ~ ^/(api|internal-api|storage)/ {
        proxy_pass http://vaultdrive;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_request_buffering off;
        proxy_buffering off;
    }
    root /srv/web/drive;                  # drive/dist-sso
    location ~ \.[a-z0-9]+$ { try_files $uri =404; }
    location /urls { try_files /urls.html =404; }
    location / { add_header Cache-Control no-cache; try_files /index.html =404; }
}

server {
    listen 443 ssl; http2 on;
    server_name account.ranlab.dev;
    ssl_certificate     /etc/ssl/ranlab.dev/fullchain.pem;
    ssl_certificate_key /etc/ssl/ranlab.dev/privkey.pem;

    location ~ ^/api/ {
        proxy_pass http://vaultdrive;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
    root /srv/web/account;                # account/dist
    location ~ \.[a-z0-9]+$ { try_files $uri =404; }
    location /u/ { add_header Cache-Control no-cache; try_files /private.html =404; }
    location /lite { try_files /lite/index.html =404; }
    # One generated page per public path: /drive/signup -> drive/signup/index.html.
    location / { add_header Cache-Control no-cache; try_files $uri.html $uri/index.html /index.html; }
}

server {
    listen 443 ssl; http2 on;
    server_name account-api.ranlab.dev;   # the anti-abuse frames
    ssl_certificate     /etc/ssl/ranlab.dev/fullchain.pem;
    ssl_certificate_key /etc/ssl/ranlab.dev/privkey.pem;
    location / {
        proxy_pass http://vaultdrive;
        proxy_set_header Host $host;
    }
}
```

Open `https://drive.ranlab.dev`. It sends you to `https://account.ranlab.dev` to sign in, or to
sign up (`https://account.ranlab.dev/drive/signup`), and back to Drive already signed in.
`e2e/scripts/serve-client.mjs` does the same locally on one port: `drive.*` → Drive (SSO),
`account.*` → Account, `*-api.*` → the server.

The standalone build above (its own `/login` page, one host) keeps working; use one or the
other.

### Security headers

The Caddyfiles send the web apps' security headers (`app_headers`): a Content-Security-Policy
that lets only the apps' own scripts run and sends nothing to other hosts, HSTS,
`Cross-Origin-Opener-Policy: same-origin`, `Cross-Origin-Resource-Policy: same-site`,
`nosniff`, a referrer policy and a Permissions-Policy. What each one does and why is in
[security/web-headers.md](security/web-headers.md). With nginx or another proxy serving the
builds itself, send the same headers on every app host (`add_header ... always;`, copied from
`(app_headers)` in `web/Caddyfile` with `{re.appbase.1}{re.appbase.2}` replaced by your domain,
such as `ranlab.dev`), except on the office editor's files and the help pages, which take their
own (`office_headers`, `help_headers`). Without them the apps work, but an injection bug in a page
could run script that reads the keys in it. After a WebClients upgrade, check the build:

```sh
node web/scripts/csp-inline.mjs web/Caddyfile e2e/.cache/WebClients/applications/{drive/dist-sso,account/dist,calendar/dist}
```

## Custom domains for organizations

An organization can use its own domain, such as `drive.acme.com` and `account.acme.com`
([admin.md, "Web addresses"](admin.md#web-addresses)).

**What the organization does.** It creates DNS records pointing its hosts at the server's
public host, for example with the server at `drive.example.net`:

```
drive.acme.com.      CNAME  drive.example.net.
account.acme.com.    CNAME  drive.example.net.
docs.acme.com.       CNAME  drive.example.net.
docs-rts.acme.com.   CNAME  drive.example.net.
```

With the separate-hosts web apps (`vaultdrive-web`), also `docs-editor`, `office`, `calendar`,
`drive-api`, `account-api`, `calendar-api` and `docs-api`. A single wildcard record (`*.acme.com. CNAME
drive.example.net.`) covers them all. A records with the server's addresses work too.

**What the operator does.**

1. Set `VAULTDRIVE_PUBLIC_URL`; the DNS check compares the organization's hosts with its host.
2. In the admin panel, set the organization's domain and run **Check DNS** once the records
   are in place.
3. Certificates. `deploy/Caddyfile` and `web/Caddyfile` have a catch-all `https://` site with
   on-demand TLS: Caddy gets a certificate for a new host on its first visit, after asking
   the server at `http://vaultdrive:8080/internal/tls/ask?domain=<host>`, which says yes only
   for the server's own hosts and the app hosts of verified domains. That route is not
   forwarded from outside, and the server refuses it under `/api` or through a proxy
   (`X-Forwarded-For`).
   With another proxy, such as nginx, add server blocks (or a `server_name` pattern) for the
   organization's hosts like the ones above, with certificates for them; a wildcard
   `*.ranlab.dev` does not cover `drive.acme.ranlab.dev`, which needs `*.acme.ranlab.dev`.
   Pass the `Host` header on unchanged: the server tells organizations apart by it.
4. With single sign-on, add `https://account.<domain>/api/auth/sso/callback` to the
   provider client's redirect URIs.

## Monitoring

| Flag (env) | Effect |
|---|---|
| `-log-format json` (`VAULTDRIVE_LOG_FORMAT`) | structured JSON logs for a log collector; `text` by default |
| `-access-log` (`VAULTDRIVE_ACCESS_LOG`) | one line per request: request ID, route pattern, status, API code, duration, bytes, user ID, client address. Raw paths are never logged, since they can hold public-link tokens |
| `-metrics-addr 127.0.0.1:9090` (`VAULTDRIVE_METRICS_ADDR`) | the operations listener: Prometheus metrics at `/metrics`, totals at `/stats`, recent errors at `/errors` and the Alertmanager webhook `/alerts`; keep it off the public network |

Every response carries an `X-Request-ID` header. A request ID sent by a trusted proxy (`-trusted-proxies`) is kept, so one ID follows a request from the proxy's log to the server's. Load balancers can probe `GET /healthz` (the process is up) and `GET /readyz` (the database answers).

The main metrics are `vaultdrive_http_requests_total{route,status,code}`, `vaultdrive_http_request_duration_seconds{route}`, `vaultdrive_http_in_flight`, `vaultdrive_auth_logins_total{result}`, `vaultdrive_auth_refreshes_total{result}`, `vaultdrive_sessions_ended_total{reason}` and database pool gauges. A rise in refreshes with `result="invalid"` is what unexpected sign-outs look like.

[monitoring.md](monitoring.md) has every metric, the ready-made Prometheus, Alertmanager and Grafana stack in `deploy/monitoring`, and its alerts.

## Backups

The compose file takes a backup every day into the `vaultdrive-backups` volume
(`/backups/set`): the database (SQLite or Postgres) and every block it names, keeping the
newest 7 snapshots and one for each of the 4 weeks before them. The database holds the locked
keys and SRP verifiers, so keep backups as private as the server, and copy them off the
machine together with `vaultdrive.env`, which is not in them.

```sh
docker compose exec vaultdrive vaultdrive backup -dir /backups/set         # one more snapshot now
docker compose exec vaultdrive vaultdrive verify-backup -from /backups/set -deep
docker compose stop vaultdrive
docker compose run --rm --no-deps vaultdrive restore -from /backups/set -replace
docker compose start vaultdrive
```

[runbook.md](runbook.md) is the step-by-step procedure (install, back up, restore, update and
roll back, with RPO/RTO and the off-site copy). [backup-restore.md](backup-restore.md) explains
what a backup holds, the schedule and its settings, restoring onto other backends, the alerts,
and what a backup does not cover. The audit signing key is not in backups: save it once
(runbook.md, 2.4).

To also keep certificates, back up the `caddy-data` volume; Caddy can always get new ones, so
it is optional.

Each drill of the runbook, with measured restore times, is recorded in
[backup-drill.md](backup-drill.md).

## Upgrades

Follow [runbook.md, section 4](runbook.md#4-update--roll-back). In short, from a release tag
rather than a branch:

```sh
cd vaultdrive/deploy
docker compose exec vaultdrive vaultdrive backup -out /backups/before-upgrade
git fetch --tags && git checkout <new tag>
docker compose up -d --build --wait                  # returns when (healthy)
docker compose exec vaultdrive vaultdrive migrate    # every migration applied
```

On start, the new version migrates the database schema if it needs to. Before it changes
anything it writes a copy of the old database to `/data/migration-backups/` and logs the path;
see [storage.md](storage.md#schema-migrations). `docker compose exec vaultdrive vaultdrive
migrate` shows the schema version. Going back to an older version is not supported, and an
older version refuses to open a database a newer one has migrated: put the backup taken
before the upgrade back into an empty database instead (runbook.md, 4.2).

Caddy's image is pinned by digest in `compose.yaml` and moves with vaultdrive's releases;
`docker compose pull caddy && docker compose up -d caddy` after an update fetches it.

## Running without Docker

Needs Go (the version in `go.mod`).

```sh
go build -o vaultdrive ./cmd/vaultdrive
cp deploy/vaultdrive.env.example /etc/vaultdrive.env  # edit it; set VAULTDRIVE_DATA too
./vaultdrive user add -config /etc/vaultdrive.env -name alice -email alice@example.com
./vaultdrive serve -config /etc/vaultdrive.env
```

Put any TLS reverse proxy in front (the `deploy/Caddyfile` works with `reverse_proxy
127.0.0.1:8080` in place of `vaultdrive:8080`), keep the server on `127.0.0.1`, and set
`VAULTDRIVE_PUBLIC_URL`. A minimal systemd unit:

```ini
[Unit]
Description=vaultdrive
After=network-online.target

[Service]
User=vaultdrive
ExecStart=/usr/local/bin/vaultdrive serve -config /etc/vaultdrive.env
Restart=on-failure
NoNewPrivileges=true
ProtectSystem=strict
ReadWritePaths=/var/lib/vaultdrive

[Install]
WantedBy=multi-user.target
```

## Commands

| Command | What it does |
|---|---|
| `vaultdrive serve` | Runs the server. |
| `vaultdrive user add -name NAME -email EMAIL [-quota-gb N]` | Creates an account. |
| `vaultdrive user delete -name NAME` | Deletes an account and everything it owns: files, shares, public links, sessions, and its memberships in other people's shares. Its blocks are removed by the next garbage collection. An account alone in its own organization is deleted with it; one that shares an organization with other users is refused. |
| `vaultdrive user prune -prefix PREFIX [-older-than 24h]` | Deletes every account whose login name starts with `PREFIX` and that is at least that old. For throwaway test accounts: the iOS client test runs sign up `ci-ios-<run>` accounts, so `user prune -prefix ci-ios- -older-than 6h` from cron cleans them up. |
| `vaultdrive user disable-2fa -name NAME` | Removes every second factor of an account. Recorded in the account's audit log (`operator.user_2fa_disable`) and in the operator log as `cli:<system user>`, as are `user 2fa-grace` (`operator.member_2fa_grace`) and `user delete` and `prune` (`operator.user_delete`, operator log only). |
| `vaultdrive domains list [-json]` | Lists every organization's web address and the hosts it needs a certificate for, reading the database without changing it. `deploy/proxy/customer-certs.sh` runs it; it needs no operator account. |
| `vaultdrive user 2fa-grace -name NAME` | Gives an organization member a new grace period to set up two-factor authentication, for one locked out by the organization's requirement with no administrator to let them in. |
| `vaultdrive backup -out DIR` / `-dir SET` | Writes a consistent backup of the database and blocks to `DIR`, or adds a snapshot to the backup set `SET` and prunes it ([backup-restore.md](backup-restore.md)). |
| `vaultdrive verify-backup -from DIR [-deep]` | Checks a backup without restoring it. |
| `vaultdrive restore -from DIR [-replace]` | Restores a backup into the configured database and block store; the server must be stopped. |
| `vaultdrive migrate [-apply]` | Shows the database schema version and pending migrations; `-apply` applies them (after a backup copy). Every other command migrates on start anyway. |
| `vaultdrive healthcheck [-url URL]` | Exits 0 when the server answers its ping route. The image's `HEALTHCHECK` uses it. |
