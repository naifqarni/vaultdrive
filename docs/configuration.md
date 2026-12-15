# Configuration reference

Every setting vaultdrive reads, in one place. `cmd/vaultdrive/settings_test.go` fails when the
server reads a setting that is missing here, so this list is complete.

## How settings are given

The first of these that sets a value wins:

1. a command-line flag, such as `vaultdrive serve -listen 0.0.0.0:8080`;
2. an environment variable, such as `VAULTDRIVE_LISTEN=0.0.0.0:8080`;
3. a config file of `KEY=VALUE` lines with the environment variable names, passed with
   `-config FILE` or `VAULTDRIVE_CONFIG=FILE`. Blank lines, `# comments`, `export` and quotes
   around values are accepted. An unknown key is an error, so a typo does not pass silently.

With the on-premises bundle ([install.md](install.md)) the settings live in
`vaultdrive.env` in the install folder, which Docker Compose passes to the server container.
`install.sh` writes the keys marked **installer** below and keeps every other line you add.
After editing the file, apply it with `docker compose up -d` (or `./install.sh` again).

Types: *bool* is `true` or `false` (also `1`, `0`); *duration* is a Go duration such as `90s`,
`30m`, `24h`; *size* is a whole number of GiB.

## Network and addresses

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `VAULTDRIVE_APPS_DOMAIN` | | | **installer.** The domain the web apps are served under: `drive.`, `account.`, `calendar.`, `docs.`, `docs-editor.`, `docs-rts.`, `office.` and the `*-api.` hosts. Read by the web image's Caddy only. |
| `VAULTDRIVE_HOST` | | | **installer.** Host name of the single-host stack (`deploy/compose.yaml`), `drive.<domain>` in the bundle. Read by Caddy only. |
| `VAULTDRIVE_DOCS_RTS_HOST` | | | **installer.** Host of Proton Docs' real-time relay, `docs-rts.<domain>`. Read by `deploy/Caddyfile` only. |
| `VAULTDRIVE_LANDING_HOSTS` | | `landing.localhost` | **installer.** Host names of the landing page for organizations (`web/landing`), such as the bare domain and `www`: comma-separated for the web image (`web/Caddyfile`), space-separated for `deploy/proxy`. Read by Caddy only. |
| `VAULTDRIVE_CONTACT_EMAIL` | | | Address the landing page's "Request a demo" form writes to. Empty, the form says no address is set. Read by Caddy only. |
| `VAULTDRIVE_ADMIN_HOST` | | | A host name for the admin panel in a proxy config of your own. Accepted in a config file; the server ignores it. |
| `VAULTDRIVE_PUBLIC_URL` | `-public-url` | taken from each request | **installer.** The external address, such as `https://drive.example.com`. Block upload and download URLs, public share links and invitation emails are built from it, and custom-domain DNS checks compare with it. Set it whenever a proxy is in front. |
| `VAULTDRIVE_LISTEN` | `-listen` | `127.0.0.1:8080` (`0.0.0.0:8080` in the image) | Address the API listens on. |
| `VAULTDRIVE_DOMAIN` | `-domain` | the request's host name | **installer** (first run only). Domain of new accounts' addresses (`alice@DOMAIN`). Changing it later does not rename existing addresses. |
| `VAULTDRIVE_TRUSTED_PROXIES` | `-trusted-proxies` | `default` | Comma-separated addresses or networks of reverse proxies whose `X-Forwarded-For` names the client. `default` is loopback and the private networks (covers Caddy in compose and most ingress controllers), `none` trusts no proxy. Rate limits and audit logs use the client address found this way. |

## Storage

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `VAULTDRIVE_DATA` | `-data` | `./data` (`/data` in the image) | Directory for `drive.db` (SQLite) and `blocks/` (encrypted file blocks). |
| `VAULTDRIVE_DB` | `-db` | SQLite in the data directory | Metadata database: a `postgres://user:password@host:5432/db?sslmode=...` URL for PostgreSQL ([storage.md](storage.md)). **installer** with `--postgres`. |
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
| `VAULTDRIVE_CALENDAR_FETCH_PRIVATE` | `-calendar-fetch-private` | `false` | Let calendars subscribed by URL be fetched from a private-network address. |
| `VAULTDRIVE_CUSTOMER_DOMAIN` | | the public host without its first label | The parent of organizations' web addresses: `acme.<it>`. Set it to make addresses such as `acme.drive.example.com`. |
| `VAULTDRIVE_TWO_FACTOR_GRACE` | `-two-factor-grace` | `336h` (14 days) | How long members an organization's two-factor requirement covers may go on without a second factor; `0` enforces it at once (someone who joins later still gets a day). An organization may set its own. |
| `VAULTDRIVE_LICENSE_PUBLIC_KEY` | `-license-public-key` | licensing off | Comma-separated Ed25519 keys (`ed25519:BASE64`) license files must be signed with; ignored by builds that carry the vendor's key ([licensing.md](licensing.md)). |
| `VAULTDRIVE_LICENSE_FILE` | `-license-file` | | License file installed at start-up, unless a license issued later is installed ([licensing.md](licensing.md)). |
| `VAULTDRIVE_CHAT_SECRET` | | | Secret that signs the short-lived tokens signing a Drive user in to Chat (`deploy/chat`). Unset, Chat sign-in is off. |
| `VAULTDRIVE_CHAT_URL` | `-chat-url` | | Where vaultdrive Chat runs, such as `https://chat.example.com` (https, or http on localhost only; no path). Drive links to Conversations there, and its chat connector (`/chat-connect`) answers this origin only. Unset, Drive shows no Conversations link and the connector answers nobody. See [chat.md](chat.md). |
| `VAULTDRIVE_CRYPTO_PROFILE` | `-crypto-profile` | `standard` | Post-quantum algorithms of every new key the web client makes: `standard` (Proton's ML-KEM-768 + X25519, ML-DSA-65 + Ed25519) or `cnsa` (ML-KEM-1024 + P-521, ML-DSA-87 + P-521). An organization admin can override it for their organization. See [crypto-cnsa.md](crypto-cnsa.md). |
| `VAULTDRIVE_CHAT_ADMIN_URL`, `VAULTDRIVE_CHAT_ADMIN_TOKEN`, `VAULTDRIVE_CHAT_SERVER_NAME` | | | Keep each organization's people and rooms on the chat server: Synapse's address from the Drive server, its admin bot's token and its server_name ([docs/chat.md](chat.md)). |
| `VAULTDRIVE_CHAT_COMPANY_SSO` | | | `1` when the chat server lets people in with company SSO (Keycloak) too: chat accounts with no Drive account are then left unlocked ([docs/chat.md](chat.md)). |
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
| `VAULTDRIVE_SESSION_RECOVERY_DELAY` | `-session-recovery-delay` | `72h` | *duration.* How long a signed-in session that started account recovery waits before it may set a new password. |
| `VAULTDRIVE_RATE_LIMIT` | `-rate-limit` | `120` | Requests per minute one client address may send to routes that need no session (sign-in, sign-up, public links, session forks). `-1` turns it off. |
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
| `VAULTDRIVE_KT_ACME_ISSUER` | `-kt-acme-issuer` | `letsencrypt` | Certificate authority of the epoch certificates: `letsencrypt` or `zerossl`, the two the clients accept. |
| `VAULTDRIVE_KT_ACME_DIRECTORY` | `-kt-acme-directory` | the issuer's | ACME directory URL (https), for example Let's Encrypt's staging directory while testing. |
| `VAULTDRIVE_KT_ACME_EMAIL` | `-kt-acme-email` | | Contact address of the ACME account. |
| `VAULTDRIVE_KT_ACME_EAB_KID` | `-kt-acme-eab-kid` | | External account binding key ID, which ZeroSSL needs. |
| `VAULTDRIVE_KT_ACME_EAB_HMAC` | | | External account binding HMAC key (base64url), which ZeroSSL needs. Read from the environment only, so it does not show in the process list. |
| `VAULTDRIVE_AUDIT_RETENTION` | `-audit-retention` | `8760h` (1 year) | *duration.* Keep audit events (the admin panel's Audit log) this long. Negative keeps them forever. Applied by the clean-up run. |
| `VAULTDRIVE_AUDIT_SIGNING_KEY` | `-audit-signing-key` | `DATA/audit-signing.key`, made on first start | PEM Ed25519 key that signs each organization's audit log. Keep it off the database host and out of database backups, and carry it to a restored server ([audit-integrity.md](audit-integrity.md)). |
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
| `VAULTDRIVE_SMTP_FROM` | | | Sender, such as `Drive <noreply@example.com>`. Required with a host. |
| `VAULTDRIVE_BRAND_NAME` | | `vaultdrive` | Product name used in emails. |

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
| `VAULTDRIVE_ADMIN_ADDR` | `-admin-addr` | off | Serve the operator's [admin panel](admin.md) on this address. Never on the public listener. The bundle sets `0.0.0.0:8081`, published on `127.0.0.1` only. |
| `VAULTDRIVE_ADMIN_TOKEN` | | | **installer** (generated). The admin panel's sign-in token, at least 24 characters. `./vaultdrivectl admin-token` prints it. |
| `VAULTDRIVE_KEYCLOAK_URL`, `VAULTDRIVE_KEYCLOAK_CLIENT_ID`, `VAULTDRIVE_KEYCLOAK_CLIENT_SECRET` | | | Our own single sign-on service for hosted customers: the Keycloak where the admin panel makes one realm per organization, and a master-realm service account (client credentials, Keycloak's `admin` role) to do it with. All three are needed; unset, the panel offers no realms. Environment or config file only ([admin.md, "Our single sign-on"](admin.md#our-single-sign-on)). |
| `VAULTDRIVE_KEYCLOAK_PUBLIC_URL` | | `VAULTDRIVE_KEYCLOAK_URL` | The https address browsers and issuers use, when the server reaches Keycloak at another one (such as `http://keycloak:8080` in the same Docker network). |
| `VAULTDRIVE_KEYCLOAK_LOGIN_THEME` | | | Login theme given to each new realm. |
| `VAULTDRIVE_CONFIG` | `-config` | | Path of a config file as described above. Environment or flag only. |

## Moving from Nextcloud

See [nextcloud-migration.md](nextcloud-migration.md).

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `VAULTDRIVE_NEXTCLOUD_URL` | `-nextcloud-url` | | Pre-fills the Nextcloud address in "Move from old drive". |
| `VAULTDRIVE_NEXTCLOUD_UPSTREAMS` | `-nextcloud-upstreams` | | `host=URL` pairs: a Nextcloud host people type, and where the server reaches it instead. |
| `VAULTDRIVE_NEXTCLOUD_ALLOW_PRIVATE` | `-nextcloud-allow-private` | `false` | Let a typed-in Nextcloud address be on a private network. |
| `VAULTDRIVE_NEXTCLOUD_DEMO_LOGIN` | | | With the password below: a throwaway Nextcloud account shown on the welcome screen. Demo servers only. |
| `VAULTDRIVE_NEXTCLOUD_DEMO_PASSWORD` | | | That account's password. |

## Bundle variables (`.env`)

`install.sh` also writes `.env` next to `compose.yaml`. Docker Compose reads it to fill in
`compose.yaml`; the server never sees it. Change these with `install.sh` options rather than
by hand.

| Variable | Option | Meaning |
|---|---|---|
| `VAULTDRIVE_REGISTRY`, `VAULTDRIVE_VERSION` | `--registry`, `--version` | Where the images come from and their tag. |
| `VAULTDRIVE_IMAGE`, `VAULTDRIVE_WEB_IMAGE`, `VAULTDRIVE_POSTGRES_IMAGE` | | The full image names, made from the two above. |
| `VAULTDRIVE_TLS`, `VAULTDRIVE_ACME_CA` | `--tls`, `--acme-ca` | The certificate mode; the policy itself is in `tls.d/tls.caddy`. |
| `VAULTDRIVE_HTTP_PORT`, `VAULTDRIVE_HTTPS_PORT` | `--http-port`, `--https-port` | Published ports. |
| `VAULTDRIVE_ADMIN_PORT` | | Loopback port of the admin panel (default 8081). |
| `COMPOSE_PROFILES` | `--postgres` | `postgres` runs the bundled PostgreSQL. |

The web image's Caddy also reads `VAULTDRIVE_UPSTREAM` (the server's address, default
`vaultdrive:8080`) and `VAULTDRIVE_SCHEME` (`https`, or `http` behind a Kubernetes ingress);
the Helm chart sets both.
