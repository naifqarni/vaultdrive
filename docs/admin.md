# Admin panel

A small web page for whoever runs the server: the **operator**, not the admins of the
organizations on it (they manage their users in the Account app, as on Proton).
For the hosted service, the step-by-step walk-through is
[guides/operator-guide.md](guides/operator-guide.md), and customers' administrators get
[guides/customer-admin-guide.md](guides/customer-admin-guide.md). The in-app administrators' reference is [docs/admin/](admin/README.md).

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
  kept for a year (`-audit-retention`), or as long as the organization's administrators
  chose ([retention.md](retention.md)).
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
- **Reset two-factor** is for someone who lost their phone or security key. It removes their
  authenticator app, its recovery codes and every security key, and signs them out
  everywhere; their password, keys and files are not touched. Where their organization
  requires two-factor sign-in of them, their next sign-in can only set up a new factor (at
  once, with no grace period, and never locked out); elsewhere they sign in with their
  password and add one when they like. They are emailed at their first address and their
  verified recovery email. Accounts that sign in through an identity provider are refused:
  reset them there. People posing as a locked-out user are a classic attack, so check who
  is asking through a channel you already trust (a call back on a known number, their
  manager), and write how in **Reason**, which goes in the operator log (the organization's
  audit log records the reset without it). The panel says whether an email reached them; if
  not, tell them yourself. The "set up a new factor now" rule lasts the organization's grace
  period from the reset (at least a day); after that the organization's usual rules apply. An
  organization's administrators can reset their own members; this button is for the
  people they cannot reset, such as an organization's owner.

**Confirming it is you.** Reset two-factor, turning off an organization's allowed networks,
adding, disabling, enabling or resetting another operator, and making an API token ask for your password and a new code from
your authenticator app (each code works once), even though you are signed in: a panel left
open, or a stolen session cookie, is then not enough to take a protection off someone. A
wrong password or code counts towards the sign-in limits and is in the operator log as
`operator.confirm_failed`; after five in one session the session ends. API tokens cannot do these. (Changing an organization's identity
provider or its realm's administrator does not ask for it yet.) With `VAULTDRIVE_ADMIN_PASSWORD_ONLY`
(development servers only) the password alone is enough.

**Calendars go with the account.** Deleting an account here, and an organization
administrator deleting a member whose account the organization made (`DELETE
/core/v4/members/{id}`, which closes the account), permanently deletes every calendar the
account owns, as Proton does when an account is deleted: the calendars' keys are locked to
the account's addresses, which go with it. That includes calendars the person shared with
colleagues: the colleagues lose them, every event included, and their apps are told the
calendar is gone. It cannot be undone. Before deleting someone whose calendars others still
use, hand those over: the owner (or an administrator signed in as a managed member) exports
the calendar from the Calendar app's settings as an .ics file, and a colleague imports it
into a calendar of their own and shares that one. The person's memberships of colleagues'
calendars only end; those calendars stay. Leaving the organization (an account that keeps
existing), being disabled or being suspended deletes no calendar.

Every action is written to the operator log with the operator who took it, and to the
audit log (`audit_events`, actor `operator`), where the organization's admins see it.

## Export and delete an organization

For a hosted customer who leaves, an organization's row in **Organizations** has
**Export data** and **Delete…**.

**Export data** downloads one `organization-<id>-<date>.tar.gz` with everything the
server keeps for the organization:

- `tables/<table>.jsonl`: its rows, one JSON object per line (users, addresses, keys,
  volumes, shares, links, revisions, blocks, calendars, contacts, the audit log, ...).
  Bytes that are not text are `{"base64": "..."}`.
- `blocks/<id>`: the encrypted blocks of its files, named by `blocks.id`.
- `manifest.json`: the organization, the export time and schema version, row counts per
  table, and every file with its size and SHA-256. `MissingBlocks` lists blocks that a row
  names but the block store no longer has (an upload that never finished).

Everything stays encrypted as the server holds it: files and names with the members'
keys, the keys with the members' passwords. The server's own credentials (sessions, API
and SCIM tokens, second factors, the identity provider's secret, join links) are left out,
and so are the members' data recovery contacts, whose rows hold key copies together with
the token that opens them.
Treat the file as carefully as the data itself. The export is logged as
`operator.org_export`.

**Delete…** asks for the organization's name and a grace period (7 days unless you
change it, at most 90). The organization is suspended at once, its owners are emailed the
date, and the row shows **Deleting on <date>** with **Cancel deletion** and **Delete now**.
Cancelling lifts the suspension, unless the organization was suspended before. When the
period ends, the garbage collector's next run (`-gc-interval`) deletes the organization,
its accounts and their data, and its realm in our single sign-on; the blocks become
stray files that the same collector removes. A legal hold refuses the deletion, and one
placed during the grace period stops it: the row then shows why, and the deletion is
tried again on each run until the hold is released or you cancel. Each step is in the
operator log and the audit log (`operator.org_delete_scheduled`,
`operator.org_delete_cancelled`, `operator.org_delete`).

## Email

Every email the server sends for a user (invitations, sign-up and shared-link codes,
activity digests, calendar invitations, deletion notices) goes through the mail outbox:
it is stored first, sent in the background, and tried again with growing pauses (1, 5 and
30 minutes, 2 and 6 hours) while the provider refuses it. The **Email** tab lists the
outbox with each message's kind, recipient, subject, tries and the provider's last error,
never its text (sign-up and shared-link codes are hidden from the subject too, and so is the whole subject of a share or calendar invitation, which names the file, calendar or event). A message given up after its last try stays as **Failed** for 7 days with
its text, so you can **Send again** once the provider works, or **Discard** it; a failed
code is not kept, since it has expired by then. A waiting
message can be sent at once. Sent messages are listed, without their text, for 7 days.
The summary line counts failed and waiting messages, and says when the server has no
email set up (SMTP), in which case messages wait until it has.

## Creating an organization

**Organizations, Create organization** makes a company's organization in one step: its
name, its web address ([Web addresses](#web-addresses)), how many users it may have, its storage
pool, its first administrator's email and, with our single sign-on, its email domain and whether
everyone needs two-factor. The web address is set before the invitation goes out, so its link
already uses `account.<address>` (`POST /api/organizations` takes it as `"Domain"`).

With email set up (SMTP and `VAULTDRIVE_PUBLIC_URL`), the administrator is **invited**: they
get an email with a link, open it, and choose their own password. Their browser makes their
keys then, and you never hold a password of theirs.

**Nothing is emailed when you create the organization.** Its web address needs a minute or two
for its certificate, and you may still be setting up its sign-in, so a link sent at once could
open on a certificate warning. The organization's page shows **Administrator's invitation:
Not sent**. Once the web address shows **Working** and the sign-in looks right, press **Send
invitation** (`POST /api/organizations/{id}/invite`). If the address does not work yet, a
warning shows above the button, which then says **Send anyway**; it does not stop you. An
invitation you have not sent waits however long you take. The link works for 7 days
from when it is sent. After that the page shows when it was sent and to whom, and **Send
again** emails a new link and stops the old one. A script that has set everything up can pass
`"SendInvite": true` to `POST /api/organizations` to send it at once.

Without email, for an address on the server's own domain (which receives no mail), or when
you untick the invitation, the administrator gets an account with a **one-time password**
instead, which the panel shows once. Pass it on; they sign in with it and change it.

Either way, they then:

1. set up the organization, which makes its key in their browser (the server cannot make it
   for them). On their first sign-in the Account app asks for this before anything else, and
   it cannot be put off; Drive reminds them on each visit until it is done. The name you gave the
   organization is filled in;
2. add users, or ask you to set up single sign-on below.

An account that already exists can also start an organization by itself, from the same
Organization profile page; it then appears in the panel.

Once the key exists, the organization's administrators land on **Organization, Overview**
in the Account app. It shows their subscription (the plan, seats and storage), seats and
storage used, how many active accounts have
two-factor sign-in and a way to recover their data, and a setup checklist that puts what
needs attention first: the organization key, the custom domain (which only you set),
single sign-on, user provisioning, requiring two-factor sign-in and the outside-sharing
policy. A Policies list shows what the organization enforces (two-factor sign-in, single
sign-on, sharing outside the organization and the watermark), each with a link to the page
that changes it. From it they can email a reminder to the accounts without two-factor sign-in or
recovery. The figures come from `GET /core/v4/organizations/overview`, which only the
organization's administrators can read and which counts only their own organization.

The organization's administrators read their own audit log in the web app under
Organization, Activity monitor: the "Organization" tab lists what was done to users,
sharing and settings, including what you did from this panel, and the "Accounts" tab the
sign-ins and security changes of the users they pick. The log is always on, holds only
their organization, and cannot be wiped from the web app.

## Our single sign-on

For hosted customers, the server can run sign-in itself: each organization gets its own realm
in **our** Keycloak, and its people sign in there. The customer needs no identity provider of
their own, and we set the security rules (password policy, brute-force protection,
two-factor). Set `VAULTDRIVE_KEYCLOAK_URL`, `VAULTDRIVE_KEYCLOAK_CLIENT_ID` and
`VAULTDRIVE_KEYCLOAK_CLIENT_SECRET` ([self-hosting.md](self-hosting.md)); the service account is
a client of Keycloak's master realm with client credentials and the `admin` role.

**Keep the service account's token small.** Keycloak's `admin` role takes in every realm's
management roles, so a token that lists roles grows with each realm. At about 130 realms it
stops fitting in a request, and Keycloak answers 431 to every admin call. Remove the `roles`
client scope from the service account's client (master realm, Clients, the client, Client
scopes, remove `roles`). Its token then stays about 1 KB whatever the number of realms, and
it keeps its rights, which Keycloak reads from its own records. With
`kcadm.sh`: `kcadm.sh delete clients/<client UUID>/default-client-scopes/<roles scope UUID> -r master`.

**One step for a new customer.** In **Create organization**, fill in *Email domain for our
sign-in* (`acme.com`). Besides the organization and its first administrator, the server then:

1. makes the realm (named after the organization, such as `acme-holding`): sign-in by email
   address, no self-registration, brute-force protection, a 12-character password policy,
   English and Arabic, first and last names optional (so nobody is stopped by Keycloak's
   "Update your profile" page), and its frontend address set to the public one;
2. registers the `vaultdrive` client in it, with the redirect address
   `https://account.<domain>/api/auth/sso/callback` (and the organization's custom domain, once
   verified), PKCE and the back-channel logout address;
3. makes the realm's first user (the organization's owner by default) with a temporary
   password, shown once. It is a normal user of the realm: your team runs the realm, and no
   customer is ever made an administrator of it or given its console;
4. sets the organization's single sign-on to the realm for the email domain, with **Require
   single sign-on** on.

An organization made before can get its realm from its row, under **Our sign-in**. If any step
fails, the realm is deleted again, so trying again starts clean.

**Their web address.** *Create organization* also offers *Web address*, filled in from the
organization's name: `acme` gives the organization the custom domain `acme.<our domain>`, so
its people use `https://drive.acme.<our domain>` and sign in at `https://account.acme.<our
domain>` (the apps find each other by their first label, so the customer's name comes second).
Names the server or its neighbours use (`drive`, `sso`, `www`, ...) are refused. With a
wildcard DNS record for our domain the check passes at once; otherwise the server checks
unverified domains again every five minutes for a week, so the address starts working as
soon as its records do. Whenever a domain becomes verified or is removed, the realm's
sign-in addresses follow. A customer's own domain (`acme.com`) still works the same way, from
the organization's row.

Each customer's hosts need a certificate. The all-in-one image gets them on its own
(on-demand TLS, `web/Caddyfile`). Behind another proxy, issue one for the customer's hosts
(`drive`, `account`, `docs`, `docs-rts`, `docs-editor`, `calendar`, `office` and the `-api`
hosts under `acme.<our domain>`), or a wildcard `*.acme.<our domain>`, and route them to the
web container with the `Host` header unchanged.

**What the customer's administrator does.** They sign in to Drive with the temporary password,
choose their own, and set up an authenticator app when two-factor is on. They add their people
from Drive's Users page (below), with addresses on the domain; each person then signs in to
Drive with that address. As with
any single sign-on, a person's keys are made and unlocked in their own browser; the realm only
says who they are.

**Managing people from Drive.** The customer's administrators can also do all of this from
the web app they already use: **Users and addresses** in the Account app, signed in to Drive
with their own account. The realm follows:

| In the Users page | In the realm |
| --- | --- |
| **Add user** with an address on the sign-in domain (the app's invitation) | The person is made with no password, and the realm emails them a link to choose one (and to set up two-factor when it is on). The link works for 7 days and ends in Drive. Their account here is made at once, as at a first sign-in, so they show in the list; their keys are still made in their own browser. No join link is sent. |
| **Add user** with an address elsewhere | Nothing: they are invited by email as before. |
| An address on the domain given to a user with a password, when single sign-on is required | The person is added and emailed the link; at their first sign-in there they move to single sign-on. |
| **Disable** / **Enable** | The person is disabled / enabled there too. Enabling also lifts a suspension the sync had copied here. |
| **Delete** | The person is deleted there first, so they cannot sign in again and come back as a new member. If the realm cannot be reached, nothing is deleted and the app shows the error. |

The realm emails through the server's own mail settings (`VAULTDRIVE_SMTP_*`), which it is
given when it is made and again before each email. Without them, adding a person on the
domain is refused with a message saying so. People added in the realm's console still get
their account at their first sign-in.

**People leaving.** Disabling or deleting a user in the realm suspends their account here and
ends their sessions at the next sync, within a minute (the server syncs every realm each
minute; **Sync now** does it at once). Enabling them again lifts that suspension. The
organization's owner is never suspended this way, and a realm that answers with no users at
all changes nothing, so a broken realm cannot lock a company out. When a user's session ends in
Keycloak (they sign out, or an administrator signs them out), Keycloak calls the back-channel
logout address and their sessions here end at once.

**From the organization's row:**

| Control | What it does |
| --- | --- |
| Open the realm's console | Keycloak's own console for the realm, for your team. |
| Sync now | Sets the client's redirect addresses again (after a custom domain is verified) and syncs the members. |
| Require / Stop requiring two-factor | Whether new users must set up an authenticator app. |
| Reset password or add user | A new temporary password for a realm user who lost theirs, or a new user on the domain. Never an administrator of the realm. |
| Delete the realm and its sign-in | After you type the realm's name: the realm with its users, and the organization's single sign-on. Accounts and files stay; people cannot sign in until single sign-on is set up again. |

Every change is in the audit log (`operator.org_realm_*`, `sso.member_deactivated`,
`sso.member_reactivated`, `sso.member_promoted`, `sso.member_demoted`, `sso.backchannel_logout`).

**A realm the customer already has.** Our Keycloak may already hold a realm for a customer,
run by the team that runs Keycloak and used by the customer's other apps (chat, meetings, ...),
with all their people in it. Attach that realm instead
of making one: in the organization's row, under **Our sign-in**, fill in *Attach the
customer's existing realm*. The server checks that the realm exists and adds only its own
`vaultdrive` client to it (refusing if the realm already has a client of that name, which
stays theirs). It never changes the realm's settings or users:

- **Two-factor** is set in the realm's own console; the panel's switch is not offered.
- **Drive's Users page** does not add, disable or delete people in an attached realm. People
  are managed in the realm, and get their Drive account at their first sign-in.
- **Detach** (or deleting the organization) removes Drive's client only. The realm and its
  users stay.

The sync works the same as for a realm we made: someone disabled or deleted in the realm is
suspended here within a minute. **Reset or add a realm administrator** is refused: the realm's
users and passwords are managed by whoever runs the realm, not from Drive. Drive's client is removed by the ID it had when it was added,
so a client of the customer's made later under the same name is never touched.

**Matching people by realm instead of by email domain.** A realm we made, or one attached with
*one domain they own*, signs in addresses on that email domain, wherever they are typed, and no
other organization may use the domain. Customers whose people use shared mail domains
(`gmail.com`) list those domains instead (*email domains it signs in*). The organization's
sign-in is then matched by its **own web address**: people sign in at
`https://account.<their address>`, and only there; on our main host, those addresses are not
sent to the realm. Several organizations may list the same shared domain, but not a domain
that another organization signs in by domain. The same choice is in the generic **Single
sign-on** form (*on its own web address only*).

Since the realm vouches for these addresses, a realm's administrator could give someone an
address that belongs to a person outside the company. An account made this way therefore holds
its address *unvouched* unless the domain is one the operator gave the organization: it stands
for the account inside its organization only, and shares or invitations from anyone else to
that address go to its real owner as an outside invitation. A provider matched by realm also
never moves password accounts to single sign-on, even when it is required.

**Administrators from a realm group.** Set **Admin group** (for example `drive-admins`, a
top-level group in the realm) and, at each sync, every single sign-on member in that group
becomes an administrator of the organization; someone who leaves the group, or is disabled,
stops being one. Membership of the group is Drive admin rights: members, policies, links,
single sign-on and the audit log. Administrators chosen in the web app, and the owner, are
never demoted by the sync. A group the realm does not have changes no one and shows as the sync's error. Files stay
end-to-end encrypted, so a new administrator has no copy of the organization's key at first:
an administrator who has it grants it in the web app (Users, the member's row), as for any new
administrator. Emptying the field keeps everyone's role as it is.

**Roles and teams from realm groups.** The admin group gives the **Owner** role. Two more
groups give narrower roles: **User Admin group** (people and groups; needs the organization
key, granted in the web app as above) and **Security Admin group** (policies, single sign-on,
the audit log; needs no organization key, and someone left with only this role loses any copy
they had). Someone in several groups holds every role they give. For an administrator the
realm made, roles are read-only in the web app: they change in the realm. Emptying all three
fields hands those administrators over to the web app, as they are.

Set **Team group** (for example `drive-teams`) and each of its direct subgroups becomes a
team in Drive, named after the subgroup, holding the organization's active members who are
in it and enabled in the realm. Nobody outside the organization is ever added. These teams
belong to the organization's owner and are read-only in Drive; unlike teams made in Drive,
they do not take in their owner, so sharing with one invites exactly its members (sharing
stays end-to-end encrypted: someone added later gets what is shared from then on). A
subgroup that goes away takes its team with it. Emptying the field keeps the teams as
ordinary teams of the owner. A team group the realm does not have changes no team.

**What stays in Drive.** Storage, sharing rules, public links, the watermark and the key
profile are set in Drive, not in the realm; the watermark only by the organization's administrators. Drive checks those
values, asks before removing anyone's access, and records who changed them; realm attributes
can do none of that.

**Who can let a new browser in.** Whoever controls the realm can reset a member's password
and sign in as them. A new browser still needs one of the member's own browsers, their backup
password, or an administrator, who resets the member's keys through the organization key. An
organization's administrators can turn that last way off (`PUT
/core/v4/organizations/device-approval {"AdminApproval": 0}`); then the realm alone can never
reach a member's files. Turning it back on needs an Owner who holds the organization key, so
someone the realm just made an administrator cannot reopen it. Waiting requests go back to the
member when it is turned off.

**In front of Keycloak.** The reverse proxy must pass `/realms/` (sign-in), `/resources/` and,
for customers' administrators, `/admin/` (the realm consoles and their API) to Keycloak.

| Admin API route | |
| --- | --- |
| `GET /api/organizations/{id}/realm` | `{Available, Realm}`: whether the service is set up, and the realm with its console, issuer, member counts, two-factor and last sync. |
| `POST /api/organizations/{id}/realm` | `{EmailDomain, Realm?, AdminEmail?, AdminName?, TwoFactor?, RequireSingleSignOn?}` makes it all; the answer carries the `TemporaryPassword` once. |
| `PUT /api/organizations/{id}/realm` | `{TwoFactor?, AdminGroup?, UserAdminGroup?, SecurityAdminGroup?, TeamGroup?}`. Two-factor only for a realm we made. |
| `POST /api/organizations/{id}/realm/attach` | `{Realm, EmailDomain?, RealmDomains?, AdminGroup?, RequireSingleSignOn?}`: attach an existing realm. Either `EmailDomain` (match by domain) or `RealmDomains` (match by the organization's web address). |
| `POST /api/organizations/{id}/realm/sync` | Sync now. |
| `POST /api/organizations/{id}/realm/admin` | `{Email, Name?}`: reset a realm user's password, or add a user (refused for an attached realm). |
| `DELETE /api/organizations/{id}/realm?confirm=<realm>` | Delete the realm (an attached one: only Drive's client) and the organization's single sign-on. |
| `POST /api/auth/sso/backchannel-logout` (public) | OpenID Connect back-channel logout, for any provider set on an organization. |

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
provider manage who has an account (SCIM 2.0, `internal/server/idp_scim.go`).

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
- **Deactivate a user**: the account is suspended and its sessions end at once, with the
  sessions it opened as other members, and the public links it holds or made stop opening
  (on its own files and calendars, and on colleagues' folders and shared drives). Activating
  it again lifts that suspension, and no other: an account the operator suspended stays
  suspended, and unsuspending the organization in the panel does not bring back someone the
  provider deactivated.
- **Remove a user**: the same as deactivating. The account and its files are kept until an
  administrator deletes the user, because encrypted files cannot be brought back after a
  mistaken delete. Deleting the member in Drive is what hands over their shared drives,
  detaches the organization's addresses or closes the account, and removes their links.
  Closing the account also deletes the calendars it owns, those shared with colleagues
  included ("Calendars go with the account", above): hand them over first.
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
| `GET`, `PUT`, `PATCH /scim/v2/Users/{id}` | Reads or changes `active`, `name`, `displayName`, `externalId`, `title`, the enterprise extension and the storage tier. Other attributes are accepted and not kept. |
| `DELETE /scim/v2/Users/{id}` | Removes the entry and suspends the account. |
| `GET /scim/v2/Groups` | Always empty. |

The provider can also choose each member's **storage tier**, and keeps HR attributes
(department, manager, title) on the entry. See [scim.md](scim.md) for the attributes and
how to map them in Keycloak, Microsoft Entra ID and Okta.

## Web addresses

Each organization can have its own web address under the server's domain, such as
`acme.ranlab.dev` for a server at `drive.ranlab.dev`: its people use
`https://drive.acme.ranlab.dev`, `https://account.acme.ranlab.dev` and so on, and see only their
company's sign-in there. The parent domain is the server's own (its public host without the
first label), or `VAULTDRIVE_CUSTOMER_DOMAIN` when set, for example `drive.ranlab.dev` to make
`acme.drive.ranlab.dev`. One address per organization.

Set it when creating the organization (**Web address** in the dialog), or later on the
organization's page under **Web address**: type the name and **Save**. The panel then shows
three steps:

1. **Address points here.** Names under the server's own domain are covered by its wildcard DNS
   record (`*.ranlab.dev`), so the check passes at once when you save. The server looks up
   `drive.<address>` and `account.<address>` and accepts a CNAME to its public host or the same
   addresses as that host. Until it passes, it is checked again every five minutes for a week.
2. **Security certificate.** A wildcard certificate for `*.ranlab.dev` does not cover
   `drive.acme.ranlab.dev`, so each organization needs its own, for all 11 hosts. With Caddy
   this happens on demand. With nginx, `deploy/proxy/customer-certs.sh` (run every minute by
   `deploy/proxy/systemd/vaultdrive-customer-certs.timer`) reads the list of addresses with
   `vaultdrive domains list -json` on the server, gets a certificate with certbot for each
   verified address that has none, writes a server block from
   `deploy/proxy/customer-host.conf.template`, tests and reloads nginx, and removes the block and
   certificate of an address that is gone. The panel shows the certificate's state, checked over
   TLS from the server, and when it expires.

   The script needs no operator account or token: the command reads the database, which root on
   the server can read anyway, and prints only names. With Docker, put this in
   `/etc/vaultdrive/customer-certs.env`:

   ```
   VAULTDRIVE_DOMAINS_CMD=docker exec vaultdrive vaultdrive domains list -json
   ```

   Installed without Docker, run it as the server's user with its config:
   `VAULTDRIVE_DOMAINS_CMD=runuser -u vaultdrive -- vaultdrive domains list -json -config /etc/vaultdrive.env`.
   The command only reads: it refuses to run where there is no database, or when the database is
   behind its binary, rather than list nothing.

   To run the script on another machine, give it an `https://` `VAULTDRIVE_ADMIN_URL` and
   `VAULTDRIVE_OPERATOR_TOKEN_FILE` with an operator **API token** instead (Operators, API
   tokens). An API token expires (365 days at most), so the local command is the better choice. When
   the script cannot read the list it stops with a message saying why (`journalctl -u
   vaultdrive-customer-certs`) and changes nothing.
3. **Sign-in follows.** The organization's realm in our single sign-on sends people back to the
   new address.

The server's own hosts are refused, and so is an address inside another organization's.
Organizations that still have a customer's own domain from before keep working; the panel offers
only to remove it.

Once verified:

- **Only the organization's own accounts sign in on its hosts.** Anyone else gets the answer
  an unknown name gets.
- **Once the address works, the organization's accounts sign in there only.** "Works" means
  verified, and used: one of its accounts has reached the server there with a session, which
  needs the DNS, the certificate and the proxy to all work. Until then they can also use the
  server's main host, so a half-finished setup locks no one out. After it, the main host (and
  every other host) answers their names as unknown ones, refuses their password, single
  sign-on and recovery phrase, and stops their sessions there, renewals and session hand-offs
  included. Personal accounts and organizations without an address keep the main host. The
  organization's **Web address** card in the panel shows which it is. If the address breaks
  (a certificate that cannot be renewed, a DNS change), **Allow the main address** opens the
  main host to the organization's accounts for up to a week
  (`PUT /api/organizations/{id}/domain/main-address` with `{"Hours": n}`; `DELETE` ends it
  early). **Mark as not used yet** forgets the first use (`DELETE
  /api/organizations/{id}/domain/home-used`), for an address marked before it really worked. All
  three are in the audit log, as is the first use, with the account that made it. Not covered yet:
  the docs, office and file-block tokens an app already holds keep working on the main host
  until they expire (minutes), and "is this name taken" at public sign-up still answers for
  these accounts. Native apps of the organization's people must use the
  organization's own API hosts (`drive-api.<domain>`, `account-api.<domain>`).
- **A name typed on the sign-in page goes to the organization's identity provider** when it
  has one (Single sign-on above), except for accounts that have a password. The sign-in page
  also shows a "Sign in with single sign-on" button that goes there without an address;
  nothing sends the browser there on its own.
  Add `https://account.<domain>/api/auth/sso/callback` to the client's redirect URIs; the
  panel shows it.
- **Every email links to the address of the organization its recipient belongs to**, whichever
  host the sender used: the first administrator's invitation (also when sent again), member
  invitations, reminders, share and calendar invitations, and activity emails. People outside
  any organization, and people invited to sign up, get the server's own address, where their
  personal account lives. The single sign-on callback the panel shows uses the address too.
  Public links and block URLs follow the host the request came on.
- **A session works only on its own organization's host.** Signed in to one organization, a
  session is refused on another's host on every request, not only at sign-in.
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
ssh -N -L 8081:127.0.0.1:8081 you@your-server
# and browse to http://localhost:8081
```

The panel speaks plain HTTP, so keep it where only the machine itself reaches it:

- **Without Docker**, set `VAULTDRIVE_ADMIN_ADDR=127.0.0.1:8081`. The server logs a warning at
  start when the address covers every interface (`:8081`, `0.0.0.0:8081`, `[::]:8081`).
- **With `compose.admin.yaml`**, the panel listens only on vaultdrive's address in a Docker
  network of its own (`admin`, `172.30.81.0/29` by default), which no other container joins.
  Caddy, Keycloak, Synapse and the other containers of the stack cannot reach it; the host's
  `127.0.0.1:8081` can. If that subnet is taken on the machine, set `VAULTDRIVE_ADMIN_SUBNET`
  and `VAULTDRIVE_ADMIN_IP` (an address in it) in `deploy/.env`.
- Never publish it on a public address or put it behind the public proxy. To let a colleague
  in, make them an operator account; they use their own SSH tunnel.

## Operators

Everyone who runs the server has their own **operator account**: a name, a password and an
authenticator app (TOTP: 1Password, Google or Microsoft Authenticator, and the like). Signing
in needs all three, and each code works once. Operators are not accounts of the drive: they
cannot sign in to the apps, and users cannot sign in here.

**Development servers only: password-only sign-in.** Starting the server with
`-admin-password-only` (`VAULTDRIVE_ADMIN_PASSWORD_ONLY=1`) lets operators set up an account
without an authenticator app and sign in with the password alone (a code that is typed must
still be right). It is off by default; never turn it on for a server with real customers.
While it is on, the server logs a warning at start, and the sign-in page and every panel page
say so. The limits on failed sign-ins stay the same. Turned off again, sessions and API tokens
signed in without a code stop working at once, and an operator set up without an app cannot
sign in (the panel answers only "Wrong name, password or code"; the server log says why) until
another operator (or `vaultdrive operator reset`) resets them for a new setup code, with which
they add one.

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
  app, sessions and tokens stop working, and you get a new setup code for them. It asks for
  your own password and code first (see [Confirming it is you](#suspending-deleting-quotas)),
  because whoever gets the setup code gets the account.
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

## The first operator

There is no shared admin token. The first operator account, like every account after it on a
server with none active, comes from the server's command line:

```sh
docker compose exec vaultdrive vaultdrive operator add -name <you>
```

It prints a one-time setup code, valid for 24 hours. On the panel's sign-in page choose
**Set up an account with a setup code**, enter it, choose a password and enroll an
authenticator. Scripts use personal API tokens made under **Operators** (the browser tests take
one as `E2E_ADMIN_TOKEN`).

## Security

- Separate listener, off unless configured; keep it off the internet. If you do put it
  behind your reverse proxy, use its own host name over HTTPS, and preferably restrict it
  to your own addresses. The panel records and rate-limits the address each request
  comes from; it believes `X-Forwarded-For` only from proxies named for it in
  `-admin-trusted-proxies` (`VAULTDRIVE_ADMIN_TRUSTED_PROXIES`, addresses or networks), never
  from those of `-trusted-proxies`, so that neither the public proxy nor another container
  on its network can choose the address it records. Behind a proxy of its own, name that
  proxy there. The compose files set none: the operator log records the address requests
  reach the panel from, which through the published loopback port is the Docker network's
  gateway.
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
| `GET /api/overview` | Counts: users, suspended, organizations, sessions, used and allotted bytes, sign-up mode, invitations, and `Mail` (waiting, sent, failed) with `MailConfigured`. |
| `GET /api/users?q=&offset=` | 50 users per page, newest first. |
| `PUT /api/users/{id}/quota` | `{"MaxSpace": bytes}` |
| `POST /api/users/{id}/suspend`, `.../unsuspend` | |
| `DELETE /api/users/{id}?confirm=<login name>` | |
| `POST /api/users/{id}/2fa/reset` | `{"Password", "Code", "Reason"}`: removes the account's second factors (see [Suspending, deleting, quotas](#suspending-deleting-quotas)); answers `MustSetUp` (its organization requires a factor, so its next session can only set one up) and `Emailed`. Session only. The user list shows `Authenticator`, `SecurityKeys` and `SSO`. |
| `GET /api/organizations?q=&offset=` | 50 organizations per page. |
| `PUT /api/organizations/{id}/limits` | `{"MaxSpace": bytes, "MaxMembers": n}`; 0 means the server's default. |
| `POST /api/organizations/{id}/suspend`, `.../unsuspend` | Suspends, or unsuspends, every account of the organization. |
| `DELETE /api/organizations/{id}?confirm=<name>` | Deletes the organization with all of its accounts and their data, now. `confirm` is its name, or its ID while it has none. |
| `POST /api/organizations/{id}/deletion` | `{"Confirm": "<name>", "GraceDays": 7}`: suspends the organization and deletes it when the grace period (1 to 90 days) ends; answers `DeleteTime`. The organization list shows `DeleteTime`, `DeleteBy` and `DeleteError`. |
| `DELETE /api/organizations/{id}/deletion` | Cancels a scheduled deletion. |
| `GET /api/organizations/{id}/export` | The organization's export, a `.tar.gz` (see [Export and delete an organization](#export-and-delete-an-organization)). |
| `GET /api/organizations/{id}/sso` | The organization's identity provider, without its secret, and the redirect URI to register. |
| `PUT /api/organizations/{id}/sso` | `{"Domain", "Issuer", "ClientID", "ClientSecret", "Enabled", "Required", "MatchBy", "RealmDomains"}`; an empty secret keeps the stored one, and `Required` left out keeps the stored policy. `MatchBy` is `domain` (the default) or `realm`, which takes `RealmDomains` instead of `Domain` and signs in only on the organization's own web address. |
| `DELETE /api/organizations/{id}/sso` | Removes the provider. |
| `GET /api/organizations/{id}/networks` | The organization's allowed networks: `Enabled`, `IncludeGuests`, `Networks`. |
| `DELETE /api/organizations/{id}/networks` | `{"Password", "Code"}`: turns the list off, keeping it, and emails the organization's administrators. Session only. |
| `GET /api/mail?state=&q=&offset=` | The mail outbox, 50 messages per page, newest first, with `Counts` per state and `MailConfigured`. `state` is `waiting`, `sent` or `failed`; `q` is part of a recipient. |
| `POST /api/mail/{id}/retry` | Sends a failed or waiting message now, with a fresh set of tries; answers `{Sent, LastError}`. |
| `DELETE /api/mail/{id}` | Discards a message. |
| `GET /api/organizations/{id}/domain` | The organization's web address, its hosts, its DNS check and, once verified, its certificate (`?certificate=0` skips the TLS check). |
| `PUT /api/organizations/{id}/domain` | `{"Domain": "acme.ranlab.dev"}`; an address under the server's own domain is checked at once. |
| `POST /api/organizations/{id}/domain/check`, `DELETE /api/organizations/{id}/domain` | Checks the DNS now; removes the address. |
| `GET /api/domains` | Every organization's address, whether it is verified, and the hosts it needs certificates for (`deploy/proxy/customer-certs.sh`). |
| `GET /api/audit?q=&offset=` | 50 audit events per page, newest first. `q` is an organization ID, a user ID, a login name or the start of an action. |
| `GET /api/signup`, `PUT /api/signup` | `{"Mode": "open" \| "invite" \| "closed"}` |
| `POST /api/signup/invites`, `DELETE /api/signup/invites/{pattern}` | `{"Pattern": "alice@example.com" \| "@example.com"}` |
| `GET /api/me` | The operator signed in, and whether by session or token. |
| `GET /api/operators` | Every operator: name, status (`pending`, `active`, `disabled`), creator, last sign-in. |
| `POST /api/operators` | `{"Name", "Password", "Code"}`: a pending operator; answers its `SetupCode`. Session only. |
| `POST /api/operators/{id}/reset` | `{"Password", "Code"}`: see [Operators](#operators). Session only. |
| `POST /api/operators/{id}/disable`, `.../enable` | `{"Password", "Code"}`: see [Operators](#operators). Session only. |
| `GET /api/tokens`, `POST /api/tokens`, `DELETE /api/tokens/{id}` | Your API tokens; `{"Label", "Days", "Password", "Code"}` makes one and answers `Token` once. Making one needs a session. |
| `GET /api/operator-log?q=&offset=` | 50 entries per page, newest first. `q` is an operator's name, the start of an action, or text in its details. |
| `GET /api/operator-log/verify` | `{"Intact", "Entries", "HeadSeq", "HeadHash", "BrokenAt", "Problem"}` |

The sign-in page's own routes need no sign-in (but the header): `GET /api/state`,
`POST /api/login` `{"Name", "Password", "Code"}`, `POST /api/logout`,
`POST /api/enroll` `{"SetupCode", "Password"}`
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
