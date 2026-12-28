# Changelog

Every release of vaultdrive, newest first. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/) (while the major version is 0, a
minor release may change behavior; the upgrade notes say how).

Add each user-visible change under **Unreleased** in the same pull request as
the change. To cut a release, the release manager renames Unreleased to the new
version and date; the release workflow publishes that section as the release
notes and refuses a tag without one. See [docs/releasing.md](docs/releasing.md).

Sections: Added, Changed, Deprecated, Removed, Fixed, Security, and **Upgrade
notes** for anything an operator must do (configuration, a long migration, a
manual step).

## [Unreleased]

### Security

- Sign-in state is kept in the database instead of one server's memory:
  failed password, second-factor and code attempts, SRP sign-in
  challenges, used security-key challenges, email and phone codes, and the
  hourly text message budget. A restart (every deploy) no longer gives
  someone guessing fresh tries, or cuts off a sign-in in progress, and a
  second server sees the same limits. The pending SRP secret is sealed with
  secrets.key. A wrong or missing email code now counts as an attempt
  before it is compared, as phone codes did.

### Added

- Office files (.docx, .xlsx, .pptx) can be co-edited by people connected
  to different servers: a room, its members and its edits since the last
  save are kept in Postgres, and a room now outlives a server restart. The
  encrypted edits are stored in the database (and its backups) until two
  minutes after the next save. See docs/office-relay.md.
- Docs can be edited live by people connected to different servers
  sharing one database: the servers relay updates, presence and commits to
  each other through Postgres. See docs/multiple-servers.md.

- Device and session controls for organizations (needs security review).
  Administrators can limit how many browsers and devices one person is
  signed in on at once, exempt people or give them their own limits, and
  choose that only sessions already signed in may sign others out. A
  browser past the limit gets the web client's own "Session limit reached"
  page and can sign the others out; a device past it is refused with a
  message. Administrators' own sessions are shorter by default: 12 hours,
  and 15 minutes without use (NIST SP 800-63B-4 AAL3), never longer than
  members'. A member's sign-ins are listed each browser or device once, and
  signing one out ends every app it opened. See docs/org-sessions.md.
- Key transparency keeps working after the build ages (needs security
  review). The web clients turn key transparency off, without telling
  anyone, 70 days after the Certificate Transparency log list built into
  them was made. The server now keeps Google's current list, signed by
  Google (fetched every 12 hours, `VAULTDRIVE_KT_CT_LOG_LIST_URL`, or
  imported with `vaultdrive kt ct-log-list import` on a server that cannot
  reach Google), and serves it at `GET /api/kt/ct-log-list`; the clients
  check Google's signature themselves and use it when it is newer than
  their own. The metric `vaultdrive_kt_ct_log_list_timestamp_seconds`, three
  alerts (40 and 14 days before the cutoff, and no list at all) and a tile
  on the operator panel's overview say when it is getting old.
- Data recovery contacts (Settings, under Recovery): an account names up to
  five people it trusts, accounts of this server (members of its
  organization when it shares one), who can help unlock its files,
  calendars and contacts after a password reset by email or text message.
  As on Proton, the owner's client gives the server only a token encrypted
  to the contact and copies of the user keys locked with it; after the
  reset the owner asks a contact for help, the contact re-encrypts the token
  to the owner's new key, and the owner's client unlocks the old keys. The
  server checks that each part is OpenPGP data addressed to the right keys
  and gives each side only its part: the contact never gets the key copies,
  and nothing signs anyone in as the owner. Adding a contact needs the
  password and second factor; accounts that sign in through single sign-on
  and members whose organization manages their keys have none. Asking is
  rate limited and needs keys locked by a reset. The owner is told by email
  when a contact is added, removed, asked and approves, the contact when
  added and asked; each step is in the audit log, the reset page lists the
  contacts, and the apps' event loop follows the changes. A contact's own
  password reset disables the accesses naming them until the owner renews
  them, and the owner's own reset calls off its pending requests and drops
  any approval. Renewing (which the apps do on their own after key changes)
  can't store the owner's password-locked key as a copy, can't end a request
  while old keys are still locked, only names the access's own contact (one
  error for any other address), and is audited and emailed to the owner.
  Adding is limited per owner; members whose organization manages their
  keys can't be contacts; a session an administrator opened as a member
  reads no access; organization exports leave accesses out; and the web
  build's contact checks the owner's signature on the token before
  re-encrypting it. Emergency access (signing in as the owner after a wait) stays
  refused and hidden (`account/v1/access/*`, `internal/server/recovery_contacts.go`,
  migration `20261225210000_recovery_contacts.sql`).
- Password reset by text message, off until the operator configures a text
  message provider (`VAULTDRIVE_SMS_PROVIDER=twilio` with
  `VAULTDRIVE_SMS_TWILIO_*`, or `webhook` with `VAULTDRIVE_SMS_WEBHOOK_URL`
  and an optional HMAC signing secret, for a local provider) and sets
  `VAULTDRIVE_SMS_PASSWORD_RESET=true`. People add a recovery phone in
  Settings, under Recovery (`PUT core/v4/settings/phone`, with the password),
  verify it with a code sent to it (`POST core/v4/verify/phone`), and turn on
  "Allow recovery by phone" (`PUT core/v4/settings/phone/reset`, with the
  password and second factor). It then works as the reset by email: the same
  answer for every username, without a masked number, the same limits and
  refusals, a code bound to the number it went to, every device signed out,
  the second factor kept, and the recovery email and the phone told. Against
  SMS pumping, codes go only to a verified number the owner stored, the server
  sends at most `VAULTDRIVE_SMS_MAX_PER_HOUR` messages an hour (100), and
  `VAULTDRIVE_SMS_ALLOWED_COUNTRIES` can limit the countries. The Recovery
  page shows the phone only where the reset is offered.
- Old keys come back after a password reset by email: the web app's "Recover
  data" (old password, recovery file or a device backup) can reactivate a user
  key the reset left inactive (`PUT /core/v4/keys/user/{id}`, with the
  password), and the address keys locked to it become active again. Only the
  same key can come back.
- Drive's locked volumes after a password reset by email: once the old keys
  are back, the web app lists the locked shares (`GET drive/shares?ShowAll=1`
  with `Locked`, `PossibleKeyPackets` and `RootLinkRecoveryPassphrase`) and
  offers to restore or delete them. `PUT drive/volumes/{id}/restore` moves
  the old files into a "Restored files" folder of the new volume, re-keys
  the old devices and moves old photos into the new photos volume for the
  app to bring back; `PUT drive/volumes/{id}/delete_locked` deletes the
  locked volume and its data. Only the owner, only locked volumes; both are
  in the audit log. This works for volumes made before this release too.
- Password reset by email, off until the operator sets
  `VAULTDRIVE_EMAIL_PASSWORD_RESET=true` (needs mail). A person turns on
  "Allow recovery by email" (with their password, and second factor if they
  have one), then
  "Forgot password" sends an 8-digit code to their verified recovery email
  (15 minutes, 5 tries, void once the address or password changes). The reset
  gives the account back but not the old files: the old keys are kept,
  locked, and Drive starts a new volume; the old password, a recovery file
  or a device backup unlocks them later, and the recovery phrase keeps them
  from the start. In an organization (one with a key or more than one
  member) it is off unless the Owner turns it on with the
  `PasswordResetByCodeDisabled` organization setting; changes, and each
  person's own choice, are in the audit log. Unlike Proton,
  the second factor stays on; an account without one is as safe as its
  recovery mailbox. Every other session is signed out and the
  recovery email is told. Accounts that sign in through single sign-on, that
  an organization manages, or that administer an organization can't use it.
  Every username gets the same answer, without a masked address, so the page
  doesn't tell who has an account.
- Drive's phone layout (FSS v7): on screens up to 680px wide Drive has one
  top bar (menu, the section's title, the app switcher, the account) with the
  search under it, bottom tabs for Files, Recent, Shared and Photos, and a
  round + button whose New menu opens as a sheet from the bottom edge. File
  rows show the name over the modified time and size; a tap opens an item and
  a long press selects it, as in the mobile apps (check boxes appear once one
  is selected), and the app switcher opens under the top bar. Light, dark
  and Arabic (right to left) follow the app.
- Storage tiers set by the identity provider. Owners make named tiers in Drive
  (`/core/v4/organizations/storage-tiers`); SCIM's new `storageTier`
  attribute, or a Keycloak realm's storage group, puts members on them. Drive
  checks every tier against the organization's storage and license, applies
  it to open apps at once, never deletes files when a tier shrinks, and
  records every change in the audit log. See docs/scim.md.
- SCIM keeps `title` and the enterprise extension (department, manager,
  employee number, cost center, organization, division), so providers read
  back what they wrote instead of re-sending it.
- Signed, reproducible releases: multi-platform server images and binaries
  built in GitHub Actions, signed with cosign (keyless), with SLSA build
  provenance and SPDX and CycloneDX SBOMs. See docs/releasing.md for how to
  verify them.
- Supply-chain checks on every pull request and daily: govulncheck, Grype on
  the source tree and the server image, and an audit of the npm packages the
  web image ships; base images and GitHub Actions pinned by digest; Dependabot.
- Upgrade test: CI starts the previous release, fills it with accounts,
  folders and files, upgrades to the new code on Postgres, and
  checks that everything is still there (`make upgrade-test`).
- Calendar: route map, schema, calendars and their keys, user settings, and
  the Calendar web app at calendar.<domain>.
- Public links restricted to email addresses, opened with an emailed code.
- End-to-end encrypted team chat on Matrix.
- SCIM user provisioning; organizations may require single sign-on.
- Organizations isolated by default, with guest accounts, linked
  organizations, an outside-sharing policy and a page for it.
- Watermarks on previews, downloads, prints, ZIP and folder downloads, the
  office editor and Proton Docs.
- Office editor: edit .xlsx, .docx and .pptx in Drive with live end-to-end
  encrypted co-editing, on its own origin with a strict policy.
- Shared drives for organizations; custom domains per organization; own
  storage pool and member limits.
- Moving from Nextcloud at first sign-in, encrypted in the browser.
- Files page with Recent and Favorites, laid out like Nextcloud Files.
- Sign-in through an organization's OpenID Connect provider (tested with
  Keycloak) and device sign-in for single sign-on members.
- Contacts: colleagues in people search, contact groups and teams.
- Operator panel: create, suspend and delete organizations; audit logs and
  log retention; one mail outbox with retries.

### Changed

- The schema is one file. The 89 migrations that built it are folded into
  `internal/store/migrations/20261227000000_schema.sql`, plain Postgres SQL
  that runs without translation; later changes go in new files after it. A
  database made from it has the same schema as one that had all 89.

- Backups are Postgres only, in a new format (format 2): one gzipped COPY
  file per table, a block list and a manifest with every file's SHA-256 and
  row count, all read in one repeatable-read transaction and restored with
  COPY in one transaction. The manifest is signed with the secrets key, and
  `restore` refuses a backup whose signature does not match, so the key
  must be in place before a restore. `verify-backup` checks every file
  without a database, and the signature when it finds the key. A backup
  restores into a database at its own schema version, with every table
  locked.
  Backups in the old format (a SQLite `drive.db`) are not read any more;
  `backup -database-only` and the move from SQLite to Postgres are gone, as
  is the check that refused to start on Postgres with accounts left in
  `DATA/drive.db`.

- The proxy install (`deploy/proxy`) runs Postgres too, with the same
  setup as `deploy/compose.yaml`. Upgrading a proxy install to it needs `postgres.env` before
  `docker compose up`, as for `deploy/compose.yaml` (upgrade notes).
- Postgres is now the standard database: `deploy/compose.yaml` runs a
  `postgres` service (it replaces `deploy/compose.postgres.yaml`) on a
  network only the server joins, with an ordinary database user and the
  superuser's password sign-in off, and the
  docs size every install on Postgres.

- Drive's web app has a new, simpler look (FSS v7): one top bar with search,
  "New" at the top of the sidebar, a shorter sidebar (My files, Recent,
  Starred, Shared, then Photos, Computers and Trash), and a file list with
  Name, Sharing, Modified and Size, whose Share, Download and menu buttons
  show on hover. Light, dark and Arabic follow the theme and language.
  Drive now opens on My files: the Dashboard and the Calendar page inside
  Drive are gone (Calendar, Chat, Docs and Contacts are their own apps).
  "Favorites" is now "Starred".

- The product is now called FSS (File Sharing System) in its apps, emails,
  passkey prompts, operator console, landing page and chat, with a new flat
  mark: a white sheet with a blue folded corner on a near-black tile. The
  landing page and the sign-in pages lose their gradients and glows.
  `BRAND_NAME` and `VAULTDRIVE_BRAND_NAME` still override the name.

- The Go toolchain is pinned in go.mod (go1.26.12), so CI, release builds and
  the vulnerability scan use the same patched standard library.
- The server image cross-compiles for linux/amd64 and linux/arm64.

### Removed

- The shared admin token (`VAULTDRIVE_ADMIN_TOKEN`) and the panel's "Set up the
  first operator with the shared admin token". `vaultdrive operator add -name
  <you>` on the server is the only way to make the first operator.
  `VAULTDRIVE_ADMIN_TOKEN` is now an unknown setting: remove it from
  `vaultdrive.env` or the config file before upgrading, or the server will not
  start with that file. The certificate job's API token is now
  `VAULTDRIVE_OPERATOR_TOKEN_FILE` (or `VAULTDRIVE_OPERATOR_TOKEN`).
- Reading server secrets stored in clear. Every secret the server keeps in the
  database (TOTP seeds, IdP client secrets, its own keys) must now be sealed:
  one in clear is refused, and the server does not start while one is present
  (check with `vaultdrive secrets status` first). The start-up warning about
  managed members' keys the organization has no copy of, and audit witness lines
  without a time, are gone too.

- SQLite. Postgres is the only database: `VAULTDRIVE_DB` (`-db`) is required,
  and the server and every command refuse to start without it. Gone with it:
  the copy written to `migration-backups/` before migrating, the adoption of
  databases from before schema migrations, and the SQLite load-test and
  upgrade-test variants.
  The tests need a Postgres server (`VAULTDRIVE_TEST_POSTGRES`; `make test-db`
  starts one).

### Fixed

- A Calendar invitation to a colleague who had never opened Calendar was
  lost: they had no calendar for the server to put it in. It now waits on
  the server (up to 180 days) and is in their calendar the first time they
  open Calendar, as the organizer's event is then; the organizer sees them
  as pending meanwhile, and an attendee whose address receives mail is told
  by email that an invitation waits. Removing the attendee or deleting the
  event withdraws it.
- Arabic shows one set of digits everywhere: sizes, dates and times in Drive,
  Account, Calendar and Docs are written 0-9, as Saudi government services do,
  where some pages mixed in Arabic-Indic digits (٠١٢). The Account app's time
  format choices read "1:00 م" in Arabic instead of "1:00pm".

- Interrupted uploads re-upload blocks correctly.

### Security

- Email codes on restricted public links have 24-hour caps kept in the
  database: a listed address is mailed at most 10 codes a day per link (more
  get the usual answer and no mail) and may type 15 wrong codes, and a link
  mails 200 codes and takes 50 wrong codes a day. After the 50th wrong code
  the link refuses every code until the day is over or its owner saves the
  list again, and the owner is mailed. Only codes mailed, and wrong codes
  typed while a code waits for a listed address, count, so someone with the
  link who knows no listed address cannot lock it. Rotating client and listed
  addresses used to allow about 500 guesses per link every 15 minutes.
- Organizations' members now stay signed in at most 24 hours from sign-in
  and 1 hour without use (an open app counts as use) until their
  administrator sets their own session rules, the reauthentication timeouts
  NIST SP 800-63B-4 recommends at AAL2. It used to be the server's 180 days,
  which is how long someone disabled at the organization's own identity
  provider, without SCIM or back-channel logout, kept a session. `0` in the
  session rules now means this default; rules may go up to the server's
  limits. `VAULTDRIVE_ORG_SESSION_MAX_AGE` and
  `VAULTDRIVE_ORG_SESSION_IDLE_TIMEOUT` move the default for the whole
  server. Accounts outside an organization keep the server's limits.
- The operator panel in `deploy/compose.admin.yaml` no longer listens on
  `0.0.0.0` inside Docker, where every container of the stack could reach it
  over plain HTTP. It listens only on vaultdrive's address in an `admin`
  network no other container joins, and stays published on `127.0.0.1:8081`
  for an SSH tunnel. The server warns at start when `VAULTDRIVE_ADMIN_ADDR`
  covers every interface.
- The secrets the database keeps are sealed at rest (review finding F8, gap
  G5): the server's own keys (sessions, block URLs, relays, key transparency),
  every user's and operator's TOTP seed and every identity provider client
  secret are encrypted with AES-256-GCM under a key that is not in the
  database or its backups: `DATA/secrets.key`, made on first start, or
  `VAULTDRIVE_SECRETS_KEY` / `VAULTDRIVE_SECRETS_KEY_FILE`. A database copy or
  backup alone no longer mints sessions or passes the second factor.
  `vaultdrive secrets status|rotate|new-key` manage the key
  (docs/security/cryptography.md, "Server secrets at rest").
- A member whose keys their organization manages can no longer add a user
  key the organization has no copy of. Turning on post-quantum protection on
  their own Encryption and keys page did, and an administrator could then
  never change their password again (every user key must be relocked with the
  organization's copies). The opt-in is hidden for them, as Proton hides new
  user keys, and letting the organization manage a member's keys now needs a
  copy of every one of their user keys. At start-up the server logs how many
  managed members already hold such a key.
- golang.org/x/net 0.62.0 (GO-2026-6860, GO-2026-6866) and
  github.com/klauspost/compress 1.20.2 (GO-2026-6865), found by the new Grype scan.
- `X-Forwarded-For` is believed only from loopback by default, no longer from
  every private network: a client on a VPN or office network could name its own
  address and pass an organization's network allow-list, escape the rate
  limits and choose the address it was audited under. `-trusted-proxies` now
  takes host names (the compose files name their Caddy container) and the
  keywords `private` and `loopback`.
- Without `VAULTDRIVE_PUBLIC_URL`, links in mail (forgot username, sharing,
  notifications), public-link URLs and the single sign-on redirect use the
  request's `Host` only when it is loopback, `VAULTDRIVE_DOMAIN` or one of its
  app hosts, or a verified organization domain; otherwise `VAULTDRIVE_DOMAIN`
  or the server's own address. An anonymous client could have a genuine
  forgot-username mail point to a host of its choice.
- The single sign-on browser routes (`/auth/sso/...`) are rate-limited per
  client address like the other routes without a session, and back-channel
  logouts get their own per-address allowance (1200 a minute, then 429 with
  `Retry-After`). They had no limit.
- The anonymous rate limiter drops the least recently used client when full
  instead of refusing every new one, and the failed sign-in counters expire in
  order under their own lock: filling either from many addresses no longer
  locks out new visitors or slows every request.

### Upgrade notes

- A database from before the schema fold has migrations this build does not
  know, and is refused at start. If it had all 89 (its newest is
  20261226151500), its schema is already the folded one: record that once,
  before starting the new build, with a one-time SQL step (done on ranlab.dev, the only such install). Backups made before the fold restore
  only with the build before it.

- A server still on SQLite does not start: this version cannot move it to
  Postgres. Move it with the previous version first (its docs/storage.md,
  "Moving from SQLite to Postgres"), then upgrade.

- Take a new backup (`vaultdrive backup -dir ...`) right after upgrading:
  this version cannot read backups taken before it. An old snapshot (one
  with a `drive.db`) left in a backup set is kept and logged on every run,
  and no block of the set is deleted while it is there: move it out of the
  set once it is no longer needed.

- **Compose installs**: `deploy/compose.yaml` now starts Postgres, and the
  server waits for it. Before `docker compose up`, create
  `deploy/postgres.env` with `PGPASSWORD=<a long random value>`
  (`(umask 077; echo "PGPASSWORD=$(openssl rand -hex 32)" > postgres.env)`):
  the server and Postgres read it, Caddy does not. Remove
  `compose.postgres.yaml` from `COMPOSE_FILE` in `deploy/.env`: the file is
  gone. With your own Postgres, turn the stack's off as
  docs/runbook.md, 1.3 shows, and put its password in `postgres.env`. An
  install that used `compose.postgres.yaml` keeps its database volume, whose
  server user is still a superuser: move its password from
  `VAULTDRIVE_DB` to `PGPASSWORD` in `postgres.env`, and demote the user
  (docs/storage.md, "An ordinary database user"); the server warns on start
  until then.

- Organization administrators are now signed out after 15 minutes without
  use and 12 hours after sign-in, unless the organization sets its own
  rule for them. To keep the old behaviour, set
  `VAULTDRIVE_ORG_ADMIN_SESSION_MAX_AGE=-1s` and
  `VAULTDRIVE_ORG_ADMIN_SESSION_IDLE_TIMEOUT=-1s`.
- A server with key transparency on in the web clients
  (`VAULTDRIVE_KT_CLIENTS` not `off`) now fetches
  `https://www.gstatic.com/ct/log_list/v3/log_list.json` and `.sig` every 12
  hours. Allow that host through the firewall, point
  `VAULTDRIVE_KT_CT_LOG_LIST_URL` at a mirror, or set it to `off` and run
  `vaultdrive kt ct-log-list import` at least monthly
  (docs/key-transparency.md, "The CT log list"). Rebuild the web apps
  image so the clients read the server's list.

- Members of organizations without their own session rules are signed out
  24 hours after sign-in, or after 1 hour without use, from the first request
  after the upgrade. To keep the old behaviour for an organization, its
  administrator sets `MaxSessionHours` and `IdleTimeoutMinutes`
  (docs/org-sessions.md); for the whole server, set
  `VAULTDRIVE_ORG_SESSION_MAX_AGE=-1s` and
  `VAULTDRIVE_ORG_SESSION_IDLE_TIMEOUT=-1s`.
- On first start the server makes `DATA/secrets.key` and seals the secrets
  still in clear. Save a copy of that file with the audit signing key, apart
  from the backups (docs/runbook.md, 2.4): backups leave it out, and a restored
  server refuses to start without it. Servers sharing one Postgres database
  must share the key (give them the same file or `VAULTDRIVE_SECRETS_KEY`).
  Upgrade them together: an older server cannot read sealed values. Backups
  from before hold the secrets in clear.
- 17 schema migrations run on first start: take a `pg_dump` before
  upgrading. `vaultdrive migrate` lists them without applying.
- `VAULTDRIVE_TRUSTED_PROXIES` defaults to loopback only. The shipped compose
  files set it to their Caddy container and need nothing. A proxy, ingress or
  load balancer that reaches vaultdrive from a private address must now be
  listed (`=10.0.4.12`, or `=private` for the old behaviour), or every client
  shares the proxy's address (docs/deploy-behind-proxy.md, "Client addresses").

## [0.1.0-alpha.2] - 2026-12-10

### Added

- Organizations with tenants: tenant ID on users and volumes, per-organization
  rate limit and audit log.
- Invite users by email; add organization users by their own work address.
- S3-compatible block storage and optional Postgres metadata.
- `vaultdrive user delete` and `vaultdrive user prune`.
- Arabic UI with right-to-left layout; a minimal UI with only Drive, Docs and
  account settings.
- The sessions list names each session's app.

### Changed

- Migrations are named by the UTC time they were written instead of a
  sequence number.
- Postgres transactions lock what they touch instead of one global lock.
- Folder listings load links in batches; core event polls skip the write lock.

## [0.1.0-alpha.1] - 2026-12-10

First alpha: a self-hosted server for Proton Drive's open-source clients.

### Added

- Proton's Drive, Account and Docs web apps, built for production and served
  against the server, with sign-up, sign-in, sharing, public links and search.
- Organizations with members, roles, quotas and two-factor policy.
- Versioned schema migrations with a backup before migrating.
- Request IDs, access log, JSON logs, Prometheus metrics, health and readiness.
- Quality gates: lint, race detector, coverage floor and fuzz tests.

### Fixed

- The server no longer freezes under load; used space is a counter.

### Security

- Seven low-risk items from the security review, including email verification
  at sign-up.

[Unreleased]: https://github.com/naifqarni/vaultdrive/compare/v0.1.0-alpha.2...HEAD
[0.1.0-alpha.2]: https://github.com/naifqarni/vaultdrive/compare/v0.1.0-alpha.1...v0.1.0-alpha.2
[0.1.0-alpha.1]: https://github.com/naifqarni/vaultdrive/releases/tag/v0.1.0-alpha.1
