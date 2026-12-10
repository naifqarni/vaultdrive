# Performance

Measured numbers for one vaultdrive node, from `tools/loadtest`
(docs/architecture.md, section 10). Update this page when a change moves them.

## How to run

```sh
go run ./tools/loadtest -clients 50 -duration 30s            # in-process server on SQLite
go run ./tools/loadtest -url https://drive.example.com -clients 200 -prefix load -password '...'
```

Each simulated client is its own user. It signs in with SRP, creates its
volume, and then loops as fast as the server answers over the web client's
mix: core event polls 35%, volume event polls 35%, folder listings (children
plus a batch of up to 50 links) 12%, `GET /core/v4/users` 8%, folder creation
5%, small-file uploads (4 to 64 KiB) 5%. Clients do not pause between calls, so
50 clients load the server far more than 50 people do: a real client polls
about every 30 seconds.

`LOADTEST_CPUPROFILE=cpu.prof` writes a CPU profile of the run and
`LOADTEST_GOROUTINES=g.txt` a goroutine dump at its end. `-max-p99 250ms`
fails the run when any operation's p99 is above the limit.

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

### 200 clients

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

## Where the time goes now

CPU profile at 50 clients: `loadLinks` (folder listings) 37%, of which per-link
`getLink` and `linkJSON` lookups are most; core event polls 17%, mostly
`checkUserChanged`, which rebuilds the whole User object on every poll to see
whether it changed. Next steps, in order of gain:

1. Load a batch of links with one query per table instead of one per link
   (the data-access layer step in architecture.md).
2. Mark users as changed when they change, instead of rebuilding and hashing
   the User object on every core event poll.
