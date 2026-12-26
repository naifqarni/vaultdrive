# Monitoring

vaultdrive exports what an operator needs to know on a private
**operations listener**, and `deploy/monitoring` runs a small stack that
scrapes it, draws it and sends alerts by email.

```
vaultdrive :9090  ──scrape──>  Prometheus  ──rules──>  Alertmanager ──webhook──> vaultdrive /alerts ──SMTP──> you
 (private network)                 │
                                   └──────────────>  Grafana (dashboard, behind its own sign-in)
node exporter (host CPU, memory, disk) ──scrape──┘
```

## The operations listener

Set `VAULTDRIVE_METRICS_ADDR` (flag `-metrics-addr`), for example
`127.0.0.1:9090`, or `0.0.0.0:9090` inside a container on a private Docker
network. Never publish it: it has no sign-in.

| Route | What it answers |
|---|---|
| `GET /metrics` | Prometheus text format |
| `GET /stats` | the totals below as JSON, for the admin panel and scripts |
| `GET /errors` | the last 100 internal errors and panics: time, route pattern, request ID and error text |
| `GET /healthz` | `ok` while the process runs |
| `POST /alerts` | Alertmanager's webhook; emails the alerts to `VAULTDRIVE_ALERT_EMAIL` |

`/alerts` sends with the server's own SMTP settings (`VAULTDRIVE_SMTP_*`), so
alerts need no second mail account. Set `VAULTDRIVE_ALERT_TOKEN` and give
Alertmanager the same token (`deploy/monitoring/alert-token`): requests
without it are refused. Without a recipient or SMTP, alerts are only logged.

Inside the server, the admin panel can call `Server.Stats(ctx)` and
`Server.RecentErrors()` for the same data.

### What is never in the metrics

Metrics carry no user data. Requests are labelled by route pattern
(`GET /drive/shares/{shareID}`), never by path, so no file, share, user or
public-link ID appears. Totals are sums over the whole server. The `/errors`
list holds the server's error text, which can name a table or a block ID but
no user's name, address or content (which the server never sees in the clear
anyway).

## Metrics

| Metric | Labels | Meaning |
|---|---|---|
| `vaultdrive_http_requests_total` | route, status, code | requests by route pattern, status class (2xx…5xx) and API result code |
| `vaultdrive_http_request_duration_seconds` | route | time to answer (histogram) |
| `vaultdrive_http_request_bytes_total` | route | request body bytes read; block uploads are `POST /storage/blocks/{blockID}` |
| `vaultdrive_http_response_bytes_total` | route | response body bytes written; block downloads are `GET /storage/blocks/{blockID}` |
| `vaultdrive_http_in_flight` | | requests being served |
| `vaultdrive_internal_errors_total` | route | requests answered with an internal error |
| `vaultdrive_http_panics_total` | route | handler panics recovered |
| `vaultdrive_rate_limited_total` | limit | requests refused by a rate limit |
| `vaultdrive_auth_logins_total` | result | sign-ins: ok, wrong, limited |
| `vaultdrive_auth_refreshes_total` | result | session refreshes: ok, invalid, expired |
| `vaultdrive_sessions_ended_total` | reason | signout, revoked, expired, other |
| `vaultdrive_users`, `vaultdrive_organizations` | | accounts and organizations |
| `vaultdrive_sessions`, `vaultdrive_sessions_active` | | signed-in sessions; those whose access token is still valid (seen recently) |
| `vaultdrive_volumes`, `vaultdrive_files`, `vaultdrive_public_links` | | volumes, files, public links |
| `vaultdrive_storage_used_bytes` | | encrypted bytes stored for all users |
| `vaultdrive_storage_quota_bytes` | | the sum of all quotas: storage promised |
| `vaultdrive_data_disk_free_bytes`, `vaultdrive_data_disk_size_bytes` | | the file system of the data directory |
| `vaultdrive_stats_up` | | 1 when the totals query worked, 0 when the database fails |
| `vaultdrive_db_open_connections`, `vaultdrive_db_in_use_connections`, `vaultdrive_db_wait_seconds_total`, `vaultdrive_db_tx_retries_total` | | database pool |
| `vaultdrive_database_size_bytes` | | size of the database: the SQLite file, or Postgres's `pg_database_size` |
| `vaultdrive_mail_total` | kind, result | emails by kind (share_invitation, signup_code, …) and result: sent, retry, gave_up |
| `vaultdrive_mail_outbox_waiting` | | emails waiting in the outbox to be sent or tried again |
| `vaultdrive_mail_outbox_oldest_waiting_seconds` | | age of the oldest waiting email, 0 when none waits |
| `vaultdrive_mail_outbox_gave_up` | | emails given up in the last 7 days, which the operator panel can send again |
| `vaultdrive_gc_runs_total` | result | cleanup runs of abandoned uploads: ok, error |
| `vaultdrive_backup_runs_total` | result | scheduled backup runs ([backup-restore.md](backup-restore.md)): ok, error |
| `vaultdrive_kt_ct_log_list_timestamp_seconds` | | while the web clients verify keys (`VAULTDRIVE_KT_CLIENTS` not `off`): Unix time Google made the CT log list the server serves them, 0 when it has none; the clients turn key transparency off 70 days after it ([key-transparency.md](key-transparency.md#the-ct-log-list)) |
| `vaultdrive_kt_ct_log_list_fetches_total` | result | fetches of Google's CT log list: ok, error |
| `vaultdrive_backup_last_success_timestamp_seconds` | | Unix time of the newest snapshot in the backup set, 0 when there is none; only with `-backup-dir` |
| `vaultdrive_gc_last_success_timestamp_seconds` | | last successful cleanup |
| `vaultdrive_retention_deleted_total` | table | rows the retention run deleted ([retention.md](retention.md)) |
| `vaultdrive_blocks_mirror_primary_write_errors_total`, `vaultdrive_blocks_mirror_secondary_write_errors_total` | | with `-blocks-mirror`: block writes and deletes that failed on that store |
| `vaultdrive_blocks_mirror_primary_read_fallbacks_total`, `vaultdrive_blocks_mirror_secondary_read_fallbacks_total` | | with `-blocks-mirror`: reads that store could not serve, served by the other |
| `vaultdrive_blocks_mirror_sync_last_success_timestamp_seconds`, `vaultdrive_blocks_mirror_sync_copied_total` | | with `-blocks-mirror`: the last successful sync, and blocks it has copied |
| `vaultdrive_blocks_mirror_lost_blocks`, `vaultdrive_blocks_mirror_conflicting_blocks` | | with `-blocks-mirror`: blocks the last sync found in neither store (data loss), or different in each |
| `vaultdrive_go_goroutines`, `vaultdrive_go_heap_bytes`, `vaultdrive_go_sys_bytes`, `vaultdrive_go_gc_total`, `vaultdrive_go_gc_pause_seconds_total` | | Go runtime |
| `vaultdrive_start_time_seconds` | | process start, for uptime |
| `vaultdrive_build_info` | version, go_version, revision, db | the running build |

The totals are computed at most every 30 seconds, so a scrape every 15
seconds does not count whole tables each time.

Upload and download speed is the rate of the block byte counters:
`rate(vaultdrive_http_request_bytes_total{route="POST /storage/blocks/{blockID}"}[1m])`.

## The stack (`deploy/monitoring`)

| Service | Image | Memory limit | Role |
|---|---|---|---|
| Prometheus | prom/prometheus v3.16.0 | 256 MB | scrapes every 15 s, keeps 30 days or 2 GB, evaluates the alert rules |
| Alertmanager | prom/alertmanager v0.35.1 | 96 MB | groups alerts and posts them to vaultdrive's `/alerts` |
| Grafana | grafana/grafana 13.3.3 | 384 MB | the "vaultdrive overview" dashboard, as the home page |
| node exporter | prom/node-exporter v1.13.1 | 48 MB | CPU, memory, disk and network of the machine |
| blackbox exporter | prom/blackbox-exporter v0.30.0 | 48 MB | checks URLs from the outside, such as the sign-in provider |

Measured on a live server: Grafana about 230 MB, Prometheus 75 MB,
Alertmanager 50 MB, node exporter 15 MB.

Prometheus was chosen over lighter stores (VictoriaMetrics) because its
alert rules, `promtool` unit tests and Grafana support need nothing extra,
and with 30 days of one server's metrics it stays well under its limit.
Alerts go out through vaultdrive's own mail settings by default, so that the
mail password lives in one place. That cannot report vaultdrive itself being
down, or its mail failing, so for a production server also set the two
optional parts below.

### Alerts that do not depend on vaultdrive

Alerts labelled `delivery="direct"` (VaultdriveDown, VaultdriveMailStuck,
VaultdriveMailFailing, AlertmanagerNotificationsFailing, ProbeFailing,
ProbeCertificateExpiresSoon) are about the path the other alerts take. With
`ALERT_SMTP_SMARTHOST` set in `deploy/monitoring/.env`, Alertmanager emails
them itself to `ALERT_EMAIL_TO`; without it they go through vaultdrive like
the rest. Use the same provider as `VAULTDRIVE_SMTP_*`:

```sh
# deploy/monitoring/.env
ALERT_EMAIL_TO=ops@example.com
ALERT_SMTP_SMARTHOST=smtp.example.com:587     # 465 is TLS, other ports STARTTLS
ALERT_SMTP_FROM=alerts@example.com
ALERT_SMTP_USERNAME=alerts@example.com
ALERT_SMTP_PASSWORD=...
```

`alertmanager/start.sh` writes the final configuration from
`alertmanager/alertmanager.yml` and these settings when the container starts
(`docker compose up -d alertmanager` after a change).

### The dead man's switch

Nothing on the machine can tell you that the machine is gone. The
`Watchdog` alert always fires; with `ALERT_HEARTBEAT_URL` set, Alertmanager
posts it to that URL every minute or two. Point it at a service outside the
machine that alerts when the posts stop: a healthchecks.io check (period
5 minutes, grace 5 minutes), an Uptime Kuma push monitor, or the customer's
own monitoring. That one alert covers a dead machine, a dead Prometheus or
Alertmanager, and a broken network.

### Checking from outside the machine

The blackbox probes (next section) run on the same machine, so they see the
proxy and the certificate but not DNS or the network from where people are.
Add one check from outside too, of `https://drive.example.com/api/tests/ping`
every minute, with the customer's monitoring or an uptime service: it is how
you learn of a DNS, network or firewall fault before the customer calls.

Setup next to the behind-a-proxy stack (docs/deploy-behind-proxy.md):

```sh
# vaultdrive.env
VAULTDRIVE_METRICS_ADDR=0.0.0.0:9090
VAULTDRIVE_ALERT_EMAIL=you@example.com
VAULTDRIVE_ALERT_TOKEN=<the same token as alert-token>

cd deploy/monitoring
cp monitoring.env.example .env      # FRONT_NETWORK, GRAFANA_ROOT_URL, GRAFANA_ADMIN_PASSWORD
openssl rand -hex 32 > alert-token
chmod 600 .env alert-token
docker compose up -d
```

The stack joins `vaultdrive-backend` to reach the server, and Grafana joins
the front proxy's network so the proxy can serve it on a host name of its
own; nothing publishes a port. Point the proxy at `vaultdrive-grafana:3000`.

To test the mail path end to end:

```sh
docker exec vaultdrive-alertmanager amtool alert add TestAlert severity=warning \
  --annotation=summary="Test alert" --alertmanager.url=http://localhost:9093
```

The email arrives within a minute (`group_wait`), and a "Resolved" one when
the alert expires.

## Checking a URL from the outside

Probe the public Drive address (`https://drive.example.com/api/tests/ping`)
first: see `probes/example.yml.example`.

Prometheus's `probe` job asks the blackbox exporter to fetch each URL listed
in `deploy/monitoring/prometheus/probes/*.yml` every 30 seconds: it must
answer 2xx over HTTPS with a valid certificate within 10 seconds. The files
belong to the deployment and are not tracked by git; with none, nothing is
probed. For a sign-in provider such as Keycloak, probe the realm's discovery
document, which only answers when the proxy, the certificate, Keycloak and
the realm all work:

```sh
cd deploy/monitoring/prometheus/probes
cat > sso.yml <<'EOF'
- targets:
    - https://sso.example.com/realms/vaultdrive/.well-known/openid-configuration
  labels:
    service: sso
EOF
```

Prometheus reads the folder again every minute, so no restart is needed
once the blackbox container runs (`docker compose up -d`). `probe_success`
and `probe_duration_seconds` are the series to graph.

## Alerts

`deploy/monitoring/prometheus/alerts.yml`, unit-tested in `alerts_test.yml`
(`promtool test rules`, run by CI). Critical alerts repeat every 2 hours,
warnings every 12.

Each row is the runbook for one alert: what it means and what to do first.
"Direct" alerts are emailed by Alertmanager itself when it has its own SMTP
settings (above). `docker compose` commands run in `/opt/vaultdrive` for the
server and in `deploy/monitoring` for the monitoring stack.

| Alert | Severity | Fires when | First steps |
|---|---|---|---|
| VaultdriveDown | critical, direct | Prometheus cannot scrape the server for 2 minutes | `docker compose ps`; `docker compose logs --tail 200 vaultdrive`. A container that exits at start names the bad setting in its last log line. If it runs, check the operations listener (`VAULTDRIVE_METRICS_ADDR`) and the backend network. |
| VaultdriveDatabaseFailing | critical | the totals query fails for 5 minutes | `GET /errors` on the operations listener. SQLite: disk full or the file's permissions; Postgres: `pg_isready`, connections, disk. |
| VaultdriveHighErrorRate | critical | over 5% of requests answer 5xx for 10 minutes, with traffic | The dashboard's Errors panel names the route; `GET /errors` has the error text and request IDs to find in the log. A release just deployed: roll back ([releasing.md](releasing.md)). |
| VaultdriveDataDiskCritical | critical | under 3% free on the data disk | Uploads are about to fail. Free space now (old backups, Docker images: `docker image prune`), then grow the disk or move blocks to S3 ([storage.md](storage.md)). |
| VaultdriveDataDiskLow | warning | under 10% free on the data disk | As above, within days. |
| VaultdriveDataDiskFillingUp | warning | at the last 6 hours' rate the data disk is full within 4 days, and under 25% is free | Find what grows: Stored data panel (users' files), Database size, backups in the data disk. |
| VaultdriveInternalErrors | warning | more than 5 internal errors in 15 minutes | `GET /errors`; match request IDs in the log. |
| VaultdrivePanics | warning | any handler panic | A bug: the log line "handler panic" has the stack. Report it with the request ID. |
| VaultdriveSlowRequests | warning | API p95 over 1 s for 15 minutes (block transfers and WebSockets excluded) | Slowest routes panel; database pool panel; host CPU and disk. [performance.md](performance.md). |
| VaultdriveDatabasePoolWaiting | warning | requests wait for database connections | The server is overloaded or a handler holds connections; [performance.md](performance.md). |
| VaultdriveSignOutSpike | warning | over 20% of session refreshes fail | People are being signed out: a clock jump on the machine, or a sign-out bug after a release (roll back). |
| VaultdrivePasswordGuessing | warning | over 50 wrong passwords in 10 minutes | Check the access log for the addresses; block them at the firewall if one address dominates. Rate limits already slow it. |
| VaultdriveRestarting | warning | the process started 3 times in an hour | `docker compose logs vaultdrive` before each start; `docker inspect` shows `OOMKilled` when memory is the cause. |
| VaultdriveMemoryHigh | warning | the process uses over 420 MB (the container limit is 512 MB) | Raise `VAULTDRIVE_MEM_LIMIT` and the container limit, or look for a leak in the Go heap panel. |
| VaultdriveMailStuck | warning, direct | an email has waited over 15 minutes in the outbox | The mail provider refuses or does not answer: invitations and codes are not arriving. The log line "email not sent, will try again" has its answer; `vaultdrive mail-test -to you@example.com` checks the settings. Mail sends itself once the provider works. |
| VaultdriveMailFailing | warning, direct | an email was given up (refused 6 times over about 9 hours) | Fix the provider as above, then send the given-up emails again from the operator panel, Email ([admin.md](admin.md)). Codes are not kept: those people ask for a new one. |
| VaultdriveGarbageCollectionFailing | warning | upload cleanup failed 3 times in an hour | The log line "garbage collection" has the error; usually the block store. |
| VaultdriveBackupsOff | warning | the server runs without scheduled backups (`VAULTDRIVE_BACKUP_DIR` unset) for an hour | Turn them on ([backup-restore.md](backup-restore.md)); if you back up another way and check it yourself, silence this alert. |
| VaultdriveBackupStale | warning | no new snapshot in the backup set for more than 26 hours | The log line "scheduled backup failed"; take one by hand ([backup-restore.md](backup-restore.md)) and check the backup disk. |
| VaultdriveBackupFailing | warning | the scheduled backup failed twice in 6 hours | As above. |
| VaultdriveKTCTLogListMissing | warning | the server has had no CT log list for 2 hours while the web clients verify keys | The log line "CT log list not fetched" (can the server reach `VAULTDRIVE_KT_CT_LOG_LIST_URL`?); on a server that cannot reach Google, import one ([key-transparency.md](key-transparency.md#the-ct-log-list)). Without one the clients use their built-in list, which stops them 70 days after the build. |
| VaultdriveKTCTLogListAging | warning | the CT log list is over 30 days old: 40 days before the web clients switch key transparency off | As above. Google publishes a new list often, so a fetching server should never see this. |
| VaultdriveKTCTLogListExpiring | critical | the CT log list is over 56 days old: 14 days before the cutoff | Fetch or import a current list now; at 70 days the clients stop verifying keys, silently. |
| HostMemoryLow, HostDiskLow, HostHighLoad | warning | the machine runs short of memory, disk or CPU | `docker stats`; the Server row of the dashboard. |
| MonitoringTargetDown | warning | the node exporter or Alertmanager stops answering | `docker compose ps` in `deploy/monitoring`. |
| AlertmanagerNotificationsFailing | critical, direct | Alertmanager failed to deliver alerts for 5 minutes | `docker compose logs alertmanager`: vaultdrive down (webhook), a wrong `alert-token`, or the mail provider. |
| PrometheusConfigReloadFailed | warning | Prometheus could not load a changed configuration | `docker compose logs prometheus` names the line; it keeps the old configuration meanwhile. |
| ProbeFailing | critical, direct | a URL in `prometheus/probes/` fails its check for 5 minutes | Open the URL; check DNS, the proxy (`docker compose logs caddy`) and its certificate. |
| ProbeCertificateExpiring | warning | the certificate of a probed URL expires within 14 days | Automatic certificates renew 30 days ahead: check the proxy's logs for the ACME error. Replace a hand-installed one. |
| ProbeCertificateExpiresSoon | critical, direct | the certificate expires within 3 days | As above, now. |
| Watchdog | none | always | Not an email: the heartbeat for the dead man's switch. |

A test (`TestMonitoringConfigNamesRealMetrics`) fails when an alert or a
dashboard panel names a vaultdrive metric the server does not export, so a
renamed metric cannot silently switch an alert off.

## The dashboard

`deploy/monitoring/grafana/dashboards/vaultdrive.json`, written by
`grafana/make-dashboard.py`. Rows: overview (up, uptime, users, active
sessions, storage, disk, request rate, error rate, API p95, upload and
download speed, firing alerts), traffic, latency and errors, sessions and
sign-ins, storage, process and database, and the machine.
