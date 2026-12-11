# Performance

Measured numbers for one vaultdrive node, from `tools/loadtest`
(docs/architecture.md, section 10). Update this page when a change moves them.

## How to run

```sh
go run ./tools/loadtest -clients 50 -duration 30s            # in-process server on SQLite
go run ./tools/loadtest -clients 200 -db 'postgres://user:pass@localhost/load?sslmode=disable'  # on Postgres
go run ./tools/loadtest -url https://drive.example.com -clients 200 -prefix load -password '...'
```

Each simulated client is its own user. It signs in with SRP, creates its
volume, and then loops as fast as the server answers over the web client's
mix: core event polls 35%, volume event polls 35%, folder listings (children
plus a batch of up to 50 links) 12%, `GET /core/v4/users` 8%, folder creation
5%, small-file uploads (4 to 64 KiB) 5%. Clients do not pause between calls, so
50 clients load the server far more than 50 people do: a real client polls
about every 30 seconds.

`-json report.json` and `-markdown report.md` write the report in those
formats too, and `-max-errors 0` fails the run when any request failed.

`LOADTEST_CPUPROFILE=cpu.prof` writes a CPU profile of the run and
`LOADTEST_GOROUTINES=g.txt` a goroutine dump at its end. `-max-p99 250ms`
fails the run when any operation's p99 is above the limit.

## In CI

`.github/workflows/load.yml` runs the tool on an in-process server, on SQLite
and on Postgres: 20 clients for 20 s on every pull request, 50 clients for
60 s on every push to main and nightly (and by hand, with other numbers).
A run fails on any failed request or a p99 over 1 s, a tripwire about ten
times the numbers below, since shared runners vary too much for a tighter
one. Each run's report (text, JSON, Markdown, a CPU profile and the binary
that wrote it, for `go tool pprof`) is kept as the artifact
`loadtest-sqlite` or `loadtest-postgres`, and the table is on the run's
summary page. Compare those, not single runs, before updating the tables
below.

## Results

4 vCPU Xeon 2.1 GHz, Go 1.26, SQLite on local disk, the load generator in the
same process (so it shares the 4 CPUs with the server). 2026-12-10.

### Before: the server froze

With 20 clients, requests stopped being answered for over a minute. Handlers
that held a database connection (an open transaction or an unfinished row
loop) and then asked for a second one exhausted the 8-connection pool, and
every request waited forever. Event polls did this as soon as a volume had
new events, so a few active users could freeze the live server. The fix and
its CI guard are described under "Changes" below.

### After the fixes, 50 clients

| Operation | req/s | p50 | p95 | p99 |
|---|---:|---:|---:|---:|
| poll core events | 487 | 24 ms | 39 ms | 57 ms |
| poll volume events | 488 | 7 ms | 14 ms | 18 ms |
| list folder | 166 | 210 ms | 311 ms | 335 ms |
| get user | 111 | 10 ms | 18 ms | 22 ms |
| create folder | 68 | 6 ms | 17 ms | 43 ms |
| upload small file | 69 | 10 ms | 22 ms | 43 ms |
| **total** | **1,391** | | | |

0 errors in 41,827 requests.

### After batch link loading, 50 clients

| Operation | req/s | p50 | p95 | p99 |
|---|---:|---:|---:|---:|
| poll core events | 666 | 41 ms | 67 ms | 82 ms |
| poll volume events | 656 | 11 ms | 23 ms | 30 ms |
| list folder | 225 | 34 ms | 54 ms | 64 ms |
| get user | 159 | 17 ms | 32 ms | 39 ms |
| create folder | 94 | 11 ms | 42 ms | 111 ms |
| upload small file | 96 | 17 ms | 47 ms | 95 ms |
| **total** | **1,896** | | | |

0 errors in 56,954 requests. Folder listings went from a p50 of 210 ms to 34
ms. Total throughput is up 36% over the table above, and every operation's p99
is now under the 100 ms read target except the two writes.

### 200 clients (before batch link loading)

| Operation | req/s | p50 | p95 | p99 |
|---|---:|---:|---:|---:|
| poll core events | 591 | 132 ms | 193 ms | 226 ms |
| poll volume events | 587 | 32 ms | 62 ms | 78 ms |
| list folder | 205 | 410 ms | 836 ms | 994 ms |
| get user | 138 | 56 ms | 95 ms | 117 ms |
| create folder | 84 | 21 ms | 47 ms | 68 ms |
| upload small file | 85 | 35 ms | 69 ms | 95 ms |
| **total** | **1,690** | | | |

0 errors in 51,021 requests. The CPUs are saturated (server and load
generator together), so latency grows with the queue.

### Postgres: one global lock versus per-resource locks, 200 clients

Postgres 16 on the same 4-core box as the server and the load generator, an
empty database per run, 30 s each.

| Transactions | req/s | create folder p50 / p99 | upload p50 / p99 | core poll p50 | errors |
|---|---|---|---|---|---|
| One at a time (global advisory lock) | 2,210 | 52 / 109 ms | 69 / 138 ms | 149 ms | 0 |
| SERIALIZABLE with retries (tried, rejected) | 1,720 at 50 clients | 15 / 123 ms | 32 ms / 1.6 s | 36 ms | 2 |
| READ COMMITTED, locks per user, volume, organization and document | **2,718** | 23 / 62 ms | 39 / 91 ms | 123 ms | 0 |

SERIALIZABLE isolation keeps every read-then-write step correct without
naming what it touches, but Postgres's conflict detection works on index pages:
with 10 clients, each on its own volume, 651 of about 560 writes had to be
retried, and the slowest uploads waited seconds. The design that shipped
locks what a transaction works on (docs/storage.md, "Transactions"), so writes
to different volumes run in parallel on one node and across nodes, which the
global lock made impossible. On this box the gain is bounded by four cores
shared with Postgres and the load generator; with separate database and API
machines it grows with the number of nodes.

Running the mix with `options=-c enable_seqscan=off` in the URL makes every
query that has no usable index stand out (`pg_stat_user_tables.seq_scan`): it
found six per-user lookups (addresses, user keys, address keys, recovery
secrets, security keys, public links per share) that read whole tables on
every `GET /core/v4/users` and core poll, now indexed.

### What it means for the targets

At one poll pair per 30 s, the 1,690 req/s one node sustains here is about
**25,000 concurrently signed-in clients per node** for the polling traffic
alone, before moving the load generator off the box. The design target of
40,000 concurrent clients (architecture.md, section 1) therefore needs two or
three API nodes on Postgres, which is what the horizontal-scaling steps are
for.

## Changes and their effect

| Change | Effect |
|---|---|
| No handler holds two database connections; `make test-one-conn` runs the suite with a single connection in CI | the server no longer freezes under concurrent event polls |
| Used space kept per volume by triggers (migration 0006) instead of summing every block | `usedSpace` fell from 24% of server CPU to out of the profile's top entries; total throughput went from about 1,300 to 1,400–1,600 req/s across runs at 50 clients |
| Volume events read the page, then check permissions; the "is shared" flag joined into the same query | one query per poll instead of one plus two per event |
| Folder listings load a batch of links with one query per table (links, shares, public URLs, revision sizes, revisions, thumbnails) instead of about eight per link | `list folder` p50 210 ms to 34 ms; total throughput 1,391 to 1,896 req/s |
| Core event polls compare the user snapshot with a read and take the write lock only when it changed | polls no longer queue behind every write on SQLite |
| Postgres transactions lock their user, volume, organization or document instead of one global lock | 2,210 to 2,718 req/s at 200 clients; write p50 halved; writes scale across nodes |
| Indexes on six per-user and per-share lookups | no sequential scans left in the load-test mix |

## Where the time goes now

CPU profile at 50 clients after the changes above: SQLite statement
preparation and stepping take about 40% (the pure-Go driver prepares every
statement again; Postgres with pgx caches them), core event polls 23% (mostly
building the User object to compare it with the last one sent), JSON encoding
8%. The next gains are structural rather than local: Postgres for the
metadata, and marking a user as changed when it changes instead of
rebuilding the User object on every poll.

## Uploads

Uploads through the real Drive web client (the `e2e/` rig), 2026-12-10. The
client encrypts each 4 MiB block in the browser and sends up to five blocks at
once, each as one `POST /storage/blocks/{id}`.

### How to run

```sh
cd e2e
scripts/start-server.sh                       # vaultdrive on :8080
node scripts/serve-client.mjs &               # the client on :4173
# nginx with TLS and HTTP/2 on :8443, proxying to :4173, as in
# deploy/proxy/nginx.conf.example; then add a round trip in front of it:
go run ../tools/netdelay -listen 127.0.0.1:9443 -to 127.0.0.1:8443 -rtt 80ms &
E2E_BASE_URL=https://localhost:9443 E2E_IGNORE_HTTPS_ERRORS=1 E2E_UPLOAD_BENCH=1 \
E2E_UPLOAD_MB=64 E2E_UPLOAD_FILES=5 E2E_USERNAME=alice E2E_PASSWORD='correct horse battery' \
  npx playwright test tests/upload-speed.spec.ts
```

`tools/netdelay` holds every byte for half the round trip in each direction,
so HTTP/2 flow-control updates arrive as late as they would from a client far
away. Leave it out (and use `http://127.0.0.1:4173`) to measure the client and
server alone.

### Results

| Path | Round trip | 1 file of 64 MiB | 5 files of 8 MiB | One 4 MiB block |
|---|---:|---:|---:|---:|
| Browser to server, no proxy, no delay | 0 | 24.9 MiB/s | 30.2 MiB/s | 0.04 s |
| nginx, HTTP/2, default body settings | 80 ms | 5.5 MiB/s | 6.0 MiB/s | 5.35 s |
| nginx, HTTP/2, `client_body_buffer_size 2m`, `http2_body_preread_size 1m` | 80 ms | **19.3 MiB/s** | **22.7 MiB/s** | 0.30 s |
| nginx, HTTP/2, default body settings | 150 ms | 3.0 MiB/s | 3.4 MiB/s | 9.92 s |
| nginx, HTTP/2, `client_body_buffer_size 2m`, `http2_body_preread_size 1m` | 150 ms | **16.5 MiB/s** | **18.3 MiB/s** | 0.50 s |

With no delay the server stores a block in 40 ms and the browser's encryption
is the limit (about 25 to 30 MiB/s on this 4-core box). Behind nginx over
HTTP/2, nginx's default `http2_body_preread_size` (64k) and
`client_body_buffer_size` (16k) are also the flow-control window of each
upload: the browser may send only 64 KB, then waits a round trip for nginx to
allow more, so a 4 MiB block took 5.4 s at 80 ms whatever the line's
bandwidth. A window of megabytes lets a block go in a few round trips, and
uploads become 3.5 times (80 ms) to 5.5 times (150 ms) faster, close to the
no-delay ceiling. `deploy/nginx_test.go` keeps the examples at 1m or more.

The same 4 MiB `curl --http2` upload at 80 ms, to a sink behind each proxy:
nginx defaults 5.4 s, nginx with the settings above 0.34 s, HTTP/1.1 0.26 s,
and Caddy (`deploy/Caddyfile`, Go's HTTP/2 server with its 1 MiB windows)
0.50 s. Caddy's window is shared by every upload on a connection, so a Caddy
front end tops out near 1 MiB per round trip in total (about 12 MiB/s at
80 ms); put nginx with the settings above in front for more.
