# System map and target design

This page says how the parts of vaultdrive fit together today, where they
overlap, conflict or are missing, and what the server is being shaped into.
[architecture.md](architecture.md) stays the reference for sessions, scale and
the data layer; this page is the reference for how the product's parts relate:
accounts, organizations, administrators, sharing, logs, email and the web apps.

Findings were checked against `main` at commit `733646f` (December 2026).

## Direction

vaultdrive is **organization and business first**: single sign-on, strong
isolation between organizations, and features that make colleagues share one
workspace. A person who signs up alone keeps working exactly as today.

One rule already in the data makes both possible: **every account belongs to
exactly one organization, and an account on its own is an organization of
one** (`orgOf` in `internal/server/organizations.go`, `users.tenant_id`).

## The parts today

```mermaid
flowchart TB
  apps["Drive, Account, Docs apps<br/>web, desktop, phone"] -->|public API| server
  operator["Operator"] -->|admin panel, private port| server
  prom["Prometheus and Grafana"] -->|metrics, private port| server
  subgraph server["vaultdrive server: one Go program"]
    identity["Identity, sessions"]
    orgs["Organizations, members"]
    keys["Keys (stored locked)"]
    sharing["Sharing, public links"]
    drive["Drive, photos"]
    docs["Docs, real-time relay"]
    logs["Activity and logs"]
    email["Email"]
    panel["Operator panel"]
    monitor["Monitoring"]
    jobs["Background jobs"]
  end
  server --> db[("Database<br/>SQLite or Postgres")]
  server --> blocks[("Block storage<br/>disk or S3")]
  server --> smtp["Mail provider (SMTP)"]
```

| Part | Responsible for | Code | State |
|---|---|---|---|
| Identity and sessions | Accounts, addresses, SRP, two-factor, recovery phrase, sessions and forks between the apps | `core.go`, `account_*.go`, `session_*.go` | Solid. No sign-in through an identity provider. |
| Organizations and members | The organization, members, roles, invitations, the organization key, managed and private members | `organizations.go`, `members.go`, `member_invite.go`, `org_admin.go`, `org_roles.go` | Works through the Account app. Policy is server-wide flags. Groups are a stub. |
| Keys | Stores locked user, address, organization, share and node keys | `account_keys.go` and the parts that own each key | Correct; see [crypto.md](crypto.md). |
| Drive | Volumes, folders, files, revisions, blocks, trash, photos, devices | `drive.go`, `files.go`, `photos.go`, `devices.go`, `misc.go` | The most complete part. |
| Sharing | Shares with people, invitations, public links, bookmarks | `sharing.go`, `public.go`, `external.go`, `bookmarks.go` | Works. Knows nothing of the organization. |
| Docs | Documents, comments, the real-time relay | `docs.go`, `docs_comments.go`, `internal/rts` | Works on one node. |
| Office co-editing | The relay between browsers editing one .xlsx, .docx or .pptx ([office-relay.md](office-relay.md)) | `office.go`, `internal/officerelay` | Memory only, one node. |
| Activity, notifications, email | Activity feed, digests, invitation and verification mail | `activity.go`, `activity_mail.go`, `notify.go`, `email_verify.go`, `internal/mail` | Each feature writes and sends its own mail. |
| Operator | Admin panel, sign-up mode, suspend, quotas, the command line | `admin.go`, `signup_mode.go`, `userdelete.go`, `cmd/vaultdrive` | Works on users, barely on organizations. |
| Storage | Database, block storage, migrations, clean-up of abandoned uploads | `internal/store`, `internal/blobstore`, `gc.go` | Good. SQL is inline in handlers. |
| Observability and deployment | Metrics, request logs, alerts, health, Compose, Caddy, the web build | `observe.go`, `monitor.go`, `internal/obs`, `deploy/`, `web/` | Good for one node. |

Every part is a set of handlers in one package, and each handler reads and
writes the database itself. Nothing sits between the parts, which is why a rule
exists in one part and not in the next.

## Conflicts

| Finding | Evidence | Effect |
|---|---|---|
| The operator can break an organization's storage pool | The organization admin's quota change checks the pool (`members.go`); the operator's writes `users.max_space` unchecked (`admin.go`, `quota`) | Members' quotas can add up to more than the pool |
| Organization limits are server-wide | `OrgMaxSpace`, `PlanMaxMembers`, `MemberAddresses`, `InvitedUsers`, `Plan` are start-up flags | Two organizations cannot differ in size, seats or key policy |
| No operator-side removal of a user in an organization, or of an organization | The panel and `user delete` refuse (`errInOrganization`) | The operator can only suspend |
| Two rules for "can this address receive mail" | `mailable` (`notify.go`), `externalAddress` (`activity_mail.go`) | They can drift apart |
| Text that describes an older server | `org_admin.go` and `account_recovery.go` say the server sends no email; README says no real client has run; the roadmap lists organizations as not planned | New work starts from wrong assumptions |

## Overlaps

| Finding | Evidence | Effect |
|---|---|---|
| Four logs record the same actions | `events` (sync), `user_events` (account refresh), `activity` (the feed), `audit_events` (security) | A new action is added in up to four places |
| Three ways to administer users | Operator panel, organization admin in the Account app, command line | Each has its own rules for creating, sizing and deleting |
| Six email senders, three delivery styles | Invitations and sign-up codes: background task (`send`). Digests: claim-then-send loop. Operator alerts: inline. | A failed send is logged and lost; only digests are safe on two nodes |

## Gaps

| Gap | Evidence |
|---|---|
| The audit log has no reader | Two `INSERT`s into `audit_events`; nothing reads it |
| No log is ever trimmed | No clean-up of `events`, `user_events`, `activity`, `audit_events` |
| No single sign-on | `GET /core/v4/saml/configs` answers an empty list; `/auth/v4/devices` is refused on purpose |
| Directory provisioning (SCIM) | Users only: assign, deactivate, remove (docs/admin.md). No groups |
| Custom domains are checked once | An organization's base domain (`org_domains.go`) is verified by an operator-run DNS check; nothing re-checks it, and sessions are not tied to the host they signed in on, only sign-in is (`mayUseHost`) |
| No groups | `GET /core/v4/groups` answers an empty list |
| No organization sharing policy | Sharing code never reads the tenant |
| The tenant boundary is enforced one handler at a time | `tenant_id` is on `users` and `volumes` only, used by the rate limit and the audit log |
| No password reset by email, no admin reminder emails | Both refused, from before the mailer existed |
| State that pins the server to one node | SRP challenges, failure counters, sign-up email codes, WebAuthn challenges, Docs rooms |
| The operator has no identity | One shared token; the audit log cannot say which operator acted |

## Target design

### Six rules

1. **One organization per account, always.** The organization row is created
   with the account, not lazily.
2. **Policy belongs to the organization; defaults belong to the server.**
   Storage pool, seats, member naming, private or managed invited members,
   sharing rules, two-factor and single sign-on requirements are stored per
   organization. Today's flags become the defaults for new organizations.
3. **Three administrators, one ladder.** The operator manages organizations
   and server-wide settings; the organization admin manages members within the
   limits the operator gave; the member manages their own account. Each level
   hands out only what it holds, through the same checks.
4. **One record of what happened.** A handler records one fact in the
   transaction of the change. Sync events, the Activity feed, the audit log and
   outgoing mail are produced from it, each with its own table and retention.
5. **One mail outbox.** Every email is a row with a template, a recipient and
   a state; one worker sends and retries.
6. **The organization boundary is enforced below the handlers.** See
   [architecture.md, section 3a](architecture.md#3a-organizations-and-tenant-isolation).

### Single sign-on with end-to-end encryption

A password account unlocks its keys with the password. A single sign-on user
has no such password, so the clients use device secrets: each device holds a
secret that unlocks the user's keys, and a new device is approved by another
of the user's devices, by an organization admin, or with a backup password
(the `/auth/v4/devices` routes). The server never holds a device secret or a
backup password, so it stays unable to read files.

The server's part, all per organization:

- a SAML service provider (`/core/v4/saml/*`): store the identity provider's
  settings, redirect, check the signed answer, open a session; OpenID Connect
  can later reach the same session step;
- the device routes, including admin approval;
- domain claim, so sign-ins for a domain go to its identity provider;
- SCIM provisioning; removing a member ends their sessions at once.

The request and response shapes are to be inventoried from the pinned client
source before any code, like every other route.

### One workspace

| Feature | Built from | Client support |
|---|---|---|
| Directory | Members and address keys | Contacts routes |
| Teams | Groups plus share membership | `/core/v4/groups` |
| Shared drives owned by the organization | A volume with `org_id` set and its own allowance; its main share is encrypted to the administrator who holds it, and people join as members of that share | `/drive/organization/volumes` (built on the server) |
| Organization activity, and an audit page for admins | The record of facts in rule 4 | The Activity page is ours; the audit page is new |

### The account on its own

Sign-up, password sign-in, recovery phrase, personal drive, sharing and public
links are unchanged. Its organization of one has no admin screens, no pool to
divide and no policy, and it can be invited into a company as today.

### Between organizations

Organizations are isolated by default (`org_links.go`, `guests.go`):

- **Not found across organizations.** A member's public key lookup and direct
  invitations only reach their own organization, its guests and linked
  organizations. Anyone else answers as an address without an account, so the
  share dialog sends an external invitation. Personal accounts (no
  organization key) are not isolated from one another.
- **Guests.** When the invitee of an external invitation from a real
  organization signs up (email code required, whatever the sign-up mode), they
  get a view-only guest account inside that organization: no storage, every
  invitation forced to viewer, no sharing, public links or administration. The
  same address may also have an ordinary account in another organization, so a
  guest's login and address are stored as `guest:<org>:<email>` and shown
  without the scope. A guest signs in with the plain address on the
  organization's domain, anywhere when no other account has the address, or on
  the browser it signed up on. Admins list and remove guests
  (`/core/v4/organizations/guests`).
- **Links.** One admin asks (`POST /core/v4/organizations/links`, which returns
  a one-time `LinkCode`, valid 7 days), the other organization's admin accepts
  with it (`POST .../links/accept`). Linked members find and share with each
  other directly. Either side removes the link (`DELETE .../links/{linkID}`).
  Removing an active link takes back what it allowed: each organization's
  accounts lose their memberships of and pending invitations to the other's
  shares (shared drives included); guests and shares inside each organization
  stay.
- **Policy.** `PUT /core/v4/organizations/sharing-policy` with
  `ExternalSharing` 0 (guests and linked organizations, the default), 1 (linked
  organizations only) or 2 (nobody outside), and `PublicLinks` 1 (the default)
  or 0. Both the sharer's and the recipient's policies apply, and so does the
  policy of the organization the item belongs to: a member of a linked
  organization who manages a share cannot invite people, guests or make public
  links that organization does not allow. `ExternalSharing` applies to new
  shares; with `PublicLinks` 0 no public link can be made and existing ones do
  not open until it is 1 again. Changes, links, guests and every refused
  attempt are in the organization's audit log.
- **A guest's scoped login never reaches a client.** Everything a client sees
  (addresses, members, share and photo-volume creators, revision signatures,
  the watermark's viewer, the audit log) uses the plain address.

### Frontend

Keep building Proton's web apps with patches (`web/`, `e2e/scripts`, about
1,900 lines) until the first business screen needs changes inside Proton's
components; then move the patches into a fork of ProtonMail/WebClients (GPLv3)
kept in its own repository. A new frontend is not planned: it would
re-implement the encryption client, sharing, Docs and uploads, and give up
client compatibility. New pages of our own, like Activity, stay separate
modules either way.

## Plan

Each step is one pull request with contract tests.

| Phase | # | Step |
|---|---|---|
| 1. A managed organization | 1 | Per-organization settings: pool, seats, member naming, private or managed invited members; flags become defaults |
| | 2 | Operator panel on organizations: create, size, suspend, delete with members; operator quota change uses the pool check |
| | 3 | Audit log reader for the operator and for organization admins; retention for all four logs |
| | 4 | Mail outbox, one worker, one template set; then password reset by email and admin reminder emails |
| | 5 | Correct the README, roadmap and stale comments |
| 2. Single sign-on | 6 | Inventory the single sign-on, device and SCIM routes from the pinned client |
| | 7 | Device routes, admin approval, backup password |
| | 8 | SAML service provider per organization, domain claim, redirect; tested in the e2e rig against a test identity provider |
| | 9 | SCIM, and "require single sign-on" as organization policy (both done; SCIM for users, not groups) |
| | 10 | Start the WebClients fork and move the patches into it |
| 3. One workspace | 11 | Teams and the directory on the groups routes |
| | 12 | Organization shared drives |
| | 13 | Organization sharing policy: members only, public links on or off |
| | 14 | One record of facts feeding sync events, Activity, audit and mail; organization activity view |
| 4. Isolation and scale | 15 | Isolation test with full organizations: members, teams, shared drives, Docs, photos |
| | 16 | Tenant ID on every table, required by the data layer |
| | 17 | Postgres row-level security; per-organization block prefixes |
| | 18 | In-memory state into the database |

Steps 15 to 18 are specified in [architecture.md](architecture.md), sections
3a, 5 and 7.
