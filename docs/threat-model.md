# Threat model

This page says who vaultdrive protects people from, and who it does not. For
each attacker it lists what they can do today, what they cannot, and the gaps
we know of. It is the reference a security pull request argues against: a
change that moves a line on this page must say so in its RFC
([rfcs/0000-template.md](rfcs/0000-template.md)) and update the page in the
same pull request.

It was written from `main` at commit `9e1db9e` (12 December 2026) and is
brought up to date with branch `sec/w2-docs` (`main` at `954bf14` plus the
security fixes merged on that branch). #267, pending then, is merged; #266
(chat) is moot. Chat (Conversations) was taken out of the product in December 2026
(`f6b36b2`); its rows below are history. Related pages:
[security-review.md](security-review.md) (route-level findings),
[crypto.md](crypto.md) (what the server stores and checks),
[architecture.md, 3a](architecture.md#3a-organizations-and-tenant-isolation)
(tenant isolation), [admin.md](admin.md) (operator panel, Keycloak, SCIM) and
[inventory/sso.md](inventory/sso.md) (device secrets and approval).

## Contents

1. [What we protect](#1-what-we-protect)
2. [The trust line in one table](#2-the-trust-line-in-one-table)
3. [Malicious server](#3-malicious-server)
4. [Operator](#4-operator)
5. [Keycloak administrators](#5-keycloak-administrators)
6. [Organization administrator](#6-organization-administrator)
7. [Removed member or leaver](#7-removed-member-or-leaver)
8. [Another tenant](#8-another-tenant)
9. [Network attacker](#9-network-attacker)
10. [Outsiders: public-link visitors, guests, sign-up](#10-outsiders-public-link-visitors-guests-sign-up)
11. [Multi-tenancy isolation layers](#11-multi-tenancy-isolation-layers)
12. [Findings of 11 December 2026](#12-findings-of-11-december-2026)
13. [Known gaps and what would close them](#13-known-gaps-and-what-would-close-them)

## 1. What we protect

| Asset | Where it lives | Protected by |
|---|---|---|
| File contents, names, thumbnails, extended attributes | Blocks and rows, as ciphertext | End-to-end encryption by the clients; the server never holds a key that opens them |
| Private keys (user, address, organization, share, node) | Rows, locked | The key password (password accounts), the device secret (single sign-on accounts), or a parent key |
| Passwords | Nowhere | SRP: the server keeps a verifier and a salt, never the password |
| Who may read and change what | Rows: shares, members, invitations, public links, organizations | The server's access checks, one per handler, pinned by contract tests |
| Metadata: folder tree, sizes, times, MIME types, who shares with whom | Rows, in clear | Only the server's access checks (security-review.md, finding 18) |
| Availability and integrity of the store | Database and block storage | The server, backups, quotas and rate limits |
| Account control: sessions, sign-in, second factor | Rows | SRP, session tokens (hashed), rate limits, audit log |

The design goal is the Proton one: **a server that is fully compromised still
cannot read content, but can see metadata, deny service, and attack the keys
people are about to use.** The sections below say where vaultdrive meets that,
and where it is weaker than Proton because a part Proton runs (key
transparency, its own signed web build) is missing here.

## 2. The trust line in one table

✅ cannot, ⚠️ can under conditions or partly, ❌ can.

| Attacker | Read existing files | Read files shared or uploaded later | Change files undetected | Take over an account | Metadata | Deny service |
|---|---|---|---|---|---|---|
| Malicious server, native clients | ✅ | ❌ key substitution (3.2) | ⚠️ with key substitution | ⚠️ offline password guessing (3.4) | ❌ | ❌ |
| Malicious server, web client it serves | ❌ (3.1) | ❌ | ❌ | ❌ | ❌ | ❌ |
| Operator with the panel only | ✅ | ✅ | ✅ | ⚠️ SSO sessions without keys (4) | ⚠️ panel fields and audit log | ❌ suspend, delete |
| Keycloak master-realm admin | ✅ | ✅ | ✅ | ⚠️ sessions, not keys (5.1) | ⚠️ as the member | ⚠️ lock out a realm |
| Customer realm admin who is also an org admin | ❌ for SSO members (5.2) | ❌ | ❌ | ❌ | ❌ | ⚠️ |
| Organization admin | ❌ managed and SSO members; ✅ private members (6) | same | same | same | ⚠️ org audit log | ⚠️ members, shared drives |
| Removed member who kept keys | ⚠️ only with the ciphertext (7) | ⚠️ same, no re-keying | ✅ | ✅ | ⚠️ what they saw | ✅ |
| Another tenant | ✅ | ✅ | ✅ | ✅ | ✅ (8) | ⚠️ shared resources |
| Network attacker | ✅ | ✅ | ✅ | ✅ | ⚠️ sizes and timing | ⚠️ |

## 3. Malicious server

"The server" here means whoever controls the vaultdrive process, its database
or its block storage: a rogue operator with shell access, an attacker who
broke in, or someone holding a stolen backup. They can change any row and any
answer.

### 3.1 The web client is the server's code

The web apps (Drive, Account, Docs, Calendar) are built by us and served
by the same deployment (`web/Caddyfile`). Nothing in the browser checks that
the JavaScript is the reviewed build: there is no Subresource Integrity on the
entry point and no signed web bundle. The apps' Content-Security-Policy
(`script-src 'self'`, one inline script by hash (the API's challenge frame), no `'unsafe-inline'` or
`'unsafe-eval'`, [security/web-headers.md](security/web-headers.md)) keeps script injected into a
page from running, but it is sent by the same server.

**Whoever controls the server can ship a page that sends keys and passwords
away, so for people who use the web apps, end-to-end encryption protects
against a stolen database or backup, not against a malicious server.** This is
true of every web-delivered end-to-end encrypted service, Proton's included;
it is stated here because the rest of this section otherwise reads stronger
than it is.

Native clients (Proton's Android, iOS and Windows apps pointed at the server,
the SDK and CLI) are built and signed by someone else, so for them the rest of
this section holds.

Partial mitigations: reproducible, signed releases and supply-chain checks
(#181) let a customer check the image they run; a browser
extension or desktop shell that pins bundle hashes would be needed to check
the page itself.

### 3.2 Public-key substitution (no key transparency)

Clients encrypt to and verify signatures with the public keys the server
returns (`GET /core/v4/keys/all`, address and member lists, the organization's
identity for `OrgKeyFingerprintSignature`). Proton's answer to a lying server
is key transparency: the clients check each key against an append-only,
audited log. vaultdrive now runs one (docs/key-transparency.md: signed key
lists, epochs with Merkle proofs, epoch certificates in the public CT logs,
and a web build that points Proton's verifier at this server), but it is
**off unless the operator sets a KT domain**, and then the clients by default
only log a failed check (`VAULTDRIVE_KT_CLIENTS=log`) rather than warn the
user. No independent monitor follows the epochs yet, KT detects a swap after
the fact rather than preventing it, and a web client served by the same
server can be served with KT taken out (3.1).

So where KT is off, or for a web client from the same server, a malicious
server can answer a lookup for `bob@acme.com` with a key it holds:

- **Shares and invitations made after that** are encrypted to the server's
  key. The share key's passphrase session key is in `KeyPacket`, so the server
  reads the whole shared tree. It can re-encrypt to Bob's real key and pass
  the invitation on, so nobody notices (a man in the middle).
- **External invitations and public-link passwords** are encrypted to the
  inviter's own address key, so they are not affected by substituting a
  third party's key.
- **Signatures**: the "who uploaded this" and "who invited you" checks verify
  against server-supplied keys, so the server can forge them for an author
  whose key it substituted.
- **Organization identity**: a single sign-on member's first sign-in checks
  `OrgKeyFingerprintSignature` against the administrator's address keys, as
  the server returns them. A server that substitutes those can hand a new
  member a fake organization key, and the member's `OrgActivationToken` then
  goes to the server.
- **New keys of your own**: the server cannot substitute your own keys in your
  own client without being noticed, because the client unlocks them with your
  password or device secret.

What does not help: the Drive share dialog does not ask people to compare
fingerprints. Contacts with pinned keys may be honoured by some flows; we have
not checked that Drive's share flow uses them, so do not rely on it.

What would close it: turn key transparency on in `warn` mode, add the
independent monitor, and serve the web client from somewhere the server
cannot change (`KT_BUILD_DOMAIN` and `KT_BUILD_VRF_KEY` compile the settings
in). Until then, this is **the main gap between vaultdrive and Proton's
model.**

### 3.3 Integrity and freshness

| Attack | Possible | Why |
|---|---|---|
| Change a file's bytes | No, detected | Blocks are signed and hashed into a manifest signed by the uploader's address key |
| Serve an older revision as current (rollback) | Yes | The revision is genuine and verifies; nothing binds "latest" |
| Hide a file, a revision, a share or an event | Yes | The event log and listings are the server's word |
| Show different trees to different people (fork) | Yes | No shared log or consistency check between clients |
| Plant data the client trusts without a signature | Fixed where found | The office relay checkpoint (#261) and the chat recovery key (#257, chat since taken out) were such cases; each is now checked |
| Downgrade the crypto profile | Yes | The profile (`/core/v4/crypto/profile`) is the server's answer. #259 makes the web client fail closed when it gets none, but a lying server can answer `standard` instead of `cnsa`. Both are post-quantum |
| Serve a weak SRP group | No | Clients only accept a modulus signed by Proton's compiled-in key (crypto.md, section 3) |

### 3.4 Offline password guessing

The database holds, for every password account, the SRP verifier and salt and
the user key locked with a bcrypt-derived key password. Either lets whoever
has the database guess passwords offline, at bcrypt speed. A strong password
is the only defence; the 12-character policy in our Keycloak realms does not
apply to password accounts, which follow the clients' own rules.

Single sign-on accounts have no password here: their keys are locked under a
random 32-byte device secret that stays in the browser, plus the backup
password if the organization allows one (also guessable offline from the
stored ciphertext).

### 3.5 Metadata

Everything in security-review.md, finding 18: the folder tree and its changes,
sizes, times, MIME types, who shares what with whom, photo times, HMACs of
names, plus our own additions: the audit log (IDs and client addresses), the
Activity feed, watermark view reports, calendar sharing, and calendar event
times, recurrence rules and attendees' answers (docs/calendar.md). Calendars
subscribed by URL are fetched by the server, which reads them in clear.

## 4. Operator

The operator runs the hosted service. Here we mean someone who has an operator
account of the admin panel (`/api/*` on the private listener) and the Keycloak service
account, but who does not change the server's code or database. With shell
access they are section 3.

| Can | Cannot |
|---|---|
| Suspend, unsuspend and delete accounts and organizations (an organization's deletion waits out a grace period, 7 days by default, and a legal hold refuses it; once done it is permanent) | Read files, names or keys through the panel; the panel has no "sign in as" |
| Change quotas, member limits, sign-up mode and invitation list | Approve a member's device or reset their keys |
| Set an organization's single sign-on issuer, client and domain (`PUT /api/organizations/{id}/sso`) | Get keys for an SSO member by pointing the issuer at an IdP they control: that gives a session, and the new browser is still pending device approval |
| Make or delete an organization's realm; reset or add a realm administrator | |
| Set an organization's watermark, including **Locked** | |
| Read the whole audit log | |

The step that matters is the SSO issuer and realm administrator reset: the
operator can make themselves a realm administrator for any customer and then
do what section 5.2 describes, if they are also an organization admin in
Drive. They are not, by default; giving the operator that role would make them
one.

Every panel action is in the audit log under the named operator account that
took it (#228/#244), each with two-factor sign-in and an append-only operator
log. The first account is made with `vaultdrive operator add` on the server;
there is no shared token.
The audit log is a table the operator's own server writes, so it records the
honest operator, not a malicious one. Its hash chain and signed heads
(docs/audit-integrity.md) make edits by anyone without the signing key
detectable, and the operator's own rewrites detectable against signed heads
an organization kept outside.

## 5. Keycloak administrators

Our Keycloak holds one realm per hosted customer (admin.md, "Our single
sign-on"). Keycloak says who someone is; it never sees a key. The server ties
a sign-in to an account only when the ID token is valid for the organization's
configured issuer and client, `email_verified` is true, the address is on the
organization's domain, and the account is an active member of that same
organization (`idp_oidc_signin.go`, `ssoCallback` and `ssoUser`).

### 5.1 Master-realm administrator (us)

The service account and anyone with master-realm admin rights can do anything
in any realm: create or edit users, mark any address on the realm's domain as
verified, reset passwords, impersonate, change the client.

- **Gets**: a valid Drive session as any SSO member of any hosted
  organization, and with it everything a session without keys reaches:
  metadata, the member's account settings, and destructive actions the routes
  allow without a password scope.
- **Does not get**: keys. A new browser waits for approval (section 5.2).
- **Lockout**: can disable every user of a realm. The server ignores a realm
  sync that returns no users and never suspends the organization's owner, so a
  broken or emptied realm cannot lock a company out completely.

### 5.2 Customer realm administrator who is also an organization admin

This is the scenario that most needs saying. A customer's realm administrator
has "manage users" in their realm. If the same person is an administrator of
the organization in Drive (normally they are), they can read any SSO member's
files:

1. Reset the member's Keycloak password (or set one, or impersonate).
2. Sign in to Drive as the member on a new browser. Their device is pending.
3. Ask for admin approval (`PUT /auth/v4/devices/{id}/admin`) and approve it
   themselves as organization admin (`POST
   /core/v4/members/{id}/devices/reset`). The admin's client decrypts the
   member's keys with the organization key (the member gave the organization a
   copy at their first sign-in, `OrgActivationToken`) and re-encrypts them to
   the new device secret.
4. The new browser now holds the member's keys.

This is the same power a Proton organization admin has over its SSO members,
and it is by design: a company that runs single sign-on can always recover its
people's data. But it should be visible, and today it is not enough:

| Signal | Today |
|---|---|
| The member's other browsers are signed out of their device (all other devices are deleted) | Yes, they find out at their next sign-in |
| The member must choose a new backup password (`sso_temporary`) | Yes, but the admin's browser is the one asked |
| Audit log entry for `devices/reset` | Yes, `member.device_admin_reset` with the member and device, written in the same transaction as the key hand-over (RFC 0002) |
| Email to the member | Yes, to every address of the member and their single sign-on login, also committed with the hand-over (RFC 0002). Signing in as a member emails them too |
| An organization can turn admin approval off | Yes (`org_device_approval.go`): only an Owner chosen in Drive changes it, and turning it back on needs the organization key. With it off, only the member's own browsers and backup password let a new browser in |

A realm administrator who is not an organization admin gets section 5.1's
session-without-keys power, limited to their realm.

Private password members (people who joined with their own password and keys
and did not accept unprivatization) are not exposed to this: the organization
holds no copy of their keys, and "require single sign-on" moves them only after
they type their old password once in their own browser.

## 6. Organization administrator

| Can | Cannot |
|---|---|
| Read everything of a **managed** member: sign in as them (`POST /core/v4/members/{id}/auth`, audited as `member.admin_sign_in`) | Read a **private** member's files. Unprivatizing needs the member's consent in their own browser |
| Approve an SSO member's new device, which gives the admin the member's keys (5.2; audited, and the member is emailed) | Read files of people in other organizations, linked ones included, beyond what was shared with them |
| Turn off backup passwords, so admin approval is the only way back in for SSO members | Exceed the operator's limits: pool, seats, the server's crypto profile floor (#259) |
| Invite, disable, delete members; change roles and quotas | Make an outside address count as proven by inviting it and sending the link elsewhere (closed by #255) |
| Hold shared drives: their keys are encrypted to the admin who made them | |
| Set sharing policy, public links on or off, watermark, SCIM token, two-factor requirement | |
| Read the organization's audit log | |
| Delete a shared drive with everything in it, for every member | |

Leaving an organization ends the leaver's memberships of its shares, shared
drives and calendars (#255).

## 7. Removed member or leaver

Proton's model has **no key rotation when someone loses access**. A member
removed from a share, or a person who leaves the organization, may have kept:

- the share's passphrase, and every folder and file key under it that their
  client unlocked (clients cache them; a determined person can dump them);
- the content session key of each file, which is per file, not per revision.

So, given the ciphertext, they can decrypt:

- every file and revision they could see before;
- **new revisions of those files** and **new files and folders under those
  folders**, because new node keys are encrypted to parent keys they hold.

What stops them is that they cannot get the ciphertext any more:

| Path to ciphertext | Closed by |
|---|---|
| Listing and download routes | Access checks on every request |
| Block URLs handed out before removal | Tokens tied to the session, at most 1 hour for downloads (security-review.md, 10) |
| Office co-editing relay | Rights re-read every 30 seconds and before each edit (#261) |
| Docs real-time relay | Rights and session re-read on open, every 30 seconds and before each update or event (RFC 0001) |
| Shared calendars | Removed on leaving (#255) and on unlinking organizations (#253) |
| A stolen backup, a storage leak, a malicious server | **Not closed.** Keys they kept still work on ciphertext from any of these |

Moving or copying does not help: a copy keeps the node keys of everything it
copies and only re-encrypts the top passphrase (#267). The only way to get
fresh keys today is to download and upload the content again into a new
folder, and share that. A "re-key this share" action is gap 13.4.

## 8. Another tenant

A tenant is an organization; a person on their own is an organization of one.

| Can | Cannot |
|---|---|
| Find out that an address has no account they may reach (cross-organization lookups answer as an address without an account) | Read, change or list another tenant's rows by guessing IDs: every route checks volume, share or link membership, and answers as "not found" |
| Send an external invitation to anyone, which mails them (subject to the sharing policy) | Reach another organization's people directly unless the organizations are linked or both people are in no organization (`userReachable`) |
| Use shared capacity: CPU, database, block storage, mail sending | Exhaust it alone: per-address and per-tenant rate limits, per-account link limit, quotas, relay memory caps (#261) |

Section 11 lists the layers that make this hold.

## 9. Network attacker

| Can | Cannot |
|---|---|
| See which hosts someone visits, sizes and timing of transfers (TLS hides the rest) | Read a password: SRP never sends it |
| Block the service | Replay a sign-in: SRP proofs are single-use and challenges expire in 5 minutes |
| Attack a deployment that does not use TLS (the server works over plain HTTP for development) | Read content: it is end-to-end encrypted inside TLS |
| | Read a public link's password: it is in the URL fragment, which browsers do not send |

Transport is TLS from Caddy (or the operator's proxy); hybrid post-quantum key
exchange where OpenSSL allows it (crypto-cnsa.md, Transport). The example
nginx config and every Caddyfile (`app_headers`) send HSTS for one year, the
host only, not preloaded.

## 10. Outsiders: public-link visitors, guests, sign-up

- **Public links**: 50-bit token plus an SRP-checked password; rate limited per
  link and address; a password change ends visitor sessions; visitors reach
  only the shared item. Links restricted to addresses need an email code,
  including on the watermark routes (#253). The link password is in the
  fragment, so it is not in server logs.
- **Guests** (view-only accounts made from an external invitation): no
  storage, every invitation forced to viewer, no sharing or links.
- **Sign-up**: off, invite-only or open per server; email verified when SMTP is
  configured. With open sign-up and no mailer anyone can claim any address
  (security-review.md, 11).
- **Session thief** (a stolen session token, cookie or refresh token):
  acts as the person until the session ends (sign-out, password change, 180
  days at most). Key changes, adding address keys and password changes need
  the password scope; the post-quantum upgrade window belongs to the session
  that signed in, after its second factor (#256). Refresh-token reuse is not
  detected: the previous refresh token works for a 2-minute grace or until the
new pair is first used, and presenting it later ends the session
(`session_tokens.go`). A session cannot unlock keys without the password or
  device secret, but in the web client it runs next to keys already unlocked
  in that browser.
- **Availability**: unauthenticated routes are rate limited per address;
  failed sign-ins count per account, per account across addresses, and per
  address. Bodies have no read timeout in the Go server
  (`ReadHeaderTimeout` and `IdleTimeout` only), so slow uploads rely on the
  proxy's limits (security-review.md, 17).

## 11. Multi-tenancy isolation layers

From outermost to innermost. A layer marked **pending** is written and waiting
in an open pull request.

| # | Layer | What it stops | Where |
|---|---|---|---|
| 1 | End-to-end encryption | A leaked row or block is ciphertext under another tenant's keys | Clients; crypto.md |
| 2 | Separate sign-in per tenant | One Keycloak realm per hosted customer; a token from one organization's issuer cannot sign in to another's domain or member | `idp_oidc_signin.go`, `idp_realm.go` |
| 3 | Host binding | Sign-in on a custom domain only for that organization's people (`mayUseHost`); sessions are not bound to the host afterwards | `org_domains.go` |
| 4 | Per-handler access checks | Every route checks volume ownership, share membership or link session; cross-tenant IDs answer as not found | `perms` in `drive.go` and each handler; contract tests |
| 5 | Reach rules | Key lookups, invitations and calendar shares only reach the same organization, linked organizations and their guests; sharing policy on both sides | `org_links.go`, `org_guests.go`, `userReachable` |
| 6 | Tenant column | `users.tenant_id` and `volumes.tenant_id`, kept by database triggers; the request carries its tenant | `internal/store/migrations/20261227000000_schema.sql` |
| 7 | Cross-organization route sweep | Calls every registered route as tenant A with tenant B's IDs and expects the not-found answer | `isolation_sweep_test.go` (#185) |
| 8 | Scope guard and Postgres row-level security | A query on a Drive, Calendar or contacts table that carries no organization scope fails; on Postgres, a Drive query that forgets its tenant filter returns nothing of other organizations. Contacts and contact addresses are per person under row-level security; calendar, contact group and team tables have the scope check only, and account, organization and audit tables neither | `internal/store/scope.go`, `guard.go`, `rls.go` (#196) |
| 9 | Per-tenant limits | Pool and seat limits per organization; per-tenant rate limit; relay memory caps | `limit_client.go`, `org_members.go`, `officerelay` |
| 10 | Per-tenant audit log and retention | Each organization reads only its own log | `audit.go`; signed hash chain, `audit_sign.go` (docs/audit-integrity.md) |

What is shared by every tenant and so is not isolated beyond layers 1 to 5:
the vaultdrive process and its memory, the database, the block store (no
per-tenant prefix or key yet), the mail sender and the Keycloak instance. A dedicated deployment per tenant (architecture.md, 3a, item 7)
is the answer for customers who need that.

## 12. Findings of 11 December 2026

Found and fixed (or fixed in an open pull request) in the reviews of that day:

| Severity | Finding | Attacker | PR | State |
|---|---|---|---|---|
| Critical | Any account could take the chat admin bot's name (`vaultdrive`) or a look-alike of a colleague's, and sign in to chat as them | Another user | #252 | Merged |
| High | Company SSO into chat bypassed Drive's checks (`preferred_username` as the chat name) | Realm admin, another user | #257 | Merged (SSO now off by default) |
| High | Post-quantum upgrade window was per account and opened before the second factor; a stolen session could add keys | Session thief | #256 | Merged |
| High | `PUT /core/v4/keys/tokens` without the password could destroy an account's keys | Session thief | #256 | Merged |
| High | The office editor could be made to load another of the victim's files and save it into a shared file | Co-editor, malicious server | #261 | Merged |
| Medium | Crypto profile was advisory: weaker account and Drive keys accepted; the web client fell back to `standard` | Malicious client, malicious server | #256, #259 | Merged |
| Medium | Office relay connections outlived the rights behind them | Removed member | #261 | Merged |
| Medium | Office relay memory unbounded | Another tenant | #261 | Merged |
| Medium | Calendar: linking an event to one you cannot write | Calendar viewer | #253 | Merged |
| Medium | Unlinking organizations left calendars shared | Formerly linked tenant | #253 | Merged |
| Medium | Chat people lookup reached any organization | Another tenant | #257 | Merged |
| Medium | The chat recovery key was not signature-checked when read back | Malicious server | #257 | Merged |
| Medium | Leavers kept chat sessions | Leaver | #252 | Merged |
| Medium | Chat invitations and messages across organizations | Another tenant | #266 | Moot: chat taken out (`f6b36b2`) |
| Medium | Chat accounts with no Drive account kept their sessions | Leaver, SSO-only account | #266 | Moot: chat taken out (`f6b36b2`) |
| Medium | An admin could make an outside address count as proven through an invitation mailed elsewhere | Organization admin | #255 | Merged |
| Medium | Leavers kept colleagues' shared calendars | Leaver | #255 | Merged |
| Medium | A copy could bring weaker keys into a CNSA volume; a password change could swap in a different key | Member, session thief | #267 | Merged |
| Low | Public-link watermark routes ignored the link's email restriction | Link holder | #253 | Merged |
| Low | The office editor's linked-picture filter could be bypassed and freeze a tab | Co-editor | #261 | Merged |

New in this threat model (not yet fixed):

| Severity | Finding | Section |
|---|---|---|
| Medium | Admin device approval (`POST /core/v4/members/{id}/devices/reset`) gave the admin the member's keys and was neither audited nor mailed to the member. **Fixed** in #273 (RFC 0002) | 5.2 |
| Medium | No key transparency: a malicious server can substitute public keys. **Built since** (docs/key-transparency.md), off by default | 3.2, 13.1 |
| Medium | The Docs real-time relay checked rights only when a connection opened, so a removed member kept receiving a document's updates while connected. **Fixed** in #270 (RFC 0001) | 7 |
| Low | All-in-one Caddy image sends no HSTS header. **Fixed** (`app_headers`, `0db9c9e`) | 9 |

## 13. Known gaps and what would close them

| # | Gap | Effect | What would close it | Size |
|---|---|---|---|---|
| 13.1 | Key transparency off by default, no monitor | Where it is off, the server can read future shares (3.2) | Turn KT on in `warn` mode, an independent monitor, a web client the server cannot change | Medium |
| 13.2 | ~~Admin device approval cannot be turned off~~ | Done: an organization can turn it off (`org_device_approval.go`). Where it stays on, an org admin who also runs the realm can read any SSO member's files (5.2), audited and emailed | Optionally a delay before the device activates | Small |
| 13.3 | The web client is served by the server | Malicious server equals full access for web users (3.1) | Published bundle hashes (signed releases are in since #181), and a pinning shell or extension | Large |
| 13.4 | No re-keying on removal | Removed members keep the keys to new content under shared folders (7) | A "re-key share" action in the client: new share and node keys for the subtree, old ones dropped | Large, client work |
| 13.5 | Rollback and forks undetected | Server can show stale or different state (3.3) | Signed, client-checked tree heads; out of reach without client changes | Large |
| 13.6 | ~~Shared chat server without reach checks~~ | Moot: chat taken out (`f6b36b2`) | | |
| 13.7 | Tenants share one database and block store | A handler bug can cross tenants (ciphertext only). Since #237 the route sweep and the scope guard back up the handler checks on the Drive, Calendar and contacts tables, with Postgres RLS on the Drive tables, and other tables rely on handler checks | Per-tenant block prefixes or keys | Medium |
| 13.8 | ~~Refresh-token reuse not detected~~ | Done: reuse after a 2-minute grace ends the session (`session_tokens.go`) | | |
| 13.9 | One shared operator token | Audit log cannot name the operator | Named operator accounts (#228/#244) | Done |
| 13.10 | Offline password guessing from a database copy | Weak passwords fall to whoever has a backup (3.4) | Minimum password strength at sign-up; encrypted backups; SSO with no backup password | Small to medium |
| 13.11 | No body read timeout | Slow-body connections need the proxy (10) | `ReadTimeout` on JSON routes, per-route deadline on block bodies | Small |
| 13.12 | ~~Docs relay keeps connections after rights change~~ | Fixed in #270 | | |
| 13.13 | ~~Server secrets in clear in the database (G5, review finding F8)~~ | Done: TOTP seeds, IdP client secrets and the server's own keys are sealed with a key outside the database and its backups ([security/cryptography.md](security/cryptography.md), "Server secrets at rest"). A backup alone no longer mints sessions or block URLs or passes the second factor; the key file next to the server does. Backups from before still hold them in clear | Change the server's HMAC keys (signs everyone out) | Small |

When a pull request closes one of these, it moves the row to section 12 (or
removes it) in the same pull request.
