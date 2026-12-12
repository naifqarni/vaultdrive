# Key transparency

Key transparency (KT) lets clients detect a server that hands out the wrong
public keys for an address, for example to read files shared with that
address. Proton's clients implement it (`packages/key-transparency` in
ProtonMail/WebClients): every address's key list is signed by its owner, the
signed lists go into a Merkle tree, and each tree root (an epoch) is published
inside a publicly trusted TLS certificate, so it ends up in the public
Certificate Transparency logs where the server cannot rewrite it.

vaultdrive builds this in phases. **Phases 1 to 4 (signed key lists, epochs
and proofs, epoch certificates, the web clients) are done.** With a KT domain
set, the web apps verify keys against the server's log.

## What the web client needs

Read from the client at the commit pinned in `e2e/webclients.lock`:

- KT is on only when the Unleash flag `KeyTransparencyLogOnly` or
  `KeyTransparencyShowUI` is on **and** the page's host is a Proton domain
  (`getBaseDomain` in `lib/helpers/utils.ts`). On any vaultdrive host it is
  off, whatever the server answers. The VRF public key and the KT domain are
  compiled in, and the compiled list of CT logs makes KT switch itself off 70
  days after it was generated.
- So KT needs a small build patch (base domain, VRF key, a fresh CT log list),
  planned for phase 4. All of the verification code stays upstream's.
- Epoch certificates must chain to Let's Encrypt or ZeroSSL, carry an SCT from
  a known CT log, and name the epoch as
  `<ChainHash[0:32]>.<ChainHash[32:64]>.<CertificateTime>.<EpochID>.1.<KT domain>`.
  A self-hosted server can get these through ACME under its own domain. Let's
  Encrypt issues at most 50 certificates per registered domain per week, so
  epochs will run every 8 hours rather than Proton's 4.

## Phase 1: signed key lists (`internal/server/signed_key_lists.go`)

A signed key list is the JSON list of an address's active keys (fingerprint,
SHA-256 fingerprints of the key and subkeys, primary flag, usage flags),
signed as text by the address's primary keys in the signature context
`key-transparency.key-list`. Every key change from a Proton client carries the
new list.

The server keeps every revision (`signed_key_lists`) and, in the same
transaction as the key change, refuses a list unless:

- the data is the clients' JSON list exactly: no unknown fields, field names
  spelled exactly and each once (the clients' JSON parser is case-sensitive,
  Go's is not), Primary 0 or 1, flags 0 to 15, well-formed hex fingerprints,
  at most 64 keys, 32 KiB;
- it lists every active key of the address exactly once, matched on both the
  fingerprint and all SHA-256 fingerprints, and no other key;
- an item is primary exactly when the key is a primary key of the address
  (one per OpenPGP version);
- the signature verifies, in the key-list context, with the address's v4
  primary key after the change. The clients always sign with it, next to the
  post-quantum primary key when there is one. A list signed only by a
  post-quantum key is refused: a freshly signed-in session may add that key
  without the password (`keys_pqc.go`), so it does not speak for the owner;
- the signature is not one already on file. Every signature the clients make
  is new, so an old one is a replay, which would roll the address back to an
  earlier list.

A refused list rolls the key change back (422, code 2000).

An address gets its first list from the first key change that carries one,
or from `POST /core/v4/keys/signedkeylists`. After that every key change must
carry a new list, so the served list never describes keys that are no longer
there. Key migration (`POST /core/v4/keys/migrate`), which re-locks keys
without changing them, needs a list only while the address has none, as the
clients send one only then. Accounts created before this change get a list the next time their
client changes a key or publishes one.

Routes:

| Route | What it does |
| --- | --- |
| `POST /core/v4/keys/setup`, `POST /core/v4/keys/address`, `POST /core/v4/keys` | first keys and new keys; the list is optional until the address has one |
| `PUT /core/v4/keys/address/active`, `PUT /core/v4/keys/address/{id}`, `PUT /core/v4/keys/{id}/primary`, `PUT /core/v4/keys/{id}/flags` | a list is always required |
| `POST /core/v4/keys/address/{id}/delete` | a list is required, except to delete an inactive key, which is in no list |
| `POST /core/v4/keys/migrate` | a list is required while the address has none |
| organization admin: member key setup, member address keys, `POST /members/{id}/keys/migrate` | the same rules for a member's addresses |
| `POST /core/v4/keys/signedkeylists` | publish a list without a key change; a list with the latest data adds no revision |
| `PUT /core/v4/keys/signedkeylists/signature` | re-sign the latest list (after the primary key changed); the stored data stays, the new signature must verify, and a list already in an epoch cannot be re-signed |
| `GET /core/v4/keys/signedkeylists?Identifier=&AfterRevision=` | the revisions after one, oldest first, 20 at a time |
| `GET /core/v4/keys/signedkeylist?Identifier=&Revision=` | one revision; without `Revision` (Android's epoch form) an empty list, as there are no epochs |

The latest list is served as `SignedKeyList` on `GET /core/v4/addresses`,
`GET /core/v4/addresses/{id}`, `GET /core/v4/keys/all` and `GET /core/v4/keys`.
Lists are readable by whoever may read the address's public keys (the same
rule as `/core/v4/keys/all`, which also answers 33102 for an address without
keys). The canonical form the clients send (`j.doe+x@` as `jdoe@`) finds the
caller's own address too. `ExpectedMinEpochID` is the next epoch when the
list is published; `MinEpochID` and `MaxEpochID` are set by the epochs
(phase 2).

What phase 1 protects on its own: the lists the server stores and serves
always match the keys it serves and carry the owner's signature, so a later
epoch commits only consistent data, and a client that checks the signature of
a list (Proton's clients do once KT is on) has something to check. It does not
yet stop a malicious server: without epochs nothing pins which list is the
real one.

## Phase 2: epochs and proofs (`internal/server/kt_epochs.go`, `internal/kt`)

Every 8 hours (`VAULTDRIVE_KT_EPOCH_INTERVAL`, 0 turns it off) the server
starts an epoch:

1. Each list published since the last epoch becomes a leaf of a sparse Merkle
   tree of depth 256, at `VRF(address)[0:28] || revision` and with value
   `SHA256(SHA256(data) || MinEpochID)`, MinEpochID being this epoch. Leaves
   never change or go away (`kt_leaves`), so the tree of any epoch is the
   leaves added up to it.
2. The list gets `MinEpochID`, and each address's latest list in the tree gets
   this epoch as `MaxEpochID`.
3. The epoch records the tree hash and `ChainHash = SHA256(PrevChainHash ||
   TreeHash)` (the first epoch's previous hash is 32 zero bytes).

The VRF is ECVRF-EDWARDS25519-SHA512-TAI (draft-irtf-cfrg-vrf-10) as the web
client's `vrf.ts` verifies it, with a key from a persistent server secret
(`kt-vrf-key` in `meta`). Its input is the canonical address
(`canonicalizeInternalEmail`: no `+tag`, no `.`, `_` or `-` in the local part,
lower case). The tree hashing, the leaf path (including the client writing a
revision's second byte as `revision >>> 18`, which caps revisions at 65535)
and the VRF are checked against the client's own code: `internal/kt/testdata`
has the client's functions and fixtures, and `TestKeyTransparencyEpochs` can
write the route answers for them (`KT_CLIENT_FIXTURES`).

Which lists go in:

- only addresses that are the server's own: not guests, and not outside
  addresses an organization attached without proof (`unvouched`), which the
  server cannot speak for;
- a canonical address belongs to the first address included with it
  (`kt_identities`), for good. A new address that is another spelling of an
  existing one (`j.doe@` next to `jdoe@`), or of one that was ever in the
  tree even if deleted since, is refused wherever addresses are made
  (sign-up, the setup of the first address, organization invitations, single
  sign-on, the operator's tools; 409 with code 12107, and the availability
  checks say taken), as Proton does. Unvouched outside addresses are not
  checked, as they stay out. An older server may already have two spellings:
  then the older account's address is taken in and the other stays out, so
  it cannot add revisions to the first one's history;
- non-ASCII addresses stay out: the client turns the VRF input into bytes one
  character at a time, which cannot tell some of them apart.

Routes (signed in):

| Route | What it does |
| --- | --- |
| `GET /kt/epochs?SinceEpochID=&Page=&PageSize=` (Android: `/kt/v1/epochs`) | epochs after SinceEpochID, newest first, up to 100 a page, and `Total` |
| `GET /kt/epochs/{id}` (Android: `/kt/v1/epochs/{id}`) | one epoch |
| `GET /kt/v1/epochs/{id}/proof?Identifier=&Revision=` (Android: `/kt/v1/epochs/{id}/proof/{email}`) | the VRF proof for the address and the 256 neighbours of the revision's path in that epoch's tree: Type 1 (existence) when the revision is a leaf, 0 (absence) otherwise |

An epoch has `EpochID`, `TreeHash`, `ChainHash`, `PrevChainHash`,
`ClaimedTime` (milliseconds: the web client reads it as a Date value),
`CertificateTime` (seconds, as written in the certificate name), and
`Certificate`, `CertificateIssuer` and `Domain`, empty without a KT domain
(phase 3). An
unknown epoch is 422 with code 2501 (the clients treat 422 as a stale epoch
and start over).

The epoch's tree is worked out before the transaction that writes it, which
only checks that nothing it relied on changed, so the write lock is not held
while hashing. Proofs come from trees kept in memory (the 4 most recently
used, never dropping the newest epoch's); a tree not in memory is built once
however many requests ask for it, one build at a time.

A proof is answered for the addresses the caller may read the public keys
of (the same rule as `/core/v4/keys/all`), and for the caller's own
addresses before their first epoch. Any other identifier gets the
unknown-address answer (422, 33102), so the proof route tells nobody about
addresses they could not look up anyway.

Trade-offs of the spelling rule, as with Proton: an address that was ever in
the tree can never be made again, even by its own organization for a member
it deleted (single sign-on then refuses that person); and two different
outside mailboxes that differ only in dots (`j.doe@mail.example` and
`jdoe@mail.example`) cannot both sign up. Lists of an address that another
spelling holds stay waiting, and each epoch logs them.

Obsolescence tokens are not used, on purpose. In Proton's protocol they
mark an address that has no keys any more, a disabled one or one with all
its keys removed, so that its owner's self-audit and others' lookups can
prove it is retired rather than missing. Here no address goes without keys:
the server has no way to disable an address and refuses to delete an
address's primary key. A deleted address answers key lookups with
33102 (address missing), which the clients take as an unknown recipient
and do not check against the tree, and its own self-audit is gone with it.
Its leaves stay, so its history cannot be rewritten, and its canonical
spelling stays held. If addresses can ever be disabled, that change must
publish an obsolescence list.

## Phase 3: epoch certificates (`internal/server/kt_certs.go`)

With `VAULTDRIVE_KT_DOMAIN` set (for example `kt.example.com`), every epoch
gets a publicly trusted certificate before it is published, so that it lands
in the public Certificate Transparency logs. The certificate names the epoch
twice: a short name `<EpochID>.<KT domain>` (the common name) and the one the
clients check,
`<ChainHash[0:32]>.<ChainHash[32:64]>.<CertificateTime>.<EpochID>.1.<KT domain>`.

How it is got:

- ACME with HTTP-01, from Let's Encrypt by default or ZeroSSL
  (`VAULTDRIVE_KT_ACME_ISSUER`, with an external account binding), or any
  directory (`VAULTDRIVE_KT_ACME_DIRECTORY`, such as Let's Encrypt's staging
  one while testing). The account key is a persistent server secret
  (`kt-acme-account-key`).
- The operator points a wildcard DNS record (`*.kt.example.com`) at the
  server, and port 80 for those names at it (a proxy that redirects to HTTPS
  works too: the authority follows the redirect). The server answers
  `/.well-known/acme-challenge/<token>` for hosts under the KT domain only,
  from `kt_acme_challenges`, so any replica can answer; the rows go once the
  certificate is issued and are refused after 15 minutes.
- The certificate's private key is thrown away: the certificate is only
  published, never served for TLS. The server checks that it holds exactly
  the two names asked for and its own key, and that its issuer's
  certificate comes with it (the clients check the SCTs against it).
- `ClaimedTime` is when the certificate was got (at least its notBefore),
  since the clients check the chain at that time.
- An epoch is written with its certificate or not at all. If the authority
  fails, nothing is written and the next try waits longer each time (1
  minute, doubling, up to an hour). New lists keep waiting meanwhile.
- Replicas sharing a database take a lease (`kt_lease`, 20 minutes,
  renewed just before the certificate is asked for) to make an epoch, so
  that only one asks for a certificate; the transaction that writes the
  epoch checks that the lease is still this server's.
- Every certificate asked for is recorded first (`kt_issued`), so it counts
  against the weekly limit even if the server stops before storing it, and
  a retry of the same epoch and tree within the hour uses it again rather
  than asking for another.
- The epoch's new holders of canonical addresses (`kt_identities`) are
  written before the certificate is asked for, so an address made meanwhile
  with the same canonical form is refused rather than shut out of the tree.
- What users do while the certificate is being got does not undo the epoch:
  a list whose address is deleted meanwhile keeps its leaf, as a deleted
  address's leaves always do. Otherwise anyone could make the server burn
  certificates by deleting an address at the right moment.
- The answers to the authority's challenges do not count against the
  anonymous rate limit; only requests for unknown tokens do.

Let's Encrypt allows 50 certificates per registered domain a week. At one
epoch every 8 hours that is 21. The server stops asking at 30 in 7 days, to
leave room for the domain's other certificates; a KT domain under a
registered domain with many other certificates should get its own.

Epochs made before a KT domain was set keep no certificate. Set the domain
before turning on the client patch.

## Phase 4: the web clients (`web/scripts/key-transparency.mjs`, `internal/server/kt_clients.go`)

The build patch points Proton's verification code at this server and changes
nothing else: every check (VRF proofs, Merkle paths, the epoch chain, the
epoch certificate's chain to Let's Encrypt or ZeroSSL, its SCTs from known CT
logs, its name, the self-audit of the user's own addresses) is Proton's.

- `getBaseDomain()` returns the server's KT domain and the VRF key is the
  server's, both from `window.__vaultdriveKT`, which each app's page loads from
  `/api/kt/config.js` before its code. With key transparency off the script
  gives `null`, and the clients keep their own rule (Proton domains only), so
  it stays off. A value that is not a domain name and a 32-byte hex key is
  ignored.
- `KT_BUILD_DOMAIN` and `KT_BUILD_VRF_KEY` at build time compile both in
  instead, for a web client served from somewhere other than the server it
  checks: then the server cannot change them, and cannot turn verification off
  either, with its toggles or a skewed clock. Users are warned when the server
  turns warnings on, or always with `KT_BUILD_MODE=warn` (default `log`). The
  settings are read once, when the app loads, and frozen.
- The CT log list is Google's current one when the build can fetch it
  (checked against Google's signing key), else the one the pinned client came
  with. The clients turn key transparency off 70 days after the list was made,
  so rebuild at least that often: the build prints the list's date, and fails
  when the list is over 30 days old (`KT_ALLOW_OLD_CT_LIST=1` lets it).
- The server turns key transparency on in the clients with the Unleash
  toggles they read: `KeyTransparencyLogOnly` (they verify and record what
  fails; `VAULTDRIVE_KT_CLIENTS=log`, the default with a KT domain) and, for
  `warn`, `KeyTransparencyShowUI` and `MailSettings.KT`, so they also warn the
  user. Turn `warn` on after a while in `log`: epochs made before the KT domain
  was set have no certificate.

The browser test (`e2e/tests/key-transparency.spec.ts`, run by
`ci-run.sh key-transparency`) uses Pebble, Let's Encrypt's test authority, for
the epoch certificates, and a test build (`E2E_KT_TEST=1 npm run build:client`,
never a release: `deploy/proxy/package.sh` refuses it) that trusts Pebble's
root and skips the SCT check (Pebble adds none), both only on a loopback host,
and logs key transparency errors to the console. It checks that an honest server passes the
self-audit and that an epoch the browser rewrites, as a lying server would
serve it, is caught.

## Next phases

1. **Monitor.** A `kt-monitor` that follows the CT logs for the KT domain and
   checks the epoch chain.

Limits that stay: KT detects a key swap after the fact rather than preventing
it, and a server that also serves the web client can serve one with KT
removed. It is fully meaningful for native clients and for a web client served
from elsewhere.
