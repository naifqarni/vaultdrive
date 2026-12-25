# Threat model

What a vaultdrive deployment protects, from whom, and what the server and the
people who run it can and cannot see. Written from the code on `main` at
`74b21e9` (December 2026). Every claim names the file it comes from; where the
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
  nc["Old Nextcloud server<br/>(migration only)"]
  client -- "TLS: ciphertext, SRP proofs, cleartext metadata" --> proxy --> server
  server --> db
  server --> blocks
  server --> smtp
  server <--> idp
  server <-- "plaintext files pass through, not stored" --> nc
  admin --> server
```

| Boundary | What crosses it |
|---|---|
| Device to server | Encrypted names, keys, file blocks and thumbnails; SRP proofs (never the password); the metadata the Proton protocol sends in clear (section 3). |
| Server to database and block store | The same, plus what the server derives: hashes, counters, session token hashes, audit rows. |
| Server to mail provider | Recipient addresses, sender display names, sign-in links and one-time codes, activity summaries without file names. |
| Server to identity provider | OIDC authorization code flow with PKCE (`idp_oidc_client.go`); SCIM calls from the provider with a bearer token (`idp_scim.go`). |
| Server to Nextcloud | During a user's migration only, the file bytes and the user's Nextcloud app password pass through server memory (`nextcloud.go`). |
| Operator to server | The admin panel on a separate listener, one shared token (`operator_panel.go`). |

## 2. Assets

| Asset | Where it lives | Protected by |
|---|---|---|
| File contents, thumbnails | Block store | AES-256 under a per-revision session key that only clients hold |
| File and folder names, extended attributes (size in clear is separate, see 3) | Database | OpenPGP encryption to the parent folder key |
| Private keys (user, address, share, folder, file, organization) | Database, always locked | Passphrases the server never sees |
| Passwords | Never stored or sent | SRP-6a: the server keeps a verifier only |
| Sessions | Database: SHA-256 of 256-bit tokens | Hash-only storage, `hmac.Equal` comparison |
| Metadata the protocol leaves in clear | Database | Server access control only (no cryptography) |
| Audit log, activity feed | Database | Server access control; operator can alter |
| Second-factor secrets (TOTP) | Database, **in clear** | Server access control only |
| Identity provider client secrets | Database, **in clear** | Server access control only |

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
  with end-to-end encryption on (Matrix still sees room membership and timing).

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
| Created, modified, trashed timestamps; the full change history (sync event log) | `links`, `events` |
| Photo capture time, photo tags and favourites | `photos` |
| HMACs of names and of photo content within a folder (equal names or equal photos in one folder are recognisable) | `links.hash`, photo content hashes |
| Who shares what with whom and with which permissions; invitation emails | `shares`, `members`, `invitations` |
| Public links: creation, expiry, access counts, last access, email addresses allowed (+) | `share_urls`, `share_url_emails` (`20261210203500_share_url_emails.sql`) |
| Client IP address and app version per sign-in and per audited action | `audit_events`, sessions |
| Who opened, downloaded or printed a watermarked file, and from which IP (+) | `audit_events` (`watermark.go`) |
| Activity feed: who did which action to which node ID, when (+) | `activity` |
| Who is co-editing which file, message sizes and timing (+) | in memory, `officerelay` |
| Nextcloud migration state and counts, not paths (+) | `nextcloud_migrations` |
| Plaintext of files while they are relayed from Nextcloud (+) | memory only, during migration |
| Request logs with user ID, route and IP, when the access log is on | stdout (`observe.go`) |

### What the operator can do even though it cannot read

These are the attacks end-to-end encryption does **not** stop. A buyer needs
to weigh them.

| # | Attack by a malicious operator or someone who took over the host | Stopped? |
|---|---|---|
| O1 | Serve modified JavaScript of the web apps that sends keys or plaintext out. The web client is loaded from the same host that stores the ciphertext. | **No.** Same limit as every web-based E2EE service. Native apps with signed builds are not affected. See gap G3. |
| O2 | Hand out a substituted public key when a user shares with a colleague (`/core/v4/keys/all`), so the share is encrypted to the operator. | **No.** Key transparency is refused (`account_extras.go`, `/kt/v1/*`). See gap G2. |
| O3 | Delete or roll back ciphertext, files or revisions; deny service. | **No** (availability and integrity of the store are the operator's). Tampered blocks are detected by clients through the manifest signature. |
| O4 | Read and keep all the metadata above. | **No.** |
| O5 | Edit or delete audit rows. | **No.** The audit log is an ordinary table. See gap G6. |
| O6 | Sign a user in without their password. | **Partly.** A forged session reaches the API but not the keys: decrypting still needs the key password (password accounts) or a device secret (single sign-on accounts). For SSO accounts, a malicious operator together with the IdP can create a session and ask an org admin to approve a new device; the approval is a human step. |
| O7 | Read the files of members whose keys the organization manages. | Only the **organization's admins** can (with the organization key, `org_members.go`, "access account"); the operator cannot, because the organization key is locked with the admin's keys. Private members are out of reach of both. |

## 4. Adversaries and how each is handled

| Adversary | Goal | Mitigations in the code | Residual risk |
|---|---|---|---|
| A1. Outsider on the network | Read or change traffic | TLS by Caddy (`deploy/Caddyfile`); SRP means a captured login is useless; content is ciphertext anyway | Default Caddyfile sets no HSTS or CSP on the main site (gap G9) |
| A2. Outsider guessing passwords | Take over an account | SRP with bcrypt-hardened verifier; per-account, per-address and global failure counters (`limit_client.go`); fake SRP parameters for unknown names; 2FA (TOTP, FIDO2) | Org "require 2FA" is not enforced by the server (gap G4) |
| A3. Outsider guessing public links | Open a shared link | 50-bit token plus SRP-checked password; access limits counted at `/auth`; at most 90-day expiry; optional email codes (`public_email.go`) | Links without a custom password are as strong as the URL is secret |
| A4. A user of another organization | Read or change another tenant's data | Per-handler access checks; cross-organization lookups answer "no account" (`org_links.go`, `org_guests.go`); ciphertext even if a check fails | No data-layer tenant scope or row-level security yet (gap G1) |
| A5. A malicious member inside the organization | Reach files not shared with them; keep access after removal | Share membership checks; removal ends sessions; storage tokens bound to the session and short-lived (1 h download, 2 h upload) | A member keeps any plaintext they already downloaded (inherent) |
| A6. A malicious organization admin | Read members' files | Private members' keys are never given to the organization; managed members' are (by design, as in Proton for business) | Buyers must decide per member; audit row `member.admin_sign_in` records it |
| A7. Stolen session token | Act as the user | Token hashing; refresh rotation with reuse detection and a 2-minute grace (`session_tokens.go`); 90-day idle and 180-day absolute limits; password change ends other sessions; password scope needed for key changes | Access tokens live 24 h (`core.go`) |
| A8. Stolen database or backup | Read data | All content and keys are ciphertext | TOTP secrets and IdP client secrets are in clear (gap G5); all metadata in section 3 is readable |
| A9. Stolen block store bucket | Read data | Ciphertext only | None for content; sizes and object counts leak |
| A10. Malicious identity provider | Sign in as members | IdP can open sessions but not unlock keys (device secrets, `auth_devices.go`) | IdP plus a careless admin approving a device is enough |
| A11. Malicious Nextcloud server during migration | Attack vaultdrive's network | Relay follows no redirects and refuses private addresses unless allowed (`VAULTDRIVE_NEXTCLOUD_ALLOW_PRIVATE`); typed-in servers are reached through the shared outbound guard (`outbound.go`) | Plaintext of migrated files transits server memory |
| A12. Denial of service | Exhaust resources | Per-address, per-session and per-tenant rate limits; field size limits (`limit_fields.go`); link count limit; SRP challenge cap | No body or write timeout on the HTTP server (`cmd/vaultdrive/main.go`); a proxy is needed |

## 5. Assumptions a buyer must accept or cover

1. The device is trusted. Malware on a signed-in device reads what the user reads.
2. The web apps are trusted as served. Deployments that need protection from the
   operator must pin the web build (reproducible build in `web/Dockerfile`) or use
   native apps.
3. Public keys returned by the server are trusted (no key transparency).
4. The operator protects the database, backups and logs as confidential: they
   hold the metadata above and some secrets in clear.
5. The TLS proxy is configured to the buyer's standard (protocols, HSTS, CSP).
6. Organization admins are trusted with managed members' data.

## 6. Out of scope

Physical security, the operator's own staff processes, the hosting provider,
and the Proton client apps themselves (vaultdrive ships patches to the web
apps only, `web/scripts`).
