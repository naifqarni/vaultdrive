# Owner succession for shares

When the person who holds a share leaves, it should not be stranded. This
page says what vaultdrive does when the owner of a shared folder, file or
organization shared drive is suspended, disabled or removed, and why the
server never needs a key to do it. Code: `internal/server/org_share_succession.go`.
The idea comes from Parsec's owner succession (RFC 1027).

## The problem

A share is managed by its holder (the owner of the volume it is on, or the
administrator who holds a shared drive) and by its members with full rights
(permissions 22). Members keep their access when the holder goes, because
each holds their own copy of the share passphrase's key packet. But if
nobody active is left to manage the share, nobody can invite people, change
roles or take anyone's access away.

The holder of a shared drive is already handed over when they leave or are
removed (`handOverOrgVolumes`, `org_volumes.go`). That does not cover a
suspended or disabled holder, nor the folders a removed member had shared
from their own drive.

## The rule

### What can be handed over

Only what belongs to the organization:

- its **shared drives**, and shares of folders inside them;
- the shares of an account the **organization made and then closed**
  (`DELETE /core/v4/members/{id}`, recorded in `users.closed_org`).

Never the personal drive of anyone whose account is still open. Someone who
joined with their own account keeps their own files out of the
organization's reach: when they leave or are removed, their account and
shares go with them. Disabling or suspending a person hands nothing of
their own drive to anyone, so an administrator cannot disable someone for a
minute to take their folders.

### When

A share **needs a successor** when its holder is not active and no active
person manages it. The holder is not active when:

| Holder | Shown as | Applies to |
|---|---|---|
| Suspended by the operator, or by the directory (SCIM, single sign-on) | `suspended` | shared drives |
| Disabled by an organization administrator | `disabled` | shared drives |
| Removed: the account was closed by the organization | `removed` | shared drives and the closed account's shares |

A manager who is suspended, disabled or closed does not count.

**Candidates** are the share's **editors** who are active members of the
share's organization. Viewers are never candidates: managing a share
includes writing to it, which the holder never gave them. Guests, people
from linked organizations and suspended accounts are never candidates
either. They are ordered highest role first, then by who has been a member
longest.

### Who may hand it over

- An **organization administrator** may make any other candidate the
  manager, after confirming their password (the client's usual password
  prompt). Never themselves, not even when they are the first editor left:
  they could get there by disabling the editors ranked above them. The list
  does not offer administrators themselves. This stops an administrator
  naming themselves; it cannot stop one who also controls another account.
- The **first candidate** may make themselves the manager, but only once the
  holder was removed. A suspension or disablement may be lifted, so until
  then only an administrator decides to act.

Closing an account also removes the public links on its own files
(`removeClosedAccountLinks`, `org_volumes.go`): nobody can sign in to it to
turn them off, and no link on a closed account's files opens.

Succession sets the heir's permissions to 22 (manage). The heir was already
an editor, so what they gain is managing access. The holder keeps the
volume, and no other member's access changes.

## Why no key is needed

The heir is already a member, so they already have the share passphrase,
encrypted to their own address key by whoever invited them. Succession only
lets them use what they already have to manage the share: invite people
(encrypting the passphrase for the invitee in their own browser), change
roles and remove people. The server cannot give access to anyone who does
not have it, and succession does not try to: an administrator who is not a
member of a share cannot make themselves its manager. If no candidate is
left, the list says so; only someone who still holds the keys can let
anyone back in.

## API

These are vaultdrive's own routes; no Proton client calls them.

`GET /drive/v2/organization/orphaned-shares` (organization administrators):

```json
{"Shares": [{"ShareID": "…", "VolumeID": "…", "LinkID": "…",
  "Kind": "share",          // or "drive"
  "DriveName": "",          // a shared drive's name; file names are encrypted
  "HolderEmail": "carol@example.test",
  "HolderState": "removed", // "suspended", "disabled" or "removed"
  "Candidates": [{"MemberID": "…", "Email": "dave@example.test", "Permissions": 6, "InviteTime": 0}]}]}
```

`POST /drive/v2/shares/{shareID}/members/{memberID}/succession` makes that
member the manager. Answers:

| Case | Answer |
|---|---|
| Done | `{"ShareID", "MemberID", "Permissions": 22}` |
| The caller is neither an administrator of the share's organization nor a candidate | 422, code 2501 (not found) |
| The share still has an active holder or manager | 422, code 2011 |
| The member is not a candidate (a viewer, not a member, suspended, outside the organization) | 422, code 2011 |
| An administrator names someone else without the password scope | 403, code 9101, `MissingScopes: ["password"]` |
| An administrator names themselves | 403, code 2011 |
| A member asks before the holder was removed, for someone else, or is not first | 403, code 2011 |

Every succession is in the organization's audit log as
`drive.share_succession`, written in the same transaction: the share, the
member, the heir's user, their previous permissions, the holder and how the
holder stood. Successions of one share are serialized (the share row is
written first), so two people acting at once cannot both name an heir. On
Postgres, a change to the holder's or the heir's state at the same instant
(an administrator enabling the holder again, say) is not serialized against
a succession; the audit row shows what happened.

The list leaves out a closed account's share that nobody could take over: it
would only tell administrators who that person shared with. A shared drive
with no candidate is still listed, so administrators know it is stuck.

The Shared drives page lists these shares for administrators under "Needs
a new manager", with a choice of candidate and a confirmation. A drive's
new manager gets its Share button there (`Manager` in
`GET /drive/organization/volumes`), to add and remove people; renaming and
deleting the drive stay with its holder. The whole journey, through the web
apps, is `e2e/tests/offboarding.spec.ts`.

## Data

`users.closed_org` is the organization that closed an account
(`DELETE /core/v4/members/{id}` for an account the organization made).
Removing the member takes the account out of the organization, so this
column is what keeps that organization's administrators in charge of the
shares the account held. It counts only while the account stays closed
(its name is still `deleted-<id>`), and closing an account also removes its
recovery phrase, so it cannot be opened again through recovery. It is set only for accounts the organization made:
a member who joined with their own account and was removed keeps it, with
their shares. Accounts closed before this column existed belong to no
organization, so their shares cannot be handed over.
