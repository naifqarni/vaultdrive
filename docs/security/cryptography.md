# Cryptography specification

The cryptography a vaultdrive deployment relies on: the client-side key
hierarchy (done by Proton's open-source clients, which vaultdrive serves),
the algorithms, the post-quantum status and its gaps, and the server's own
cryptography. Written from `main` at `74b21e9`.

The protocol-level detail, with the exact byte layouts and the test vectors,
is in [../crypto.md](../crypto.md). This page is the buyer-facing summary and
adds the server-side primitives that page does not cover.

## 1. Who does what

| Party | Cryptographic role |
|---|---|
| Client (Proton web, Android, iOS, Windows apps, Drive SDK) | Generates every key, encrypts and signs every name, key and block, verifies signatures, derives the key password. Uses OpenPGP.js (`@protontech/crypto` 2.2.0, `@protontech/drive-sdk` 0.25.0) or GopenPGP v3 / go-srp in the native apps. |
| Server | Runs the server half of SRP; checks the shape of OpenPGP material; hashes blocks and checks verification tokens; verifies signatures it can verify with public keys (manifest, sharing); issues and checks its own tokens. It never decrypts user data. |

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
| Account keys (post-quantum, optional) | OpenPGP v6, ML-DSA-65 + Ed25519 composite signing (algorithm 30), ML-KEM-768 + X25519 composite encryption (algorithm 35) | client; server accepts v6 keys |
| Drive share, folder and file keys | OpenPGP v4, Ed25519 + X25519, passphrase of 32 random bytes | Drive SDK `DriveCrypto.generateKey` |
| File content | AES-256 session key per revision; SEIPDv2 (AES-256-GCM, AEAD) for new files, SEIPDv1 (AES-256-CFB + MDC) for older ones; 4 MiB blocks | client |
| Content integrity | SHA-256 of each encrypted block; a manifest of all block and thumbnail hashes signed by the uploader's address key; per-block verification token (XOR of a 32-byte code with the block's first 32 bytes) | client signs, server checks (`CheckVerificationToken`, `VerifyManifestSignature`) |
| Name lookup | HMAC-SHA256 with the parent folder's hash key | client computes, server checks format and uniqueness |
| Sharing | Share passphrase session key re-encrypted to the invitee's address key; detached signatures with OpenPGP signature contexts (`drive.share-member.*`) | client signs, server verifies (`VerifyDetached`) |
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

Post-quantum keys are supported but **off by default** on `main`. PR 151
(post-quantum keys on by default for every account) is open and on hold.

With post-quantum account keys:

| Layer | Post-quantum today? |
|---|---|
| User and address keys, address key tokens | Yes (ML-KEM-768 + X25519, ML-DSA-65 + Ed25519) |
| Share passphrase (encrypted to the address key) | Yes |
| Invitations to a post-quantum invitee | Yes |
| Manifest, passphrase and sharing signatures | Yes (ML-DSA) |
| **Share, folder and file node keys** | **No.** The Drive SDK hard-codes `type: 'ecc'` (X25519 and Ed25519). |
| **Node passphrases, names, hash keys, content key packets, extended attributes** | **No.** Encrypted to those classical node keys. |
| Block and thumbnail content | AES-256 is quantum-resistant, but its key travels in a classical content key packet, so overall protection is that of the node keys |
| SRP login | No (2048-bit discrete log). It protects sign-in, not stored data. |
| Public link password (SKESK) | Symmetric, as strong as the password |
| TLS | Depends on the proxy. Caddy with a current Go negotiates X25519MLKEM768 hybrid key exchange where both ends support it; this is not configured or tested in the repository. |

**Known gaps** (also in the gap list in [README.md](README.md)):

1. Folder and file keys are classical. Someone who records ciphertext today
   and breaks X25519 later can walk down from any share key whose passphrase
   they can reach. Closing this needs the Drive clients to generate v6
   node keys, and every client to read them.
2. Shares made before an account's upgrade stay encrypted to its v4 address
   key; no client re-encrypts share passphrases.
3. Post-quantum by default (PR 151) is on hold; native apps (iOS untested)
   may not read a v6 primary user key.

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
| Operator panel cookie | HMAC-SHA256 over the expiry and the admin token's hash; 12-hour lifetime | `admin-session-key` (database) and `VAULTDRIVE_ADMIN_TOKEN` (min. 24 bytes) | `operator_panel.go` |
| TOTP second factor | RFC 6238, HMAC-SHA1, 30 s steps, replay blocked by `last_step` | per-user secret **stored in clear** | `account_2fa.go` |
| TOTP recovery codes | SHA-256 hashes | — | `account_2fa.go` |
| FIDO2 / WebAuthn | ES256 / EdDSA / RS256 assertions checked against stored public keys | — | `account_2fa_fido2.go` |
| Single sign-on | OIDC authorization code with PKCE; ID token checked with the provider's JWKS, **RS256 only** | IdP client secret **stored in clear** | `idp_oidc_client.go`, `idp_oidc_signin.go` |
| SCIM | Bearer token, stored as a hash | — | `idp_scim.go` |
| Organization invitations, join links | Random tokens stored as hashes | — | `org_member_invite.go` |
| Randomness | `crypto/rand` throughout | — | |

**Gaps in the server's own cryptography:**

- The server's HMAC secrets live in the same database they protect. A copy of
  the database lets someone mint block URLs and verification codes for that
  server. Moving them to a key file, environment variable or KMS is gap G5.
- TOTP secrets and IdP client secrets are not encrypted at rest. Gap G5.
- There is no FIPS 140-validated module. Go's standard library offers a FIPS
  140-3 mode (`GODEBUG=fips140=on`) since Go 1.24; it has not been tried with
  vaultdrive, and the OpenPGP code (`go-crypto`, `gopenpgp`) is outside it.
  The clients' cryptography (OpenPGP.js) is not FIPS-validated either. Gap G11.

## 6. Key management for the operator

| Material | Generated by | Rotation |
|---|---|---|
| User data keys | Clients | By the user (password change, key reactivation); not by the server |
| TLS certificates | Caddy (ACME) | Automatic |
| `VAULTDRIVE_ADMIN_TOKEN` | Operator | By changing it; this signs every browser out |
| Server HMAC secrets | Server, first start | No rotation command (gap G5) |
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
