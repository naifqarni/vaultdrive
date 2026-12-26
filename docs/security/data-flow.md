# Data flow, residency and retention

Where every kind of data goes, where it is kept, how long, and how it is
deleted. Written from branch `sec/w2-docs` (`main` at `954bf14` plus the
security fixes merged on that branch). For who can read each item, see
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
  feeds["Calendar feeds (by URL)"]
  ca["ACME CA and CT logs"]

  app -- "1. SRP sign-in" --> caddy --> vd
  app -- "2. encrypted names, keys, metadata" --> vd --> db
  app -- "3. encrypted blocks (signed URL)" --> vd --> bs
  vd --> mem
  vd --> logs
  vd --> prom
  vd -- "invitations, codes, digests" --> smtp
  vd <-- "OIDC sign-in, SCIM" --> idp
  vd -- "fetches subscribed calendars" --> feeds
  vd -- "TLS and key transparency epoch certificates" --> ca
```

Upload, step by step (`files.go`, [../crypto.md §7](../crypto.md#7-file-content)):

1. The client creates the file node: encrypted name, node key, passphrase,
   content key packet. Stored in `links` and `revisions` as a draft.
2. It asks for block upload URLs; the server returns HMAC-signed URLs bound to
   the session (2 hours).
3. It uploads each encrypted block with a verification token; the server
   checks the token, computes SHA-256 and writes the block under a
   server-generated ID.
4. It commits the revision with a manifest signature; the server checks that
   every block arrived and that the block indexes are consecutive, requires a
   manifest signature to be present, and makes the revision active. It does
   not verify the signature; downloading clients do, against the block hashes.

## 2. What is stored where

| Store | Contents | Encrypted by client? |
|---|---|---|
| Database: accounts | Login names, email addresses, display names, SRP salts and verifiers, key salts, locked private keys, public keys, settings | Keys: yes. Names and addresses: no. |
| Database: organizations | Name, logo, members, roles, quotas, policies (2FA requirement, sharing policy, watermark policy, crypto profile, audit retention), legal holds, org key (locked), domains, IdP settings **including client secret in clear**, SCIM token hash | Org key only |
| Database: drive | Volumes, shares, links (tree, encrypted name, name HMAC, MIME type, sizes, timestamps, state), revisions, block lists with hashes, thumbnails' metadata, photos (capture time, tags), favourites, search extracts (encrypted) | Names, keys, XAttr, search extracts: yes. Structure, sizes, MIME, times: no. |
| Database: sharing | Share members and permissions, invitations (with invitee email), public links (token, SRP verifier, expiry, counters), email-restricted links | Key packets: yes. Who and what: no. |
| Database: Docs | Document updates and comments | Yes |
| Database: calendar and contacts | Calendars, members, keys (locked), events, attendees, contacts | Event details and contact cards: yes. Event times, recurrence, UID, attendees' answers, membership: no |
| Database: key transparency | Signed key lists, epochs, epoch certificates, the VRF key | No (public data, plus the server's VRF key) |
| Database: logs | `events`, `user_events` (sync), `activity` (feed), `audit_events` (security: actor, action, IDs, IP, request ID; hash-chained), `operator_audit` (operator log, append-only) | No (IDs only, never names) |
| Database: auth | Session token hashes, session info (app version), TOTP secrets **in clear**, recovery code hashes, FIDO2 public keys, device records; operator accounts (PBKDF2 password hashes, TOTP secrets **in clear**, session and token hashes) | No |
| Database: server secrets | HMAC keys for storage URLs, sessions, relays; KT keys (`st.Secret`, `meta` table) | No |
| `DATA/audit-signing.key`, `DATA/audit-witness.log` | The audit log's Ed25519 signing key and the witness of signed heads; kept out of the database and of backups | No |
| `DATA/secrets.key` | The key that seals the server's secrets in the database (its own keys, TOTP seeds, identity provider client secrets); kept out of the database and of backups | No |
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
| Calendar subscriptions | The feed's host | The server fetches the feed URL a user adds, from public addresses only (`outbound.go`) |
| Monitoring | Prometheus, Grafana, Alertmanager in `deploy/monitoring`, on the same host | Alerts can go out by email or webhook if configured |
| TLS certificates | ACME CA (Let's Encrypt by default) | Host names become public in certificate transparency logs. An internal CA can be used instead. |
| Key transparency epochs (only with `VAULTDRIVE_KT_DOMAIN`) | Let's Encrypt or ZeroSSL, and the public CT logs | Each epoch's chain hash is published in a public certificate, by design. Off by default. |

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
| Audit log | 365 days, or what the organization chose (90 days to 100 years, or forever); kept while a legal hold applies; trimmed only as a verified prefix of the chain | `VAULTDRIVE_AUDIT_RETENTION` (negative: forever), per organization | `retention.go`, `audit_verify.go` |
| Operator log | Forever (triggers refuse deletion) | | `operator_audit.go` |
| Activity feed | 365 days | `VAULTDRIVE_ACTIVITY_RETENTION` | `retention.go` |
| Sync event logs (`events`, `user_events`, `calendar_model_events`) | 90 days; a client behind that reloads | `VAULTDRIVE_EVENT_RETENTION` | `retention.go` |
| Sent mail | Body emptied when sent; row deleted 7 days later | | `mail_outbox.go` |
| Sessions | Usable 90 days idle, 180 days at most; expired sessions are ended by the retention run | `VAULTDRIVE_SESSION_MAX_AGE` | `session_tokens.go`, `retention.go` |
| Unfinished SSO sign-ins | 10 minutes, rows pruned after an hour | | `idp_oidc_signin.go` |
| Pre-upgrade database copies | **Until the operator deletes them** | | `internal/store` |
| Request logs | The operator's log system | | |

Retention hooks for later work: the background loop in `gc.go` (`RunGC`)
runs garbage collection and the retention run (`retention.go`,
[../retention.md](../retention.md)); the remaining rules (trash, revisions,
pre-upgrade copies) belong there.

## 5. Deletion

| Action | What is deleted | What remains |
|---|---|---|
| User deletes a file permanently / empties trash | Link, revisions, block rows in one transaction; block objects at the next garbage collection | Sync events and activity entries naming the link ID; audit row |
| Operator deletes an account (`vaultdrive user delete`, admin panel) | Keys, addresses, sessions, volumes, shares, links, memberships, bookmarks; the account's organization of one; blocks via GC | Audit rows (until retention), sync events of shared volumes. **Refused** for a member of a multi-user organization. |
| Organization admin deletes a created member | Sessions, keys, addresses, sign-in | **The member's encrypted files stay** in the data store until removed by hand (`org_members.go`, `docs/self-hosting.md`) (gap G7) |
| Organization admin removes an invited member | Organization membership only | The account and its files (it is their own account) |
| SCIM deactivate / delete | Suspends the account and ends sessions | Account and files, until an admin deletes the user |
| Operator deletes an organization (admin panel, name must be confirmed) | Suspended at once and deleted when its grace period ends (7 days by default, at most 90), unless cancelled; a legal hold refuses it. Then the organization with all of its accounts and their data; blocks via GC | Audit rows (until retention), the operator log entry, and any export made before (`operator_org_offboard.go`) |
| Backups | Not touched by any deletion | Deleted data stays in backups until they rotate |

Deletion is logical-then-physical: block objects are removed from disk or the
bucket, not overwritten. Because every block is ciphertext under a key that
was deleted with the account, a deleted block left on media is not readable;
this is the crypto-shredding argument buyers usually ask for. It holds only
if no other copy of the keys exists: a shared file's keys are also held by
the people it was shared with.

## 6. Backups

- `vaultdrive backup` makes a consistent snapshot of the database and the
  blocks while the server runs, for SQLite or Postgres and disk or S3, and
  restores onto either (`internal/backup`, [../backup-restore.md](../backup-restore.md)).
- Backups are not encrypted by vaultdrive. The blocks in them are ciphertext;
  the database copy holds everything in section 2 that is not client-encrypted,
  including the server secrets and TOTP secrets. Encrypt backups at rest.
- The audit signing key is not in backups, on purpose; keep a copy apart.
- Restore drills: [../backup-drill.md](../backup-drill.md).

## 7. Data subject requests

| Request | How |
|---|---|
| Access / export of content | The user downloads their files in the apps (decryption happens on their device). The server cannot export decrypted data. |
| Access to metadata | No self-service export of the metadata held about a user (gap G10). Organization admins can export their organization's audit log (CSV or JSONL); the operator can export a whole organization. |
| Erasure | Account deletion, above. |
| Rectification | The user changes names, addresses, display name in the apps. |
