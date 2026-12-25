# Threat model

What a vaultdrive deployment protects, from whom, and what the server and the
people who run it can and cannot see. Written from the code of branch
`sec/w2-docs` (December 2026: `main` at `954bf14` plus the security fixes merged
on that branch). Every claim names the file it comes from; where the
code and an older document disagree, the code wins.

Read with [cryptography.md](cryptography.md) (how the keys work) and
[data-flow.md](data-flow.md) (where each piece of data is kept).

## 1. System and trust boundaries

```mermaid
flowchart LR
  subgraph device["User's device (trusted for that user)"]
    client["Proton web, desktop or phone app<br/>holds the decrypted keys"]
  end
  subgraph host["Deployment (operator's machines)"]
    proxy["TLS proxy (Caddy)<br/>serves the web apps' JavaScript"]
    server["vaultdrive server<br/>API, relays, jobs"]
    admin["Operator panel<br/>private port"]
    db[("Database<br/>SQLite or Postgres")]
    blocks[("Block store<br/>disk or S3")]
  end
  idp["Organization's identity provider<br/>(OIDC, SCIM)"]
  smtp["Mail provider (SMTP)"]
  client -- "TLS: ciphertext, SRP proofs, cleartext metadata" --> proxy --> server
  server --> db
  server --> blocks
  server --> smtp
  server <--> idp
  admin --> server
```

| Boundary | What crosses it |
|---|---|
| Device to server | Encrypted names, keys, file blocks and thumbnails; SRP proofs (never the password); the metadata the Proton protocol sends in clear (section 3). |
| Server to database and block store | The same, plus what the server derives: hashes, counters, session token hashes, audit rows. |
| Server to mail provider | Recipient addresses, sender display names, sign-in links and one-time codes, activity summaries without file or folder names. |
| Server to identity provider | OIDC authorization code flow with PKCE (`idp_oidc_client.go`); SCIM calls from the provider with a bearer token (`idp_scim.go`). |
| Server to calendar feeds | For "add calendar from URL", the server fetches the feed itself (public addresses only, `outbound.go`, `calendar_subscriptions.go`), so it reads that feed in clear. |
| Operator to server | The admin panel on a separate listener; each operator signs in with a personal account (password and TOTP) or a personal API token (`operator_accounts.go`, `operator_signin.go`). |

## 2. Assets

| Asset | Where it lives | Protected by |
|---|---|---|
| File contents, thumbnails | Block store | AES-256 under a per-revision session key that only clients hold |
| File and folder names, extended attributes (size in clear is separate, see 3) | Database | OpenPGP encryption to the parent folder key |
| Private keys (user, address, share, folder, file, organization) | Database, always locked | Passphrases the server never sees |
| Passwords | Never stored or sent | SRP-6a: the server keeps a verifier only |
| Sessions | Database: SHA-256 of 256-bit tokens | Hash-only storage, `hmac.Equal` comparison |
| Metadata the protocol leaves in clear | Database | Server access control only (no cryptography) |
| Audit log | Database | Per-organization hash chain, heads signed with a key kept outside the database (`audit_sign.go`): edits are detectable, not prevented |
| Activity feed | Database | Server access control; operator can alter |
| Second-factor secrets (TOTP, users' and operators') | Database, sealed with the secrets key (AES-256-GCM), which is kept outside the database and its backups | The server process and whoever holds `secrets.key` |
| Identity provider client secrets | Database, sealed with the secrets key | The server process and whoever holds `secrets.key` |

## 3. What the server and operator can see

The operator here means anyone with full control of the host: the database, the
block store, the binary, the TLS proxy and the web apps it serves.

### Cannot see (end-to-end encrypted)

- File and document contents, including Proton Docs and the office editor's
  live edits (`internal/rts`, `internal/officerelay` relay ciphertext only).
- File, folder, album and document names.
- Thumbnails and extended attributes (modification time, plaintext SHA-1,
  block sizes).
- Search index entries (`/drive/search/extracted-data` stores client-encrypted
  blobs, `misc.go`).
- Passwords, key passphrases, private keys in the clear, content session keys.
- Public-link passwords (the random part travels in the URL fragment, the
  custom part is checked by SRP).
- Calendar event details (title, description, location):
  encrypted to the calendar key. The times are not (see below).

### Can see (metadata in clear)

This list is the same as for Proton's own service, plus what vaultdrive adds
(marked +). It is the honest answer to "what does the server know".

| Metadata | Source |
|---|---|
| Account login names, email addresses, display names | `users`, `addresses` |
| Organization membership, roles, quotas, organization name and logo | `org_members`, `organizations` |
| The folder tree shape: which node is inside which, how many children | `links.parent_id` |
| Number of files, encrypted size of every file and block, revision count | `links`, `revisions`, `blocks` |
| MIME type of each file (clients send it in clear) | `links.mime` |
| Created, modified, trashed timestamps; the change history (sync event log, 90 days) | `links`, `events` |
| Calendar event start, end, time zone, recurrence rule and UID; calendar membership; attendees and their answers | `calendar_events`, `calendar_members`, `calendar_event_attendees` (`docs/calendar.md`) |
| Photo capture time, photo tags and favourites | `photos` |
| HMACs of names and of photo content within a folder (equal names or equal photos in one folder are recognisable) | `links.hash`, photo content hashes |
| Who shares what with whom and with which permissions; invitation emails | `shares`, `members`, `invitations` |
| Public links: creation, expiry, access counts, last access, email addresses allowed (+) | `share_urls`, `share_url_emails` (`20261210203500_share_url_emails.sql`) |
| Client IP address and app version per sign-in and per audited action | `audit_events`, sessions |
| Who opened, downloaded or printed a watermarked file, and from which IP (+) | `audit_events` (`watermark.go`) |
| Activity feed: who did which action to which node ID, when (+) | `activity` |
| Who is co-editing which file, message sizes and timing (+) | in memory, `officerelay` |
| Request logs with user ID, route and IP, when the access log is on | stdout (`observe.go`) |

### What the operator can do even though it cannot read

These are the attacks end-to-end encryption does **not** stop. A buyer needs
to weigh them.

| # | Attack by a malicious operator or someone who took over the host | Stopped? |
|---|---|---|
| O1 | Serve modified JavaScript of the web apps that sends keys or plaintext out. The web client is loaded from the same host that stores the ciphertext. | **No.** Same limit as every web-based E2EE service. Native apps with signed builds are not affected. See gap G3. |
| O2 | Hand out a substituted public key when a user shares with a colleague (`/core/v4/keys/all`), so the share is encrypted to the operator. | **Not by default.** Key transparency exists (`signed_key_lists.go`, `kt_epochs.go`, `kt_certs.go`) but is off unless a KT domain is set, and then only logs failures unless set to `warn`; it detects a swap after the fact rather than preventing it, and a web client served by the same operator can be served without it. See gap G2. |
| O3 | Delete or roll back ciphertext, files or revisions; deny service. | **No** (availability and integrity of the store are the operator's). Tampered blocks are detected by clients through the manifest signature. |
| O4 | Read and keep all the metadata above. | **No.** |
| O5 | Edit or delete audit rows. | **Detected, not prevented.** The log is a signed hash chain (`docs/audit-integrity.md`): edits by someone without the signing key break the chain, and the operator's own rewrites show against signed heads an organization kept outside. Rows written outside the change's transaction can be lost in a crash (G6). |
| O6 | Sign a user in without their password. | **Partly.** A forged session reaches the API but not the keys: decrypting still needs the key password (password accounts) or a device secret (single sign-on accounts). For SSO accounts, a malicious operator together with the IdP can create a session and ask an org admin to approve a new device; the approval is a human step. |
| O7 | Read the files of members whose keys the organization manages. | Only the **organization's admins** can (with the organization key, `org_members.go`, "access account"); the operator cannot, because the organization key is locked with the admin's keys. Private members are out of reach of both. |

## 4. Adversaries and how each is handled

| Adversary | Goal | Mitigations in the code | Residual risk |
|---|---|---|---|
| A1. Outsider on the network | Read or change traffic | TLS by Caddy (`deploy/Caddyfile`); SRP means a captured login is useless; content is ciphertext anyway | HSTS for each app host, not its subdomains and not preloaded; no script-src policy on the main apps (gap G9) |
| A2. Outsider guessing passwords | Take over an account | SRP with bcrypt-hardened verifier; per-account, per-address and global failure counters (`limit_client.go`); fake SRP parameters for unknown names; 2FA (TOTP, FIDO2) | Weak passwords can be guessed offline from a database copy; the organization's 2FA requirement does not cover members who sign in through the identity provider (`org_2fa_enforce.go`) |
| A3. Outsider guessing public links | Open a shared link | 50-bit token plus SRP-checked password; access limits counted at `/auth`; at most 90-day expiry; optional email codes (`public_email.go`) | Links without a custom password are as strong as the URL is secret |
| A4. A user of another organization | Read or change another tenant's data | Per-handler access checks; cross-organization lookups answer "no account" (`org_links.go`, `org_guests.go`); ciphertext even if a check fails | The data-layer scope guard covers the Drive, Calendar and contacts tables only, and Postgres row-level security the Drive tables only; account, organization and audit tables rely on handler checks (gap G1) |
| A5. A malicious member inside the organization | Reach files not shared with them; keep access after removal | Share membership checks on every request; removal from the organization ends the member's sessions; Docs and office relays re-check rights while connected | Removal from a share ends no session: block URLs already handed out stay valid until they expire (1 h download, 2 h upload, `storageGetTTL`, `storagePutTTL`). No re-keying, so a removed member who kept keys can read ciphertext they get later by other means; they keep any plaintext they already downloaded (inherent) |
| A6. A malicious organization admin | Read members' files | Private members' keys are never given to the organization; managed members' are (by design, as in Proton for business) | Buyers must decide per member; audit row `member.admin_sign_in` records it |
| A7. Stolen session token | Act as the user | Token hashing; refresh rotation with reuse detection and a 2-minute grace (`session_tokens.go`); 90-day idle and 180-day absolute limits; password change ends other sessions; password scope needed for key changes | Access tokens live 24 h (`core.go`) |
| A8. Stolen database or backup | Read data | All content and keys are ciphertext | TOTP secrets, IdP client secrets and the server's HMAC keys are sealed with a key that is not in the database or its backups (G5, done), so they need the key file too; backups from before that change hold them in clear; all metadata in section 3 is readable; offline password guessing against SRP verifiers |
| A9. Stolen block store bucket | Read data | Ciphertext only | None for content; sizes and object counts leak |
| A10. Malicious identity provider | Sign in as members | IdP can open sessions but not unlock keys (device secrets, `auth_devices.go`) | IdP plus a careless admin approving a device is enough |
| A11. Malicious Nextcloud server during migration | Attack vaultdrive's network | Relay follows no redirects and refuses private addresses unless allowed (`VAULTDRIVE_NEXTCLOUD_ALLOW_PRIVATE`); typed-in servers are reached through the shared outbound guard (`outbound.go`) | Plaintext of migrated files transits server memory |
| A12. Denial of service | Exhaust resources | Per-address, per-session and per-tenant rate limits; field size limits (`limit_fields.go`); link count limit; SRP challenge cap | No body or write timeout on the HTTP server (`cmd/vaultdrive/main.go`); a proxy is needed |

## 5. Assumptions a buyer must accept or cover

1. The device is trusted. Malware on a signed-in device reads what the user reads.
2. The web apps are trusted as served. Deployments that need protection from the
   operator must check the signed web apps image (cosign, `docs/releasing.md`)
   and serve it from a host the operator does not control, or use native apps.
   The web build is not yet byte-for-byte reproducible.
3. Public keys returned by the server are trusted, unless key transparency is
   turned on (`docs/key-transparency.md`).
4. The operator protects the database, backups and logs as confidential: they
   hold the metadata above and some secrets in clear.
5. The TLS proxy is configured to the buyer's standard (protocols, HSTS, CSP).
6. Organization admins are trusted with managed members' data.

## 6. Out of scope

Physical security, the operator's own staff processes, the hosting provider,
and the Proton client apps themselves (vaultdrive ships patches to the web
apps only, `web/scripts`).
