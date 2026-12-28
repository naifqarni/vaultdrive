# Configuration reference

Every setting vaultdrive reads, in one place. `cmd/vaultdrive/settings_test.go` fails when the
server reads a setting that is missing here, so this list is complete.

## How settings are given

The first of these that sets a value wins:

1. a command-line flag, such as `vaultdrive serve -listen 0.0.0.0:8080`;
2. an environment variable, such as `VAULTDRIVE_LISTEN=0.0.0.0:8080`;
3. a config file of `KEY=VALUE` lines with the environment variable names, passed with
   `-config FILE` or `VAULTDRIVE_CONFIG=FILE`. Blank lines, `# comments`, `export` and quotes
   around values are accepted. An unknown key is an error, so a typo does not pass silently; the keys of features taken out (`VAULTDRIVE_CHAT_*`, `VAULTDRIVE_LICENSE_*`) are ignored with a warning.

Types: *bool* is `true` or `false` (also `1`, `0`); *duration* is a Go duration such as `90s`,
`30m`, `24h`; *size* is a whole number of GiB.

## Network and addresses

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `VAULTDRIVE_APPS_DOMAIN` | | | **installer.** The domain the web apps are served under: `drive.`, `account.`, `calendar.`, `docs.`, `docs-editor.`, `docs-rts.`, `office.` and the `*-api.` hosts. Read by the web image's Caddy only. |
| `VAULTDRIVE_HOST` | | | **installer.** Host name of the single-host stack (`deploy/compose.yaml`), `drive.<domain>` in the bundle. Read by Caddy only. |
| `VAULTDRIVE_DOCS_RTS_HOST` | | | **installer.** Host of Proton Docs' real-time relay, `docs-rts.<domain>`. Read by `deploy/Caddyfile` only. |
| `VAULTDRIVE_OFFICE_SAME_ORIGIN` | | `off` | `on` serves the office editor (`web/office`) on Drive's own origin for a host that has no `office.<domain>` (Drive on an IP address, or on a name that does not start with `drive.`). Off, such a host gets no office editor. Never on a `drive.` host. The editor then shares Drive's storage, session and keys, so a bug in ONLYOFFICE could reach them: for trials on one machine only (web/office/README.md, "Security"). Read by `deploy/Caddyfile` and `deploy/proxy/Caddyfile` only. |
| `VAULTDRIVE_LANDING_HOSTS` | | `landing.localhost` | **installer.** Host names of the landing page for organizations (`web/landing`), such as the bare domain and `www`: comma-separated for the web image (`web/Caddyfile`), space-separated for `deploy/proxy`. Read by Caddy only. |
| `VAULTDRIVE_CONTACT_EMAIL` | | | Address the landing page's "Request a demo" form writes to. Empty, the form says no address is set. Read by Caddy only. |
| `VAULTDRIVE_ADMIN_HOST` | | | A host name for the admin panel in a proxy config of your own. Accepted in a config file; the server ignores it. |
| `VAULTDRIVE_PUBLIC_URL` | `-public-url` | taken from each request | **installer.** The external address, such as `https://drive.example.com`. Block upload and download URLs, public share links and invitation emails are built from it, and custom-domain DNS checks compare with it. Set it whenever a proxy is in front. Without it a request's `Host` is used only when it is loopback, `VAULTDRIVE_DOMAIN` or one of its app hosts (`drive.`, `account.`, ...), or a verified organization domain; any other host gets `VAULTDRIVE_DOMAIN`, else the address the connection came to, so a client cannot have links mailed to a host it picked. |
| `VAULTDRIVE_LISTEN` | `-listen` | `127.0.0.1:8080` (`0.0.0.0:8080` in the image) | Address the API listens on. |
| `VAULTDRIVE_DOMAIN` | `-domain` | the request's host name | **installer** (first run only). Domain of new accounts' addresses (`alice@DOMAIN`). Changing it later does not rename existing addresses. |
| `VAULTDRIVE_TRUSTED_PROXIES` | `-trusted-proxies` | `default` (`caddy`, `web` in the compose files) | Comma-separated addresses, networks or host names of the reverse proxies whose `X-Forwarded-For` names the client. `default` is loopback only; `private` stands for the private networks (10/8, 172.16/12, 192.168/16, fc00::/7) and `loopback` for 127/8 and ::1; `none` trusts no proxy. A host name, such as a proxy container's, is resolved again every 30 seconds and whenever an unknown peer appears. A list replaces the default. Rate limits, organization network allow-lists and audit logs use the client address found this way, so list only your proxies: any other listed address can name its own. The admin listener does not use this list (`VAULTDRIVE_ADMIN_TRUSTED_PROXIES`). See [deploy-behind-proxy.md](deploy-behind-proxy.md#client-addresses). |

## Storage

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `VAULTDRIVE_DATA` | `-data` | `./data` (`/data` in the image) | Directory for `blocks/` (encrypted file blocks) and the server's key files. |
| `VAULTDRIVE_DB` | `-db` | none (required) | Metadata database: a `postgres://user:password@host:5432/db?sslmode=...` URL ([storage.md](storage.md)). **installer** with `--postgres`. |
| `VAULTDRIVE_BLOCKS` | `-blocks` | `blocks/` in the data directory | Block store: a directory, or `s3://BUCKET/PREFIX?endpoint=HOST:PORT&path-style=1&insecure=1` for an S3-compatible bucket (MinIO, Ceph, AWS, R2, B2) ([storage.md](storage.md)). |
| `VAULTDRIVE_S3_ACCESS_KEY_ID` | | | S3 access key. Never put credentials in the URL. Without it the usual AWS sources (environment, shared config, instance role) are tried. |
| `VAULTDRIVE_S3_SECRET_ACCESS_KEY` | | | S3 secret key. |
| `VAULTDRIVE_BLOCKS_MIRROR` | `-blocks-mirror` | off | A second block store that keeps a copy of every block and is read when the first fails: a directory or `s3://` URL, as for `VAULTDRIVE_BLOCKS` ([storage.md](storage.md)). |
| `VAULTDRIVE_BLOCKS_MIRROR_DEGRADED_WRITES` | `-blocks-mirror-degraded-writes` | `0` | With a mirror, accept writes that only one store took while the other is down; the sync copies them later. |
| `VAULTDRIVE_BLOCKS_MIRROR_SYNC` | `-blocks-mirror-sync` | `1h` | With a mirror, how often to copy blocks that one store lacks to it; `0` turns it off. |
| `VAULTDRIVE_S3_MIRROR_ACCESS_KEY_ID` | | | S3 access key for an S3 mirror. Required: the mirror never uses the first store's credentials. |
| `VAULTDRIVE_S3_MIRROR_SECRET_ACCESS_KEY` | | | S3 secret key for an S3 mirror. |

## Accounts, plans and organizations

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `VAULTDRIVE_OIDC_ALLOW_PRIVATE` | `-oidc-allow-private` | `false` | Let organization admins set an identity provider at a private-network or local address. Providers the operator sets may always be there. |
| `VAULTDRIVE_SOURCE_URL` | `-source-url` | `https://github.com/naifqarni/vaultdrive/tree/{version}` | Where `GET /source` sends users for the source of the running version (GNU AGPL section 13). An https URL; `{version}` becomes the release, or `main` in a development build. Set it to your own repository or archive if you run a modified build. |
| `VAULTDRIVE_CALENDAR_FETCH_PRIVATE` | `-calendar-fetch-private` | `false` | Let calendars subscribed by URL be fetched from a private-network address. |
| `VAULTDRIVE_CUSTOMER_DOMAIN` | | the public host without its first label | The parent of organizations' web addresses: `acme.<it>`. Set it to make addresses such as `acme.drive.example.com`. |
| `VAULTDRIVE_TWO_FACTOR_GRACE` | `-two-factor-grace` | `336h` (14 days) | How long members an organization's two-factor requirement covers may go on without a second factor; `0` enforces it at once (someone who joins later still gets a day). An organization may set its own. |
| `VAULTDRIVE_CRYPTO_PROFILE` | `-crypto-profile` | `standard` | Post-quantum algorithms of every new key the web client makes: `standard` (Proton's ML-KEM-768 + X25519, ML-DSA-65 + Ed25519) or `cnsa` (ML-KEM-1024 + P-521, ML-DSA-87 + P-521). An organization admin can override it for their organization. See [crypto-cnsa.md](crypto-cnsa.md). |
| `VAULTDRIVE_ALLOW_SIGNUP` | `-allow-signup` | `false` | **installer** (`--signup open`). Let anyone who can reach the server create an account from a client. The [admin panel](admin.md) can override it at run time (open, invite only, closed). |
| `VAULTDRIVE_SIGNUP_QUOTA_GB` | `-signup-quota-gb` | `5` | *size.* Storage quota of an account created by sign-up. |
| `VAULTDRIVE_QUOTA_GB` | `-quota-gb` (on `user add`) | `100` | *size.* Default quota for `vaultdrive user add`. |
| `VAULTDRIVE_PLAN` | `-plan` | `bundlepro2024` | Plan every account sees. There are no payments: the apps see a paid plan with every supported feature on, so they show no upgrade prompts and accounts can enable multi-user support. `free` turns plans and organizations off. |
| `VAULTDRIVE_PLAN_MAX_MEMBERS` | `-plan-max-members` | `100` | Most users one organization may have, its admin included. |
| `VAULTDRIVE_ORG_QUOTA_GB` | `-org-quota-gb` | `10240` | *size.* Storage an organization admin can share out among the organization's users. |
| `VAULTDRIVE_MEMBER_ADDRESSES` | `-member-addresses` | `email` | How organization admins name new users: `email` (any address, such as a work address) or `domain` (a new address on `VAULTDRIVE_DOMAIN`, which also lets admins make users private). See [self-hosting.md, "Multi-user organizations"](self-hosting.md#multi-user-organizations). |
| `VAULTDRIVE_INVITED_USERS` | `-invited-users` | `private` | Users an admin invites by email: `private` (their keys stay their own; admins cannot read their files) or `managed` (the organization gets a copy of their key unless the admin made them private). |
| `VAULTDRIVE_MAX_FOLDER_CHILDREN` | `-max-folder-children` | `100000` | Most items one folder may hold. `0` keeps the default. |
| `VAULTDRIVE_MAX_FOLDER_DEPTH` | `-max-folder-depth` | `100` | Deepest a file or folder may be nested. `0` keeps the default. |
| `VAULTDRIVE_MAX_LINKS` | `-max-links` | `1000000` | Most files and folders (trash and unfinished uploads included) one account may have. |
| `VAULTDRIVE_PASSWORD` | | | The password `vaultdrive user add` sets. When unset it is read from standard input. Environment only, never a config file. |

## Sessions and abuse limits

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `VAULTDRIVE_SESSION_MAX_AGE` | `-session-max-age` | `4320h` (180 days) | *duration.* A session ends this long after sign-in, however often it is refreshed. Many organizations choose `720h` (30 days) or less. |
| `VAULTDRIVE_ORG_SESSION_MAX_AGE` | `-org-session-max-age` | `24h` | *duration.* How long an organization's members stay signed in, from sign-in, until the organization's administrator sets their own rule ([org-sessions.md](org-sessions.md)). Never past `VAULTDRIVE_SESSION_MAX_AGE`. Negative (`-1s`) leaves the server's limit. Accounts outside an organization are not affected. |
| `VAULTDRIVE_ORG_SESSION_IDLE_TIMEOUT` | `-org-session-idle-timeout` | `1h` | *duration.* An organization member's session ends after this long without a request, until the administrator sets their own rule. An open web app counts as use. Negative (`-1s`) leaves the server's 90 days. |
| `VAULTDRIVE_ORG_ADMIN_SESSION_MAX_AGE` | `-org-admin-session-max-age` | `12h` | *duration.* An organization administrator's session ends this long after sign-in, until the organization sets its own rule for administrators. Never longer than the members' rule. Negative (`-1s`) leaves the members' rule ([org-sessions.md](org-sessions.md)). |
| `VAULTDRIVE_ORG_ADMIN_SESSION_IDLE_TIMEOUT` | `-org-admin-session-idle-timeout` | `15m` | *duration.* An organization administrator's session ends after this long without a request. Never longer than the members' rule. Negative (`-1s`) leaves the members' rule. |
| `VAULTDRIVE_SESSION_RECOVERY_DELAY` | `-session-recovery-delay` | `72h` | *duration.* How long a signed-in session that started account recovery waits before it may set a new password. |
| `VAULTDRIVE_RATE_LIMIT` | `-rate-limit` | `120` | Requests per minute one client address may send to routes that need no session (sign-in, sign-up, public links, session forks). `-1` turns it off. |
| `VAULTDRIVE_SHARED_ADDRESSES` | `-shared-addresses` | empty | Addresses that many people share, as `ADDRESS=PEOPLE` or `NETWORK=PEOPLE`, comma-separated: an office's NAT or a VPN's exit, e.g. `203.0.113.7=400`. Each such address gets that many people's allowance of `VAULTDRIVE_RATE_LIMIT` and of failed sign-ins (30 per 15 minutes per person); limits per account stay as they are. An IPv6 entry covers at least the /64 it is in, as clients are counted by /64. The address is the client address found through `VAULTDRIVE_TRUSTED_PROXIES`, so set that first: an entry is never matched if the server sees the proxy's address, and any address trusted there (all private networks with `private`) can claim a listed address by sending `X-Forwarded-For`. Without it, an office of a few hundred people signing in at nine from one address is refused (docs/performance.md, "Many people behind one address"). |
| `VAULTDRIVE_SESSION_RATE_LIMIT` | `-session-rate-limit` | `1200` | Requests per minute one signed-in session may send. `-1` turns it off. |
| `VAULTDRIVE_TENANT_RATE_LIMIT` | `-tenant-rate-limit` | `30000` | Requests per minute all sessions of one organization may send to this server. `-1` turns it off. |

## Background work and retention

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `VAULTDRIVE_EVENT_RETENTION` | `-event-retention` | the server's default | How long sync events are kept; clients further behind reload everything. Negative keeps them forever ([retention.md](retention.md)). |
| `VAULTDRIVE_DRAFT_TTL` | `-draft-ttl` | `3h` | *duration.* Delete an unfinished upload after this long without block activity. |
| `VAULTDRIVE_GC_INTERVAL` | `-gc-interval` | `10m` | *duration.* How often abandoned drafts and orphan blocks are cleaned up and retention is applied. `0` turns it off. |
| `VAULTDRIVE_KT_EPOCH_INTERVAL` | `-kt-epoch-interval` | `8h` | *duration.* How often a key transparency epoch starts (docs/key-transparency.md). `0` turns epochs off. |
| `VAULTDRIVE_KT_DOMAIN` | `-kt-domain` | | Domain under which each key transparency epoch gets a publicly trusted certificate over ACME HTTP-01, such as `kt.example.com` (at most 40 characters). Its names need a wildcard DNS record (`*.kt.example.com`) that reaches this server on port 80. Without it, epochs get no certificate and clients cannot verify them (docs/key-transparency.md). |
| `VAULTDRIVE_KT_CLIENTS` | `-kt-clients` | `log` with a KT domain, else `off` | What the web clients do with key transparency: `off`; `log`, they verify the keys they use against the log and record failures; `warn`, they also warn the user, best turned on after a while in `log` with no failures. Needs `VAULTDRIVE_KT_DOMAIN`, and a web build with the key transparency patch (docs/key-transparency.md). |
| `VAULTDRIVE_KT_CT_LOG_LIST_URL` | `-kt-ct-log-list-url` | Google's (`https://www.gstatic.com/ct/log_list/v3/`) | Where the server gets the Certificate Transparency log list (`log_list.json` and `log_list.sig`) it serves to the web clients, every 12 hours, while `VAULTDRIVE_KT_CLIENTS` is not `off`. The clients turn key transparency off 70 days after the list they use was made, so this keeps a deployed build verifying. A mirror's directory (plain HTTP is fine: Google's signature is checked, here and in the browser), or `off` on a server that cannot reach it, which then needs `vaultdrive kt ct-log-list import` at least monthly (docs/key-transparency.md, "The CT log list"). |
| `VAULTDRIVE_KT_ACME_ISSUER` | `-kt-acme-issuer` | `letsencrypt` | Certificate authority of the epoch certificates: `letsencrypt` or `zerossl`, the two the clients accept. |
| `VAULTDRIVE_KT_ACME_DIRECTORY` | `-kt-acme-directory` | the issuer's | ACME directory URL (https), for example Let's Encrypt's staging directory while testing. |
| `VAULTDRIVE_KT_ACME_EMAIL` | `-kt-acme-email` | | Contact address of the ACME account. |
| `VAULTDRIVE_KT_ACME_EAB_KID` | `-kt-acme-eab-kid` | | External account binding key ID, which ZeroSSL needs. |
| `VAULTDRIVE_KT_ACME_EAB_HMAC` | | | External account binding HMAC key (base64url), which ZeroSSL needs. Read from the environment only, so it does not show in the process list. |
| `VAULTDRIVE_AUDIT_RETENTION` | `-audit-retention` | `8760h` (1 year) | *duration.* Keep audit events (the admin panel's Audit log) this long. Negative keeps them forever. Applied by the clean-up run. |
| `VAULTDRIVE_AUDIT_SIGNING_KEY` | `-audit-signing-key` | `DATA/audit-signing.key`, made on first start | PEM Ed25519 key that signs each organization's audit log. Keep it off the database host and out of database backups, and carry it to a restored server ([audit-integrity.md](audit-integrity.md)). |
| `VAULTDRIVE_SECRETS_KEY` | | `DATA/secrets.key`, made on first start | The key that seals the server's secrets in the database (its own keys, TOTP seeds, identity provider client secrets): base64 32-byte keys, comma-separated, the one in use first and older ones after it. `vaultdrive secrets new-key` makes one. Set it to keep the key in a secret manager rather than a file; a mounted file (`VAULTDRIVE_SECRETS_KEY_FILE`) is better where you can, since environment variables show in `docker inspect` and `/proc`. Never in a backup: a config file copied into a backup has this line left out ([backup-restore.md](backup-restore.md), [security/cryptography.md](security/cryptography.md)). |
| `VAULTDRIVE_SECRETS_KEY_FILE` | | `DATA/secrets.key` | Another place for the secrets key file, such as a mounted secret. A named file that is missing stops the server. Servers sharing one database must share the key. |
| `VAULTDRIVE_AUDIT_TRUSTED_KEYS` | `-audit-trusted-keys` | none | More base64 public keys whose audit signatures still verify, such as the key before a rotation. |
| `VAULTDRIVE_AUDIT_ACCEPT_NEW_KEY` | `-audit-accept-new-key` | `false` | Make a new signing key although the database holds logs signed by another one. Without it such a server refuses to start. Environment or flag only, for one start: a config file may not set it. |
| `VAULTDRIVE_AUDIT_ADOPT` | `-audit-adopt` | `false` | Adopt audit logs whose start is not signed (retention from before signing) after this server already adopted once, for a database restored from before the upgrade. Environment or flag only, for one start: a config file may not set it. |
| `VAULTDRIVE_AUDIT_ACCEPT_ROLLBACK` | none | none | `TENANT:SEQ:HASH12`, as the server's log names it: accept that an organization's audit log went back to an older state after a restore or crash. The acceptance is recorded in the log. |
| `VAULTDRIVE_AUDIT_CHECKPOINT_INTERVAL` | `-audit-checkpoint-interval` | `1h` | *duration.* How often each organization's signed audit head is kept as a checkpoint. |
| `VAULTDRIVE_ACTIVITY_RETENTION` | `-activity-retention` | `8760h` | *duration.* Keep Drive's Activity entries this long. Negative keeps them forever. |

## Email

Without `VAULTDRIVE_SMTP_HOST` no mail is sent: sharing still works, but nobody is notified,
email invitations and sign-up email codes are unavailable. Check the settings with
`vaultdrive mail-test -to you@example.com` (`docker compose exec vaultdrive vaultdrive mail-test ...`).

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `VAULTDRIVE_SMTP_HOST` | | | SMTP server (a relay inside your network is fine). Failed deliveries are retried for about nine hours. |
| `VAULTDRIVE_SMTP_PORT` | | `587` | SMTP port. |
| `VAULTDRIVE_SMTP_SECURITY` | | `starttls` (`tls` on port 465) | `starttls`, `tls` or `none`. |
| `VAULTDRIVE_SMTP_USERNAME` | | | SMTP sign-in. |
| `VAULTDRIVE_SMTP_PASSWORD` | | | SMTP password. |
| `VAULTDRIVE_SMTP_FROM` | | | Sender, such as `Drive <noreply@example.com>`. Required with a host. Use an address on a domain whose SPF, DKIM and DMARC records allow the SMTP server (below). |
| `VAULTDRIVE_SMTP_REPLY_TO` | | | Where replies to the server's emails go, such as `IT help desk <help@example.com>`. Without it replies go to the From address. |
| `VAULTDRIVE_MAIL_LANGUAGE` | | `en` | `en` or `ar`: the language of emails to people whose own choice is not known. Someone with an account gets emails in the language they chose in the Account app; someone without one, in the language of whoever shared with or invited them, when that person chose one. Arabic emails are laid out right to left. |
| `VAULTDRIVE_BRAND_NAME` | | `FSS` | Product name used in emails. |
| `VAULTDRIVE_EMAIL_PASSWORD_RESET` | `-email-password-reset` | `false` | *bool.* Offer password reset by email (needs mail). A person who turns on "Allow recovery by email" (with their password, and second factor if they have one) can then reset a forgotten password with a code sent to their verified recovery email. The reset gets them back in, but their files from before stay locked until they unlock them with their old password, a recovery file or a device backup; the recovery phrase keeps them without that step. In an organization it stays off for members until the Owner turns it on (`PasswordResetByCodeDisabled`). Off by default for now: a person without a second factor could opt in, and then their recovery mailbox alone would be a way into the account. Never offered to accounts that sign in through single sign-on, that an organization manages, or that administer an organization. The second factor stays on. |

Every email carries a `Message-ID` on the From address's domain, `Auto-Submitted: auto-generated`
(so out-of-office replies are not sent back), and is quoted-printable, so any relay takes it.
Activity digests, the only emails people sign up for, carry `List-Unsubscribe` pointing to the
Activity page where they are turned off. Links in emails are built from `VAULTDRIVE_PUBLIC_URL`
(or an organization's own verified address). Without it, an email sent while answering a request
takes its links from the request's host name, which the client chooses: set it on any server that
sends email. Direction controls (U+202A to U+202E, U+2066 to U+2069) are taken out of every
email, so a name someone chose cannot make an address read as another.

### Delivery: SPF, DKIM and DMARC

Mail from a domain without these records goes to spam or is refused (Gmail and Microsoft 365
refuse unauthenticated bulk mail). For the domain of `VAULTDRIVE_SMTP_FROM`, say `example.com`:

| Record | Name | Value (example) | Why |
|---|---|---|---|
| SPF (TXT) | `example.com` | `v=spf1 include:<your provider's SPF domain> -all` | says which servers may send for the domain; with your own relay, `v=spf1 ip4:<its address> -all` |
| DKIM (TXT or CNAME) | `<selector>._domainkey.example.com` | the public key your provider or relay gives you | signs each message so it cannot be altered or forged |
| DMARC (TXT) | `_dmarc.example.com` | `v=DMARC1; p=quarantine; rua=mailto:dmarc@example.com` | tells receivers to reject mail that fails SPF and DKIM, and sends you reports; start with `p=none` for a week, read the reports, then tighten |
| PTR | the relay's IP address | the relay's host name | receivers check that the sending address resolves back to a name |

The server signs nothing itself: DKIM signing is done by the SMTP provider or relay
(Microsoft 365, Google Workspace, Amazon SES, Postfix with OpenDKIM). A government or company
network usually has a relay already; ask its mail team to allow the server's address and to sign
for the From domain. Check a setup by sending `vaultdrive mail-test -to` to a Gmail address and
opening "Show original": SPF, DKIM and DMARC must all say `PASS`.

Calendar invitations to people outside the server are sent with the user's own address as From.
For those to pass DMARC, the relay must be allowed to send for the users' address domain too
(the organization's domain), or invitations to outside guests may land in spam.

## Text messages

Without `VAULTDRIVE_SMS_PROVIDER` no text message is sent: people can't verify a recovery phone,
and password reset by text message is off. With a provider, people can add and verify a recovery
phone in Settings, under Recovery; with `VAULTDRIVE_SMS_PASSWORD_RESET` too, those who turn on
"Allow recovery by phone" can reset a forgotten password with a code sent to it. Codes go only to a
number the owner stored with their password and verified, never to a number typed on the sign-in
page. The server never logs a message's text, nor a whole phone number. A send times out after 10
seconds.

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `VAULTDRIVE_SMS_PROVIDER` | | none | `twilio` or `webhook`. Unset: no text messages. A provider's setting without it stops the server, so that a typo doesn't leave it off. |
| `VAULTDRIVE_SMS_TWILIO_ACCOUNT_SID` | | | With `twilio`: the account SID. |
| `VAULTDRIVE_SMS_TWILIO_AUTH_TOKEN` | | | With `twilio`: the auth token (or an API key's secret). |
| `VAULTDRIVE_SMS_TWILIO_FROM` | | | With `twilio`: the sender number, in `+E.164` form. Give this or the messaging service, not both. |
| `VAULTDRIVE_SMS_TWILIO_MESSAGING_SERVICE_SID` | | | With `twilio`: a messaging service to send through, instead of a number. |
| `VAULTDRIVE_SMS_WEBHOOK_URL` | | | With `webhook`: an `https` URL (`http` only to a loopback address, for a local relay) that gets each message as `POST` with the JSON body `{"to":"+966501234567","text":"..."}`, for a local provider. Any `2xx` answer is a success. |
| `VAULTDRIVE_SMS_WEBHOOK_SECRET` | | none | With `webhook`: the requests then carry `X-Vaultdrive-Timestamp` (Unix seconds) and `X-Vaultdrive-Signature: sha256=` followed by the hex HMAC-SHA256, under this secret, of the timestamp, a `.` and the body. Check it, and refuse timestamps more than a few minutes old. |
| `VAULTDRIVE_SMS_PASSWORD_RESET` | `-sms-password-reset` | `false` | *bool.* Offer password reset by text message (needs a provider). Works as the reset by email: the same limits, the same answer for every username, never for accounts that sign in through single sign-on, that an organization manages, that administer an organization, or that are closed, suspended or disabled. Every device is signed out, the second factor stays on, the files from before stay locked, and the recovery email (if verified) and the phone are told. In an organization it stays off for members until the Owner turns it on (`PasswordResetByCodeDisabled`). Without a second factor, the phone alone is a way into the account. |
| `VAULTDRIVE_SMS_MAX_PER_HOUR` | | `100` | Most text messages the whole server sends in an hour, against SMS pumping (people making the server send paid messages to numbers they profit from). Reset codes and phone verification codes each get this many. Codes are also limited per account, per client address and per number (across accounts), and a verification code is only sent while SMS reset is on. |
| `VAULTDRIVE_SMS_ALLOWED_COUNTRIES` | | all | Comma-separated ISO country codes (`SA,AE`) or calling codes (`+966`): the only countries text messages go to, and recovery phones may be in. Countries that share a calling code (`+1`: the US, Canada and the Caribbean; `+7`) can't be told apart. |

## Operations

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `VAULTDRIVE_BACKUP_DIR` | `-backup-dir` | off | Backup set that scheduled backups go into, ideally on another disk ([backup-restore.md](backup-restore.md)). |
| `VAULTDRIVE_BACKUP_INTERVAL` | `-backup-interval` | `24h` | With a backup set: time between backups. |
| `VAULTDRIVE_BACKUP_KEEP` | `-backup-keep` | `7` | With a backup set: newest backups to keep. |
| `VAULTDRIVE_BACKUP_KEEP_WEEKLY` | `-backup-keep-weekly` | `4` | With a backup set: also keep the newest backup of this many earlier weeks, `-1` for none. |
| `VAULTDRIVE_LOG_FORMAT` | `-log-format` | `text` | `text` or `json` (**installer** sets `json`, for log collectors). Logs go to standard error. |
| `VAULTDRIVE_ACCESS_LOG` | `-access-log` | `false` | Log one line per request. |
| `VAULTDRIVE_METRICS_ADDR` | `-metrics-addr` | off | Serve Prometheus metrics, `/stats`, `/errors` and the Alertmanager webhook `/alerts` on this address. Keep it on a private network ([monitoring.md](monitoring.md)). The bundle sets `0.0.0.0:9090`, reachable on the compose network only. |
| `VAULTDRIVE_ALERT_EMAIL` | | | Who gets alert emails (sent with the SMTP settings). |
| `VAULTDRIVE_ALERT_TOKEN` | | | **installer** (generated). Bearer token Alertmanager must send to `/alerts`. |
| `VAULTDRIVE_ADMIN_ADDR` | `-admin-addr` | off | Serve the operator's [admin panel](admin.md) on this address. Never on the public listener. Use `127.0.0.1:8081`; a warning is logged when it covers every interface. `compose.admin.yaml` binds it to vaultdrive's address in a Docker network of its own and publishes it on `127.0.0.1` only. |
| `VAULTDRIVE_ADMIN_TRUSTED_PROXIES` | `-admin-trusted-proxies` | none | Comma-separated addresses or networks (`loopback`, `private` as above; no host names) of a reverse proxy in front of the admin listener whose `X-Forwarded-For` it believes, for the operator log and its sign-in limits. By default it believes none, not even `VAULTDRIVE_TRUSTED_PROXIES`, and records the peer's address: with the bundle's published port that is the Docker network's gateway. |
| `VAULTDRIVE_ADMIN_PASSWORD_ONLY` | `-admin-password-only` | `false` | Development servers only: operators set up and sign in to the admin panel with a password alone, without an authenticator code. The server warns at start and the panel says so on every page. Turned off again, sessions and API tokens signed in without a code stop working, and an operator set up without an authenticator must be reset. Never turn it on for a server with real users. See [admin.md](admin.md#operators). |
| `VAULTDRIVE_KEYCLOAK_URL`, `VAULTDRIVE_KEYCLOAK_CLIENT_ID`, `VAULTDRIVE_KEYCLOAK_CLIENT_SECRET` | | | Our own single sign-on service for hosted customers: the Keycloak where the admin panel makes one realm per organization, and a master-realm service account (client credentials, Keycloak's `admin` role) to do it with. All three are needed; unset, the panel offers no realms. Environment or config file only ([admin.md, "Our single sign-on"](admin.md#our-single-sign-on)). |
| `VAULTDRIVE_KEYCLOAK_PUBLIC_URL` | | `VAULTDRIVE_KEYCLOAK_URL` | The https address browsers and issuers use, when the server reaches Keycloak at another one (such as `http://keycloak:8080` in the same Docker network). |
| `VAULTDRIVE_KEYCLOAK_LOGIN_THEME` | | | Login theme given to each new realm. |
| `VAULTDRIVE_CONFIG` | `-config` | | Path of a config file as described above. Environment or flag only. |

## Moving from Nextcloud

See [nextcloud-migration.md](nextcloud-migration.md).

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `VAULTDRIVE_NEXTCLOUD_URL` | `-nextcloud-url` | | Pre-fills the Nextcloud address in "Move from old cloud". |
| `VAULTDRIVE_NEXTCLOUD_UPSTREAMS` | `-nextcloud-upstreams` | | `host=URL` pairs: a Nextcloud host people type, and where the server reaches it instead. |
| `VAULTDRIVE_NEXTCLOUD_ALLOW_PRIVATE` | `-nextcloud-allow-private` | `false` | Let a typed-in Nextcloud address be on a private network. |
| `VAULTDRIVE_NEXTCLOUD_DEMO_LOGIN` | | | With the password below: a throwaway Nextcloud account shown on the welcome screen. Demo servers only. |
| `VAULTDRIVE_NEXTCLOUD_DEMO_PASSWORD` | | | That account's password. |

## Web image

The web image's Caddy reads `VAULTDRIVE_UPSTREAM` (the server's address, default
`vaultdrive:8080`) and `VAULTDRIVE_SCHEME` (`https`, or `http` behind an ingress).
