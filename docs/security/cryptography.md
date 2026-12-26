# Cryptography specification

The cryptography a vaultdrive deployment relies on: the client-side key
hierarchy (done by Proton's open-source clients, which vaultdrive serves),
the algorithms, the post-quantum status and its gaps, and the server's own
cryptography. Written from branch `sec/w2-docs` (`main` at `954bf14` plus
the security fixes merged on that branch).

The protocol-level detail, with the exact byte layouts and the test vectors,
is in [../crypto.md](../crypto.md). This page is the buyer-facing summary and
adds the server-side primitives that page does not cover.

## 1. Who does what

| Party | Cryptographic role |
|---|---|
| Client (Proton web, Android, iOS, Windows apps, Drive SDK) | Generates every key, encrypts and signs every name, key and block, verifies signatures, derives the key password. Uses OpenPGP.js (`@protontech/crypto`, `@protontech/drive-sdk`; in vaultdrive's web build, Proton's OpenPGP.js 6.3.1 rebuilt with the CNSA algorithms, `web/openpgp`) or GopenPGP v3 / go-srp in the native apps. |
| Server | Runs the server half of SRP; checks the shape and algorithms of OpenPGP keys (including the crypto profile floor, `crypto_profile.go`); computes SHA-256 of each block and checks its verification token; checks the signatures on key transparency key lists (`signed_key_lists.go`); issues and checks its own tokens. It does **not** verify manifest or sharing signatures: it only requires them to be present and passes them to clients, which verify them. It never decrypts user data. |

The server validates and stores, the client encrypts. Everything in
`internal/cryptocompat/` is tested against vectors made by Proton's own client
code (`tools/cryptovectors`), so the server accepts exactly what the clients
produce.

## 2. Algorithms

| Use | Algorithm | Where |
|---|---|---|
| Login | SRP-6a, 2048-bit safe-prime group, `g = 2`, SHA-512-based expanding hash, password pre-hashed with bcrypt (cost 10) and a 10-byte salt; verifier version 4 | `go-srp` v0.0.7, `internal/cryptocompat`, `internal/srpmod` |
| SRP group authenticity | Modulus is an OpenPGP cleartext message signed with Proton's Ed25519 key, which every client pins; vaultdrive reuses a modulus Proton has already signed | `internal/srpmod`, [../crypto.md §3](../crypto.md#3-the-srp-modulus-signature) |
| Key password | bcrypt (cost 10) over the password with a 16-byte per-key salt; 31-character result is the user key passphrase | client; server stores the salt only |
| Account keys (classic) | OpenPGP v4, Ed25519 signing, X25519 (Curve25519 ECDH) encryption | client |
| Account keys (post-quantum, `standard` profile, the default) | OpenPGP v6, ML-DSA-65 + Ed25519 composite signing (algorithm 30), ML-KEM-768 + X25519 composite encryption (algorithm 35). vaultdrive's web apps add these keys to every account after sign-in (`web/pqc/pqcAutoUpgrade.ts`); the v4 keys are kept | client; server enforces the profile on new v6 keys |
| Account keys (`cnsa` profile, optional per server or organization) | OpenPGP v6, ML-DSA-87 + ECDSA P-521 (algorithm 42), ML-KEM-1024 + ECDH P-521 (algorithm 38) | client; [../crypto-cnsa.md](../crypto-cnsa.md) |
| Drive share, folder and file keys | vaultdrive's web build: OpenPGP v6 keys of the crypto profile. Proton's native apps: OpenPGP v4, Ed25519 + X25519 (accepted under `standard`, refused under `cnsa`). Passphrase of 32 random bytes | Drive SDK, patched by `web/scripts/crypto-profile.mjs` |
| File content | AES-256 session key per revision; SEIPDv2 (AES-256-GCM, AEAD) for new files, SEIPDv1 (AES-256-CFB + MDC) for older ones; 4 MiB blocks | client |
| Content integrity | SHA-256 of each encrypted block; a manifest of all block and thumbnail hashes signed by the uploader's address key; per-block verification token (XOR of a 32-byte code with the block's first 32 bytes) | client signs and verifies the manifest; server computes the hashes and checks the verification token (`files.go`, `verifyBlockHead`), and requires a manifest signature without verifying it |
| Name lookup | HMAC-SHA256 with the parent folder's hash key | client computes, server checks format and uniqueness |
| Sharing | Share passphrase session key re-encrypted to the invitee's address key; detached signatures with OpenPGP signature contexts (`drive.share-member.*`) | client signs and verifies; server stores the signatures without verifying them |
| Public links | Share passphrase session key in a SKESK under bcrypt(link password, 16-byte salt); separate SRP verifier for the link password | client; server checks SRP |
| Proton Docs real-time edits | Encrypted by the Docs client; relayed as opaque messages | `internal/rts` |
| Office co-editing | Message key derived in the browser from the file's content session key | `internal/officerelay`, [../office-relay.md](../office-relay.md) |
| Transport | TLS, terminated by Caddy (automatic certificates, Caddy's defaults: TLS 1.2 and 1.3) | `deploy/Caddyfile` |

## 3. Key hierarchy

```
password ──bcrypt(KeySalt)──► key password
                                 │ unlocks
                                 ▼
                             user key ──────────────── (managed members: copy locked
                                 │ token encrypted to     with a token encrypted to
                                 ▼                        the organization key)
                            address key  (one per email address)
                                 │ passphrase encrypted to, signed by
                                 ▼
                             share key   (one per volume root, shared folder, public link)
                                 │
                                 ▼
                          root folder key ── hash key (HMAC of child names)
                                 │
                                 ▼
                       folder key ... folder key
                                 │
                                 ▼
                             file key ── content key packet ── content session key (AES-256)
                                                                     │
                                                          blocks, thumbnails
```

- Every node key is a fresh key with a fresh random passphrase, encrypted to
  its parent's key, so access to a folder gives access to everything below it
  and nothing above it.
- Sharing re-encrypts the share key's passphrase session key to the invitee's
  address key. Unsharing stops the server from handing out the ciphertext; it
  does not re-key (a removed member who kept the key material could decrypt
  ciphertext they obtain later by other means). This is the Proton model.
- Single sign-on accounts have no password: a per-device secret unlocks the
  keys, a new device is approved by another device, an organization admin, or
  a backup password (`auth_devices.go`). The server never holds a device
  secret or the backup password.
- Organization key: an organization admin's client holds it. Managed members'
  user keys are reachable from it, which is what lets an admin "access
  account" (`org_admin.go`). Private members' keys are not.
- Recovery: a recovery phrase or recovery file kept by the user re-encrypts
  the keys (`account_recovery.go`). Without one, a forgotten password means
  the data is lost; no administrator and no operator can recover it.

## 4. Post-quantum status

vaultdrive's web apps make post-quantum keys **by default**: after a sign-in
they add v6 user and address keys of the server's crypto profile to any
account that has none (`web/pqc/pqcAutoUpgrade.ts`, [../crypto.md
§10](../crypto.md#10-post-quantum-status)), and the patched Drive SDK makes
share, folder and file keys of the profile (`web/scripts/crypto-profile.mjs`).
The profile is `standard` (ML-KEM-768 + X25519, ML-DSA-65 + Ed25519) unless the
server or an organization chooses `cnsa` ([../crypto-cnsa.md](../crypto-cnsa.md)).

| Layer | Post-quantum today? |
|---|---|
| User and address keys, address key tokens | Yes, once the account has signed in to a web app |
| Share passphrase (encrypted to the address key) | Yes |
| Invitations to a post-quantum invitee | Yes |
| Manifest, passphrase and sharing signatures | Yes (ML-DSA) |
| Share, folder and file node keys | **Yes when made by the web apps**; **no** when made by Proton's native apps (v4 X25519/Ed25519 keys, which the `standard` profile still accepts) |
| Node passphrases, names, hash keys, content key packets, extended attributes | As the node key they are encrypted to |
| Block and thumbnail content | AES-256 is quantum-resistant; its key travels in a content key packet, so overall protection is that of the node keys |
| SRP login | No (2048-bit discrete log). It protects sign-in, not stored data. |
| Public link password (SKESK) | Symmetric, as strong as the password |
| TLS | Depends on the proxy. Caddy with a current Go negotiates X25519MLKEM768 hybrid key exchange where both ends support it; this is not configured or tested in the repository. |

**Known gaps** (also in the gap list in [README.md](README.md)):

1. Folders and files made by Proton's native apps have classical node keys
   under `standard`. Someone who records that ciphertext today and breaks
   X25519 later can walk down from it. The `cnsa` profile refuses such keys.
2. Data made before an account's upgrade keeps its classical keys; there is no
   re-encryption of existing data, and shares made before the upgrade stay
   encrypted to the v4 address key.
3. The web build applies these changes as text patches to Proton's code
   (`web/scripts/*.mjs`), which skip with a warning when upstream code moves;
   a build must be checked for those warnings.
4. Native apps (iOS untested) may not read a v6 primary user key.

## 5. The server's own cryptography

The server holds no key that decrypts user data, but it does use cryptography
for its own tokens. These are the primitives, and where their keys live.

| Purpose | Primitive | Key | Code |
|---|---|---|---|
| Session access and refresh tokens | 256-bit random; stored as SHA-256; compared with `hmac.Equal` | — | `core.go` (`hashToken`), `session_tokens.go` |
| Refreshed token derivation (idempotent refresh) | HMAC-SHA256 | `session-token-key`, random, **stored in the database** (`st.Secret`) | `session_tokens.go`, `server.go` |
| Block upload and download URLs | HMAC-SHA256 over block ID, expiry and session; 1 h download, 2 h upload | `storage-token-key`, random, **stored in the database** | `server.go`, `files.go` |
| Email verification, public-link email codes, recovery and WebAuthn challenges | HMAC-SHA256 | `storage-token-key` (the same server secret) | `email_verify.go`, `public_email.go`, `account_recovery.go`, `account_2fa_fido2.go` |
| Docs and office relay connection tokens | HS256 JWT, 5-minute validity | `docs-rts-token-key`, `office-relay-token-key`, random, **stored in the database** | `internal/rts/token.go`, `internal/officerelay/token.go` |
| Operator panel sign-in | Personal account: password (PBKDF2-SHA256, 600,000 iterations) and TOTP; browser session is a random cookie stored as SHA-256, 12-hour lifetime; personal API tokens (`vdop_`, stored as SHA-256, at most 365 days). The first account comes from `vaultdrive operator add` on the server | operator TOTP secret, sealed with the secrets key (section 5, "Server secrets at rest") | `operator_accounts.go`, `operator_signin.go` |
| Audit log integrity | SHA-256 hash chain per organization; heads signed with Ed25519; operator log hash-chained, append-only by trigger | `audit-signing.key`, a **file outside the database** (not in backups) | `audit_chain.go`, `audit_sign.go`, `operator_audit.go`, [../audit-integrity.md](../audit-integrity.md) |
| Key transparency | VRF over addresses, sparse Merkle tree per epoch, epoch certificates over ACME | `kt-vrf-key`, `kt-acme-account-key`, **stored in the database** | `kt_epochs.go`, `kt_certs.go`, [../key-transparency.md](../key-transparency.md) |
| TOTP second factor | RFC 6238, HMAC-SHA1, 30 s steps, replay blocked by `last_step` | per-user secret, sealed with the secrets key (below) | `account_2fa.go` |
| TOTP recovery codes | SHA-256 hashes | — | `account_2fa.go` |
| FIDO2 / WebAuthn | ES256 / EdDSA / RS256 assertions checked against stored public keys | — | `account_2fa_fido2.go` |
| Single sign-on | OIDC authorization code with PKCE; ID token checked with the provider's JWKS, **RS256 only** | IdP client secret, sealed with the secrets key (below) | `idp_oidc_client.go`, `idp_oidc_signin.go` |
| SCIM | Bearer token, stored as a hash | — | `idp_scim.go` |
| Organization invitations, join links | Random tokens stored as hashes | — | `org_member_invite.go` |
| Randomness | `crypto/rand` throughout | — | |

### Server secrets at rest

The database keeps a few values that let whoever reads them act as the server
or as a user. They are sealed (envelope encryption) with a key-encryption key
that is **not in the database and not in backups** (`internal/store/secrets.go`):

| Column | What it is |
|---|---|
| `meta.v` | The server's own keys: `storage-token-key` (block URLs, verification and reset codes), `session-token-key` (refresh tokens), `office-relay-token-key`, `docs-rts-token-key`, `kt-vrf-key`, `kt-acme-account-key` |
| `totp.secret`, `totp.pending` | Users' TOTP seeds |
| `operators.totp_secret`, `operators.totp_pending` | Operators' TOTP seeds |
| `sso_providers.client_secret` | Each organization's identity provider client secret |

Not sealed, because the server cannot use them to act as anyone: hashes
(`token_hash`, `code_hash`, `password_hash`, `enroll_hash`, SCIM and operator
tokens), SRP verifiers, the keys the clients lock (`private_key`, `token`,
`passphrase` columns), public keys, and the holiday calendars' passphrases
(public data the server hands everyone).

- **Key**: 32 random bytes, in `DATA/secrets.key` (mode 0600, made on first
  start, next to `audit-signing.key`), in the file `VAULTDRIVE_SECRETS_KEY_FILE`
  names, or in `VAULTDRIVE_SECRETS_KEY` (base64, comma-separated, current key
  first), which suits a secret manager or KMS that injects environment variables.
- **Cipher**: AES-256-GCM with a fresh 96-bit nonce per value. The associated
  data is the format prefix, the key ID, the column's purpose and the row's ID,
  so a value moved to another row or column does not open.
- **Format**: `vdenc:1:<key id>:<base64url(nonce, ciphertext, tag)>`. The
  version and key ID let keys rotate while older values stay readable, as in
  Rails' ActiveRecord encryption and Vault's transit engine. The key ID is the
  first 4 bytes of a SHA-256 of the key, so it says nothing about the key.
- **Start-up**: with no key and no key file the server makes one, unless the
  database already holds sealed values: then it refuses to start and names
  the key it needs (a restore without the key, or a second server not given
  the first one's). A value without the prefix is refused when read, and the
  server does not start while one is present, naming its table and column:
  the server writes every value sealed, so one in clear was written by
  someone else.
- **Rotation**: `vaultdrive secrets rotate` puts a new key first in the key file
  and re-seals every value with it (with `VAULTDRIVE_SECRETS_KEY`, put a new key
  from `vaultdrive secrets new-key` first in the list, then run it). Older keys
  stay listed so older backups still restore; remove one once no backup needs
  it. A running server reads the key file again when it meets a key it lacks.
  `vaultdrive secrets status` counts values by key. Rotation re-seals the
  secrets; it does not change them (the server's HMAC keys stay the same, so
  sessions survive).

Backups in the old format, taken before this change, hold these values in
clear: protect them as before, or remove them once newer backups exist.

**Gaps in the server's own cryptography:**

- The server's own keys are sealed, not replaced: whoever read them from an
  older backup can still use them. There is no command yet that changes them
  (that would sign everyone out).
- There is no FIPS 140-validated module. Go's standard library offers a FIPS
  140-3 mode (`GODEBUG=fips140=on`) since Go 1.24; it has not been tried with
  vaultdrive, and the OpenPGP code (`go-crypto`, `gopenpgp`) is outside it.
  The clients' cryptography (OpenPGP.js) is not FIPS-validated either. Gap G11.

## 6. Key management for the operator

| Material | Generated by | Rotation |
|---|---|---|
| User data keys | Clients | By the user (password change, key reactivation); not by the server |
| TLS certificates | Caddy (ACME) | Automatic |
| Operator passwords, TOTP, API tokens | Each operator | Reset by another operator or `vaultdrive operator`; tokens expire |
| Audit signing key | Server, first start (file) | New key with `VAULTDRIVE_AUDIT_ACCEPT_NEW_KEY=1`; old public keys kept in `VAULTDRIVE_AUDIT_TRUSTED_KEYS` |
| Secrets key (`secrets.key`) | Server, first start (file), or the operator (`VAULTDRIVE_SECRETS_KEY`) | `vaultdrive secrets rotate`; older keys stay in the file until no backup needs them |
| Server HMAC secrets | Server, first start; sealed with the secrets key | Not changed (sealing them again does not change them) |
| IdP client secret, SCIM token | Organization admin | Through the Account app |
| S3 credentials, SMTP password | Operator | Environment variables |

## 7. Verification

- `go test ./internal/cryptocompat/` checks the server against vectors from
  Proton's client code, including the post-quantum hierarchy
  (`TestPostQuantumDriveHierarchy`) and the SRP handshake
  (`TestSRPHandshakeAgainstClient`).
- `TestModulusKeyIsTheSameInEveryClient` fails if Proton rotates the modulus
  signing key.
- `internal/server/security_test.go` holds the regression tests for the
  findings in [../security-review.md](../security-review.md).
