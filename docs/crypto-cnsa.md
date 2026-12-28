# Crypto profiles: standard and CNSA 2.0

Every OpenPGP key the web client makes on this server follows the server's **crypto profile**:
the account's user and address keys, and every share, folder and file key Drive makes. There are
two, both post-quantum:

| Profile | Signing (primary key) | Encryption (subkey) | Hash | Who defined it |
|---|---|---|---|---|
| `standard` (default) | ML-DSA-65 + Ed25519, algorithm 30 | ML-KEM-768 + X25519, algorithm 35 | SHA-512 for signatures; SHA3-256 in the KEM combiner | RFC 9580 + draft-ietf-openpgp-pqc; what Proton's own clients make |
| `cnsa` | **ML-DSA-87 + ECDSA P-521**, algorithm 42 | **ML-KEM-1024 + ECDH P-521**, algorithm 38 | SHA-512 for signatures (anything under 384 bits refused); SHA3-256 in the KEM combiner | draft-ietf-openpgp-nist-bp-comp |

Both are v6 keys. Data is encrypted with AES-256 either way: file blocks with AES-256-GCM (SEIPD
v2), names, passphrases and tokens with AES-256 in CFB mode (SEIPD v1, what Proton's clients
write). Classic (non-post-quantum) keys are not a profile.

The `cnsa` profile follows the algorithms of NSA's CNSA 2.0 suite (ML-KEM-1024, ML-DSA-87, AES-256,
SHA-384/512), each paired with a classic P-521 algorithm, as the Nextcloud end-to-end encryption
app does. It is not a CNSA 2.0 certification: see [Open points](#open-points).

## Choosing the profile

- **Server-wide:** `VAULTDRIVE_CRYPTO_PROFILE=standard|cnsa` (flag `-crypto-profile`), default
  `standard`.
- **Per organization:** an organization admin sets `PUT /core/v4/crypto/profile {"Profile":
  "cnsa"}`, or `""` to follow the server again.
- `GET /core/v4/crypto/profile` answers `{Profile, Source, ServerProfile, SigningAlgorithm,
  EncryptionAlgorithm}`. Signed in, it is the profile of the user's organization; on a public link
  (anonymous uploads), that of the link owner's; otherwise the server's.

The profile decides what **new** keys are. A key already made stays as it is, and a client reads
both profiles' keys either way, so changing it does not lock anyone out. An account's keys follow
the profile in force when it first signs in: the post-quantum upgrade (docs/crypto.md, section 10)
makes its v6 user and address keys of that profile, and the server takes those first keys without
the password only when they are of that profile. There is no re-encryption of existing data.

The server enforces the profile, as a floor:

- **Account keys.** A new v6 user or address key that is not of the account's profile (the other
  profile, or a v6 key with no post-quantum algorithm) is refused with 422, code 2011, whether
  or not the password was given.
- **Share, folder and file keys.** A new key may not be weaker than the caller's profile (for a
  visitor of a public link, the link owner's). Under `cnsa` only CNSA keys are taken, so clients
  that make v4 keys cannot create anything there. Under `standard` a v6 key must be a
  post-quantum key of either profile; v4 keys, which Proton's mobile and desktop clients make,
  still pass. A key that lands in a volume of another organization must also meet that
  organization's profile when it is stronger. Existing keys are never checked where they are.
- **Copies.** A copy keeps the keys of what it copies. A copy into another volume is therefore
  refused (422, code 2011) when any key in the copied tree is weaker than a new key may be in
  that volume; inside one volume everything can be copied. An organization that switches to
  `cnsa` should know what follows: files made before with v4 or standard keys can no longer be
  copied to another of its volumes (from a personal drive to a shared drive, say); they have to
  be downloaded and uploaded again, which gives them CNSA keys.
- **Password change and reset.** A user key sent with a new password must be the stored key,
  locked again (same primary key fingerprint), else 422, code 2001. No other key can take an existing key's
  place that way.
- **Organizations.** An organization may choose a stronger profile than the server's, not a
  weaker one: on a `cnsa` server `PUT /core/v4/crypto/profile {"Profile": "standard"}` is refused
  (422, code 2011), and a weaker choice stored earlier no longer counts.

The web client fails closed: when it cannot read the profile it makes no key (the upgrade waits
for the next sign-in, an upload or a new folder fails) instead of falling back to `standard`.
A page that never signs in (a public link) asks for the profile without a session and so gets
the server's; where the link owner's organization chose a stronger one, the server refuses the
visitor's upload.

## What changed where

| Part | Change |
|---|---|
| Go OpenPGP (`third_party/go-crypto`) | ProtonMail/go-crypto v1.5.2 with algorithms 38 and 42 added (`internal/ecc/p521kem.go`, `mldsa_ecdsa/`), wired in with a `replace` in `go.mod`. Checked against the draft's test vectors (`internal/cryptocompat/testdata/nist-bp-comp`, made with Sequoia). Proton's own go-crypto tests are not vendored (`third_party/go-crypto` has no `_test.go` files), so CI does not re-run them |
| Cross-check with the Nextcloud app | Its frozen Y-Wing golden vector (`src/services/ywing.spec.ts`) is for a different construction (HKDF-SHA-512 combiner, no OpenPGP), so it cannot be shared; `internal/cryptocompat/nextcloud_ywing_test.go` rebuilds it from the same inputs with the primitives the server's OpenPGP library uses (CIRCL ML-KEM-1024 from a seed, Go's P-521 ECDH), which shows they produce the same bytes as the app's noble code |
| Browser OpenPGP (`web/openpgp`) | `cnsa.patch` on Proton's OpenPGP.js 6.3.1 (tag `@proton/v6.3.1`), built by `build.sh` into the web build in place of the npm package. A plain rebuild of the tag is byte-identical to the npm package; the patched one passes the same draft vectors. Key type `pqc-cnsa` |
| Web client (`web/scripts/crypto-profile.mjs`) | Reads the profile, and makes account keys (`KEYGEN_CONFIGS`), legacy Drive keys (`driveKeys.ts`) and the Drive SDK's node keys (`openPGPCrypto.js`) of it. Lets `@protontech/crypto`'s key checks accept 38 and 42 |
| Server | Stores and checks keys of both profiles (`ValidateLockedPrivateKey`, `InspectKey` with `IsCNSA`), the profile routes (`internal/server/crypto_profile.go`), `organizations.crypto_profile` |

## Speed

Measured in the e2e rig (headless Chromium, server on the same machine), the same client build,
one server per profile, with an account whose keys are of that profile
(`e2e/tests/crypto-profile-speed.spec.ts`, 50 files of 4 KiB):

| | standard | cnsa | cnsa / standard |
|---|---|---|---|
| Upload 50 small files at once | 10.5 s (4.8 files/s) | 18.9 s (2.7 files/s) | 1.8x slower |
| Open the folder fresh (page load, sign-in keys, 50 names) | 5.9 s median | 9.7 s median | 1.65x slower |
| Create a folder | 1.4 s | 1.9 s | 1.4x slower |

Per operation, OpenPGP.js in Node.js (`web/openpgp`, 20 runs each):

| | standard | cnsa |
|---|---|---|
| Generate a key | 98 ms | 139 ms |
| Unlock a key (passphrase) | 46 ms | 48 ms |
| Encrypt and sign a name | 16 ms | 32 ms |
| Decrypt and verify a name | 6 ms | 32 ms |
| Sign / verify | 11 / 3 ms | 15 / 16 ms |
| Armored private key | 18.9 KB | 26.3 KB |
| Encrypted, signed name | 4.8 KB | 6.7 KB |
| Signature | 3.5 KB | 4.9 KB |

The difference is P-521, which OpenPGP.js computes in JavaScript (noble-curves): a P-521 verify is
about 12 ms against well under 1 ms for Ed25519, and every name, passphrase and manifest is
verified. ML-KEM-1024 and ML-DSA-87 themselves cost little more than their smaller siblings.
WebCrypto has P-521, but its ECDSA hashes the message itself, while the draft signs the OpenPGP
digest directly, so only the ECDH half could move to WebCrypto; not done yet.

## Transport

Separate from the stored data: TLS between the browser and the server uses the hybrid
post-quantum key exchange X25519MLKEM768 where both ends offer it (every current browser does).

- **Caddy** 2.10 and newer does it by default. Checked against Caddy 2.11.2 with a Go client that
  offers only X25519MLKEM768. The images used (`caddy:2`, `caddy:2.11.9-alpine`) are newer;
  `deploy/caddyfile_test.go` keeps them so.
- **nginx**: the examples (`deploy/proxy/nginx.conf.example`, `docs/self-hosting.md`) set
  `ssl_ecdh_curve X25519MLKEM768:X25519:prime256v1:secp384r1;`. That needs nginx built with
  OpenSSL 3.5 or newer (`nginx -V`); older OpenSSL refuses to start with it, so drop
  `X25519MLKEM768` there. `deploy/nginx_test.go` checks the examples.

TLS certificates stay classic (ECDSA or RSA): no browser accepts post-quantum certificates yet.

## Open points

- **Experimental code points.** Algorithms 38 and 42 are the numbers the draft uses today; it says
  they may change before it becomes an RFC. Keys made now would then need re-making. Fine while the
  server is in development; decide before production data.
- **Needs an external audit** before anyone relies on it: the patches to go-crypto and OpenPGP.js
  are new code in the key-handling path, checked only against the draft's vectors and round trips.
- **Other clients**: Proton's Android, iOS, Windows and macOS apps and the Drive SDKs know neither
  v6 node keys nor algorithms 38/42. With `cnsa` (and, for node keys, with `standard` too) those
  apps cannot open what the web client made. Keep the profile per deployment until they do.
- **Sign-up** still makes v4 keys first; the upgrade at the first sign-in adds the profile's v6
  keys (docs/crypto.md, section 10). The v4 keys stay.
- **SRP** login is classical, as in Proton's protocol; it authenticates, it does not protect stored
  data.
