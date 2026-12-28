# How vaultdrive keeps organizations apart

This page is for the security team of an organization that is choosing
vaultdrive, and for anyone who has to answer that team's questions. It says
what separates one organization's data from another's on a shared server,
what tests prove it, and what is not built yet. The design behind it is in
[architecture.md, section 3a](architecture.md#3a-organizations-and-tenant-isolation);
the rules for sharing between organizations are in
[system-map.md](system-map.md), "Between organizations".

## The short version

- **Contents are end-to-end encrypted.** Files, folder and file names,
  documents, comments, calendar events and keys reach the server already
  encrypted under keys that only the people they are shared with hold. The
  server cannot read them, so a mistake on the server would expose ciphertext,
  not content.
- **Every request is checked against the caller's organization.** The session
  carries its organization, and every route checks that the caller is the
  owner, a member of the share, or holds a public link, before it reads or
  changes anything. Another organization's object answers exactly as an object
  that does not exist, so a caller cannot even learn that it exists.
- **Organizations are closed by default.** Members of one organization cannot
  look up or directly invite the accounts of another. Sharing outside goes
  through a view-only guest account inside the sharing organization, or a link
  between two organizations that both administrators have agreed to. Each
  organization chooses how far its members may share outside it: with guests
  and linked organizations, with linked organizations only, or with nobody.
- **An administrator manages their own organization and nothing else.** Every
  administrator route acts only on the caller's own organization, and the
  audit log an administrator reads holds only their organization's events.
- **The database refuses queries that do not say whose data they mean.**
  Every query on drive data runs with the organization scope of the request
  or of a named background job; one without a scope fails before it reaches
  the database. On Postgres, row-level security then hides every other
  organization's rows from the query, so even a query that forgot its own
  filter cannot read or change another organization's data.
- **A test calls every route with another organization's IDs.** The route list
  comes from the server itself, so a new route is covered the day it is added,
  and the test fails if a new kind of ID appears that it does not know how to
  fill. It runs on Postgres in CI.

## What separates organizations, layer by layer

| Area | How it is kept apart |
| --- | --- |
| Accounts | Each account belongs to exactly one organization (`users.tenant_id`). Database triggers move an account and all of its volumes when it joins, changes or leaves an organization, whichever code path does it. |
| Files, folders, shared drives | Every file and folder belongs to one volume, and every volume to one organization (`volumes.tenant_id`). Access is checked per request from the owner, the share's members and public links. A shared drive belongs to the organization, not to the administrator who made it. |
| Keys | Each account's keys are encrypted with its own password; each organization has its own key, held encrypted for its administrators. No key is shared between organizations. Public keys of an organization's members are not found by other organizations unless the two are linked. |
| Sharing | Direct sharing outside the organization only reaches linked organizations; anyone else gets a guest account inside the sharing organization, which can only view. The organization's sharing policy is checked on every invitation, refused attempts are in its audit log, and making the policy stricter removes the outside access it no longer allows, after the administrator confirms. |
| Documents and comments | Stored per document, which belongs to a volume; read and written with the same access check as the file. |
| Live editing (Docs and the office editor) | A connection starts with a short-lived signed token, and the server now checks the person's access again every 30 seconds while the connection is open. When access ends, the connection is closed. |
| Calendars and contacts | Each calendar has its own members and keys; every route checks membership. Calendar and contact tables are behind the database guard too (below). Contacts and their addresses (plain text) also have per-person row-level security on Postgres: only the person who owns them sees them, not colleagues, nor administrators of the same organization unless they sign in as a member whose keys the organization manages (which the member is told about). Calendars, contact groups and teams have the guard alone. |
| Search | Names are encrypted, so the search index is built on the device. What the server keeps of it is encrypted per person, and it returns entries only for files that person can still open. |
| Events and sync | Each person's change feed holds only changes to what they can open; their event cursor is their own. |
| Audit log | Each event is recorded under the organization that owns the data it touched, with the actor's address and name as they were at the time. An administrator reads only their organization's events. For actors from another organization (a linked organization opening a shared file) the log shows who they are, but not their network address. |
| Storage limits and rate limits | An organization's storage pool is shared out as member quotas that cannot exceed it. Rate limits apply per session and per organization, so one organization's runaway client cannot slow the others down. |
| Background jobs | The jobs are clean-up of abandoned uploads, activity emails, the mail outbox, calendar subscription syncs and the sync of an organization's teams from its sign-in realm. Clean-up works per upload and never across volumes; activity emails are built with the same access check as the app, so they only mention what the person can open now. |
| Logs | Server logs never hold file contents or names, which reach the server encrypted. |
| Database | Every statement on drive data (volumes, files and folders, revisions, blocks, shares, members, invitations, public links with their allowed emails, codes, grants and visitor sessions, saved links, photos, Docs and their comments, events and the rest, 40 tables) needs an organization scope, and so does every statement on calendars and contacts (22 more tables). The database driver checks this on every statement, in transactions and prepared statements too, on SQLite and Postgres. A signed-in request's scope is the caller's organization and the organizations that shared something with them; a public link's is the organization that owns the link. Work that crosses organizations on purpose (the operator console, clean-up jobs, activity emails, finding a public link by its token) names its reason in the code, so every crossing can be found in one search. On Postgres, the request's statements run as a role that is subject to row-level security, with policies that show a row only when its volume belongs to an organization in the scope (a saved link, only when the account that saved it does). A signed-in request's scope also names the person it acts for, and a person's contacts and contact addresses show only to that person (within their organization); no other scope, a visitor's or an organization-wide one, sees any. Calendar, contact group and team tables have no policy yet: calendars are shared across organizations on purpose, which the request scope does not cover, and groups and teams are shared with colleagues, so they get the scope check alone. |

## What changed in this release

These gaps were found by a review of every route and closed:

1. **People who leave keep no access.** When a member leaves or is removed,
   their membership of every share inside the organization (including other
   members' personal shares) and their pending invitations to those shares are
   removed with them, whatever the organization's sharing policy. The public
   links they made on what stays with the organization (its shared drives
   and other members' files) are removed too, so whoever they gave a link to
   loses it with them; neither the sharing policy nor the item's owner keeps
   such a link, and the owner can make a new one. Links on the leaver's own
   files go with those files. Someone who leaves with an account of their
   own also loses the addresses the organization gave them (on its domains,
   or outside addresses an administrator added): those emails stop being
   theirs, so they can no longer sign in, be found or pass an email check
   with them, and the organization can give them to someone else. The
   address keys stay, so what they encrypted with them still opens. Each removal is in the share's activity, under
   the person who left or the administrator who removed them, and each
   public link removed is in the organization's audit log
   (`drive.public_link_stop`).

   A member whose account the organization made is not left with an
   account of their own: deleting them closes the account. Its own files
   stay on the server for the organization (share succession), but the
   public links on them and its calendar links are removed in the same
   step and recorded in the organization's audit log
   (`drive.public_link_stop`, `calendar.public_link_stop`), so they do not
   go on serving the organization's files outside its public link policy
   once the account is out of it. Its calendars are deleted, as when an
   account is deleted, and it is taken out of colleagues' calendars. As a
   second line, a link whose holder's account is closed never opens, and
   its policy and audit log are the organization's that closed it.

   While a member is disabled or suspended (by the operator, SCIM or the
   realm sync), their public links do not open: those on their own files
   and calendars, and those they made on a colleague's folder or a shared
   drive. Nothing is deleted, so enabling them again brings the links
   back.
2. **An invitation reveals nothing about other organizations.** Inviting an
   address answers the same way whether the address is unknown, belongs to
   another organization or is a guest, so an administrator cannot use
   invitations to find out who uses vaultdrive elsewhere. A guest account
   cannot be invited, and can no longer accept an invitation.
3. **Domains belong to the organization that claimed them.** An organization
   cannot give its members addresses on a domain another organization has
   claimed for sign-in or verified, and nobody can sign up on their own with an
   address on a claimed domain.
4. **Shared drives cannot be orphaned.** An administrator whose organization
   still has shared drives cannot join another organization until those drives
   are deleted or handed over.
5. **The audit log stays with the data's owner.** An event is recorded under
   the organization that owns the files or share it touched, and keeps the
   actor's identity as it was, so a former member's new address in another
   organization never shows up in their old organization's log.
6. **Live editing ends when access ends.** Docs and office editor connections
   were checked only when opened; they are now checked every 30 seconds and
   closed when the person loses access or their rights shrink.
7. **The event cursor is per person.** A person's sync cursor is compared with
   their own feed, not with the whole server's, so it says nothing about
   activity elsewhere.
8. **A stricter sharing policy takes effect on what was shared before.** When
   an administrator narrows how far members may share outside, the access the
   new policy no longer allows is removed: guests' and other organizations'
   memberships and invitations on the organization's shares, invitations by
   email, and its own members' places on other organizations' shares. The
   administrator first sees how much will go and confirms it; the removal is
   in the audit log. Public links are not people and are not affected.
9. **Signing in on an organization's own domain reveals nothing.** An account
   of another organization that tries to sign in there gets the same answer
   as a name that does not exist, instead of being sent to its own
   organization's sign-in page.

## The tests

| Test | What it proves |
| --- | --- |
| `TestCrossOrganizationSweep` | Two organizations. Acme has an administrator, a member, personal files shared between them, a shared drive, a public link, a document with a commit and comments, a calendar with a meeting and its attendee, a synced computer, a guest and keys. Rival's administrator calls every authenticated route the server registers (687 routes, 697 calls) with Acme's IDs. No call succeeds, and every answer matches the one for an ID that does not exist. Every path parameter is either filled from Acme's data or listed with the reason it needs no fixture. |
| `TestCrossTenantIsolation` | The same sweep between two accounts with files, and a check that nothing the second can list names anything of the first. |
| `TestCrossOrganizationIsolation` | Members, their sign-in devices, identity provider settings and the unprivatization records, between two organizations. |
| `isolation_boundary_test.go`, `sharing_policy_test.go`, `TestOrgDomainSignIn` | One test for each fix above, each of which fails on the code before this release. |
| `org_offboard_test.go` | A deleted member's own Drive and calendar links stop and are in the organization's audit log; a closed account's links never open; a disabled member's or a SCIM-deactivated member's links close and come back; a member who used Calendar can be deleted. |
| `TestQueryWithoutScopeFails` (package store) | Queries on drive data without an organization scope fail, whether run directly, in a transaction, as a prepared statement, through a join or a subquery, and nothing they would have changed is changed. The same queries run with a scope. On SQLite and on Postgres. |
| `TestPostgresRowLevelSecurity` (package store) | Two organizations on Postgres, on one reused database connection. Under one organization's scope, a query with no filter at all sees only that organization's rows in every scoped table; it cannot read, update or delete the other's rows by ID, put a file into the other's volume, or move its own volume to the other. A system scope sees both. |
| `TestScopedTablesCoverVolumeData` (package store) | Every table that points at drive data is guarded: one with a volume, share, link, public link, revision, Docs thread or similar column (also as a suffix, such as `cover_link_id`), or with a foreign key to a guarded table. A new table that is not fails the test. |

To run them: `go test ./internal/server -run 'Isolation|Sweep|Leaving|Invitation|Claimed|Joining|AuditLog|Realtime|EventCursor|Tightening|OrgDomainSignIn|DeletedMember|ClosedAccount|DisabledMemberPublic|DeleteMemberWith|SCIMDeactivation'`
and `go test ./internal/store -run 'Scope|RowLevel'`. The whole server suite
also runs with the database guard on, so every handler is checked for a
query without a scope.
Set `VAULTDRIVE_TEST_POSTGRES` to a Postgres URL to run them on Postgres.

## Not built yet

We would rather you hear these from us:

- **Accounts, keys and organization tables are not behind the database
  guard.** They are read before sign-in and, for public keys, across linked
  organizations on purpose. Each route's own check and the cross-organization
  sweep keep them apart.
- **Row-level security needs a database user that may create roles.** The
  server sets it up itself when it starts on Postgres. When it cannot (its
  database user may not create or take on the role, or the role bypasses
  row-level security), the server does not start, and its error gives the
  statements an administrator runs to allow it.
- **A signed-in person's scope includes every organization that shared
  something with them.** Within that, the route's access check decides what
  they may open, as before.
- **Stored blocks are not grouped by organization.** Encrypted file blocks are
  stored under random IDs, not under a per-organization prefix, and there is
  no per-organization storage key or bucket yet. Blocks are encrypted on the
  device, so this is about data residency and export, not about who can read
  them.
- **Joining an organization does not undo earlier outside shares.** A person
  who joins an organization that allows less outside sharing keeps the
  shares they had, until an administrator removes them or tightens the
  policy again. (Removing the link between two organizations does remove the
  direct shares made between them while they were linked.)
- **Old audit events written before this release** may still show the network
  address of an actor from another organization.
- **The gaps between someone's event IDs** still show roughly how much happens
  on the server between two of their own events.
- **A dedicated database or bucket per customer** is designed but not built.
