# Data flow, residency and retention

Where every kind of data goes, where it is kept, how long, and how it is
deleted. Written from `main` at `74b21e9`. For who can read each item, see
[threat-model.md](threat-model.md).

## 1. Data flow

```mermaid
flowchart TB
  subgraph browser["User's device"]
    app["Drive / Account / Docs / office editor<br/>encrypts before upload, decrypts after download"]
  end
  subgraph deploy["Deployment (one region, operator's choice)"]
    caddy["Caddy: TLS, web app files"]
    vd["vaultdrive server"]
    mem["Memory only:<br/>SRP challenges, failure counters,<br/>Docs and office relay rooms,<br/>sign-up email codes"]
    db[("Database<br/>SQLite file or Postgres")]
    bs[("Blocks<br/>directory or S3 bucket")]
    logs["stdout logs<br/>(operator's log system)"]
    prom["Prometheus metrics<br/>(private port)"]
  end
  smtp["SMTP provider"]
  idp["Identity provider"]
  nc["Old Nextcloud"]

  app -- "1. SRP sign-in" --> caddy --> vd
  app -- "2. encrypted names, keys, metadata" --> vd --> db
  app -- "3. encrypted blocks (signed URL)" --> vd --> bs
  vd --> mem
  vd --> logs
  vd --> prom
  vd -- "invitations, codes, digests" --> smtp
  vd <-- "OIDC sign-in, SCIM" --> idp
  app -- "migration: requests relayed" --> vd <-- "plaintext, streamed" --> nc
```

Upload, step by step (`files.go`, [../crypto.md §7](../crypto.md#7-file-content)):

1. The client creates the file node: encrypted name, node key, passphrase,
   content key packet. Stored in `links` and `revisions` as a draft.
2. It asks for block upload URLs; the server returns HMAC-signed URLs bound to
   the session (2 hours).
3. It uploads each encrypted block with a verification token; the server
   checks the token, computes SHA-256 and writes the block under a
   server-generated ID.
4. It commits the revision with a manifest signature; the server rebuilds the
   manifest from its own hashes and checks the signature before the revision
   becomes active.

## 2. What is stored where

| Store | Contents | Encrypted by client? |
|---|---|---|
| Database: accounts | Login names, email addresses, display names, SRP salts and verifiers, key salts, locked private keys, public keys, settings | Keys: yes. Names and addresses: no. |
| Database: organizations | Name, logo, members, roles, quotas, policies (2FA requirement, sharing policy, watermark policy), org key (locked), domains, IdP settings **including client secret in clear**, SCIM token hash | Org key only |
| Database: drive | Volumes, shares, links (tree, encrypted name, name HMAC, MIME type, sizes, timestamps, state), revisions, block lists with hashes, thumbnails' metadata, photos (capture time, tags), favourites, search extracts (encrypted) | Names, keys, XAttr, search extracts: yes. Structure, sizes, MIME, times: no. |
| Database: sharing | Share members and permissions, invitations (with invitee email), public links (token, SRP verifier, expiry, counters), email-restricted links | Key packets: yes. Who and what: no. |
| Database: Docs | Document updates and comments | Yes |
| Database: logs | `events`, `user_events` (sync), `activity` (feed), `audit_events` (security: actor, action, IDs, IP, request ID) | No (IDs only, never names) |
| Database: auth | Session token hashes, session info (app version), TOTP secrets **in clear**, recovery code hashes, FIDO2 public keys, device records | No |
| Database: server secrets | HMAC keys for storage URLs, sessions, relays, the admin cookie (`st.Secret`) | No |
| Database: mail outbox | Recipient, subject, body until sent | No (body emptied once sent or given up) |
| Block store | One object per encrypted block or thumbnail, named by a random block ID | Yes, entirely |
| `DATA/migration-backups/` | A SQLite copy made before each schema upgrade | Same as the database |
| Logs (stdout) | Start-up, errors, warnings; with `-access-log`, one line per request with user ID, route, status and client IP | No |
| Prometheus | Counters and histograms by route, status and result code; no user IDs | No |
| Memory only | SRP challenges (5 min), failed-login counters (15 min), sign-up email codes (10 min, hashed), Docs rooms, office relay rooms (dropped 24 h after the last connection, and on restart) | Relay messages: yes |

## 3. Data residency

vaultdrive is self-hosted: all data stays where the operator puts it. There
is no call home, no telemetry and no vendor-operated component.

| Data | Location is decided by | Notes |
|---|---|---|
| Database | `VAULTDRIVE_DB` (local SQLite file or a Postgres URL) | |
| Encrypted blocks | `VAULTDRIVE_BLOCKS` (local directory or an S3 bucket with an explicit region and endpoint) | Any S3-compatible service, including in-country ones. One bucket per deployment; no per-tenant bucket yet (gap G1). |
| Web app files | Served by the deployment's own Caddy | Sentry DSNs are emptied at build time (`web/build.sh`), so the web apps report nothing to Proton or anyone else |
| Email | The operator's SMTP provider (`VAULTDRIVE_SMTP_*`) | Leaves the deployment: recipient addresses, sender names, links and codes. Use an in-country relay where required. Optional: without SMTP no mail is sent. |
| Single sign-on | The organization's own IdP | Only sign-in and provisioning data |
| Nextcloud migration | The old Nextcloud server | Plaintext transits the vaultdrive server's memory; nothing is stored |
| Monitoring | Prometheus, Grafana, Alertmanager in `deploy/monitoring`, on the same host | Alerts can go out by email or webhook if configured |
| Chat (optional) | Synapse and Element in `deploy/chat`, on the same host | |
| TLS certificates | ACME CA (Let's Encrypt by default) | Host names become public in certificate transparency logs. An internal CA can be used instead. |

For a Saudi government deployment: put the host, the Postgres server and the
S3 service in a Saudi region or on-premises, use an in-country SMTP relay or
turn mail off, and use an internal CA if host names must not appear in public
CT logs. Nothing else needs to leave the country.

## 4. Retention

| Data | Kept for | Setting | Code |
|---|---|---|---|
| Files and folders in use | Until deleted by the user | | |
| Trash | **Until the user empties it.** No automatic purge after N days. | none (gap G8) | |
| Old revisions | **Forever.** No count or age limit (`MaxRevisionCount: 0`). | none (gap G8) | `extras.go` |
| Abandoned upload drafts | 3 hours without block activity | `VAULTDRIVE_DRAFT_TTL` | `gc.go` |
| Orphan blocks (after delete) | Removed by the next garbage collection (every 10 minutes) | `VAULTDRIVE_GC_INTERVAL` | `gc.go` |
| Public links | At most 90 days; expired links stop working | per link | `public.go` |
| Audit log | 365 days | `VAULTDRIVE_AUDIT_RETENTION` (negative: forever) | `logs.go` |
| Activity feed | 365 days | `VAULTDRIVE_ACTIVITY_RETENTION` | `logs.go` |
| Sync event logs (`events`, `user_events`) | **Forever.** Clients hold cursors into them. | none (gap G8) | `logs.go` comment |
| Sent mail | Body emptied when sent; row deleted 7 days later | | `mail_outbox.go` |
| Sessions | Usable 90 days idle, 180 days at most; rows of expired sessions are not cleaned up | `VAULTDRIVE_SESSION_MAX_AGE` | `session_tokens.go` |
| Unfinished SSO sign-ins | 10 minutes, rows pruned after an hour | | `sso.go` |
| Pre-upgrade database copies | **Until the operator deletes them** | | `internal/store` |
| Request logs | The operator's log system | | |

Retention hooks for later work: the background loop in `gc.go`
(`RunGC`) already runs garbage collection, log pruning and SSO pruning
together; new retention rules (trash, revisions, event logs, per-organization
audit retention) belong there.

## 5. Deletion

| Action | What is deleted | What remains |
|---|---|---|
| User deletes a file permanently / empties trash | Link, revisions, block rows in one transaction; block objects at the next garbage collection | Sync events and activity entries naming the link ID; audit row |
| Operator deletes an account (`vaultdrive user delete`, admin panel) | Keys, addresses, sessions, volumes, shares, links, memberships, bookmarks; the account's organization of one; blocks via GC | Audit rows (until retention), sync events of shared volumes. **Refused** for a member of a multi-user organization. |
| Organization admin deletes a created member | Sessions, keys, addresses, sign-in | **The member's encrypted files stay** in the data store until removed by hand (`members.go`, `docs/self-hosting.md`) (gap G7) |
| Organization admin removes an invited member | Organization membership only | The account and its files (it is their own account) |
| SCIM deactivate / delete | Suspends the account and ends sessions | Account and files, until an admin deletes the user |
| Operator deletes an organization (admin panel, name must be confirmed) | The organization with all of its accounts and their data; blocks via GC | Audit rows, including the `operator.org_delete` row |
| Backups | Not touched by any deletion | Deleted data stays in backups until they rotate |

Deletion is logical-then-physical: block objects are removed from disk or the
bucket, not overwritten. Because every block is ciphertext under a key that
was deleted with the account, a deleted block left on media is not readable;
this is the crypto-shredding argument buyers usually ask for. It holds only
if no other copy of the keys exists: a shared file's keys are also held by
the people it was shared with.

## 6. Backups

- `vaultdrive backup -out DIR` makes a consistent copy of a SQLite database
  and block directory while the server runs (`cmd/vaultdrive/backup.go`). It
  refuses Postgres and S3; those are backed up with `pg_dump` and bucket
  replication.
- Backups are not encrypted by vaultdrive. The blocks in them are ciphertext;
  the database copy holds everything in section 2 that is not client-encrypted,
  including the server secrets and TOTP secrets. Encrypt backups at rest.
- Restore testing is covered by a separate thread.

## 7. Data subject requests

| Request | How |
|---|---|
| Access / export of content | The user downloads their files in the apps (decryption happens on their device). The server cannot export decrypted data. |
| Access to metadata | No self-service export of the metadata and audit rows held about a user (gap G10). |
| Erasure | Account deletion, above. |
| Rectification | The user changes names, addresses, display name in the apps. |
