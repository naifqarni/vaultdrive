# Writes grafana/dashboards/vaultdrive.json. Run from deploy/monitoring after
# changing a panel: python3 grafana/make-dashboard.py grafana/dashboards/vaultdrive.json
import json, sys
ds = {"type": "prometheus", "uid": "prometheus"}
panels = []
pid = [0]
y = [0]
def nid():
    pid[0] += 1
    return pid[0]
def row(title):
    panels.append({"type": "row", "title": title, "id": nid(), "collapsed": False,
                   "gridPos": {"h": 1, "w": 24, "x": 0, "y": y[0]}, "panels": []})
    y[0] += 1
def stats(items):
    w = 24 // len(items)
    for i, (title, expr, unit) in enumerate(items):
        panels.append({"type": "stat", "title": title, "id": nid(), "datasource": ds,
            "gridPos": {"h": 4, "w": w, "x": i * w, "y": y[0]},
            "targets": [{"refId": "A", "expr": expr, "datasource": ds, "instant": True}],
            "fieldConfig": {"defaults": {"unit": unit, "decimals": 0 if unit in ("none", "short") else None,
                                         "color": {"mode": "fixed", "fixedColor": "text"}}, "overrides": []},
            "options": {"reduceOptions": {"calcs": ["lastNotNull"], "fields": "", "values": False},
                        "colorMode": "none", "graphMode": "none", "textMode": "value", "justifyMode": "auto"}})
    y[0] += 4
def ts(pairs):
    w = 24 // len(pairs)
    for i, (title, targets, unit) in enumerate(pairs):
        panels.append({"type": "timeseries", "title": title, "id": nid(), "datasource": ds,
            "gridPos": {"h": 8, "w": w, "x": i * w, "y": y[0]},
            "targets": [{"refId": chr(65 + j), "expr": e, "legendFormat": l, "datasource": ds} for j, (e, l) in enumerate(targets)],
            "fieldConfig": {"defaults": {"unit": unit, "custom": {"fillOpacity": 8, "lineWidth": 2, "showPoints": "never"}}, "overrides": []},
            "options": {"legend": {"displayMode": "list", "placement": "bottom"}, "tooltip": {"mode": "multi", "sort": "desc"}}})
    y[0] += 8

UP = 'route="POST /storage/blocks/{blockID}"'
DOWN = 'route="GET /storage/blocks/{blockID}"'
API = 'route!~".*storage/blocks.*|GET /websockets.*|unmatched"'

row("Overview")
stats([
    ("Up", 'up{job="vaultdrive"}', "bool_yes_no"),
    ("Uptime", 'time() - vaultdrive_start_time_seconds', "s"),
    ("Users", 'vaultdrive_users', "short"),
    ("Active sessions", 'vaultdrive_sessions_active', "short"),
    ("Storage used", 'vaultdrive_storage_used_bytes', "bytes"),
    ("Data disk free", 'vaultdrive_data_disk_free_bytes', "bytes"),
])
stats([
    ("Requests/s", 'sum(rate(vaultdrive_http_requests_total[5m]))', "reqps"),
    ("Server errors", 'sum(rate(vaultdrive_http_requests_total{status="5xx"}[5m])) / clamp_min(sum(rate(vaultdrive_http_requests_total[5m])), 1e-9)', "percentunit"),
    ("API p95", 'histogram_quantile(0.95, sum by (le) (rate(vaultdrive_http_request_duration_seconds_bucket{%s}[5m])))' % API, "s"),
    ("Upload speed", 'sum(rate(vaultdrive_http_request_bytes_total{%s}[5m]))' % UP, "Bps"),
    ("Download speed", 'sum(rate(vaultdrive_http_response_bytes_total{%s}[5m]))' % DOWN, "Bps"),
    ("Firing alerts", 'count(ALERTS{alertstate="firing"}) or vector(0)', "short"),
])
row("Traffic")
ts([
    ("Requests by status", [('sum by (status) (rate(vaultdrive_http_requests_total[5m]))', "{{status}}")], "reqps"),
    ("Top routes", [('topk(8, sum by (route) (rate(vaultdrive_http_requests_total[5m])))', "{{route}}")], "reqps"),
])
ts([
    ("Block transfer throughput", [
        ('sum(rate(vaultdrive_http_request_bytes_total{%s}[1m]))' % UP, "upload"),
        ('sum(rate(vaultdrive_http_response_bytes_total{%s}[1m]))' % DOWN, "download")], "Bps"),
    ("Block upload latency", [
        ('histogram_quantile(0.5, sum by (le) (rate(vaultdrive_http_request_duration_seconds_bucket{%s}[5m])))' % UP, "p50"),
        ('histogram_quantile(0.95, sum by (le) (rate(vaultdrive_http_request_duration_seconds_bucket{%s}[5m])))' % UP, "p95")], "s"),
])
row("Latency and errors")
ts([
    ("API latency", [
        ('histogram_quantile(0.5, sum by (le) (rate(vaultdrive_http_request_duration_seconds_bucket{%s}[5m])))' % API, "p50"),
        ('histogram_quantile(0.95, sum by (le) (rate(vaultdrive_http_request_duration_seconds_bucket{%s}[5m])))' % API, "p95"),
        ('histogram_quantile(0.99, sum by (le) (rate(vaultdrive_http_request_duration_seconds_bucket{%s}[5m])))' % API, "p99")], "s"),
    ("Slowest routes (p95)", [('topk(8, histogram_quantile(0.95, sum by (le, route) (rate(vaultdrive_http_request_duration_seconds_bucket{%s}[5m]))))' % API, "{{route}}")], "s"),
])
ts([
    ("Errors", [
        ('sum by (route) (rate(vaultdrive_http_requests_total{status="5xx"}[5m]))', "5xx {{route}}"),
        ('sum by (route) (rate(vaultdrive_internal_errors_total[5m]))', "internal {{route}}"),
        ('sum by (route) (rate(vaultdrive_http_panics_total[5m]))', "panic {{route}}")], "reqps"),
    ("Client errors and rate limits", [
        ('sum by (code) (rate(vaultdrive_http_requests_total{status="4xx"}[5m]))', "4xx code {{code}}"),
        ('sum by (limit) (rate(vaultdrive_rate_limited_total[5m]))', "limited: {{limit}}")], "reqps"),
])
row("Sessions and sign-ins")
ts([
    ("Sign-ins", [('sum by (result) (rate(vaultdrive_auth_logins_total[5m]))', "{{result}}")], "ops"),
    ("Session refreshes", [('sum by (result) (rate(vaultdrive_auth_refreshes_total[5m]))', "{{result}}")], "ops"),
    ("Sessions ended", [('sum by (reason) (rate(vaultdrive_sessions_ended_total[5m]))', "{{reason}}")], "ops"),
])
ts([
    ("Sessions", [('vaultdrive_sessions', "signed in"), ('vaultdrive_sessions_active', "active")], "short"),
    ("Accounts", [('vaultdrive_users', "users"), ('vaultdrive_organizations', "organizations"), ('vaultdrive_public_links', "public links")], "short"),
])
row("Storage")
ts([
    ("Stored data", [('vaultdrive_storage_used_bytes', "used"), ('vaultdrive_storage_quota_bytes', "promised (quotas)")], "bytes"),
    ("Data disk", [('vaultdrive_data_disk_size_bytes - vaultdrive_data_disk_free_bytes', "used"), ('vaultdrive_data_disk_size_bytes', "size")], "bytes"),
    ("Files", [('vaultdrive_files', "files"), ('vaultdrive_volumes', "volumes")], "short"),
])
row("Mail and backups")
ts([
    ("Emails", [('sum by (result) (increase(vaultdrive_mail_total[1h]))', "{{result}} per hour")], "short"),
    ("Mail outbox", [('vaultdrive_mail_outbox_waiting', "waiting"), ('vaultdrive_mail_outbox_gave_up', "given up (last 7 days)")], "short"),
    ("Oldest email waiting", [('vaultdrive_mail_outbox_oldest_waiting_seconds', "age")], "s"),
])
ts([
    ("Age of the newest backup", [('time() - vaultdrive_backup_last_success_timestamp_seconds', "age")], "s"),
    ("Backup runs", [('increase(vaultdrive_backup_runs_total[6h])', "{{result}} per 6 hours")], "short"),
    ("Database size", [('vaultdrive_database_size_bytes', "database")], "bytes"),
])
row("Process and database")
ts([
    ("Memory", [('vaultdrive_go_sys_bytes', "from OS"), ('vaultdrive_go_heap_bytes', "heap")], "bytes"),
    ("Goroutines and in-flight requests", [('vaultdrive_go_goroutines', "goroutines"), ('vaultdrive_http_in_flight', "in flight")], "short"),
    ("Database connections", [('vaultdrive_db_open_connections', "open"), ('vaultdrive_db_in_use_connections', "in use"),
                              ('rate(vaultdrive_db_wait_seconds_total[5m])', "wait s/s"), ('rate(vaultdrive_db_tx_retries_total[5m])', "tx retries/s")], "short"),
])
ts([
    ("Garbage collection", [('increase(vaultdrive_gc_runs_total[1h])', "{{result}} per hour"), ('rate(vaultdrive_go_gc_total[5m])', "Go GC/s")], "short"),
])
row("Server")
ts([
    ("CPU", [('1 - avg(rate(node_cpu_seconds_total{mode="idle"}[5m]))', "busy")], "percentunit"),
    ("Memory available", [('node_memory_MemAvailable_bytes', "available"), ('node_memory_MemTotal_bytes', "total")], "bytes"),
    ("Root disk free", [('node_filesystem_avail_bytes{mountpoint="/"}', "free")], "bytes"),
    ("Network", [('sum(rate(node_network_receive_bytes_total{device!~"lo|veth.*|br.*|docker.*"}[5m]))', "in"),
                 ('sum(rate(node_network_transmit_bytes_total{device!~"lo|veth.*|br.*|docker.*"}[5m]))', "out")], "Bps"),
])
for p in panels:
    fc = p.get("fieldConfig", {}).get("defaults", {})
    if fc.get("decimals", 1) is None:
        del fc["decimals"]
dash = {"uid": "vaultdrive", "title": "vaultdrive overview", "tags": ["vaultdrive"], "timezone": "browser",
        "schemaVersion": 41, "version": 1, "editable": False, "refresh": "30s",
        "time": {"from": "now-6h", "to": "now"}, "panels": panels, "templating": {"list": []},
        "annotations": {"list": []}}
json.dump(dash, open(sys.argv[1], "w"), indent=2)
print(len(panels), "panels")
