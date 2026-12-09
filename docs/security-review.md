# Security review

Review of the server as of December 2026 (main after #18). It covers
authorization on every route group, SRP and session handling, input
validation, block transfer tokens, rate limiting, and what the server can
learn or leak beyond what the end-to-end encryption already hides.

Severity is judged for a self-hosted server with several accounts that do
not trust each other:

- **High**: one user can read, change or brute-force another user's data or account.
- **Medium**: integrity or availability harm, or a weakness that makes a stolen session worse.
- **Low**: a small leak or a hardening gap that needs another weakness to matter.
- **Info**: worth knowing; no change planned.

Regression tests for every fixed finding are in `internal/server/security_test.go`.

## Summary

| # | Finding | Severity | Status |
|---|---|---|---|
| 1 | Cross-volume block upload through the owner permission shortcut | High | Fixed in #17 |
| 2 | Blocks of a committed revision could be rewritten | Medium | Fixed in #17 |
| 3 | Failed-login limit bypassed by respelling the login name | High | Fixed in #22 |
| 4 | Unbounded in-memory SRP challenges (unauthenticated memory DoS) | Medium | Fixed in #22 |
| 5 | Availability checks reveal accounts when sign-up is disabled | Low | Fixed with this document |
| 6 | No rate limiting beyond per-account login counters; account lockout DoS | Medium | Open |
| 7 | Sessions outlive a password change; refresh tokens never expire | Medium | Open |
| 8 | New primary address key accepted without a password proof | Medium | Open |
| 9 | Metadata is not counted against quota and fields have no size limits | Medium | Open |
| 10 | Storage tokens are reusable for 6 hours and not bound to a session | Low | Open |
| 11 | External sign-up claims any email address without verification | Low | Open |
| 12 | Public URLs and sign-up domain derived from the Host header | Low | Open |
| 13 | Members keep access to a shared folder after the owner trashes it | Low | Open |
| 14 | Public-link path walk can return IDs above a member's share | Low | Open |
| 15 | Public-link access limit checked at `/info` only | Low | Open |
| 16 | Device-flow user codes can be probed by any signed-in user | Low | Open |
| 17 | HTTP server has no body or idle timeouts | Info | Open |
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

Upload tokens live 6 hours, and the retry path accepts a second upload of a
block that already arrived. That also worked after the revision was
committed, so whoever held the token could replace the bytes of an active
file, including after losing write access. Clients would notice through the
manifest signature, but the file would be broken. `POST /storage/blocks/{id}`
now requires the block's revision to be a draft (422, code 2000).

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

## Open

### 6. Rate limiting and account lockout (Medium)

The only throttle is 10 failed logins (or public-link passwords) per account
or link per 15 minutes. There is no per-client limit anywhere, so:

- anyone can lock any account out for 15 minutes by sending 10 bad proofs,
  and keep it locked;
- every other route, including unauthenticated ones (`/auth/info`,
  `/drive/urls/{token}/info`, the fork routes, sign-up), can be called as
  fast as the server answers.

Recommendation: run the server behind a reverse proxy with per-IP limits
(documented in the README), and add a per-IP failure counter next to the
per-account one so a lockout needs the attacker to fail from many addresses.

### 7. Session lifetime (Medium)

- Changing the password (`PUT /core/v4/keys/private`,
  `PUT /core/v4/settings/password`) leaves every other session valid, so a
  stolen session survives the obvious remedy. The user can revoke sessions
  by hand (`DELETE /auth/v4/sessions`).
- Refresh tokens have no absolute lifetime: a session refreshed once a day
  lives forever. Rotation happens on every refresh, but reuse of an old
  refresh token is not detected.

Recommendation: end other sessions on a login-password change (the clients
expect this from Proton), and give sessions an absolute lifetime.

### 8. Address keys without a password proof (Medium)

`POST /core/v4/keys/address` (and its newer form `POST /core/v4/keys`) adds a key to one of the user's addresses and
can make it primary without the password scope. Someone holding a stolen
session can add a key they control; people who share with that address
afterwards encrypt to it. Proton's own clients send this request right after
creating an address, so whether to require the scope needs checking against
the clients before changing it.

### 9. Metadata size and quota (Medium)

Quota counts only uploaded block bytes. Every JSON body may be 8 MiB and
most string fields (names, keys, xattrs, signatures, search payloads,
album data) have no length limit, so any account can grow the database
without bound by creating many links or large metadata. Recommendation:
per-field limits that match what clients send (names and keys are a few KB),
and a per-user cap on links and on search data.

### 10. Storage tokens (Low)

`docs/architecture.md` describes block tokens as one-time, but they are an
HMAC over block ID and expiry: valid for 6 hours, reusable, and not bound to
the session that asked for them. A download URL keeps working after the
member or public-link visitor who received it loses access. The data is
ciphertext the holder could already decrypt, so the impact is small.
Recommendation: shorter download lifetime (for example 1 hour), and fix the
architecture document.

### 11. Unverified external sign-up (Low)

With `AllowSignup`, `POST /core/v4/users/external` creates an account for any
email address without proving ownership. Invitations are addressed by email,
so someone who registers `victim@example.com` first receives what others
share with that address. There is no mail service to verify with; the
safest default is to leave external sign-up off unless the operator trusts
the people who can reach the server.

### 12. Host header (Low)

When `PublicURL` (and `Domain`) are not set, the server builds block URLs,
public-link URLs and the domain of new addresses from the request's `Host`
and `X-Forwarded-Proto` headers. Block URLs are only returned to the
requester, so a forged header mostly harms the sender, but a sign-up can
choose its address domain this way. Recommendation: require `PublicURL` in
production, and warn at start-up when it is missing.

### 13. Trashed shared folders (Low)

`access.perms` ignores link state. When the owner trashes a shared folder,
members no longer see it in "shared with me", but can still list and read
it by ID until it is deleted for good. Proton hides trashed shares.

### 14. Public-link path walk (Low)

`GET /drive/urls/{token}/links/{linkID}/path` for a signed-in user walks
parent IDs until it reaches the public link or the volume root. For a link
the user reaches through another share, the walk continues above that share
and returns the IDs of folders the user cannot see (IDs only, no names), and
a walk that leaves the volume answers 500.

### 15. Public-link access limit (Low)

`MaxAccesses` is checked in `/info` but `num_accesses` is only increased in
`/auth`, so several visitors who fetch `/info` at the same time can all get
in past the limit.

### 16. Device-flow codes (Low)

User codes are 8 characters from a 32-letter alphabet (40 bits) valid for 10
minutes. Any signed-in user may probe codes with
`GET /auth/v4/sessions/forks/code/{code}` without a limit, and approving a
code someone else's device is waiting on signs that device into the
attacker's account. The search space makes a hit unlikely; a per-session
attempt limit would close it.

### 17. HTTP timeouts (Info)

`cmd/vaultdrive` sets `ReadHeaderTimeout` only. A slow client can hold a
connection open for the length of a block upload body indefinitely. A
reverse proxy with body and idle timeouts covers this.

### 18. What the server learns (Info)

The server stores what the Proton protocol sends in clear, and so learns:
the folder tree and how it changes over time (event log), the number and
encrypted size of files and blocks, timestamps, the MIME type of files
(sent unencrypted by the clients), who shares what with whom and with what
rights, photo capture times, tags and favourites, and HMACs of names and
photo content (equal names or photos in one folder are recognisable). It
does not learn names, contents, thumbnails, extended attributes or keys.
None of this goes beyond Proton's own server. The server adds nothing to it
except request logs: unknown endpoints are logged with their path, which can
contain volume and link IDs.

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
  every request.
- **Sharing**: share management requires the volume owner or an admin
  member; invitations can be read, accepted and rejected only by the
  invitee; members' events are filtered to what was shared with them.
- **Photos and albums**: owner-only, with every lookup filtered by volume.
- **Copy**: read on the source, write on the target, quota of the target
  owner.
- **Block storage paths**: block IDs are server-generated and only reach the
  file system after the HMAC token for that ID was checked.
