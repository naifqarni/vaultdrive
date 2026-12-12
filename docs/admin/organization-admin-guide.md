# Organization admin guide

This guide is for the people who run an organization on a vaultdrive server: its owner and
its administrators. The person who runs the server itself is the **operator**; their panel
is described in [docs/admin.md](../admin.md). Some steps can only be done by the operator,
and this guide says so where that is the case.

[العربية](organization-admin-guide.ar.md)

## How to read this guide

Each feature is marked with where it stands:

- **Available**: on `main` today.
- **In review (#N)**: in an open pull request that is not merged yet. It may change before
  it ships, and where two pull requests propose different behaviour for the same feature,
  both are described. Don't promise these to customers yet.

File contents and file and folder names are end-to-end encrypted. Nothing in the organization console,
the audit log or the reports can read them: items show up as IDs and owners, never as file
names.

Server routes are given for scripts and for support. They are the same ones the web app
calls. Routes that start with `/api/` belong to the operator panel.

---

## 1. Getting started

**Available**

An organization is created in one of two ways:

- **By the operator**, from the operator panel (Organizations, Create organization). The
  first administrator gets an email invitation that works for 7 days and chooses their own
  password. Without email set up on the server, they get a one-time password instead,
  which the operator passes on.
- **By an existing account**, from the Account app's **Multi-user support** page (in
  organization settings; some screens call this area *Users and addresses*). Any account can
  do this unless the operator has turned organizations off. It becomes the organization's owner.

The first step after that is always the same: on the Multi-user support page, enable
multi-user support. This makes the **organization key** in your browser. The server only
stores it and cannot make it for you. Until the key exists you cannot invite people by
email, link with other organizations, or open the Outside sharing page.

Limits per organization are set by the operator. The defaults are **100 users** and a
**10 TiB storage pool**. Ask the operator to change them.

**In review (#170): Overview page.** A new first item in the organization sidebar,
**Overview**, shows:

- four cards: **Users** ("X of Y", with invitations not accepted yet or seats left),
  **Storage** (used of the pool, and how much is assigned to users), **Two-factor sign-in**
  and **Account recovery** (the share of active accounts that have them);
- a **Setup** checklist: Organization key, Your own domain, Single sign-on, User
  provisioning (SCIM), Two-factor sign-in required, Accounts with two-factor sign-in,
  Accounts that can be recovered, Sharing outside the organization. Steps only the
  operator can do are shown as such and not counted;
- **At a glance** counts: active accounts, administrators, suspended, signed in with single
  sign-on, guests, linked organizations, shared drives.

The two reminder buttons send an email to the accounts concerned. They work at most once an
hour each and need email on the server.

## 2. Inviting and removing members

**Available**

There are three ways to add someone. Each takes a seat: **pending invitations count
against the user limit**.

| Way | What happens |
| --- | --- |
| **Invite by email** (a new person) | The server makes the account and emails a link. The link works for **7 days**. Sending the invitation again makes a new link and stops the old one. This needs email (SMTP) on the server; without it, create the user with a password instead. |
| **Create with a password** | The account is made at once and is managed by the organization. You are asked for your own password. |
| **Invite an existing account** on the server | Nothing is emailed. The person accepts or declines in their own account settings. These invitations do not expire. Someone who is already in an organization with other users cannot be invited. |

People invited by email are **private** by default: administrators cannot read their files
or sign in as them. The operator can change this server-wide (`-invited-users managed`).

You can also set each member's storage quota (it comes out of the organization's pool),
rename them, sign out all of their sessions, and, for a member who is not private, use
**Access account** to sign in as them (asks for your password).

**Removing a member** (asks for your password):

- You cannot remove yourself or the organization's owner.
- A member who joined with their **own existing account** keeps that account and its files.
  They only lose the organization's access to their keys.
- A member the organization **created** (by password or email invitation) is signed out
  everywhere and can no longer sign in. Their addresses and keys are removed. Their files are
  **not** deleted: they stay on the server until the operator removes them.
- A pending invitation is cancelled the same way.

**Disabling a member** signs them out everywhere. On `main` it does **not** stop them from
signing in again with their password. If you need someone locked out now, ask the operator
to suspend the account, or remove the member.

**In review**

- **#177**: a disabled member can no longer sign in ("Your organization has disabled this
  account"), and a disabled administrator loses administrator rights.
- **#185**: inviting an address that can't be invited gives one answer, whatever the
  reason: "This address can't be invited. Only accounts on this server that are not in
  another organization can be invited". The server no longer tells you that the address
  belongs to another organization.
- **#176**: you can list a member's sessions one by one (device, client, when created, when
  last used) and end a single one. See [Sessions](#8-sessions).

## 3. Roles

**Available**

The server knows two kinds of member: **member** and **administrator**. One administrator
is the **owner**: the account that founded the organization. The owner always stays an
administrator, and cannot be disabled, removed or leave the organization.

The Account app's **Edit user** dialog offers three roles:

| Role | Meant for | Needs the organization key |
| --- | --- | --- |
| **Owner** (shown in the app as *Organization Admin*) | everything | yes |
| **User Admin** | users and groups | yes |
| **Security Admin** | security policies, single sign-on, activity log, data retention | no |

Giving someone Owner or User Admin makes them an administrator. Removing the last of those
two makes them a member again (asks for your password). Only Owners can assign roles.
Custom roles are not offered.

**Important:** on `main` the server does not yet check these roles. **Every administrator
can do everything an Owner can**, whatever role they hold, and Security Admin given to a
member who is not an administrator grants nothing. Treat every administrator as a full
administrator until the change below ships.

**In review: enforcing the roles.** Two pull requests do this, and they differ.

- **#190** (the one that merges cleanly today):

  | Action | Owner | User Admin | Security Admin |
  | --- | :-: | :-: | :-: |
  | Invite, create, edit, disable, remove members; quotas; members' sessions and devices; guests | ✓ | ✓ | |
  | Assign roles, make someone an administrator, Access account | ✓ | | |
  | Two-factor requirement and reminders, sharing policy, watermark, sign-in log switch | ✓ | | ✓ |
  | Single sign-on and SCIM | ✓ | | ✓ |
  | Read and export the audit log | ✓ | | ✓ |
  | Organization key, name, logo, shared drives, linked organizations | ✓ | | |
  | Allowed networks, session rules, legal holds, reports (other pull requests) | ✓ | | |

  A Security Admin does not have to be an administrator. A refused action answers "Your
  administrator role does not allow this. Ask an owner of the organization".

- **#177** uses the same three roles with stricter rules: a role only counts for an
  enabled administrator (a Security Admin who is not an administrator gets nothing), and
  only an Owner can act on another administrator ("Only an Owner can manage another
  administrator"). It keeps the sharing policy, watermark, SCIM and guests for Owners only.

## 4. Single sign-on (SSO) and SCIM provisioning

**Available**

Single sign-on uses OpenID Connect (SAML is not supported). Setup is split:

- **The operator** sets the organization's **email domain** in the operator panel. Nothing
  proves that an organization owns a domain, so only the operator can set it. The operator
  can also set the first provider. See [docs/admin.md, Single sign-on](../admin.md#single-sign-on).
- **You** then manage the rest in the Account app under **Settings, Organization, Single
  sign-on**: turn sign-in on and off, set the issuer URL (https), client ID and client
  secret (an empty secret keeps the stored one), copy the redirect URI into your provider,
  and see how many people have signed in through it.

What members get:

- Anyone who types an address on the domain is sent to your provider, which must mark the
  address as verified. An address with no account yet gets one on first sign-in, within the
  user limit.
- Accounts that already have a password keep using it, which includes administrators, so
  turning SSO on cannot lock you out.
- **Require single sign-on** (off by default) moves password users on the domain to the
  provider at their next sign-in; their password becomes a backup password that unlocks their
  keys. The **owner** is always left out, so one account can sign in if the provider is down.
  Turning the policy off does not move anyone back.

**SCIM** (same page): **Turn on provisioning** shows the SCIM base URL
(`https://<domain>/api/scim/v2`) and a token, **shown once**. **Make a new token** replaces it;
**Turn off provisioning** stops it and keeps the directory. Then your provider can:

- **assign** a user (the account and keys are still made in their browser at first sign-in);
- **deactivate** or **remove** a user: the account is suspended and its sessions end at once.
  Nothing is deleted. Reactivating lifts only that suspension;
- **rename** a user.

While provisioning is on, only assigned, active addresses get a new account. Groups are
not provisioned. The owner cannot be deactivated through SCIM. Changes appear in the audit
log.

**In review**

- **#170**: the Single sign-on page gets Copy buttons and asks for confirmation before
  requiring single sign-on, making a new SCIM token, or turning provisioning off.
- **#177**: saving single sign-on settings and making or replacing a SCIM token ask for
  your password. Turning provisioning off does not.
- **#178**: a license can leave out the `sso` or `scim` feature; see
  [Licensing and seats](#12-licensing-and-seats).

## 5. Requiring two-factor authentication

**Available**

In the Account app's organization settings you can require two-factor sign-in of
**administrators** or of **everyone** (`PUT /core/v4/organizations/require2fa`,
`Require` 1 or 2; `DELETE` turns it off). The member list shows who has an
authenticator app or a security key, and **Send a reminder** emails those without one (once an hour,
needs email on the server).

**On `main` the requirement is enforced only by the apps, not by the server.** A client that
ignores it, or the API, is not stopped. If a member loses their second factor, only the
operator can turn it off (`vaultdrive user disable-2fa`).

**In review: server enforcement.** Two pull requests propose this, and only one can merge.

| | **#179** | **#182** |
| --- | --- | --- |
| Grace period | set by the operator for the whole server (default 14 days) | set per organization, 0 to 90 days (default 14) |
| Grace counts from | the later of when the rule was set and when the member joined | when the rule was set (new members joining later get none) |
| After the grace period | the member can only read their account and set up a second factor; everything else is refused, the organization console included | the member can still use account settings and read the organization console; Drive, Calendar, Contacts, the audit log and changes in the console are refused |
| Lock-out option | **Lock out** (off by default): sign-in itself is refused, and an administrator gives the member a new grace period to set up a factor | none |
| Exempt | single sign-on accounts, guests, an administrator signed in as a member | single sign-on accounts, guests |

In both, a member who sets up a second factor gets full access again at once.

## 6. Sharing policies and outside sharing

**Available**

**Who members can share with** (Account app, **Settings, Organization, Outside sharing**;
needs the organization key):

| Setting | Members can share with |
| --- | --- |
| **Guests and linked organizations** (default) | members of linked organizations, and anyone else as a guest: a view-only account that cannot upload, share or make links |
| **Linked organizations only** | members of organizations you linked |
| **Nobody outside the organization** | only members of this organization |

Refused shares are recorded in the audit log.

On the same page:

- **Linked organizations**: **Create link code** makes a one-time code that works for 7
  days; the other organization's administrator enters it with **Link**. Unlinking stops new
  shares; existing ones stay.
- **Guests**: lists people outside who have guest accounts. **Remove** deletes the guest
  account and its access.

**Public links** can be switched off for the whole organization. Turning them off refuses new
links and makes existing ones stop working until they are turned on again. There is **no
switch for this in the web app yet**: it is the `PublicLinks` field (0 or 1) of
`PUT /core/v4/organizations/sharing-policy`.

Expiry (at most 90 days ahead, if set), a password and a maximum number of opens are set
**per link** by the person who shares. There is no organization-wide rule for them (none of the pull requests adds one
either).

A **watermark** can be set for the organization's files. It discourages and traces copies;
it does not stop them ([docs/watermark.md](../watermark.md)).

**In review**

- **#185: stricter policy removes existing outside access.** When a stricter setting would
  cut access people outside already have, saving asks first: "Remove access from people
  outside?" with how many people and invitations are affected. **Remove and save** takes the
  access away at once. Public links are not affected.
- **#177: share permissions.** Nobody can give more access than they have, change their own
  access, or stop a share unless they own it or administer it. Share invitation emails are
  limited (100 per account and 10 per address in 15 minutes). Restricted public links that
  ask for an email code are harder to guess.
- **#177: outside addresses.** By default an administrator cannot add an address outside
  the organization's verified domains to their own account.
- **#185: claimed domains.** An address on a domain another organization has claimed cannot
  be used for your members, and people cannot sign themselves up with one.

## 7. Allowed networks

**In review (#173).** Not on `main`.

You can limit access to your organization to listed networks
(`GET`/`PUT /core/v4/organizations/networks`). There is no page for it in the web app yet.

- Up to **100 entries**, each an IPv4 or IPv6 address or range (CIDR), with an optional
  label. A list that is turned on must have at least one entry.
- It covers every signed-in request from every app, administrators and owner included, and
  file downloads and uploads.
- Guests are left out unless you turn on **IncludeGuests**.
- Not covered: public links, SCIM, the single sign-on callback, and the password step of
  sign-in itself (the requests after it are refused).
- Refused requests answer "Your organization only allows access from its own networks.
  Connect from an allowed network, or ask your administrator", and are written to the audit
  log (at most once a minute per account and address).
- **Lock-out guard:** you cannot save a list that leaves out the address you are saving
  from. If you still lock everyone out, the operator can switch the list off.
- A change reaches every server within about 10 seconds; open sessions are refused from
  their next request.

## 8. Sessions

**Available**

- You can sign out all of a member's sessions.
- How long a session may last is set by the operator for the whole server (180 days by
  default, ended after 90 days without use).

**In review (#176): session rules.** Per organization
(`GET`/`PUT /core/v4/organizations/session-policy`; no page in the web app yet):

- **Maximum session length**: 1 to 4,320 hours (180 days).
- **Idle timeout**: 5 minutes to 90 days.
- 0 means the server's limit. Your values can only be shorter than the server's.
- They apply to every member, administrators and owner included, and to sessions already
  open. A session over a limit ends at its next request; the member signs in again.

You can also list a member's sessions and end one. Your own current session cannot be ended
this way.

## 9. Audit log and export

**Available**

The audit log is always on, holds only your organization, and cannot be wiped or turned
off. It records sign-ins, password and two-factor changes, member and role changes,
sharing, public links, permanent deletions, single sign-on and SCIM changes, and some of
the actions the operator took on your organization. Each event has who, when, from which address and on
which IDs. File names never appear.

In the Account app under **Organization, Activity monitor**:

- the **Organization** tab: what was done to members, sharing and settings, filtered by
  event type, person, text and dates;
- the **Accounts** tab: sign-ins and security changes of the members you pick.

If this page is missing from your web app, ask the operator: the default web build may hide
it. The routes under `/account/organization/events/` work either way.

**Download** gives a CSV (Time, User, User name, Event, Details, IP) of up to **10,000 rows**.

Events are kept for **365 days** by default; the operator sets this for the whole server.

Some changes are not recorded yet: renaming a member, the organization's name and logo,
other organization settings, and renaming or deleting a shared drive.

**In review (#169): tamper-evident log.**

- Each new event is sealed into a chain of hashes, so a changed, missing or reordered event
  shows up. **Check integrity** (`GET /account/organization/events/integrity`) checks the
  whole chain and says where it breaks.
- **JSON export** (`.../events/export/organization?Format=jsonl`): one line per event with its
  hashes, oldest first, with no row limit, and the chain's head on the last line. Only the
  date filters apply.
- Every download, CSV or JSON, is itself recorded ("Audit log downloaded").
- Events from before this change are not in the chain.

## 10. Retention and legal hold

**Available**

- The audit log and the Drive activity feed are each kept for 365 days by default. The
  operator sets this for the whole server.
- There is no legal hold on `main`, and no organization-wide rule that deletes files after a
  time.

**In review: audit log retention per organization.** Two pull requests add it differently:

| | **#180** | **#188** |
| --- | --- | --- |
| Route | `PUT /core/v4/organizations/settings/audit-retention` | `PUT /core/v4/organizations/audit-retention` |
| Values | 90 to 36,500 days, -1 for forever, 0 for the server's | 30 to 3,650 days, 0 for the server's |
| Shorter than the server's | applied | ignored: the server's time is the minimum |

**#180** also trims old sync history, dead sessions and expired codes on its own. This has no
setting for organizations and does not touch files.

**In review (#188): legal holds.** (`GET`/`POST /core/v4/organizations/legal-holds`,
`DELETE .../legal-holds/{id}`; no page in the web app yet.)

- A hold has a name and covers **one member** or the **whole organization**. Up to 100 holds
  can be active.
- While a hold is active, files it covers **cannot be deleted permanently**: emptying the
  trash, deleting from the trash, deleting old versions, removing a device, a photo library
  or a shared drive are refused. Moving to the trash and restoring still work.
- A held member cannot be removed from the organization, and their account cannot be
  deleted, by you, by themselves or by the operator.
- While any hold is active, the organization's audit log is not trimmed.
- Releasing a hold asks for your password. Released holds stay in the list.
- **Not covered:** a member who **leaves on their own** is not stopped, and after they leave
  an organization-wide hold no longer covers them.

## 11. Storage and sharing reports

**Available**

- The organization's storage pool is set by the operator. You give each member a quota out
  of it; pending invitations and shared drives take their share of it too.
- The only report on `main` is the audit log download.

**In review (#189): reports.** JSON for scripts, and CSV downloads. There is no page for
them in the web app yet.

- **Members** (`/core/v4/organizations/reports/members`, `.../export` for CSV): each member's
  name, address, role, whether enabled, storage used and allowed, created, last active,
  number of sessions, authenticator app, security key, single sign-on.
- **Sharing** (`/core/v4/organizations/reports/sharing`, `.../export`): everything shared
  outside the organization: public links, invitations by email, and shares with people
  outside, with who shared it, with whom, the permission, created, expiry, number of opens,
  last open, and whether a custom password is set. Shares between members are left out.
- Up to 50,000 rows each. No filters. CSV downloads are recorded in the audit log.
- Items appear as IDs and owners, because names are encrypted. Email addresses are shown.

## 12. Licensing and seats

**Available**

There is no licensing on `main`. The user limit and the storage pool are the only limits,
and the operator sets them.

**In review (#178): seat licensing.**

- A license is a signed file. **Only the operator installs it**, for the whole server or for
  one organization. You cannot see the license from the organization console yet.
- It can limit **seats**, **storage** and **features** (`sso`, `scim`), and can expire.
- For an organization license, **every member counts as a seat**: pending invitations,
  suspended accounts and single sign-on accounts too. A suspended member keeps their seat
  until removed. When seats are full, adding or inviting is refused: "All seats of the
  license are taken. Remove a user or extend the license".
- When a license expires there is a **grace period** (30 days by default). After it, the
  organization is **read-only**: files can be opened, downloaded, shared and deleted, but
  nothing new can be uploaded or created and no one can be added. Renewing lifts this at
  once.

## 13. When a member leaves

**Available**

What happens when a member is removed or leaves on their own:

| | |
| --- | --- |
| Sign-in | A member the organization created can no longer sign in. A member who joined with their own account keeps it. |
| Their files | Kept. A created member's files stay on the server until the operator removes them. An existing account takes its own files with it. |
| Shared drives | Their membership of the organization's shared drives ends. A drive they hold passes to another administrator who is a member of it; if there is none, the removal is refused until you add one. |
| Their public links | Not removed. |
| Shares colleagues made with them | On `main`, not removed (see below). |
| The owner | Cannot leave or be removed. |

Before removing someone, check their shared drives, and use the sharing report (#189, in
review) or ask the operator about public links they made.

**In review**

- **#185** removes the leaver's access to every share in the organization and their pending
  invitations, whatever the sharing policy.
- **#177** removes those only when the policy is *Linked organizations only* or *Nobody
  outside the organization*; with the default policy they stay.
- **#188**: a member under a legal hold cannot be removed (but can still leave).
- Neither pull request removes public links the leaver made.

---

## Asking the operator

These are the operator's, not yours:

- the user limit and the storage pool;
- the single sign-on email domain and custom domains;
- suspending or deleting an account, and deleting an organization;
- turning off a member's second factor when they lose it;
- how long the audit log and sessions are kept server-wide;
- installing a license (#178, in review).
