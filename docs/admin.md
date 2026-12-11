# Admin panel

A small web page for whoever runs the server: the **operator**, not the admins of the
organizations on it (they manage their users in the Account app, as on Proton).

It shows:

- **Users**: login name, address, storage used of its quota, organization, creation date and
  whether it is signed in or suspended. Search by name, address, user ID or organization ID.
  Click a user to change their quota, suspend or unsuspend them, or delete them.
- **Organizations**: organizations with a name or more than one user (every account that
  has used the apps also has a private organization of its own; those are not listed),
  with their users, pending invitations, storage and owner. Click one to set its limits:
  the storage its admins can share out among its users, and how many users it may have.
  An empty field uses the server's default (`-org-quota-gb`, `-plan-max-members`). A limit
  cannot go below what the organization already uses. A user's quota in an organization
  comes out of that storage, whether the organization's admin or the operator sets it.
  *Suspend* locks every account of the organization out at once: sessions end, sign-in is
  refused and public links stop working, and the data is kept. Unsuspending it lifts the
  suspension of every account in it, also of one you had suspended by itself before. *Delete* removes the
  organization with all of its accounts and their files, after you type its name; it
  cannot be undone.
- **Audit log**: security-relevant actions, newest first: sign-ins, password and two-factor
  changes, changes to users and roles, sharing, public links, permanent deletions and
  everything done in this panel (with the operator as "Operator"; the **Operator log** names
  the person). It shows who did it, in which organization, from which
  address and to which IDs; names of files are encrypted and never appear. Events are
  kept for a year (`-audit-retention`).
- **Sign-up**: who may create an account.
  - *Open*: anyone who can reach the server.
  - *Invite only*: only the addresses and domains on the list. `alice@example.com` lets in
    one account and is used up by it; `@example.com` lets in any address on that domain
    and stays. A username sign-up on the server's own domain counts as
    `name@<domain>`. This relies on email verification (SMTP, see
    [self-hosting.md](self-hosting.md#email)): without it, anyone who knows an invited
    address could use it.
  - *Closed*: nobody. The operator (`vaultdrive user add`) and organization admins can still
    add users.

  Until the mode is first changed here, `VAULTDRIVE_ALLOW_SIGNUP` decides between open and
  closed.

## What it can and cannot see

Only what the server already stores in the clear: login names, addresses, sizes, dates and
organization names. File and folder names, file contents and keys are encrypted by the
clients and stay that way: nothing in the panel can decrypt them, and it has no way to sign
in as a user.

## Suspending, deleting, quotas

- **Suspend** signs the account out everywhere, refuses every new sign-in (the apps show
  "This account has been suspended by the server administrator"), and stops its public
  links. Nothing is deleted; **Unsuspend** restores everything.
- **Delete** removes the account and everything it owns, like `vaultdrive user delete`.
  Type the login name to confirm. An account that shares an organization with other users
  is refused: an organization admin removes it first (or suspend it instead).
- **Quota** sets the account's storage limit. The apps pick it up at their next event poll.

Every action is written to the operator log with the operator who took it, and to the
audit log (`audit_events`, actor `operator`), where the organization's admins see it.

## Creating an organization

**Organizations, Create organization** makes a company's organization in one step: its
name, how many users it may have, its storage pool, and its first administrator's email.

With email set up (SMTP and `VAULTDRIVE_PUBLIC_URL`), the administrator is **invited**: they
get an email with a link that works for 7 days, open it, and choose their own password. Their
browser makes their keys then, and you never hold a password of theirs. Until they do, the
organization's row offers **Send the administrator's invitation again**, which emails a new
link and stops the old one (`POST /api/organizations/{id}/invite`).

Without email, for an address on the server's own domain (which receives no mail), or when
you untick the invitation, the administrator gets an account with a **one-time password**
instead, which the panel shows once. Pass it on; they sign in with it and change it.

Either way, they then:

1. open Settings, Multi-user support, and enable it, which makes the organization's key in
   their browser (the server cannot make it for them);
2. add users, or ask you to set up single sign-on below.

An account that already exists can also start an organization by itself, from the same
Multi-user support page; it then appears in the panel.

The organization's administrators read their own audit log in the web app under
Organization, Activity monitor: the "Organization" tab lists what was done to users,
sharing and settings, including what you did from this panel, and the "Accounts" tab the
sign-ins and security changes of the users they pick. The log is always on, holds only
their organization, and cannot be wiped from the web app.

## Single sign-on

An organization can sign its members in through its own identity provider over OpenID
Connect. Keycloak is the provider this is tested against; any provider that publishes
`/.well-known/openid-configuration` and signs ID tokens with RS256 should work.

Open the organization in the Organizations tab and fill in **Single sign-on**:

| Field | What to enter |
| --- | --- |
| Email domain | The domain of the members' addresses, such as `example.com`. One organization per domain. |
| Issuer URL | The provider's issuer, such as `https://keycloak.example.com/realms/acme`. It must be https. The server reads its metadata when you save, so a wrong URL fails at once. |
| Client ID, client secret | A confidential client you registered at the provider, with the standard (authorization code) flow. The secret is stored in the database and never shown again; leave the field empty to keep it. |

In the provider, set the client's redirect URI to the one the panel shows:
`https://account.<your domain>/api/auth/sso/callback`.

What happens then:

- Someone types an address on that domain on the sign-in page and is sent to the provider.
  The provider must confirm that address as verified (`email_verified`).
- An address with no account yet gets one in the organization on its first sign-in, inside
  the organization's user limit and with the server's sign-up quota. The organization needs
  its key and identity set up first (an administrator does that in the web app, under
  Organization); until then the panel says so and new members are refused.
- An account that already has a password keeps signing in with it. That includes the
  organization's own administrators, so turning the provider on cannot lock them out.
- A single sign-on member has no password. Each of their browsers keeps a device secret that
  unlocks their keys; a new browser is let in with their backup password, from another
  browser they are signed in on, or by an administrator. The server never sees the secret
  ([docs/inventory/sso.md](inventory/sso.md)).
- **Require single sign-on** (off by default) ends that exception for the organization's
  users. A user with a password and an address on the organization's domain is sent to the
  provider like everyone else. On their first sign-in through it they are asked for their
  password once more: it unlocks their keys in that browser and becomes their backup
  password. From then on the server refuses the password for sign-in. The move is in the
  organization's audit log as "User moved to single sign-on". The organization's owner is
  left out, so there is always one account that can sign in if the provider is down; so is
  anyone whose address is not on the organization's domain. Switching the policy off does
  not move anyone back: a moved account stays a single sign-on account.
- **Turn off** stops sign-in through the provider and keeps the settings; **Remove** deletes
  them. The members' accounts and files stay, but they cannot sign in until a provider is
  set again.

### Setting up Keycloak

In the Keycloak admin console, in the realm your people are in:

1. **Clients, Create client.** Client type OpenID Connect, a client ID such as `vaultdrive`.
2. Turn **Client authentication** on (a confidential client) and leave **Standard flow** on.
3. **Valid redirect URIs**: `https://account.<your domain>/api/auth/sso/callback`.
4. Save, open the **Credentials** tab and copy the client secret.
5. The issuer URL is `https://<keycloak host>/realms/<realm>`.

Each person needs an email on the organization's domain, marked as verified in Keycloak.

`TestKeycloakSignIn` runs the whole sign-in against a real Keycloak. It is skipped unless a
realm is named:

```sh
VAULTDRIVE_TEST_KEYCLOAK_ISSUER=http://127.0.0.1:8089/realms/acme \
VAULTDRIVE_TEST_KEYCLOAK_BROWSER=$PWD/e2e/scripts/keycloak-login.mjs \
go test -run TestKeycloakSignIn ./internal/server/
```

The realm needs a client `vaultdrive` with the secret `kc-test-secret` that accepts
`http://127.0.0.1:*` as redirect URI, and a user `bob` (password `bob-password`) with the
verified address `bob@acme.test`; `VAULTDRIVE_TEST_KEYCLOAK_CLIENT_ID`, `_CLIENT_SECRET`,
`_USER`, `_PASSWORD` and `_EMAIL` change those. Without `_BROWSER` an HTTP client fills in
Keycloak's form in place of a headless browser.

`e2e/scripts/keycloak-account-flow.mjs` does the same through Proton's real Account app: the
address typed on the sign-in page, Keycloak's login page, the "Join organization" screen
with a backup password, and Drive; then, on a browser the account has not used, the device
approval screen and the backup password. The header of the script lists what it needs.

`e2e/scripts/keycloak-org-policies.mjs` checks "require single sign-on" and user provisioning
the same way, on an organization made by `e2e/tests/org-onboarding.spec.ts`: the owner keeps
a password and turns provisioning on from the Single sign-on page; a person Keycloak knows
but the directory does not is refused; provisioned over SCIM they join and open Drive;
deactivated, their open session ends and they cannot sign in, and reactivated they can; a
member who had a password is sent to Keycloak, enters the old password once, and from then
on it is their backup password. It changes the accounts it uses, so each run needs a fresh
organization.

### What the organization's administrators see

In the web app, an administrator of the organization opens **Settings,
Organization, Single sign-on** (`web/org-sso`, patched in by
`web/scripts/org-sso.mjs`; `GET` and `PUT /core/v4/organizations/sso`).

- Before the operator has set the organization's email domain, the page
  says that single sign-on is not set up and to ask the operator.
- After that it shows whether sign-in is on, the domain, how many people
  have signed in through the provider, and the redirect URI to enter in the
  provider. The administrator can switch sign-in on and off and change the
  issuer, the client ID and the client secret. The secret is never shown; an
  empty field keeps the stored one. A new issuer is asked for its metadata
  before it is saved.
- **Require single sign-on** is on the same page, for the policy described above.
- The email domain stays with the operator, here in the panel: nothing
  proves that an organization owns a domain, and whoever holds a domain's
  sign-in gets every new address on it.
- A change is in the organization's audit log as "Single sign-on settings
  changed".

### User provisioning (SCIM)

With single sign-on set up, an administrator of the organization can let the identity
provider manage who has an account (SCIM 2.0, `internal/server/scim.go`).

1. In the web app, **Settings, Organization, Single sign-on**, press **Turn on
   provisioning**. The page shows the **SCIM base URL** (`https://<your domain>/api/scim/v2`)
   and a **SCIM token**. The token is shown once; the server keeps only its hash. **Make a
   new token** replaces it, **Turn off provisioning** refuses it and keeps the directory.
2. In the provider (Okta, Microsoft Entra ID, or another SCIM client), enter the base URL
   and the token as a bearer token, and map the user name to the email address. The
   address must be on the organization's single sign-on domain.

What the provider can then do:

- **Assign a user**: the address is entered in the organization's directory. The account
  and its keys are still made in that person's browser at their first single sign-on; the
  server cannot make keys for them. A seat is taken at that first sign-in, not before.
- While provisioning is on, **only assigned, active addresses** get a new account at their
  first sign-in. Without provisioning, anyone the provider signs in on the domain gets one.
- **Deactivate a user**: the account is suspended and its sessions end at once. Activating
  it again lifts that suspension, and no other: an account the operator suspended stays
  suspended, and unsuspending the organization in the panel does not bring back someone the
  provider deactivated.
- **Remove a user**: the same as deactivating. The account and its files are kept until an
  administrator deletes the user, because encrypted files cannot be brought back after a
  mistaken delete.
- **Rename a user**: a single sign-on account takes its display name from the provider.
- People who were members before provisioning are listed, so the provider matches them by
  email address instead of failing to create them.

The organization's owner cannot be deactivated or removed through SCIM. The address
(`userName`) cannot be changed. Groups are not provisioned: `GET /Groups` answers an empty
list. A token only ever sees and changes its own organization's users. Every change is in
the organization's audit log ("User provisioned by the identity provider" and so on).

| SCIM route | |
| --- | --- |
| `GET /scim/v2/ServiceProviderConfig`, `/ResourceTypes`, `/Schemas` | What is supported: patch and filter, no bulk, sort or ETags. |
| `GET /scim/v2/Users` | The directory. `filter=userName eq "..."` or `externalId eq "..."`, `startIndex`, `count` (at most 200). |
| `POST /scim/v2/Users` | Assigns an address. `409 uniqueness` when it is taken. |
| `GET`, `PUT`, `PATCH /scim/v2/Users/{id}` | Reads or changes `active`, `name`, `displayName`, `externalId`. Other attributes are accepted and not kept. |
| `DELETE /scim/v2/Users/{id}` | Removes the entry and suspends the account. |
| `GET /scim/v2/Groups` | Always empty. |

## Custom domains

An organization can have its own base domain, such as `acme.com`, so that its people use
`https://drive.acme.com`, `https://account.acme.com` and so on. A subdomain of the server's
own domain works too: `acme.ranlab.dev` (apps at `drive.acme.ranlab.dev`, ...) for a server at
`drive.ranlab.dev`. One domain per organization.

Open the organization in the Organizations tab and fill in **Custom domain**:

1. Enter the base domain (`acme.com`, without `drive.` or `https://`) and **Save**. The
   server's own hosts and domain are refused, and so is a domain inside another
   organization's.
2. The organization creates DNS records for its hosts, pointing at the server's public host
   (the panel names it): CNAMEs for `drive`, `account`, `docs` and `docs-rts` (and
   `docs-editor`, `calendar`, `drive-api`, `account-api`, `calendar-api`, `docs-api` with the
   separate-hosts web apps), or one wildcard `*.acme.com`.
3. **Check DNS**. The server looks up `drive.<domain>` and `account.<domain>` and accepts a
   CNAME to its public host or the same addresses as that host. The panel shows what it found
   wrong. The domain is used only once a check passed; run it again after any DNS change.
   It needs `VAULTDRIVE_PUBLIC_URL`.

Once verified:

- **Only the organization's own accounts sign in on its hosts.** Anyone else gets the answer
  an unknown name gets, or, if their own organization has a custom domain, a message that
  sends them there. The organization's people can still use the server's main host.
- **Sign-in goes straight to the organization's identity provider** when it has one
  (Single sign-on above), whatever name is typed, except for accounts that have a password.
  Add `https://account.<domain>/api/auth/sso/callback` to the client's redirect URIs; the
  panel shows it.
- **Links use the organization's hosts**: public links, block URLs and links in mail sent
  for actions taken there.
- Session cookies stay host-only, as on the main host.
- With `deploy/Caddyfile` or the `vaultdrive-web` image, Caddy gets the certificates on
  demand ([self-hosting.md](self-hosting.md#custom-domains-for-organizations)).

**Remove** stops using the domain at once. Each node reads the verified domains every 30
seconds, so on several nodes a change shows up everywhere within that time.

## Turning it on

The panel is off by default. Set `VAULTDRIVE_ADMIN_ADDR` (`-admin-addr`), the address it
listens on. It is served only there, never on the public API listener.

With Docker Compose, start with `compose.admin.yaml`, which publishes the panel on the
machine's loopback address only:

```sh
docker compose -f compose.yaml -f compose.admin.yaml up -d                      # API-only stack
docker compose -f compose.yaml -f compose.web.yaml -f compose.admin.yaml up -d  # with the web apps
```

Then make your own operator account (next section) and open the panel through an SSH
tunnel from your computer:

```sh
ssh -L 8081:127.0.0.1:8081 you@your-server
# and browse to http://localhost:8081
```

## Operators

Everyone who runs the server has their own **operator account**: a name, a password and an
authenticator app (TOTP: 1Password, Google or Microsoft Authenticator, and the like). Signing
in needs all three, and each code works once. Operators are not accounts of the drive: they
cannot sign in to the apps, and users cannot sign in here.

**The first operator.** On the server:

```sh
vaultdrive operator add -name alice
# with Docker Compose:
docker compose exec vaultdrive vaultdrive operator add -name alice
```

It prints a **setup code**, valid for 24 hours and good once. In the panel, choose **Set up an
account with a setup code**, enter it, choose a password (at least 12 characters), add the
key shown to the authenticator app and enter the code it shows. The account is then active;
sign in with it.

**More operators.** Signed in, open **Operators**, **Add operator**. The panel shows the new
person's setup code once; pass it on, and they set up their own password and app the same
way. Nobody else ever sees either.

On the same tab:

- **Disable** signs the operator out at once, stops their API tokens and refuses their
  sign-in; **Enable** lets them back in.
- **Reset password and app** is for someone who lost either: their password, authenticator
  app, sessions and tokens stop working, and you get a new setup code for them.
- Nobody disables or resets their own account here, and the last active operator cannot be
  reset, so the panel always has someone who can sign in.
- **Your API tokens**: scripts send `Authorization: Bearer vdop_...` and act as you, in your
  name in the operator log. A token lasts 1 to 365 days (90 by default), is shown once, and
  can use the API but cannot add or change operators or make tokens. Revoke it here, or with
  `DELETE /api/tokens/{id}` using the token itself.

**Locked out?** The commands work on the server's database, without the panel:

```sh
vaultdrive operator list
vaultdrive operator reset -name alice      # a new setup code; the old password and app stop working
vaultdrive operator disable -name alice
vaultdrive operator enable -name alice
vaultdrive operator verify-log             # checks the operator log's chain
```

They are written to the operator log as `cli:<system user>`.

## Operator log

The **Operator log** tab lists everything operators did, newest first, numbered from 1: who
(the operator's name, or `cli:<user>` for the commands), what (`operator.user_suspend`,
`operator.org_sso`, ...), on what (IDs and settings), when, and from which address, with the
request ID the audit log also carries. It includes sign-ins, failed sign-ins with the name that
was typed, sign-outs, setting accounts up, and adding, disabling, resetting and enabling
operators and tokens. Reading lists is not logged.

The log is append-only:

- The database refuses to change or delete an entry (triggers on `operator_audit`), and
  retention never removes any; it is kept for as long as the server is.
- Each entry carries the SHA-256 of its fields and of the entry before it, and
  `operator_audit_head` the last number and hash. The tab, `GET /api/operator-log/verify` and
  `vaultdrive operator verify-log` walk the chain and say where it breaks: an entry changed,
  one missing, or the newest ones removed.
- Someone who can write to the database could still rewrite the whole chain. Note the latest
  number and hash the tab shows from time to time, somewhere else: a later log must hold that
  hash at that number.

## Upgrading from the shared token

Before operator accounts, one shared `VAULTDRIVE_ADMIN_TOKEN` signed everyone in, and the
audit log could only say "operator". After the upgrade:

1. Nothing signs in with the token any more, in the browser or as a bearer token for scripts.
2. While no operator account is active, the sign-in page offers **Set up the first operator
   with the shared admin token**: enter the token and your name, and you get a setup code for
   that account (running it again before the account is set up replaces the code).
   `vaultdrive operator add` on the server does the same without the token.
3. As soon as one operator account is active, the token does nothing at all, the log says
   `operator.shared_token_retired`, and the server warns at start while it is still set.
   Remove `VAULTDRIVE_ADMIN_TOKEN` from `vaultdrive.env` or the config file.
4. Scripts that sent the token: make an API token under **Operators** and send that instead.
   The browser tests (`E2E_ADMIN_TOKEN`) take such a token too.

Browsers signed in with the token are signed out by the upgrade.

## Security

- Separate listener, off unless configured; keep it off the internet. If you do put it
  behind your reverse proxy, use its own host name over HTTPS, and preferably restrict it
  to your own addresses.
- Each person has their own account with a password (PBKDF2-SHA256, 600,000 rounds) and a
  TOTP second factor; a code works once. Ten failed sign-ins from one address, or for one
  name, (100 from everywhere) lock sign-in for 15 minutes. Setup codes and API tokens are
  random, stored only as SHA-256 hashes, and setup codes expire after 24 hours.
- Signing in gives the browser a random session cookie (`HttpOnly`, `SameSite=Strict`, and
  `Secure` over HTTPS) valid for 12 hours, kept on the server as a hash, so signing out,
  disabling or resetting an operator ends it at once.
- Every request that changes something must carry the `X-Vaultdrive-Admin: 1` header,
  which another site cannot add, so cross-site request forgery is refused.
- The page has a strict Content Security Policy (no inline scripts, no framing) and never
  inserts server text as HTML.

## API

Scripts use the same API with an operator's API token, `Authorization: Bearer vdop_...`
(plus `X-Vaultdrive-Admin: 1` on changes). Errors are an HTTP status with `{"Error": "..."}`.

| Route | What it does |
|---|---|
| `GET /api/overview` | Counts: users, suspended, organizations, sessions, used and allotted bytes, sign-up mode, invitations. |
| `GET /api/users?q=&offset=` | 50 users per page, newest first. |
| `PUT /api/users/{id}/quota` | `{"MaxSpace": bytes}` |
| `POST /api/users/{id}/suspend`, `.../unsuspend` | |
| `DELETE /api/users/{id}?confirm=<login name>` | |
| `GET /api/organizations?q=&offset=` | 50 organizations per page. |
| `PUT /api/organizations/{id}/limits` | `{"MaxSpace": bytes, "MaxMembers": n}`; 0 means the server's default. |
| `POST /api/organizations/{id}/suspend`, `.../unsuspend` | Suspends, or unsuspends, every account of the organization. |
| `DELETE /api/organizations/{id}?confirm=<name>` | Deletes the organization with all of its accounts and their data. `confirm` is its name, or its ID while it has none. |
| `GET /api/organizations/{id}/sso` | The organization's identity provider, without its secret, and the redirect URI to register. |
| `PUT /api/organizations/{id}/sso` | `{"Domain", "Issuer", "ClientID", "ClientSecret", "Enabled", "Required"}`; an empty secret keeps the stored one, and `Required` left out keeps the stored policy. |
| `DELETE /api/organizations/{id}/sso` | Removes the provider. |
| `GET /api/audit?q=&offset=` | 50 audit events per page, newest first. `q` is an organization ID, a user ID, a login name or the start of an action. |
| `GET /api/signup`, `PUT /api/signup` | `{"Mode": "open" \| "invite" \| "closed"}` |
| `POST /api/signup/invites`, `DELETE /api/signup/invites/{pattern}` | `{"Pattern": "alice@example.com" \| "@example.com"}` |
| `GET /api/me` | The operator signed in, and whether by session or token. |
| `GET /api/operators` | Every operator: name, status (`pending`, `active`, `disabled`), creator, last sign-in. |
| `POST /api/operators` | `{"Name"}`: a pending operator; answers its `SetupCode`. Session only. |
| `POST /api/operators/{id}/reset`, `.../disable`, `.../enable` | See [Operators](#operators). Session only. |
| `GET /api/tokens`, `POST /api/tokens`, `DELETE /api/tokens/{id}` | Your API tokens; `{"Label", "Days"}` makes one and answers `Token` once. Making one needs a session. |
| `GET /api/operator-log?q=&offset=` | 50 entries per page, newest first. `q` is an operator's name, the start of an action, or text in its details. |
| `GET /api/operator-log/verify` | `{"Intact", "Entries", "HeadSeq", "HeadHash", "BrokenAt", "Problem"}` |

The sign-in page's own routes need no sign-in (but the header): `GET /api/state`,
`POST /api/login` `{"Name", "Password", "Code"}`, `POST /api/logout`,
`POST /api/bootstrap` `{"Token", "Name"}`, `POST /api/enroll` `{"SetupCode", "Password"}`
(answers the authenticator key `Secret` and its `otpauth://` `URI`) and
`POST /api/enroll/confirm` `{"SetupCode", "Code"}`.

## Shared drives of an organization

An organization administrator can make shared drives
(`POST /drive/organization/volumes`): volumes that belong to the
organization and not to a person.

- Each drive has a name and a storage allowance. The allowance comes out of
  the organization's storage pool, next to what is given to members, and the
  drive's files count against it and not against anyone's own storage.
- The drive's keys are encrypted to the administrator who made it. Other
  people open it as members of its main share, invited like to any shared
  folder. An administrator who is not a member sees the drive's name only.
- When the administrator who holds a drive is removed or leaves, the drive
  goes to another administrator who is a member of it. If there is none,
  the removal is refused until one is added.
- A member who leaves the organization loses their membership of its drives.
- The web client has a **Shared drives** page in the sidebar
  (`web/shared-drives`, patched in by `web/scripts/shared-drives.mjs`). It
  lists the drives a person can open. Administrators also see the drives
  they are not a member of, by name, and get **New shared drive** (name and
  size in GB). The administrator who holds a drive gets **Share** on it,
  which is the same dialog as for any folder: add people, choose view or
  edit. Opening a drive shows it like any shared folder.
- A drive made on that page has its share passphrase encrypted to the root
  folder's key as well as to the administrator, like any shared folder.
  Proton's Share dialog needs that. A drive made straight through the route
  with the passphrase encrypted to the administrator only still works, but
  has to be shared through the invitation routes.
- The list (`GET /drive/organization/volumes`) gives each drive's root
  folder as `LinkID`, and `Holder` for the administrator who holds it. The
  root folder of a drive carries a `Membership` block for its holder, since
  clients take a volume that is not "My files" and has no membership for a
  synced computer, which is read-only.
- The administrators who manage a drive (its holder, or an organization
  administrator who is a member of it with full rights) rename it
  (`PUT /drive/organization/volumes/{volumeID}` with `VolumeName`, and the
  root folder's new name encrypted to the share key as `Name`) and delete it
  (`DELETE /drive/organization/volumes/{volumeID}`). Deleting removes
  everything in it for every member at once, its history on the Activity
  page included, and gives its allowance back to the organization. The
  Shared drives page offers both to the holder, next to **Share**.
- Items moved to the trash inside a drive are restored with the **Undo** of
  the notification; the **Deleted files** page lists "My files" only.
- There is no route to change a drive's allowance yet.
