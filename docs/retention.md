# Retention

Everything that grows with use and is not someone's files is trimmed by one
background run (`internal/server/retention.go`). It starts with the clean-up
run (`-gc-interval`, every 10 minutes by default) and does its work at most
once an hour. With `-gc-interval 0` nothing is trimmed.

| What | Table | Kept | Setting |
|---|---|---|---|
| Drive sync events | `events` | 90 days | `-event-retention` / `VAULTDRIVE_EVENT_RETENTION` |
| Account sync events | `user_events` | 90 days | the same |
| Calendar sync events | `calendar_model_events` | 90 days | the same |
| Audit log | `audit_events` | a year, or what the organization chose | `-audit-retention` / `VAULTDRIVE_AUDIT_RETENTION`, and per organization (below) |
| Activity feed | `activity` | a year | `-activity-retention` / `VAULTDRIVE_ACTIVITY_RETENTION` |
| Sessions nothing can refresh again | `sessions` and what hangs off them, `guest_sessions` | until past the idle timeout (90 days) or the absolute lifetime (`-session-max-age`, 180 days) | |
| Email codes and grants of public links | `share_url_codes`, `share_url_grants` | until they expire | |
| Organization join links | `org_join_tokens` | until they expire | |
| Search indexing leases | `search_leases` | until their deadline | |
| Failed second-factor counts (memory) | | 15 minutes | |

Already trimmed elsewhere, before this run existed: upload drafts and stray
blocks (`gc.go`), unfinished single sign-on logins (`idp_oidc_signin.go`), sent mail
(`mail_outbox.go`), public link sessions (`public.go`), session forks
(`account_forks.go`), the recently-accessed list (1000 per user, `misc.go`) and
Proton Docs updates once committed (`docs.go`).

A negative duration keeps that log forever. Every deletion goes in batches,
so a first run on a large table does not hold the database for long. The
metric `vaultdrive_retention_deleted_total{table}` counts what went.

## Sync events and client cursors

Every client keeps a cursor (an event ID) into its volume's events and its
account's events and asks for what came after it. When events after a cursor
have been deleted, the client cannot catch up from the log, so:

- the highest ID deleted from each stream is kept in `event_floors`;
- a cursor below it gets `Refresh` (drive v2, core and calendar routes) or error 2061
  (the legacy drive route), and the client reloads everything, as it does for
  a cursor the server never issued;
- the newest event of each volume, user and calendar is never deleted, so the
  `latest` cursor does not move and a quiet client is never sent a reload;
- the newest event of each file or folder that still exists is kept too,
  because search extracts compare it to tell whether a file changed
  (`misc.go`); without it every old file would be indexed again.

A client offline for longer than the retention does one full reload when it
comes back. 90 days is the session idle timeout: a session that has been
away longer than that has to sign in again anyway.

## Audit log per organization

An organization's administrators choose how long its audit log is kept:

```
PUT /core/v4/organizations/settings/audit-retention   {"Days": 3650}
```

`Days` is `0` for the server's retention, `-1` for forever, or between 90 and
36500. `GET /core/v4/organizations/settings` shows `AuditRetentionDays` and
the server's `ServerAuditRetentionDays` (`-1`: forever). The change is itself
in the audit log (`organization.audit_retention`, with `days=` the new value
and `previous=` the one before).

Keeping the log for less time than it is kept now (the server's retention
or the organization's own, whichever applies), or for a number of days after
forever, makes the next run delete events, so it asks for the password
again: the call answers 9101 with `MissingScopes: ["password"]`, and the app
retries with the password proof in the body or after unlocking the session.
Keeping it longer, or forever, does not ask.

Retention removes an organization's oldest events through the audit chain
(docs/audit-integrity.md): it checks the chain first and removes only a
verified prefix, each batch signing the number and hash of the last event
removed in the same transaction as the delete and recording the removal in
the chain (`audit.pruned`), so the integrity check still reports the rest as
intact. A chain that does not verify is not trimmed.

A legal hold (docs/org-holds.md), on the whole organization or on one of
its members, is honoured in `auditRetentionOverrides`: while it is active the
organization is reported there as kept forever, whatever it chose.

## Not trimmed yet

- Revisions are never purged (`RevisionRetentionDays` is reported as 3650);
  they are files, not logs.
- `user_snapshots`, `kt_verified_epochs`, `nextcloud_migrations` and settings
  tables hold one row per account or address and go with it.
