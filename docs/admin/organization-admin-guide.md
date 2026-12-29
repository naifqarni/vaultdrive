# Organization admin guide

This guide is for the people who run an organization on a vaultdrive server: its owner and
its administrators. The person who runs the server itself is the **operator**; their panel
is described in [docs/admin.md](../admin.md). Some steps can only be done by the operator,
and this guide says so where that is the case. If we host the service for you, see also
[the hosted service's admin guide](../guides/customer-admin-guide.md).

[العربية](organization-admin-guide.ar.md)

## How to read this guide

It describes what the server does on `main`. Some settings have no page in the web app yet
and can only be changed through the server's API; the guide says **API only** for those.
Server routes are the same ones the web app calls. Routes that start with `/api/` belong to
the operator panel.

**Who may do it** names the administrator roles that can use a feature (see
[Roles](#3-roles)).

File contents and file and folder names are end-to-end encrypted. Nothing in the
organization console, the audit log or the reports can read them: items show up as IDs and
owners, never as file names.

---

## 1. Getting started

An organization is created in one of two ways:

- **By the operator**, from the operator panel. The first administrator gets an email
  invitation that works for 7 days and chooses their own password. Without email set up on
  the server, they get a one-time password instead, which the operator passes on.
- **By an existing account**, from the Account app's **Multi-user support** page (in
  organization settings; some screens call this area *Users and addresses*). Any account can
  do this unless the operator has turned organizations off. It becomes the organization's
  owner.

The first step after that is always the same: on the Multi-user support page, enable
multi-user support. This makes the **organization key** in your browser; only an Owner can
do it. The server only stores the key and cannot make it for you. Until it exists you cannot
invite new people by email. Until then, an administrator also sees **Finish setting up
\<name\>** in the Account app, which cannot be put off, and a notice in Drive that can be put
off for the session.

Limits per organization are set by the operator: by default **100 users** and a **10 TiB
storage pool**. When the organization has a license, the lower of the two applies (see
[Licensing and seats](#12-licensing-and-seats)). Ask the operator to change them.

### The Overview page

**Overview** is the first item of the organization settings. Every administrator sees it,
whatever their role, even before the organization key exists.

- **Users**: "X of Y", with the number of invitations not accepted yet, or else the seats
  left.
- **Storage**: used of the pool, and how much is assigned to users. *Assigned* adds up the
  quotas of accounts only. Quotas of pending invitations and of shared drives are also taken
  from the pool, so the pool can be full while this number looks lower.
- **Two-factor sign-in** and **Account recovery**: the share of active accounts (joined,
  enabled, not suspended) that have an authenticator app or security key, and that can be
  recovered.
- **Setup**: Organization key, Your own domain, Single sign-on, User provisioning (SCIM),
  Two-factor sign-in required, Accounts with two-factor sign-in, Accounts that can be
  recovered, Sharing outside the organization. Steps that only the operator can do are shown
  as such and not counted. "Two-factor sign-in required" counts as done only when it is
  required of everyone, or when single sign-on is required.
- **Subscription**: the plan; seats "X of Y in use", with a **Manage users** button; the
  organization's storage and how much is used; and the license: when it renews or ends, or
  that it has no end date. A badge says Active, Ending soon (30 days or less), "Expired: renew
  soon" or "Expired: read-only". To add seats or storage, or to renew, contact your provider.
- **Policies**: Two-factor sign-in, Single sign-on (only once the operator has set it up),
  Sharing outside the organization, and Watermark (Off, "On for every file", or "On for every
  file, shares cannot turn it off"), each with a **Change** link to its page.
- **At a glance**: active accounts, administrators, suspended, signed in with single
  sign-on, guests, linked organizations, shared drives. *Suspended* counts accounts the
  operator or your identity provider suspended, not members an administrator disabled.

The two **Send a reminder** buttons email the enabled accounts concerned. Each kind can be
sent once an hour, and only with email set up on the server. Who may do it: Owner, Security
Admin.

## 2. Inviting and removing members

There are three ways to add someone. Each takes a seat: **pending invitations count against
the user limit**.

| Way | What happens |
| --- | --- |
| **Invite by email** (a new person) | Asks for your password. The server makes the account and emails a link that works for **7 days**. Sending the invitation again makes a new link and stops the old one. This needs the organization key and email (SMTP) on the server; without email, create the user with a password instead. |
| **Create with a password** | Asks for your password. The account is made at once and is managed by the organization. |
| **Invite an existing account** on the server | Nothing is emailed. The person accepts or declines in their own account settings. These invitations do not expire. Only an account that is alone in its own organization can be invited; every other case gets one answer: "This address can't be invited. Only accounts on this server that are not in another organization can be invited". |

When the organization is full you see "The organization has no users left", "Not enough
storage left in the organization", or, when a license sets the limit, "All seats of the
license are taken. Remove a user or extend the license".

People invited by email are **private** by default: administrators cannot read their files
or sign in as them. The operator can change this for the whole server.

You can also:

- set each member's storage quota (it comes out of the organization's pool, together with
  pending invitations' quotas and shared drives). A member on a storage tier can't be changed
  by hand (see [Storage tiers](#storage-tiers));
- rename them;
- sign them out everywhere (**Revoke sessions**), or list their sessions and end one
  (API only: `GET /core/v4/members/{id}/sessions`, `DELETE .../sessions/{uid}`);
- use **Access account** to sign in as an enabled member whose keys the organization
  manages. Who may do it: Owner only.

**Disabling a member** (the member's actions, **Disable user**; **Enable user** undoes it) signs them out everywhere, and every later sign-in, by password,
single sign-on, recovery phrase or invitation link, is refused with "Your organization's
administrator has disabled your account". A disabled administrator loses all administrator
rights. You cannot disable yourself or the organization's owner. A pending invitation
cannot be disabled; withdraw it instead. Public links the member made do not open while they
are disabled, and work again once they are enabled. When someone leaves, disable them first: the shared drives they hold are then
listed for a new manager (see below), and nothing of their own drive changes hands until you
remove them.

**Removing a member** (asks for your password):

- You cannot remove yourself or the organization's owner, nor a member under a legal hold
  ("This account is under a legal hold of its organization and cannot be deleted or
  removed").
- A member who joined with their **own existing account** keeps that account and its files.
  They only lose the organization's access to their keys.
- A member the organization **created** (by password or email invitation) can no longer sign
  in: the account is closed, and its addresses and keys are removed. Their files are **not**
  deleted: they stay on the server until the operator removes them.
- Removing a pending email invitation also stops its link.

See [When a member leaves](#13-when-a-member-leaves) for what happens to their shares.

Who may do it: Owner, User Admin. Only an Owner can act on another administrator.

## 3. Roles

The server knows two kinds of member: **member** and **administrator**. One administrator
is the **owner**: the account that founded the organization. The owner always stays an
administrator, and cannot be disabled, removed or leave the organization.

Each administrator holds one or more of three roles, set in the Account app's **Edit user**
dialog:

| Role | Meant for | Needs the organization key |
| --- | --- | --- |
| **Owner** (shown in the app as *Organization Admin*) | everything | yes |
| **User Admin** | members and guests | yes |
| **Security Admin** | security policies, single sign-on, activity log, data retention | no |

How the roles work:

- **A role only narrows what an administrator can do.** It never makes a member an
  administrator: a member who is not an administrator gets nothing from Security Admin.
- An administrator with no role assigned holds Owner. Several administrators can hold
  Owner; only the founder has the protections above.
- An administrator must keep Owner or User Admin. Removing the last of them makes them a
  member again (asks for your password, and hands over any shared drive they hold). So in
  practice **Security Admin is given together with User Admin**.
- **Only an Owner** assigns roles, makes someone an administrator, and acts on another
  administrator ("Only an Owner can manage another administrator").
- A refused action answers "Your administrator role does not allow this". Someone who is not
  an enabled administrator gets "Only organization administrators can do this".
- **Actions that work through the organization key need it**, whatever the role. An
  administrator who hasn't been given the key yet gets "You need the organization key for
  this. An administrator who has it can grant it to you." This covers adding, inviting,
  editing, disabling and removing members, their addresses and keys, listing or ending their
  sessions, approving their devices, Access account, removing a guest, and assigning roles.
  An Owner who holds the key grants it from the person's row on the Users page (asks for
  your password).
- When the organization uses the operator's own sign-in service, **roles can come from groups
  there** (see [Groups, teams and storage from the sign-in
  service](#groups-teams-and-storage-from-the-sign-in-service)). Those roles are changed in
  the sign-in service, not in Drive: "This is managed in your organization's sign-in service,
  not in Drive". The Users page doesn't show which administrators these are.

| Action | Owner | User Admin | Security Admin |
| --- | :-: | :-: | :-: |
| Invite, create, edit, disable, remove members; quotas; members' sessions and devices; a new two-factor grace period | ✓ | ✓ | |
| Guests: list and remove | ✓ | ✓ | |
| Members report | ✓ | ✓ | |
| Storage tiers: list | ✓ | ✓ | |
| New-device approval setting: read | ✓ | | ✓ |
| Two-factor requirement and reminders, sharing policy, watermark, sign-in log switch | ✓ | | ✓ |
| Single sign-on settings | ✓ | | ✓ |
| Audit log: read, export, check integrity; audit log retention | ✓ | | ✓ |
| Allowed networks, session rules | ✓ | | ✓ |
| Legal holds: list | ✓ | | ✓ |
| Sharing report | ✓ | | ✓ |
| Overview, license status, shares that need a new manager | ✓ | ✓ | ✓ |
| Roles, Access account, organization key, name, logo and other settings, shared drives, linked organizations, SCIM, two-factor lock-out, placing and releasing legal holds, making and changing storage tiers, changing new-device approval | ✓ | | |

A User Admin can act on plain members and on themselves, not on other administrators.

## 4. Single sign-on (SSO) and SCIM provisioning

Single sign-on uses OpenID Connect (SAML is not supported).

**The operator** sets up the provider first: the organization's **email domain**, and the
provider's issuer, client ID and secret. Nothing proves that an organization owns a domain,
so only the operator can set or change the domain. Until then the page says that single
sign-on is not set up and to ask the operator.

**You** then manage it in the Account app under **Settings, Organization, Single sign-on**:

- turn sign-in on and off, and change the issuer URL, client ID and client secret (an empty
  secret keeps the stored one). The issuer must be https and reachable on a public address,
  and must answer as an OpenID Connect issuer;
- copy the redirect URI into your provider. It uses your organization's own web address if
  it has one;
- see how many people have signed in through it.

**Every change on this page asks for your password**, and your second factor if you have one.
Who may do it: Owner, Security Admin.

What members get:

- Anyone who types an address on the domain is sent to your provider, which must mark the
  address as verified. An address with no account yet gets one on first sign-in, within the
  user limit.
- **On your organization's own Account address**, the sign-in page offers **Sign in with
  single sign-on**, which goes to your provider without asking for an address first. Nothing
  happens on its own. When single sign-on is optional, the password form comes first and the
  single sign-on button under it. When it is required, the page shows only the button and a small
  **Sign in with a password** link for the owner; the form behind it still refuses everyone but
  the owner and addresses outside the domain. There is no "Create account" on this address.
- Accounts that already have a password keep using it, which includes administrators, so
  turning SSO on cannot lock you out.
- **Require single sign-on** (off by default) moves password users on the domain to the
  provider. Saving it **signs them out at once**; from then on their password and recovery
  phrase no longer sign them in: their name goes to the provider, and an app that asks for a
  password anyway gets "Incorrect login credentials", the same answer as for a name nobody
  has, so the sign-in never tells anyone who your members are. At their first sign-in through the
  provider their password becomes a backup password that unlocks their keys. Only the
  **owner** is left out, so one account can sign in if the provider is down. Turning the
  policy off does not move anyone back. The page asks you to confirm before requiring it.
- A disabled member cannot sign in through the provider either.

**SCIM** is on the same page. Who may do it: Owner only.

- **Turn on provisioning** needs single sign-on set up first, your password, and, when the
  organization has a license, a license that includes SCIM. It shows the **SCIM base URL** and
  a **token, shown once**. **Make a new token** replaces it (asks for your password and a
  confirmation); **Turn off provisioning** stops it and keeps the directory (asks for a
  confirmation).
- In your provider, enter the base URL and the token as a bearer token, and map the user name
  to the email address on the SSO domain.

Then your provider can:

- **assign** a user. The account and keys are still made in their browser at first sign-in.
  With a license, an assigned active entry takes a seat from the moment it is assigned;
- **deactivate** or **remove** a user: the account is suspended and its sessions end at once.
  Nothing is deleted. Reactivating lifts only that suspension;
- **rename** a user who signs in through single sign-on.

While provisioning is on, only assigned, active addresses get a new account. Groups are not
provisioned. SCIM keeps a user's job title and HR attributes, but the only one that changes
anything is `storageTier` (see [Storage tiers](#storage-tiers)). The owner cannot be
deactivated through SCIM. If the operator suspends the organization, SCIM is refused. Changes
appear in the audit log.

### Groups, teams and storage from the sign-in service

This applies only when your organization signs in through **the operator's own sign-in
service** (a Keycloak realm the operator made for you or attached), not to another OpenID
Connect provider. **The operator** chooses which groups there do what; you can't see or change
that setting, and sync problems are shown only to the operator.

- **Roles.** Members of the chosen groups become administrators with the matching role: Owner,
  User Admin or Security Admin. Someone in several groups holds each role they give. Only
  enabled single sign-on members with a verified address count, and the founding owner is never
  changed.
- These roles are **read-only in Drive**, and the groups change only the administrators they
  made: someone you made an administrator in Drive is left alone. An Owner can still give a
  group-made Owner or User Admin the organization key, which they start without.
- **Someone who leaves the group** becomes a member again, loses the key, and their shared
  drives are handed over. If they hold a shared drive no other administrator is in, they are
  kept until there is one.
- **Teams.** Each subgroup of a chosen team group becomes a team in Drive, read-only for
  everyone, owners included (at most 500 teams, names up to 100 characters).
- **Storage.** Subgroups of a chosen storage group put people on [storage
  tiers](#storage-tiers).
- The service is read **every minute**. If a group suddenly answers with nobody in it, nothing
  changes until the next read says the same, so one bad answer doesn't demote everyone.

### Approving a single sign-on member's new device

When a single sign-on member signs in on a new browser, it needs their keys. By default an
administrator can let it in: this **resets the member's keys** under a new passphrase, signs
them out on their other devices, removes those devices, asks them to choose a new backup
password, and emails them that a new device was let in. Approving needs Owner or User Admin and
the organization key.

You can turn this off, so that only the member's own signed-in browsers or their backup
password can let a new device in. Then whoever controls the sign-in service can't approve their
own browser into a member's files. API only: `GET`/`PUT /core/v4/organizations/device-approval`
with `AdminApproval` 0 or 1. Reading it: Owner, Security Admin. Changing it: an Owner chosen in
Drive, not one made by a group ("Only an Owner chosen in Drive can change who approves
devices"); turning it back on also needs the organization key. Turning it off sends waiting
requests back to the member. While it is off, members asking for approval see "Your
organization does not let administrators approve new devices. Use your backup password or one
of your signed-in devices."

## 5. Requiring two-factor authentication

You can require two-factor sign-in of **administrators** (the owner included) or of
**everyone**. The server enforces it. Who may do it: Owner, Security Admin.

**Grace period.** Members without a second factor get time to set one up.

- By default it is the server's (14 days, set by the operator). You can set your own, from 0
  to 90 days (API only: `GracePeriodDays` in `PUT /core/v4/organizations/require2fa`).
- Each member's deadline counts from when the requirement started or when they were added,
  whichever is later. Someone added after it started always gets at least 1 day.
- Turning the requirement on, or widening it from administrators to everyone, starts the
  grace period again. Narrowing it, saving it again, or changing the number of days does not:
  fewer days can end the grace period at once.
- You cannot require something that would apply to you at once while you have no second
  factor yourself: "Set up two-factor authentication on your own account first, or give
  members a grace period".

**After the grace period** a member without a second factor can only set one up. They can
read their account and settings, add an authenticator app or security key, and sign out.
Everything else is refused, Drive, Calendar, Contacts and the whole organization console
included: "Your organization requires two-factor authentication. Set it up in your account's
security settings to continue". As soon as they add a factor, the same session gets full
access again. These refusals are written to the audit log (at most once an hour per
account).

**Lock-out** (off by default; API only, the `TwoFactorLockout` organization setting; Owner
only, and only if you have a second factor yourself). When it is on, a member past the grace
period cannot sign in at all: "Your organization requires two-factor authentication, and the
time to set it up has passed. Ask an administrator of your organization to let you set it
up".

**A new grace period for one member** (API only: `PUT /core/v4/members/{id}/2fa-grace`; Owner,
User Admin) gives them the organization's grace period again from now, at least 1 day. It
works with or without lock-out.

Not covered: single sign-on accounts, guests, and an administrator signed in as a member.

The member list shows who has an authenticator app or a security key, and **Send a reminder**
emails those without one (once an hour, needs email on the server). If a member loses their
second factor, an Owner or User Admin resets it from the member's menu, **Reset two-factor
authentication**, after checking it is really them asking (call them back on a number you
know). It asks for your password and your own second factor, removes their app, recovery codes
and security keys, signs them out, emails them, and is audited. Where two-factor sign-in is
required of them, their next sign-in can only set up a new factor. Not for yourself, an Owner
(the operator does that) or single sign-on members (your identity provider does); another
administrator only by an Owner.

## 6. Sharing policies and outside sharing

**Who members can share with** (Account app, **Settings, Organization, Outside sharing**;
needs the organization key). Who may change it: Owner, Security Admin. The page also loads
linked organizations, which only an Owner may see, so at the moment it needs an Owner.

| Setting | Members can share with |
| --- | --- |
| **Guests and linked organizations** (default) | members of linked organizations, and anyone else as a guest: a view-only account that cannot upload, share or make links |
| **Linked organizations only** | members of organizations you linked |
| **Nobody outside the organization** | only members of this organization |

The other organization's policy counts too: "This person's organization does not accept
shares from outside it". Refused shares are recorded in the audit log. The same settings, on
both sides, decide who can be invited to a chat or ask to join one, and members an
organization disabled can't be reached there.

When a stricter setting would cut access people outside already have, saving asks first:
**Remove access from people outside?**, with how many people and invitations are affected.
**Remove and save** takes the access away at once, including your members' access to other
organizations' shares that the new setting no longer allows. Public links are not affected.

On the same page:

- **Linked organizations** (Owner only): **Create link code** makes a one-time code that
  works for 7 days; the other organization's administrator enters it with **Link**.
  **Unlinking takes back what either side shared with the other**, calendars included.
- **Guests** (Owner, User Admin): people outside who have guest accounts. **Remove** deletes
  the guest account and its access.

**Public links** can be switched off for the whole organization (API only: `PublicLinks` 0 or
1 in `PUT /core/v4/organizations/sharing-policy`). Off refuses new links, Drive and Calendar
("Your organization does not allow public links"), and makes existing ones stop working until
they are turned on again.

Expiry (at most 90 days ahead, if set), a password and a maximum number of opens are set **per
link** by the person who shares. A link can also be limited to listed email addresses, who
must enter a code sent to them. There is no organization-wide rule for expiry, passwords or
opens.

Other rules members meet:

- Nobody can give more access than they have, or change their own access. Only the owner of
  a share or an administrator of it can stop sharing.
- Share invitation emails are limited to 100 per account and 10 per address every 15 minutes.
- By default an administrator cannot add an address outside the organization's domains to
  their own account (the `SelfOutsideAddressesDisabled` setting; Owner only, and turning it
  off asks for your password).
- Password reset with a code by email or text message is off for your members unless you turn
  it on (`PasswordResetByCodeDisabled` set to `false`; Owner only, and it asks for your password).
  Even then each member turns it on themselves, administrators and managed members never can, and
  without a second factor the recovery mailbox or phone is enough to take over the account, so
  require two-factor sign-in first. Turning it off again stops codes already sent. Both, and each
  member's own choice, are in the audit log. Guests follow their own account's settings.
- An address on a domain another organization has claimed cannot be used for your members.

A **watermark** can be set for the organization's files (Owner, Security Admin). It
discourages and traces copies; it does not stop them ([docs/watermark.md](../watermark.md)).

## 7. Allowed networks

API only (`GET`/`PUT /core/v4/organizations/networks`). Who may do it: Owner, Security Admin.

You can limit access to your organization to listed networks.

- Up to **100 entries**, each an IPv4 or IPv6 address or range (CIDR), with an optional label.
  A list that is turned on must have at least one entry.
- It covers every signed-in request from every app, administrators and owner included, file
  downloads and uploads, and the password step of sign-in.
- Sign-in through single sign-on or a recovery phrase is not checked at that moment, but every
  request after it is.
- Guests are left out unless you turn on `IncludeGuests`. Public links and SCIM are not
  covered.
- Refused requests answer "Your organization only allows access from its own networks.
  Connect from an allowed network, or ask your administrator", and are written to the audit
  log (at most once a minute per account and address).
- **Lock-out guard:** you cannot turn on a list that leaves out the address you are saving
  from. If everyone is locked out anyway, the operator can switch the list off.
- A change reaches every server within about 10 seconds; open sessions are refused from their
  next request.

## 8. Sessions

Unless you set your own rules, your organization's sessions last at most **24 hours** from
sign-in and end after **1 hour** without use (an open app counts as use), the reauthentication
timeouts NIST SP 800-63B-4 recommends. The operator sets the server's limits, which no rule
goes past (180 days by default, ended after 90 days without use).

**Session rules** for your organization (API only:
`GET`/`PUT /core/v4/organizations/session-policy`; Owner, Security Admin):

- **Maximum session length**: 1 to 4,320 hours (180 days). It counts from the original
  sign-in.
- **Idle timeout**: 5 minutes to 90 days.
- 0 means the default (24 hours, 1 hour). Longer values are allowed up to the server's limits.
- **With your own identity provider and no SCIM**, disabling someone there does not sign them
  out here: the session lifetime is how long they keep a session already open. Keep it short,
  turn on SCIM ([section 4](#4-single-sign-on-sso-and-scim-provisioning)), and disable leavers
  in Drive as well.
- They apply to every account of the organization, administrators, the owner and guests
  included, and to sessions already open. A session over a limit ends at its next request;
  the person signs in again.

**A member's sessions** (Owner, User Admin): **Revoke sessions** signs them out everywhere. The
API also lists their sessions one by one (device, client, created, last used) and ends a single
one with the sessions started from it. Your own current session cannot be ended this way.

## 9. Audit log and export

The audit log is always on, holds only your organization, and cannot be wiped or turned off.
It records sign-ins, security changes, member, role and setting changes, sharing, public
links, file views, downloads and prints where a watermark applies, permanent deletions, legal
holds, network and session rules, report downloads, and actions the operator took on your
organization. Each event has who, when, from which address and on which IDs. File names never
appear. Who may read and export it: Owner, Security Admin.

In the Account app under **Organization, Activity monitor**:

- the **Organization** tab: what was done to members, sharing and settings, filtered by event
  type, person, text (which also matches the address of the member an event is about) and
  dates;
- the **Accounts** tab: sign-ins and security changes of the members you pick.

**Download** gives a CSV (Time, User, User name, Event, Details, IP) of up to **10,000 rows**.
The IP is left out for people outside the organization.

A few recorded events are not listed in the Organization tab or the CSV, such as license
changes by the operator and failed sign-ins. They are in the JSON export below.

**Tamper-evident chain** (API only):

- Every event is sealed into a chain of hashes, so a changed, missing or reordered event shows
  up. `GET /account/organization/events/integrity` checks the whole chain and says where it
  breaks. Trimming old events keeps the chain checkable.
- **JSON export**: `GET /account/organization/events/export/organization?Format=jsonl`, one line
  per event with its hashes, oldest first, with no row limit, and the chain's head on the last
  line. Only the date filters apply. Events from before the chain was introduced are left out.
  See [docs/audit-integrity.md](../audit-integrity.md) to verify a download.
- Every download, CSV or JSON, is itself recorded ("Audit log downloaded").

## 10. Retention and legal hold

**Audit log retention.** By default the server's (365 days, set by the operator). You can set
your own (API only: `PUT /core/v4/organizations/settings/audit-retention` with `Days`; Owner,
Security Admin):

- 90 to 36,500 days, -1 to keep forever, or 0 for the server's. A shorter time than the
  server's applies.
- Making it shorter, or going from forever to a number of days, asks for your password.
- The change is recorded with the old and new values. The current values are in
  `GET /core/v4/organizations/settings` (`AuditRetentionDays`, `ServerAuditRetentionDays`).

The Drive activity feed is kept for 365 days. The server also trims old sync history, dead
sessions and expired codes on its own; this does not touch files. There is no rule that
deletes files after a time.

**Legal holds** (API only: `GET`/`POST /core/v4/organizations/legal-holds`,
`DELETE .../legal-holds/{id}`). Placing and releasing: Owner only. Listing: Owner, Security
Admin.

- A hold has a name and covers **one member** or the **whole organization**. Up to 100 holds
  can be active.
- While a hold is active, files it covers **cannot be deleted permanently**: emptying the trash,
  deleting from the trash, deleting old versions, removing a device, a photo library or a shared
  drive are refused ("This is under a legal hold of your organization and cannot be deleted
  permanently"). Moving to the trash and restoring still work.
- A held member can neither be removed nor leave the organization, and their account cannot be
  deleted, by you, by themselves or by the operator. An organization-wide hold does this for
  everyone, guests included, so guests cannot be removed while it is active.
- While any hold is active, the organization's whole audit log is kept.
- Releasing a hold asks for your password. Released holds stay in the list. Placing and releasing
  are recorded with the hold's name, scope and member.

## 11. Storage and sharing reports

The organization's storage pool is set by the operator. You give each member a quota out of it;
pending invitations and shared drives take their share of it too.

### Storage tiers

A tier is a named size, such as "Standard" at 50 GiB, that sets the storage of everyone on it.
API only: `GET /core/v4/organizations/storage-tiers` lists them (Owner, User Admin); `POST`,
and `PUT` or `DELETE .../storage-tiers/{name}`, make, change and remove them (Owner only).

- Up to 50 tiers. Names are 1 to 64 letters, digits, spaces, `-`, `_` or `.`, and match whatever
  the case. A tier can't be larger than the organization's storage.
- Which tier a member is on comes from the identity provider: first the `storageTier` attribute
  of their SCIM entry, then the storage subgroups of the operator's sign-in service (the
  largest if they are in several), then the **default tier**, which applies to single sign-on
  members only. The founding owner is never put on a tier.
- While a member is on a tier, their quota can't be changed by hand: "This member's storage
  comes from the storage tier your sign-in service puts them in. Change the tier there, or the
  tier's size in Drive."
- A change that adds storage is checked against the pool and the license, and is refused as a
  whole if it doesn't fit: "Not enough storage left in the organization for this tier".
- Making a tier smaller never deletes files: people over their new size can't upload until they
  are under it.
- You can't remove the default tier, or a tier people are on; move them in the identity provider
  first.

**Reports** (API only; JSON, and CSV downloads under `.../export`):

- **Members** (`GET /core/v4/organizations/reports/members`; Owner, User Admin): each member,
  pending invitations included, with name, address, role (administrator or member), whether
  enabled, storage used in their own drives and allowed, created, last active, number of
  sessions, authenticator app, security key, single sign-on.
- **Sharing** (`GET /core/v4/organizations/reports/sharing`; Owner, Security Admin): everything
  shared outside the organization (public links, invitations by email, and shares with guests or
  members of other organizations) with who shared it, with whom, the permission, created, and for
  public links the expiry, number of opens and last open, and whether a custom password is set.
  Shares between members are left out.
- Up to 50,000 rows each, with no filters. CSV downloads are recorded in the audit log.
- Items appear as IDs and owners, because names are encrypted. Email addresses are shown.

The members report counts single sign-on accounts as protected by a second factor; the Overview
page does not.

## 12. Licensing and seats

A license is a signed file that **only the operator installs**, for the whole server or for one
organization. It can limit **seats**, **storage** and **features** (`sso`, `scim`), and can
expire.

Any administrator can read the organization's license status (API only:
`GET /core/v4/organizations/license`): seats used and allowed, storage, features, expiry and
state. For a server-wide license it shows only the state, dates and features. The Overview page
shows the seats, not the license's expiry or state.

- For an organization license, **every member counts as a seat**: pending invitations, disabled
  and single sign-on accounts too. A member keeps their seat until removed. When seats are full,
  adding or inviting is refused: "All seats of the license are taken. Remove a user or extend the
  license".
- When a license expires there is a **grace period** (30 days unless the license says
  otherwise). After it, the organization is **read-only**: files can be opened, downloaded,
  shared and deleted, but nothing new can be uploaded or created, no one can be added and quotas
  cannot be raised. People see "The license has expired. Files can still be opened, downloaded
  and deleted, but nothing new can be added until it is renewed". A renewal takes effect within
  30 seconds.

## 13. When a member leaves

What happens when a member is removed or leaves on their own:

| | |
| --- | --- |
| Sign-in | A member the organization created and you **remove** can no longer sign in. A member who **leaves** on their own keeps their account, and so does one who joined with an existing account. |
| Their files | Kept. A removed member's files stay on the server until the operator removes them. Someone who keeps their account takes their own files with it. |
| Shared drives | Each drive they hold passes to the administrator who has been a member of it longest. If there is none, removing or leaving is refused until you add one. |
| Shares and invitations | Their access to every share that stays with the organization, shared drives and colleagues' items, ends, and their pending invitations to them are withdrawn, whatever the sharing policy. |
| Public links | Links they made on shared drives and on colleagues' items are removed; the owner can make new ones. Links on their own files are removed when you remove a member the organization created (nobody could turn them off any more), and kept by someone who keeps their account. |
| Calendars | They leave colleagues' shared calendars, and their pending calendar invitations are withdrawn. The calendars of a member the organization created are deleted when you remove them, as when an account is deleted. |
| Legal hold | A held member can neither be removed nor leave. |
| The owner | Cannot leave or be removed. |

When a removed member's account is closed, their own files stay on the server and their folders
shared with colleagues stay shared: give each to a new manager (below). The public links on their
own files stop at once, and no link on them opens again.

**Shares that need a new manager.** The **Shared drives** page lists, under **Needs a new
manager**, shared drives whose holder was suspended, disabled or removed, and shares held by a
removed member. Any administrator can give one to another editor of it, after entering their
password. The new manager of a shared drive gets its **Share** button on the same page, to add
and remove people. Viewers, guests and people from linked organizations cannot be chosen. Once the holder
was removed, the first editor can also take it over. See
[docs/share-succession.md](../share-succession.md).

---

## Asking the operator

These are the operator's, not yours:

- the user limit and the storage pool;
- the single sign-on provider and email domain, and custom domains;
- which groups in the operator's sign-in service give roles, teams and storage tiers;
- suspending or deleting an account, and deleting an organization;
- removing an Owner's lost second factor, or giving a member a new grace period from the server;
- switching off your allowed networks if everyone is locked out;
- the server-wide defaults for the audit log, sessions and the two-factor grace period;
- installing or renewing a license.

### If the operator closes the organization

The operator can export an organization and delete it after a waiting period (7 days by
default, up to 90). From the moment it is scheduled, the organization and every account in it
are suspended and signed out: signing in shows "This account has been suspended by the server
administrator". Every administrator gets an email with the deletion date. Only the operator can
export the data, give more time or cancel; contact them for any of these.

An active legal hold stops the deletion: "This organization has a legal hold. It cannot be
deleted until its administrators release it". Because administrators are suspended during the
waiting period, the operator has to cancel the deletion before a hold can be released.
