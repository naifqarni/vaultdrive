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
| `vaultdrive_gc_runs_total` | result | cleanup runs of abandoned uploads: ok, error |
| `vaultdrive_backup_runs_total` | result | scheduled backup runs ([backup-restore.md](backup-restore.md)): ok, error |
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
Alerts go out through vaultdrive's own mail settings rather than
Alertmanager's SMTP so that the mail password lives in one place.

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

| Alert | Severity | Fires when |
|---|---|---|
| VaultdriveDown | critical | Prometheus cannot scrape the server for 2 minutes |
| VaultdriveDatabaseFailing | critical | the totals query fails for 5 minutes |
| VaultdriveHighErrorRate | critical | over 5% of requests answer 5xx for 10 minutes, with traffic |
| VaultdriveDataDiskCritical | critical | under 3% free on the data disk |
| VaultdriveInternalErrors | warning | more than 5 internal errors in 15 minutes |
| VaultdrivePanics | warning | any handler panic |
| VaultdriveSlowRequests | warning | API p95 over 1 s for 15 minutes (block transfers and WebSockets excluded) |
| VaultdriveDatabasePoolWaiting | warning | requests wait for database connections |
| VaultdriveSignOutSpike | warning | over 20% of session refreshes fail |
| VaultdrivePasswordGuessing | warning | over 50 wrong passwords in 10 minutes |
| VaultdriveGarbageCollectionFailing | warning | upload cleanup failed 3 times in an hour |
| VaultdriveBackupStale | warning | no new snapshot in the backup set for more than 26 hours |
| VaultdriveBackupFailing | warning | the scheduled backup failed twice in 6 hours |
| VaultdriveDataDiskLow | warning | under 10% free on the data disk |
| VaultdriveMemoryHigh | warning | the process uses over 420 MB (the container limit is 512 MB) |
| HostMemoryLow, HostDiskLow, HostHighLoad | warning | the machine runs short of memory, disk or CPU |
| MonitoringTargetDown | warning | the node exporter or Alertmanager stops answering |
| ProbeFailing | critical | a URL in `prometheus/probes/` fails its check for 5 minutes |
| ProbeCertificateExpiring | warning | the certificate of a probed URL expires within 7 days |

A test (`TestMonitoringConfigNamesRealMetrics`) fails when an alert or a
dashboard panel names a vaultdrive metric the server does not export, so a
renamed metric cannot silently switch an alert off.

## The dashboard

`deploy/monitoring/grafana/dashboards/vaultdrive.json`, written by
`grafana/make-dashboard.py`. Rows: overview (up, uptime, users, active
sessions, storage, disk, request rate, error rate, API p95, upload and
download speed, firing alerts), traffic, latency and errors, sessions and
sign-ins, storage, process and database, and the machine.
