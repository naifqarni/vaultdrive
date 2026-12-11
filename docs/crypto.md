# Cryptography a Proton Drive compatible server must handle

This is the crypto side of the server contract: what clients send, what the
server must check, store and give back, and what it can never see. Every rule
here is taken from Proton's open-source client code and is backed by a test in
`internal/cryptocompat/` that runs against vectors produced by that client
code.

Sources read (versions pinned in `tools/cryptovectors/package.json`):

- `@protontech/crypto` 2.2.0: SRP (`src/srp/`), the OpenPGP wrapper
  (`CryptoProxy`), HMAC (`src/subtle/hmac.ts`), key checks
  (`src/pmcrypto/key/check.ts`).
- `@protontech/drive-sdk` 0.25.0 and its source repository
  (github.com/ProtonDriveApps/sdk): `client/js/src/crypto/driveCrypto.ts`,
  `openPGPCrypto.ts`, `internal/{nodes,shares,sharing,upload,download}`, and
  the incubating account module (`incubating/account/js` and `/cs`).
- `github.com/ProtonMail/go-srp` v0.0.7 and `gopenpgp/v3` v3.5.2, which the
  Android, iOS and Windows clients use through Proton's Go crypto bindings.

## Contents

1. [What the server sees](#1-what-the-server-sees)
2. [SRP login](#2-srp-login)
3. [The SRP modulus signature, and how to live with it](#3-the-srp-modulus-signature)
4. [Account keys](#4-account-keys)
5. [Drive key hierarchy](#5-drive-key-hierarchy)
6. [Names and name hashes](#6-names-and-name-hashes)
7. [File content: blocks, verification tokens, manifest](#7-file-content)
8. [Thumbnails](#8-thumbnails)
9. [Sharing and public links](#9-sharing-and-public-links)
10. [Post-quantum status](#10-post-quantum-status)
11. [Server validation checklist](#11-server-validation-checklist)
12. [Test vectors](#12-test-vectors)

## 1. What the server sees

The server is a store for ciphertext and public keys. It never receives a
password, a private key in the clear, a passphrase, a session key or any file
content. The only secrets it derives are the SRP session values, and those are
useless outside one login.

What the server can and should check is limited to:

- the server half of SRP;
- the **shape** of uploaded OpenPGP material (right armor type, right packets,
  private keys passphrase-locked);
- **hashes** of the encrypted blocks it receives, the per-block verification
  tokens, and the manifest built from those hashes;
- **signatures** it can check with public keys only (manifest, sharing
  signatures, modulus).

Everything else (decrypting, signature checks that need a private key) happens
in clients. The tests in `internal/cryptocompat` do those client steps too, so
that we know the material is understood end to end, not just accepted.

## 2. SRP login

Proton's SRP is SRP-6a over a fixed 2048-bit group with its own encoding.
Implemented server side by `go-srp` (`srp.NewServer`); wrapped in
`cryptocompat.NewSRPChallenge` / `SRPChallenge.Verify`.

**Encoding.** Every number on the wire is exactly 256 bytes, **little
endian**, standard base64: modulus `N`, verifier `v`, ephemerals `A` and `B`,
proofs. The generator is `g = 2`.

**Hash.** `H(x) = SHA512(x‖0) ‖ SHA512(x‖1) ‖ SHA512(x‖2) ‖ SHA512(x‖3)`
(256 bytes). Read as a little-endian integer wherever a number is needed.

| Value | Definition |
|---|---|
| `k` | `H(g as 256 LE bytes ‖ N)` mod N |
| `x` (version 3 and 4) | `H(bcrypt(password, "$2y$10$" + bcryptBase64(salt ‖ "proton")) ‖ N)` where `salt` is the 10-byte SRP salt and the bcrypt output string is used as bytes |
| `v` | `g^x mod N` |
| `B` | `(k·v + g^b) mod N` |
| `u` | `H(A ‖ B)` |
| client proof `M1` | `H(A ‖ B ‖ S)` |
| server proof `M2` | `H(A ‖ M1 ‖ S)` |

Versions 0 to 2 hash the password with the username instead of a salt. A new
server only ever issues **version 4** verifiers and only needs 3/4.

**Flow** (`/core/v4/...` for web/SDK, `/auth/v4/...` for Android; both
spellings are needed):

1. `POST auth/v4/info {Username}` → `{Version: 4, Modulus, ServerEphemeral,
   Salt, SRPSession}`. `Modulus` is the **signed** cleartext message (section
   3). For unknown usernames return stable fake values so account existence
   does not leak (the server already does this).
2. `POST auth/v4 {Username, ClientEphemeral, ClientProof, SRPSession}` →
   check the proof; on success return `ServerProof` with the tokens. Clients
   compare `ServerProof` with their own expected value and **abort** the login
   if it differs, so a server that skips SRP cannot log anyone in.
3. Each `SRPSession` is single use and short lived.

The same handshake (`ClientEphemeral`, `ClientProof`, `SRPSession`) also
unlocks the password and locked scopes (`PUT core/v4/users/password`,
`/unlock`) and authorises password changes, and visitors use it to open a
password-protected public link.

**Setting a password.** When a client creates an account, changes its
password or creates a public link, it first calls `GET auth/v4/modulus`
(`{Modulus, ModulusID}`) and then sends `Auth: {Version, ModulusID, Salt,
Verifier}` (or `UrlPasswordSalt`, `SRPVerifier`, `SRPModulusID` for links).
Validate: version 4 (or 3), 10-byte salt, 256-byte verifier, a `ModulusID` the
server issued. See `ValidateSRPVerifier`.

**Key password.** Separate from SRP. `GET core/v4/keys/salts` returns a 16-byte
`KeySalt` per user key. The client computes
`bcrypt("$2y$10$" + bcryptBase64(KeySalt), password)` and drops the first 29
characters, leaving a 31-character string that is the passphrase of the user
key. The server only stores the salt. `cryptocompat.ComputeKeyPassword` and
the server's `account.KeyPassphrase` both match the client (test
`TestAccountKeyPassphraseMatchesClient`).

The web-sign-in path (`auth/v4/sessions/forks`) hands the key password to the
client inside an AES-256-GCM blob instead; that is an account-service feature
and out of scope here.

## 3. The SRP modulus signature

Every client verifies the `Modulus` it receives before using it. The modulus
must be an OpenPGP cleartext-signed message, and the signature must verify
against one public key that is **compiled into the client**:

- fingerprint `248097092b458509c508dac0350585c4e9518f26`
  (Ed25519, user ID `proton@srp.modulus`)
- web/JS: `SRP_MODULUS_KEY` in `@protontech/crypto/src/srp/constants.ts`,
  checked in `src/srp/utils/modulus.ts`;
- Go (`go-srp`, used by Android, iOS and the .NET wrapper on Windows): the
  `modulusPubkey` constant, checked by `readClearSignedMessage` inside
  `NewAuth` with no way to turn it off;
- C# SDK: `SrpClient.Create(..., SrpClient.GetDefaultModulusVerificationKey())`
  in `ProtonApiSession.cs`.

If verification fails the client stops with "Unable to verify server
identity". We do not have the private half of that key, so we cannot sign a
modulus of our own. The test `TestModulusKeyIsTheSameInEveryClient` confirms
the JS key and the Go key are the same key, and will fail if a future client
release rotates it.

### Options

**A. Reuse a modulus Proton has already signed (recommended, and what the
server does now).** The signature covers only the modulus bytes, not a user,
a server or a date, so one published signed modulus works for every account
forever. `internal/srpmod` ships such a modulus, taken from the MIT-licensed
`go-proton-api` test server. The tests show that:

- it verifies against the compiled-in key (`TestSignedModuliVerifyAgainstProtonKey`);
- Proton's JS client, given that exact modulus, completes a login against our
  Go server half, including the server proof the client checks
  (`TestSRPHandshakeAgainstClient`, handshake 0);
- it is a 2048-bit safe prime (`TestServedModulusIsSafePrime`).

Reusing a known modulus does not weaken SRP: `N` is a public group parameter
that Proton itself hands to anyone who asks, and the security of SRP rests on
the password verifier and the random secrets, which stay ours. The only
exposure is that a future client release could ship a new key, at which point
the old signature stops verifying. Regenerating the vectors against a new
client release catches that.

**B. Patch the client with our own key.** Possible only where we rebuild the
client:

| Client | Where the key lives | What a patch means |
|---|---|---|
| Web | `SRP_MODULUS_KEY` in `@protontech/crypto` | Change one constant, rebuild the web app |
| C# SDK / Windows | `SrpClient.GetDefaultModulusVerificationKey()` passed to `SrpClient.Create` | Pass our key instead; rebuild and re-sign the app |
| Android, iOS | `modulusPubkey` constant in `go-srp` | Fork go-srp, rebuild the gomobile crypto bindings and the app |

None of the clients reads this key from configuration or an environment
variable, so there is no "configure" option for unmodified release builds. Our
key would only be needed if we wanted to serve moduli of our own, which buys
nothing over option A.

**C. Not viable.** Serving an unsigned or self-signed modulus, or stripping
the signature: every client rejects it.

## 4. Account keys

| Object | Locked with | Stored by server | Notes |
|---|---|---|---|
| User key (`core/v4/users` → `User.Keys[].PrivateKey`) | key password (section 2) | armored, locked private key | |
| Address key (`core/v4/addresses` → `Keys[]`) | `Token` | `PrivateKey`, `Token`, `Signature` | |
| Address key token | | armored message encrypted **to the user key**, plus a detached armored `Signature` by the user key | The decrypted token (64 hex chars in the vectors) is the address key passphrase. Old accounts have no token; their address key is locked with the key password directly |

Key versions: v4 (EdDSA + ECDH Curve25519, the classic case) or v6, including
post-quantum keys (section 10). Fingerprints are 40 hex characters for v4 and
64 for v6.

Server rules: accept only **locked** private keys (`ValidateLockedPrivateKey`),
token must be an armored message (`ValidateArmoredMessage`), signature an
armored signature (`ValidateArmoredSignature`). Public keys for other users
come from `core/v4/keys/all?Email=...` and are what clients verify sharing
signatures with.

## 5. Drive key hierarchy

```
address key
 └─ share key            passphrase encrypted to address key, signed by address key
     └─ root folder key  passphrase encrypted to share key, signed by address key
         ├─ hash key     encrypted to and signed by root key
         └─ child node key  passphrase encrypted to parent node key, signed by address key
             ├─ (folder) hash key
             └─ (file) content key packet → content session key → blocks
```

Every share and node key is made by `DriveCrypto.generateKey`:

- a fresh **v4** key, Ed25519 primary + Curve25519 ECDH subkey, user ID
  `Drive key`;
- a passphrase of 32 random bytes, **base64 encoded** (44 ASCII characters);
- the key is exported locked with that passphrase (`NodeKey` / `Key`);
- the passphrase is encrypted to the parent key (`NodePassphrase` /
  `Passphrase`) and signed with a **detached** signature
  (`NodePassphraseSignature` / `PassphraseSignature`).

Signing key: the address key of the acting user (`SignatureEmail`). For
anonymous uploads into a public link there is no address, and the parent node
key signs instead (`SignatureEmail` empty).

File node keys are created with `aeadProtect: true` (the key advertises
SEIPDv2), which is what makes their content AEAD. Folder, root and share keys
are not. Clients still accept older files without it.

Moving a node re-encrypts the same passphrase to the new parent, reusing the
passphrase session key, and re-encrypts the name. The server swaps
`NodePassphrase`, `NodePassphraseSignature`, `Name`, `Hash` and
`NameSignatureEmail` together.

**Volume bootstrap** (`SharesCryptoService.generateVolumeBootstrap`): share key
for the address key, root key for the share key, the name `root` encrypted to
the share key, a hash key for the root.

## 6. Names and name hashes

**Name** (`Name`): the UTF-8 name, encrypted to the **parent** node key (the
share key for the root) with an **embedded** signature by the address key.
Armored message: one PKESK + SEIPD v1. `NameSignatureEmail` names the signer.

**Rename** keeps the parent, so the client re-uses the name's session key and
also includes a PKESK for the parent key. The server stores the new message
and hash; nothing else changes (`TestDriveKeyHierarchy` checks the session key
is reused).

**Hash key** (`NodeHashKey`, folders only): another 32 random bytes as base64
text, encrypted to the folder's own node key and signed by it (older clients
signed with the address key; clients accept both).

**Name hash** (`Hash` / `NameHash`): lowercase hex
`HMAC-SHA256(key = parent hash key as its 44 UTF-8 bytes, message = UTF-8
name)`, 64 characters. The server cannot compute it. It must:

- check the format (`ValidateNameHash`);
- enforce **uniqueness of `Hash` within a parent** among live children, which
  is how name conflicts are detected (clients send candidate hashes to
  `.../checkAvailableHashes` for the same purpose).

## 7. File content

**Content key packet** (`ContentKeyPacket`, base64): a single PKESK that
carries the revision's content session key (AES-256), encrypted to the file's
node key. New files use a v6 PKESK (session key for SEIPDv2/AES-256-GCM);
older files a v3 PKESK (SEIPDv1). `ContentKeyPacketSignature` is an armored
detached signature by the node key over the **raw session key bytes**.

**Blocks.** Plaintext is cut into blocks of 4 MiB (the last one shorter).
Each block is encrypted with the content session key and **no PKESK**, so the
upload is a bare SEIPD packet (v2 for new files, v1 for old ones). Each block
also has `EncSignature`: a detached signature by the address key over the
plaintext block, itself encrypted to the node key (armored message, PKESK +
SEIPD v1). Downloaders ignore block signatures; the manifest signature is what
is checked.

**Block hash.** `SHA-256(encrypted block bytes)`. Current clients do not send
it; the server must compute it while receiving the upload, store it, and
return it base64 as `Hash` when listing revision blocks. Downloaders verify
each block against it before decrypting (`BlockHash`).

**Verification code and tokens.** Before uploading blocks, the client fetches
`GET drive/v2/volumes/{vol}/links/{link}/revisions/{rev}/verification` →
`{VerificationCode, ContentKeyPacket}`, decrypts one block with that content
key as a self-check, and sends with each block a token:

```
token[i] = VerificationCode[i] XOR encryptedBlock[i]   for i in 0..31
           (bytes past the end of a short block count as 0)
```

For the small-file endpoints (`files/small`, `revisions/small`, files up to
128 KiB), the client derives `VerificationCode` itself as the **last 32 bytes
of the content key packet**. Use the same rule for the regular endpoint so
both paths agree (`VerificationCodeFromContentKeyPacket`). On upload, recompute
the token from the bytes actually received and reject a mismatch
(`CheckVerificationToken`). This catches corrupted uploads and blocks
encrypted for a different revision.

**Manifest.** The bytes signed by `ManifestSignature` at commit:

```
manifest = SHA256(thumbnail type 1) ‖ SHA256(thumbnail type 2) ‖ ...
         ‖ SHA256(block 1) ‖ SHA256(block 2) ‖ ... ‖ SHA256(block n)
```

Thumbnails by ascending type, then blocks by ascending index, no separators.
An empty file has an empty manifest, which is still signed. The signature is
an armored detached signature by the content signing key (the address key of
`SignatureAddress`, or the node key for anonymous uploads).

Downloaders rebuild the manifest from what the revision listing returns, in
that order (`Thumbnails` first, then `Blocks` page by page), so the server
**must** list thumbnails by type and blocks by index. At commit the server can
build the manifest from the hashes it computed (`Manifest`) and verify the
signature with the signer's public keys (`VerifyManifestSignature`), which
proves the revision is complete and unaltered before it becomes active.

**Extended attributes** (`XAttr`): JSON with `Common.ModificationTime`,
`Size`, `BlockSizes`, `Digests.SHA1` (hex SHA-1 of the plaintext), encrypted
to the node key with an embedded signature, compressed. Opaque to the server.

## 8. Thumbnails

A thumbnail is encrypted with the **same content session key** as the blocks,
with an **embedded** signature by the content signing key, no PKESK: one SEIPD
packet. Types: 1 = preview, 2 = HD preview, more in Photos.
Hash: `SHA-256` of the encrypted bytes, as for blocks, and it is part of the
manifest. At most one thumbnail per type per revision.

## 9. Sharing and public links

**Invitation** (`POST drive/v2/shares/{id}/invitations`):

- `KeyPacket`: base64 PKESK carrying the share key's **passphrase session
  key**, encrypted to the invitee's address key;
- `KeyPacketSignature`: base64 detached signature by the inviter's address key
  over the key packet bytes, with critical signature context
  `drive.share-member.inviter`.

**Accept**: `SessionKeySignature`, base64 detached signature by the invitee's
address key over the raw session key, context `drive.share-member.member`.

**External invitation** (invitee has no Proton account yet):
`ExternalInvitationSignature` over the text
`"<invitee email>|<base64 session key>"`, context
`drive.share-member.external-invitation`.

The server can verify all three with public keys alone (`VerifyDetached` with
the context). A signature made with one context does not verify under
another; the test checks that.

**Public links** (`POST drive/shares/{id}/urls`):

| Field | Content |
|---|---|
| `Password` | the URL password, encrypted to the creator's address key (armored) |
| `SharePasswordSalt` | 16-byte salt |
| `SharePassphraseKeyPacket` | base64 SKESK: the share passphrase session key encrypted with `bcrypt-keypassword(URL password, SharePasswordSalt)` (same derivation as the key password) |
| `UrlPasswordSalt`, `SRPVerifier`, `SRPModulusID` | SRP verifier for the URL password, version 4 |
| `Flags` | 2 = random password only, 3 = random + custom |

Visitors log in to the link with SRP against `SRPVerifier`, then open the key
packet with the salted password. Validate with `ValidatePasswordKeyPacket`,
`ValidateSRPVerifier`, `ValidateArmoredMessage`.

## 10. Post-quantum status

Which post-quantum algorithms new keys use, Proton's (ML-KEM-768/ML-DSA-65) or CNSA 2.0's
(ML-KEM-1024/ML-DSA-87 with P-521), is the server's crypto profile: [crypto-cnsa.md](crypto-cnsa.md).

Proton's client crypto supports post-quantum OpenPGP keys: v6 keys with an
**ML-DSA-65 + Ed25519** composite primary key (algorithm 30) and an
**ML-KEM-768 + X25519** composite encryption subkey (algorithm 35). The JS
library generates them with `type: 'pqc', config: { v6Keys: true }`, and
accepts them only when v6 keys are enabled; GopenPGP v3 has the same profile.

What is and is not post-quantum when an account uses such keys:

| Part | Post-quantum? | Why |
|---|---|---|
| User and address keys | **Yes**, if the account has PQ keys | ML-KEM-768 + X25519 for encryption, ML-DSA-65 + Ed25519 for signatures |
| Address key token, anything encrypted to the address key | **Yes** | PKESK uses ML-KEM |
| Share passphrase (encrypted to the address key) | **Yes** | same |
| Sharing invitations to a PQ invitee | **Yes** | key packet is encrypted to their address key |
| Manifest, passphrase and sharing signatures by a PQ address key | **Yes** | ML-DSA |
| Share, folder and file node keys | **No** in Proton's clients; **yes** in this server's web build | The Drive SDK generates v4 Ed25519/Curve25519 node keys; the web build here makes them of the crypto profile (see "Folder and file keys") |
| Node passphrases, names, hash keys, content key packets, XAttr | **No** in Proton's clients; **yes** here | Encrypted to the node keys |
| Block and thumbnail content | Symmetric, **yes in practice** | AES-256 (GCM or CFB) is not broken by known quantum attacks; its key travels in a classical content key packet, so overall protection is that of the node keys |
| Name hashes | Symmetric, **yes** | HMAC-SHA256 |
| SRP login | **No** | Discrete log in a 2048-bit group. It authenticates the session; it does not protect stored data |
| Public link password (SKESK) | Symmetric, **yes** | bcrypt + AES; strength is the password's |
| TLS | Out of scope | Depends on the server's TLS stack |

So with PQ account keys the top of the tree is quantum resistant, but anyone
who can break X25519 and obtain the encrypted node passphrases could still
walk down from the share key. Fully PQ Drive data would need the clients to
generate PQ node keys, which they do not do today.

Server rules for PQ keys: accept v6 keys everywhere a key is uploaded (64-hex
fingerprints, larger armored keys: a PQ public key with its self-signatures is about 14 KB binary (19 KB armored), an
ML-KEM PKESK about 1.2 KB, an ML-DSA signature about 3.4 KB), and do not cap
field sizes below that. `InspectKey` reports `PostQuantum` and
`PostQuantumSignatures`, which the server can store and expose.
`TestPostQuantumAccountKeys` and `TestPostQuantumDriveHierarchy` run the whole
Drive tree under a PQ address key and pin down exactly which links are PQ;
`TestGoGeneratedPostQuantumKeyInterop` checks Go can encrypt to a PQ key the
JS client made and the client key opens it.

### Post-quantum keys by default

Proton's clients never make PQ keys at sign-up: Proton's web apps make them through an opt-in,
"Enable post-quantum protection", on the Account app's **Encryption and keys** page
(`/u/0/mail/encryption-keys`). On this server every account gets them without asking:
`web/scripts/pqc-default.mjs` adds `web/pqc/pqcAutoUpgrade.ts` to the web build, which runs the
opt-in's own steps after a sign-in. Drive runs it before it shows any files (20 seconds at
most), so a new account's first volume is made with the PQ address key; the Account app runs it
in the background. An account that has its keys is left alone, so later sign-ins cost nothing.
A step that fails is tried again at the next sign-in. Old keys are kept.

The app has the key password after a sign-in but not the login password, which the key routes
ask for. So for 15 minutes after a sign-in the server takes the account's **first** v6 user key,
the token re-encryption to that key, and each address's **first** v6 key without the password.
Any other key still needs it. The window is narrow on purpose:

- It belongs to the session that signed in (`session_info.pq_upgrade_until`) and to sessions
  forked from it, which is how Drive gets its session from the Account app. Another session of
  the same account, such as a stolen one, gains nothing when the user signs in somewhere. A
  session that still owes its second factor reaches none of the key routes.
- A token re-encryption passes only as the upgrade's own step: the primary user key is a v6 key
  of the profile, every new key packet is addressed to it, and the token is not encrypted to it
  yet. So each token passes once; replacing it again needs the password. The token it replaces is
  kept (`address_keys.token_before_upgrade`), since the server cannot check that the new key
  packet opens.
- A v6 user or address key must be a key of the account's crypto profile
  (`docs/crypto-cnsa.md`), with the password too. A v6 key of the other profile, or one with no
  post-quantum algorithm, is refused (422, code 2011).

A stolen access token of the session that just signed in could still add a first v6 key of its
own before the real client does; that is the same exposure as the password scope a fresh sign-in
has on Proton, and it is closed once the real keys exist.

The server (`internal/server/keys_pqc.go`) serves each step:

| Step | What the server does |
|---|---|
| Opt-in page | Turns on the Unleash toggle `CryptoPostQuantumOptIn` and reports `PgpV6Capable` per session in `GET /auth/v4/sessions` (`true` for Proton's web apps, `false` for other apps, `null` without an app version). Serves `GET /mail/v4/forwardings/outgoing` and `.../incoming` empty |
| `PUT /core/v4/settings/flags {SupportPgpV6Keys: 1}` | Taken from any session. Back to 0 is refused once the account holds v6 keys |
| `POST /core/v4/keys/user` | Password, or the sign-in window for the first v6 key. Stores the v6 key as the only primary user key; the v4 user key stays, so everything encrypted to it still opens |
| `PUT /core/v4/keys/tokens` | Password, or the sign-in window once a v6 user key exists. Replaces each address key token's key packet (now encrypted to the v6 user key) and its signature; the data packet is kept |
| `POST /core/v4/keys/address` | Password for a further key, or the sign-in window for the address's first v6 key. Stores the v6 key next to the v4 one; each OpenPGP version keeps **its own primary key**, as the clients expect (`getPrimaryAddressKeysForSigning` throws without exactly one v4 primary) |

A v6 key is refused (2011) until `SupportPgpV6Keys` is set, at setup too.
`key_version` on `user_keys` and `address_keys` records each key's version. An address lists
its v6 primary key first, then its v4 primary key, then the rest (`addressKeyOrder`);
`GET /core/v4/keys/all` uses the same order. The web Drive app signs and encrypts with the first
key, and the server names the same key as a new share's `AddressKeyID`.

The opt-in made by Proton's own code encrypts the new v6 address key's token to the v4 user key
(it uses the user keys it loaded before making the new one). The upgrade re-encrypts every token
to the v6 user key at the end, which also repairs an account that opted in that way.

### What the web client uses, measured

Packets stored for a classic account and for one upgraded by the real web
client (`e2e/tests/post-quantum.spec.ts`), read from the database:

| Object | Classic account | With post-quantum keys |
|---|---|---|
| User key | v4 EdDSA (Ed25519) + ECDH (Curve25519), self-signatures SHA-256 | **v6 ML-DSA-65 + Ed25519** primary, **ML-KEM-768 + X25519** subkey, self-signatures SHA-512 (v4 key kept, not primary) |
| Address key | same as the user key | v6 PQ key, primary and listed first; v4 key still primary for v4 |
| Address key token | PKESK v3 (ECDH) + SEIPD v1 | PKESK v3 **ML-KEM** + SEIPD v1, signed with ML-DSA, for both address keys |
| Share passphrase | PKESK v3 ECDH + SEIPD v1, EdDSA signature (SHA-512) | New accounts: PKESK v3 **ML-KEM** + SEIPD v1, **ML-DSA** signature (SHA-512). Shares made before the upgrade stay encrypted to the v4 address key: no client re-encrypts a share passphrase |
| Share, folder and file node keys | v4 EdDSA + ECDH | unchanged (the Drive SDK makes v4 node keys) |
| Node passphrase, name, XAttr | PKESK v3 ECDH + SEIPD v1 | same; node passphrase signature by ML-DSA |
| Content key packet | PKESK **v6** to the node key (ECDH), for SEIPD v2 | same |
| File blocks | **SEIPD v2, AES-256-GCM** (AEAD) | same |
| Manifest signature | EdDSA, SHA-512 | **ML-DSA-65 + Ed25519**, SHA-512 |

SEIPD v1 is AES-256 in CFB mode with the SHA-1 modification detection code;
the clients still write it for passphrases, names and tokens. File contents
use SEIPD v2 with AES-256-GCM, so the SHA-1 MDC is not on file data.

### Folder and file keys

The Drive SDK makes every share, folder and file key itself, hard-coded as a classic key
(`generateKey` in `@protontech/drive-sdk`'s `openPGPCrypto.js`: `type: 'ecc', curve:
'ed25519Legacy'`). This server's web build patches that, and the legacy `driveKeys.ts`, so that
**node keys are v6 post-quantum keys of the server's crypto profile** too
(`web/scripts/crypto-profile.mjs`, [crypto-cnsa.md](crypto-cnsa.md)): names, node passphrases,
hash keys, content key packets and XAttr are then encrypted with ML-KEM, and the whole tree is
post-quantum. `e2e/tests/post-quantum.spec.ts` checks every key Drive sends up. The server already
accepted v6 node keys (`ValidateLockedPrivateKey`). The tables above describe Proton's unpatched
clients. Proton's other Drive clients (Windows, Android, iOS, the SDKs) have not been tested with
v6 node keys.

### Clients that cannot use PQ keys

Only Proton's web apps are known to read v6 keys. Every other app is reported with
`PgpV6Capable: false`, which no longer holds anything back: the upgrade runs anyway. **iOS is not
checked yet** (it needs a Mac): an iOS or other non-web app signing in to an upgraded account
finds a v6 primary user key and may not read it, which could block its sign-in. Check that
before relying on those apps, and list each app known to read v6 keys in `pgpV6Capable`.

## 11. Server validation checklist

| When | Check | Helper |
|---|---|---|
| Serving SRP parameters | Serve a Proton-signed modulus | `internal/srpmod`, `VerifySignedModulus` |
| Login | Verify client proof, return server proof, single-use session | `NewSRPChallenge`, `Verify` |
| Password / link set | Version 3/4, 10-byte salt, 256-byte verifier, known modulus ID | `ValidateSRPVerifier` |
| Any private key upload | Parses, private, passphrase-locked, v4 or v6 | `ValidateLockedPrivateKey` |
| Public key upload | Parses, v4 or v6 | `InspectKey` |
| Encrypted metadata (names, passphrases, hash keys, XAttr, tokens, EncSignature, link password) | Armored `PGP MESSAGE`: PKESK/SKESK packets then exactly one SEIPD | `ValidateArmoredMessage` |
| Detached signatures (passphrase, content key packet, manifest, token) | Armored `PGP SIGNATURE` of signature packets only | `ValidateArmoredSignature` |
| Sharing signatures | base64 signature packets; verify with inviter/invitee public keys and the right context | `ValidateBinarySignature`, `VerifyDetached` |
| ContentKeyPacket, invitation KeyPacket | base64 PKESK only | `ValidateKeyPacket` |
| SharePassphraseKeyPacket | base64 SKESK only | `ValidatePasswordKeyPacket` |
| Name hash | 64 lowercase hex, unique among live siblings | `ValidateNameHash` |
| Block / thumbnail upload | One SEIPD packet, no PKESK; compute SHA-256; check verification token | `ValidateEncryptedBlock`, `BlockHash`, `CheckVerificationToken` |
| Revision listing | Thumbnails by type, blocks by index, `Hash` = base64 SHA-256 | `Manifest` ordering |
| Commit | Every block present 1..n, manifest signature verifies with signer's public keys | `Manifest`, `VerifyManifestSignature` |

## 12. Test vectors

`internal/cryptocompat/testdata/vectors.json` is written by
`tools/cryptovectors/generate.mts`, which runs Proton's own code: SRP from
`@protontech/crypto`, and `DriveCrypto` plus `UploadCryptoService` from the
Drive SDK. It contains three accounts (Alice and Bob classic, one PQ), a full
volume (share, root, a folder with a non-ASCII name, a rename, three files:
two blocks plus two thumbnails with AEAD, one legacy non-AEAD file, one empty
file), sharing material, a public link, and recorded SRP handshakes against
all three signed moduli including the one the server serves.

All keys and passwords in it are throwaway test material. To regenerate:

```
cd tools/cryptovectors
npm install
npm run generate
go test ./internal/cryptocompat/
```

Each regeneration uses fresh randomness, so the file changes completely; the
tests only rely on relationships inside it.
