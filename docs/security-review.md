# Security review

Review of the server as of December 2026 (main after #18); statuses are
brought up to date with branch `sec/w2-docs` (`main` at `954bf14` plus the
security fixes merged on that branch). It covers
authorization on every route group, SRP and session handling, input
validation, block transfer tokens, rate limiting, and what the server can
learn or leak beyond what the end-to-end encryption already hides.

Severity is judged for a self-hosted server with several accounts that do
not trust each other:

- **High**: one user can read, change or brute-force another user's data or account.
- **Medium**: integrity or availability harm, or a weakness that makes a stolen session worse.
- **Low**: a small leak or a hardening gap that needs another weakness to matter.
- **Info**: worth knowing; no change planned.

Who each finding protects against, and the gaps that remain by design, are in
[threat-model.md](threat-model.md).

Regression tests for every fixed finding are in `internal/server/security_test.go`.

## Summary

| # | Finding | Severity | Status |
|---|---|---|---|
| 1 | Cross-volume block upload through the owner permission shortcut | High | Fixed in #17 |
| 2 | Blocks of a committed revision could be rewritten | Medium | Fixed in #17 |
| 3 | Failed-login limit bypassed by respelling the login name | High | Fixed in #22 |
| 4 | Unbounded in-memory SRP challenges (unauthenticated memory DoS) | Medium | Fixed in #22 |
| 5 | Availability checks reveal accounts when sign-up is disabled | Low | Fixed with this document |
| 6 | No rate limiting beyond per-account login counters; account lockout DoS | Medium | Fixed in #32 |
| 7 | Sessions outlive a password change; refresh tokens never expire | Medium | Fixed in #32; refresh-token reuse detection added since |
| 8 | New primary address key accepted without a password proof | Medium | Fixed in #32 |
| 9 | Metadata is not counted against quota and fields have no size limits | Medium | Fixed in #32 |
| 10 | Storage tokens are reusable for 6 hours and not bound to a session | Low | Fixed in #65 |
| 11 | External sign-up claims any email address without verification | Low | Fixed in #65 (when mail is configured) |
| 12 | Public URLs and sign-up domain derived from the Host header | Low | Fixed in #65 |
| 13 | Members keep access to a shared folder after the owner trashes it | Low | Fixed in #65 |
| 14 | Public-link path walk can return IDs above a member's share | Low | Fixed in #65 |
| 15 | Public-link access limit checked at `/info` only | Low | Fixed in #65 |
| 16 | Device-flow user codes can be probed by any signed-in user | Low | Fixed in #65 |
| 17 | HTTP server has no body or write timeouts | Info | Open (idle timeout added) |
| 18 | Metadata the protocol itself exposes to the server | Info | By design |

## Fixed

### 1. Cross-volume block upload (High, fixed in #17)

`access.perms` returned full rights to the owner of a volume for any link
ID, without checking that the link is in that volume. Most handlers then
load the link with a volume filter, so they failed safely, but
`POST /drive/blocks` looked up the revision by link and revision ID alone.
A user could name their own volume plus another user's draft link and
revision and receive upload URLs that put blocks into that draft (charged to
their own quota). Draft IDs reach other people, for example share members
through the pending entries of `checkAvailableHashes`.

Owners now get rights only on links that exist in their volume.

### 2. Committed blocks could be rewritten (Medium, fixed in #17)

Upload tokens lived 6 hours then (2 hours now, finding 10), and the retry path accepts a second upload of a
block that already arrived. That also worked after the revision was
committed, so whoever held the token could replace the bytes of an active
file, including after losing write access. Clients would notice through the
manifest signature, but the file would be broken. `POST /storage/blocks/{id}`
now requires the block's revision to be a draft (422, code 2000), and each
upload attempt is stored under a key of its own and attached only while the
revision is a draft (`blocks.storage_key`), so an attempt that lands after the
commit cannot change the committed data either.

### 3. Login limit bypass (High, fixed in #22)

The failed-login counter was keyed by the lowercased text typed, while the
account lookup trims spaces and also accepts any address of the account.
`alice`, ` alice`, `alice  `, `alice@domain` and so on each had their own
10 attempts per 15 minutes, so the limit did not slow online password
guessing at all. Attempts on an existing account now count against the
account; unknown names count against the trimmed, lowercased name, so the
answers still do not show which accounts exist. Password re-authentication
uses the same per-account counter.

### 4. Unbounded SRP challenges (Medium, fixed in #22)

`POST /auth/info` and `GET /drive/urls/{token}/info` are unauthenticated and
each kept an SRP challenge in memory for 5 minutes. The public-link route
never pruned the map and neither had a cap. Challenges are now capped at
50,000 pending (422, code 2028 past that), expired ones are pruned, and the
failed-attempt map is pruned the same way.

### 5. Account enumeration through availability checks (Low, fixed here)

`GET /core/v4/users/available` and `/availableExternal` answered "taken" or
"free" to anyone, even with sign-up disabled, although `POST /auth/info`
takes care to answer unknown names with stable fake parameters. With
sign-up disabled they now refuse like the sign-up routes (422, code 12087).
With sign-up enabled the check is needed by the sign-up form and stays.

### 6. Rate limiting and account lockout (Medium, fixed in #32)

The only throttle was 10 failed logins (or public-link passwords) per
account or link per 15 minutes, with no per-client limit anywhere. Anyone
could lock any account out by sending 10 bad proofs, and unauthenticated
routes (`/auth/info`, `/drive/urls/{token}/info`, the fork routes, sign-up)
could be called as fast as the server answered.

Now (`internal/server/limit_client.go`):

- Routes that need no session are limited per client address with a token
  bucket (120 requests a minute by default, `VAULTDRIVE_RATE_LIMIT`).
- A failed sign-in, re-authentication or public-link password counts
  against three counters per 15 minutes: the account (or link) from that
  address (10), the account from all addresses (100), and the address
  whatever it names (30). Locking someone else out now takes failures from
  ten addresses, and password spraying from one address stops at 30 guesses.
  A correct password clears the account counters but not the address one.
- The client address comes from `X-Forwarded-For` only when the request
  arrives from a trusted proxy (loopback by default, the Caddy container in compose,
  `VAULTDRIVE_TRUSTED_PROXIES`), read from the right so a client cannot
  choose its own address. IPv6 clients are grouped by /64.
- Every refusal is HTTP 422 with code 2028 and no `Retry-After`, which ends
  the attempt cleanly in every client (server behaviour 4.1 and 4.2).

A reverse proxy with its own limits is still worth having for everything
else (authenticated routes and block transfers).

### 7. Session lifetime (Medium, fixed in #32)

Changing the login password (`PUT /core/v4/settings/password`, or
`PUT /core/v4/keys/private` with a new verifier) left every other session
valid, and refresh tokens had no absolute lifetime. A login-password change
now ends every other session of the account, as Proton does, and the
session that made the change stays. Refreshing can keep a session alive for
at most 180 days after its sign-in (`VAULTDRIVE_SESSION_MAX_AGE`); a session
forked from another keeps its parent's sign-in time, so forking does not
reset the clock.

Since then, reuse of an already rotated refresh token is detected
(`session_tokens.go`): refreshing is idempotent, the previous refresh token may
be replayed for 2 minutes or until the new pair is first used (so a client
whose answer was lost can retry), and presenting it after that ends the
session.

### 8. Address keys without a password proof (Medium, fixed in #32)

`POST /core/v4/keys/address` and `POST /core/v4/keys` added a key to one of
the user's addresses, and could make it primary, without the password scope.
Someone holding a stolen session could add a key they control, and people
who share with that address afterwards would encrypt to it.

The first key of an address still needs no password: Proton's clients send
it right after creating an address, and when they find an address without
keys after sign-in (the iOS and Android apps do both). Any further key now
needs the password scope or an inline proof (403, code 9101 otherwise). The
web client's settings page answers 9101 by asking for the password and
retrying, which is how Proton's own server treats key changes.

### 9. Metadata size and quota (Medium, fixed in #32)

Quota counts only uploaded block bytes, and every JSON body could be 8 MiB
with most string fields unbounded. Now (`internal/server/limit_fields.go`):

- Every string in a JSON request body is limited to 64 KiB (422, code 2001
  naming the field). Names, hashes, keys and signatures that clients send
  are a few KB. Two fields are allowed more: `XAttr` up to 1 MiB (it lists
  the block sizes of a file, enough for files of several hundred GB) and
  search `ExtractedData` up to twice its 64 KiB decoded limit; Docs comment
  `Content` keeps its own 1 MiB limit.
- Each account may have at most 1,000,000 links (files and folders, trash
  and drafts included, `VAULTDRIVE_MAX_LINKS`). Creating a file, folder,
  album or device, or copying a tree, past that answers 422 with code
  200002, the code clients show as "storage full". Search data and the
  other per-link metadata are bounded through it.

Still open: revisions are kept without a count limit. A revision with
content uses quota through its blocks, but a stream of empty revisions of
one file is bounded only by the field limits.

## Fixed after the first round

### 10. Storage tokens (Low, fixed)

Block tokens are no longer reusable for 6 hours by anyone who holds them.
Download tokens last 1 hour and upload tokens 2 hours. Each token carries the
session that asked for it under its HMAC, and the storage routes check that
the session still exists: signing out, a revoked session, or a revoked,
expired or trashed public link ends every token it was given. A member who
loses access keeps a download URL only until it expires (at most an hour),
and only for ciphertext they could already decrypt. Test:
`TestStorageTokenLifetimeAndSession`.

### 11. Unverified external sign-up (Low, fixed when mail is configured)

With a mailer configured (`VAULTDRIVE_SMTP_*`), `POST /core/v4/users/external`
needs proof that the person owns the address. It uses Proton's human
verification by email, which the apps implement: sign-up answers 9001 with
the `email` method, `POST /core/v4/users/code` mails a 6-digit code to the
address, and the retried sign-up carries `address:code` in the
`x-pm-human-verification-token` headers (or `Token` and `TokenType` in the
body). The verified address must be the one registered. Codes last 10
minutes, are kept hashed in memory and are spent by the sign-up. An address
gets at most 5 codes and 5 wrong guesses per 15 minutes. Without a mailer
nothing is verified, as before, so external sign-up should stay off on such
servers unless the operator trusts everyone who can reach them. Test:
`TestExternalSignupEmailVerification`.

### 12. Host header (Low, fixed)

A sign-up, or an external account setting up its first address, can no
longer pick its address domain through the `Host` header. Without
`VAULTDRIVE_DOMAIN` or `VAULTDRIVE_PUBLIC_URL`, creating an address is
refused with a message for the administrator. The server logs a warning at
start-up when no public URL is set, since block and public-link URLs then
follow the request's host (they are only returned to the requester).
Test: `TestSignupNeedsConfiguredDomain`.

### 13. Trashed shared folders (Low, fixed)

`access.perms` now ignores a share whose root link is in the trash, so
members can neither list nor read a shared folder while the owner has it
trashed; restoring it gives access back, as on Proton. A share on a folder inside a
trashed folder grants nothing either, until the folder is restored. Test:
`TestTrashedShareHidesFromMembers`.

### 14. Public-link path walk (Low, fixed)

The walk stops at the public link, the volume root, or, for anyone who is
not the owner, the top of the share they reach the link through, so it no
longer returns IDs above a member's share. A walk that loses its way answers
2501 instead of 500. Test: `TestPublicPathStopsAtMemberShare`.

### 15. Public-link access limit (Low, fixed)

`/auth` now counts the access and checks `MaxAccesses` in one conditional
update, so visitors who all fetched `/info` first cannot pass the limit.
Test: `TestPublicLinkAccessLimitAtAuth`.

### 16. Device-flow codes (Low, fixed)

Looking up or approving a device code allows 10 unknown codes per account per
15 minutes; after that both answer 422 with code 2028 until the window ends.
Test: `TestDeviceCodeGuessLimit`.

### 17. HTTP timeouts (Info)

`cmd/vaultdrive` sets `ReadHeaderTimeout` (30 s) and `IdleTimeout` (2 min)
only. A slow client can hold a connection open for the length of a block
upload body indefinitely. A
reverse proxy with body and idle timeouts covers this.

### 18. What the server learns (Info)

The server stores what the Proton protocol sends in clear, and so learns:
the folder tree and how it changes over time (event log), the number and
encrypted size of files and blocks, timestamps, the MIME type of files
(sent unencrypted by the clients), who shares what with whom and with what
rights, photo capture times, tags and favourites, and HMACs of names and
photo content (equal names or photos in one folder are recognisable). It
does not learn names, contents, thumbnails, extended attributes or keys.
None of this goes beyond Proton's own server. vaultdrive adds its own records:
the audit log (actor, action, target IDs, client IP), the Activity feed,
watermark view and download reports, and request logs (unknown endpoints are
logged with their path, which can contain volume and link IDs).

## Reviewed with no finding

- **SQL**: every query uses placeholders. The only concatenated fragments
  are constants (table names, column lists, `ASC`/`DESC`).
- **Session tokens**: 256-bit random tokens; only SHA-256 hashes are stored
  and compared with `hmac.Equal`. Guest and public-link sessions cannot reach
  signed-in routes.
- **SRP**: `go-srp` with the publicly known signed modulus, one proof per
  challenge (the challenge is removed before it is checked), challenges
  expire after 5 minutes, and unknown names get stable fake salts and
  verifiers.
- **Cookies**: `HttpOnly`, `Secure` behind TLS, `SameSite=Lax`, scoped to
  `/api/` and `/api/auth/refresh`. A cookie is only used together with the
  `x-pm-uid` header, which a cross-site form cannot send, and the server
  sends no CORS headers.
- **Session forks**: 256-bit selectors, consumed once in a single delete,
  10-minute lifetime.
- **Public links**: 10-character tokens (50 bits) plus an SRP-checked
  password; a password change cuts off existing visitor sessions; visitor
  rights stop at the shared link and are re-checked against the URL on
  every request. The web app re-sends the password fields with a new salt
  on every save of the link's settings, so in such a save only adding or
  removing the custom password counts as a change: a visitor keeps the
  link while the owner edits its expiry or permissions, and a custom
  password changed for another custom password from the web app leaves
  visitors already in until their 12-hour session ends.
- **Sharing**: share management requires the volume owner or an admin
  member; invitations can be read, accepted and rejected only by the
  invitee; members' events are filtered to what was shared with them.
- **Photos and albums**: owner-only, with every lookup filtered by volume.
- **Copy**: read on the source, write on the target, quota of the target
  owner.
- **Block storage paths**: block IDs are server-generated and only reach the
  file system after the HMAC token for that ID was checked.
