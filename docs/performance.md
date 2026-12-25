# Performance

Measured numbers for one vaultdrive node, from `tools/loadtest`
(docs/architecture.md, section 10). Update this page when a change moves them.

## How to run

```sh
go run ./tools/loadtest -clients 50 -duration 30s            # in-process server on SQLite
go run ./tools/loadtest -clients 200 -db 'postgres://user:pass@localhost/load?sslmode=disable'  # on Postgres
go run ./tools/loadtest -scenario blocks -blocks-mirror data    # blocks mirrored to a second directory
go run ./tools/loadtest -url https://drive.example.com -clients 200 -prefix load -password '...'
```

Each simulated client is its own user. It signs in with SRP, creates its
volume, and then loops as fast as the server answers over the web client's
mix: core event polls 35%, volume event polls 35%, folder listings (children
plus a batch of up to 50 links) 12%, `GET /core/v4/users` 8%, folder creation
5%, small-file uploads (4 to 64 KiB) 5%. Clients do not pause between calls, so
50 clients load the server far more than 50 people do: a real client polls
about every 30 seconds.

`-scenario` picks one path at a time instead of that mix (`tools/loadtest/scenarios.go`):

| Scenario | Each client loops over |
|---|---|
| `web` | the mix above (the default) |
| `signin` | SRP sign-in on a fresh session (`auth/info`, `auth`), then sign-out |
| `blocks` | a file of `-file-mib` MiB (16): draft, upload links, its 4 MiB blocks five at a time, commit; then its block list and blocks, five at a time; then trash and delete |
| `share` | a folder shared with the next client: share, invite, the invitee lists and accepts, lists what is shared with them; unshare |
| `chat` | `POST /chat/v1/session` |
| `office` | groups of `-room-size` (5) editors on one file each, over the co-edit relay's websocket, each sending `-office-rate` (2) edits a second; every delivery is timed from the sender's clock, and the first editor saves every 100 edits |
| `active` | people at a human pace (below) |
| `org` | one organization's busiest hour: everyone's tabs polling, the morning sign-ins, 30% working, 10% in Docs ("A first customer's organization") |

`-levels 10,50,200` runs the scenario at each client count in turn and ends
with the curve. Against a running server, `-create-users N -db URL` first
makes the users in its database. The client's half of SRP (bcrypt and the
modulus checks) is done once per user and reused, so `signin` measures the
server; even so it costs the load generator about 70 ms of CPU a sign-in.

`LOADTEST_CPUPROFILE=cpu.prof` writes a CPU profile of the run and
`LOADTEST_GOROUTINES=g.txt` a goroutine dump at its end; `LOADTEST_SLOW=500ms`
prints every operation slower than that with the time it ended, to line
stalls up with the server's log. `-max-p99 250ms` fails the run when any
operation's p99 is above the limit, and `-slo default` when any
operation's p95 misses its service level (below).

## A first customer's organization (2026-12-25)

**One organization of 300 or 1,000 people, all working at once in the
busiest hour of the morning, uses 10% (300 people) to 30% (1,000 people) of
one core and about 100 MB of memory. Every metadata call answered within
its service level with room to spare: p95 under 25 ms, against a target of
300 ms. Nothing failed, on SQLite or on Postgres. The limits a customer
meets first are not CPU but configuration and housekeeping:** the
per-address sign-in limit when the whole office comes from one address,
the per-organization request limit above about 3,000 people, and the
collector's sweeps on a large store (below).

### The profile (`-scenario org`, `tools/loadtest/org.go`)

The users are members of **one organization**. They model 9:00 to 10:00
on a working morning:

| Who | Share | What they do |
|---|---:|---|
| Everyone | 100% | A Drive tab and a Calendar tab open. Each tab polls its event loops every 30 s, as the web apps do: `/core/v4/events` from both tabs, `/drive/v2/volumes/{id}/events` and `/calendar/v1/{id}/modelevents`. One sign-in per person in the 15-minute morning rush, through the web apps: guest session, SRP `auth/info` and `auth`, user, addresses, salts, then a session fork pulled by Drive and one pulled by Calendar (11 requests, 5 of them without a session). |
| Working | 30% | At a human pace, per hour: opens 60 folders (children, then their links in batches of 50); views the Calendar week 10 times (four event windows each); uploads 10 small files and 3 files of 1 to 50 MiB (log-uniform, in 4 MiB blocks); downloads 6 of those; creates 2 meetings; reads the user 6 times; makes 2 folders; opens Docs' recent list twice; shares a folder once (share, invite, accept, unshare); walks the whole tree once, as Drive's search does when it builds its index. |
| Writing in Docs | 10% | In rooms of 5 on one document, over the real-time relay's websocket. Each editor sends an update every 2 s. The relay's acknowledgement and the delivery to the other four are timed. |

Each member starts with 4 folders and 100 small files, 20 meetings this
week, and one file of 1 to 50 MiB if they are working. `-speed N` makes
everyone act N times as often, so 1,000 clients at `-speed 4` stand for
4,000 people.

### Set-up

The machine is a 4-vCPU Xeon (2.1 GHz) container, shared with other work,
so expect a few percent of noise. vaultdrive runs as its own process
(`vaultdrive serve`, `GOMAXPROCS=2`) with its default rate limits, pinned
with Postgres 16 to two cores (`taskset -c 0,1`), as on a 2-vCPU server that
runs everything. The load generator runs on the other two cores and drives
it over HTTP with `-url`. Blocks are on local disk. Each person comes from
an address of their own (`X-Forwarded-For`), except in the NAT runs.
`-watch-pid`, `-watch-cpus`, `-watch-dir` and `-watch-db` report the
server's CPU, memory and disk writes, the two cores' use, the data
directory's growth and Postgres's size and connections during the mix.
Runs at speed 1 last 5 minutes; the faster ones last 2 to 3 minutes.

```sh
go run ./tools/loadtest -create-users 1000 -org -data /srv/vd -password 'loadtest password'
GOMAXPROCS=2 taskset -c 0,1 vaultdrive serve -data /srv/vd -listen 127.0.0.1:18080 &
taskset -c 2,3 go run ./tools/loadtest -url http://127.0.0.1:18080 -scenario org -clients 1000 \
  -duration 5m -watch-pid $! -watch-cpus 0,1 -watch-dir /srv/vd -slo default
```

### Results: the real load (speed 1)

| | 300, SQLite | 300, Postgres | 1,000, SQLite | 1,000, Postgres |
|---|---:|---:|---:|---:|
| requests/s (HTTP) | 49 | 50 | 166 | 168 |
| poll core events p50 / p95 / p99 | 1.4 / 2.7 / 4.8 ms | 2.9 / 5.9 / 9.8 ms | 1.6 / 4.6 / 9.4 ms | 2.9 / 9.1 / 19 ms |
| poll volume events p95 | 1.8 ms | 3.8 ms | 4.5 ms | 7.6 ms |
| poll calendar events p95 | 1.3 ms | 2.7 ms | 2.3 ms | 4.7 ms |
| open a folder p95 | 14 ms | 12 ms | 15 ms | 17 ms |
| calendar week view p95 (4 requests) | 12 ms | 21 ms | 17 ms | 24 ms |
| upload small file p95 | 11 ms | 16 ms | 10 ms | 22 ms |
| 4 MiB block up / down p95 | 54 / 21 ms | 73 / 22 ms | 73 / 21 ms | 97 / 24 ms |
| web sign-in p95 (11 requests) | 164 ms | 180 ms | 162 ms | 231 ms |
| Docs update ack p95 / delivery p95 | 2.8 / 2.8 ms | 5.6 / 5.7 ms | 5.1 / 5.4 ms | 10.0 / 10.2 ms |
| errors | 0 | 0 | 0 | 0 |
| vaultdrive CPU (of one core) | 9% | 9% | 29% | 24% |
| both cores busy, incl. Postgres (of 200%) | 27% | 44% | 64% | 78% |
| vaultdrive peak memory (RSS) | 79 MB | 88 MB | 93 to 110 MB | 96 MB |
| Postgres connections, most at once | | 17 | | 17 |
| data directory growth | about 30 MiB/min | 28 MiB/min | 130 to 150 MiB/min | 170 MiB/min |
| database growth | | 1.6 MiB/min | | 5.4 MiB/min |

The data directory grows with the uploads: about 8 to 10 GiB an hour for
1,000 people in this hour, since 300 working people upload three files of
12 MiB on average each. A real day averages far less than the peak hour.

### Results: headroom (1,000 clients, faster)

| | 4,000 people, SQLite | 4,000 people, Postgres | 10,000 people, SQLite | 10,000 people, Postgres |
|---|---:|---:|---:|---:|
| requests/s (HTTP) | 658 | 657 | 1,137 | 1,155 |
| poll core events p95 / p99 | 34 / 66 ms | 99 / 178 ms | 966 ms / 1.2 s | 1.1 / 1.5 s |
| open a folder p95 | 43 ms | 112 ms | 1.0 s | 1.2 s |
| web sign-in p95 | 341 ms | 752 ms | 4.4 s | 5.6 s |
| Docs delivery p95 | 37 ms | 43 ms | 9.7 s | 15.5 s |
| errors | 0 | 0 | 1 (relay closed a slow reader) | 88 (same) |
| vaultdrive CPU / both cores | 99% / 101% | 61% / 141% | 184% / 182% | 90% / 195% |

On two cores the knee is between 4,000 and 10,000 people. At 4,000 every
metadata call still meets its service level. At 10,000 the cores are
saturated and everything queues; the Docs relay degrades first, because
every update is a database write. With Postgres on the same two cores, it
takes about as much CPU as vaultdrive. Give it its own cores, or keep
SQLite, which needs less CPU on one machine at this size.

Without `-tenant-rate-limit -1`, the 4,000-people runs failed 6% of their
requests with 429. The default limit of 30,000 requests a minute per
organization on one node is reached at about 3,000 people at this pace
(166 requests a second per 1,000 people; see sizing.md).

### Service levels

The load-test workflow (`.github/workflows/load.yml`) runs this scenario on
main, nightly and on demand, on SQLite and Postgres: 200 clients at
`-speed 10`, standing for 2,000 people, with `-slo default`. It fails, and
opens the "main is red" issue, when any operation's p95 misses its level
(`tools/loadtest/slo.go`). Operations with fewer than 20 timings are not
judged. `tools/loadtest -scenario org -clients 100 -speed 10 -duration 45s
-seed-files 20 -slo default` runs the same check locally in a minute.

| Operations | p95 at most |
|---|---:|
| every metadata call (polls, listings, user, calendar, sharing steps, uploads of small files, Docs' recent list) | 300 ms |
| a web sign-in (11 requests, two SRP steps) | 1 s |
| a 4 MiB block, up or down | 1 s |
| Docs relay: acknowledgement and delivery | 250 ms |
| connecting to a Docs room | 1 s |

Whole-file operations, a share cycle and the search walk are made of
requests that are judged on their own lines.

### Docs relay under load (2026-12-25)

The load-test workflow failed on main (commit 8aaab74, Postgres) with Docs
acknowledgement and delivery p95 at 250 ms, the service level, while every
metadata call met its own. The relay handled a room's messages one at a
time, each in its own transaction, under the room's lock: a slow write (a
busy CPU, a slow `fsync`) held up every update behind it, and the queue
fed on itself. Every 100 updates it also wrote a commit, which reads and
rewrites the whole document, under the same lock, so the stall grew with
the document. And both writes locked the document's whole volume on
Postgres, so editing waited for every other write to that volume (an
organization's shared drive) and for its other documents.

Now a room stores whatever queued during the previous write in one
transaction (group commit), commits in the background while updates go on,
and locks only the document's link and folders (`FOR SHARE`), which only
trashing, moving or deleting them waits for. Updates are still durable
before they are acknowledged or relayed, in arrival order, and refused for a
deleted or trashed document (`TestUpdatesAreStoredTogetherInOrder`,
`TestUpdatesFlowDuringCommit`, `TestDocsRelayLocksTheDocumentNotTheVolume`).

The org scenario as the workflow runs it (200 clients, `-speed 10`, 90 s,
20 editors in rooms of 5, about 100 updates a second), with the load
generator, vaultdrive and Postgres 16 pinned together to the cores shown, on
a 4-vCPU Xeon (2.1 GHz). Docs acknowledgement, before / after (delivery is
within 1 ms of it):

| | p95 | p99 |
|---|---:|---:|
| 1 core, Postgres (3 runs before, 2 after) | 368 ms, 673 ms, 1.28 s / 204 ms, 200 ms | 745 ms, 1.40 s, 1.82 s / 358 ms, 318 ms |
| 2 cores, Postgres | 21 ms / 16 ms | 86 ms / 56 ms |
| 2 cores, SQLite | 11 ms / 6 ms | 30 ms / 22 ms |
| 4 cores, Postgres | 6 ms / 4 ms | 14 ms / 8 ms |

On one core everything misses its level; before, the Docs tail swung from
run to run as the rooms' queues built up, and after, it stays at about the
level of the metadata calls. Commits still rewrite the whole document, so
a document that is never squashed (the web editor squashes one of more than
500 updates only behind its `DocsClientSquashingEnabled` flag, which this
server does not serve; the load test never squashes) costs more to commit as
it grows, now off the path of
the updates on Postgres; on SQLite a commit still holds the one writer.

### Many people behind one address

Requests without a session are limited to 120 a minute per address, and
failed sign-ins to 30 per 15 minutes. A web sign-in sends 5 requests without
a session. Here, 300 people signed in within 5 minutes from **one** address
(`-nat -rush 5m`), as from an office's NAT, a proxy or a VPN exit.
**225 of 291 sign-ins were refused** (422, code 2028), and 30 mistyped
passwords in a quarter of an hour would lock out the whole office. A
server on the organization's own network, where each person has their own
address, does not have this problem. A hosted server that the staff reach
through one public address does: list that address with
`VAULTDRIVE_SHARED_ADDRESSES`, which gives it its people's allowances
(pull request 353), or meanwhile raise `VAULTDRIVE_RATE_LIMIT` (sizing.md).

### What this test found and fixed

| Problem | Effect | Fix |
|---|---|---|
| Every volume event poll listed the volume's invitations of people without an account by reading every share on the server (no index on `shares.volume_id`) | at 4,000 people this one query took 14% of the server's CPU, and the cost per poll grew with the number of shares of everyone | index `shares_volume`; `TestVolumePollFindsSharesByIndex`; `BenchmarkConvertibleExternal` 580 to 27 µs. At 4,000 people, volume polls p50 went from 5.8 to 2.6 ms and p95 from 27 to 17 ms |
| The collector listed every block file and ran one query per file, and read every block row in its write transaction, every 10 minutes | 2 to 3 s per run with 100,000 blocks (8 GB); this grows with the data stored, not with use | sweeps in batches and at most hourly, and indexes on drafts (pull request 352) |
| The per-address limits counted a whole office behind NAT as one person | most morning sign-ins refused | `VAULTDRIVE_SHARED_ADDRESSES` (pull request 353, waiting for its security review) |

### Where the time goes now

The CPU profile at 4,000 people on SQLite (`LOADTEST_CPUPROFILE`):

- **Preparing SQLite statements: about a quarter of the server's CPU.**
  The pure-Go driver prepares every statement again. A statement cache per
  connection would be the largest single gain on SQLite; Postgres (pgx)
  caches statements already.
- **Core event polls: 21% of the server's CPU**, mostly rebuilding the User object
  to compare it with the last one sent (including the used space).
- **Looking up the session on every request: 15%**, one indexed query
  whose cost is mostly that statement preparation.
- The SRP lookup at sign-in reads the whole `users` table on Postgres (the
  name-or-address condition uses no index; `enable_seqscan=off` shows it).
  This costs nothing at 1,000 users but grows with the number of accounts.

## One small server: how many people (2026-12-11)

**A 2-vCPU, 4 GB server running vaultdrive, Postgres and an S3 service
together handles about 4,000 to 5,000 people actively using the web app:
at 4,000 every operation's p99 is under 150 ms except 4 MiB uploads
(340 ms). At 6,000 it is at the knee (polls p99 450 ms, uploads 1 s), and
at 8,000 the two cores are saturated (polls p99 1.4 s). Nothing failed at
any level; past the knee everything waits.**
On a server shared with other services (ranlab.dev also runs a VPN and other
apps), count on about half: 2,000 to 2,500 active people.

"Active" is the `active` scenario: a browser tab open and in use, which
polls the core and volume event loops every 30 s and, per hour, opens 60
folders, uploads 12 small files and six 4 MiB files, downloads twelve
4 MiB files, makes 3 folders, reads the user 12 times, shares once, signs
in to chat twice and signs in once (6 operations a minute in all). People
who are signed in but idle cost far less (4 polls a minute each).

### Set-up

A 4-vCPU Xeon (2.1 GHz) container. vaultdrive (`GOMAXPROCS=2`), Postgres 16
(`shared_buffers=512MB`) and SeaweedFS's S3 server all pinned to the same two
cores with `taskset`, as on a 2-vCPU server that runs everything; the load
generator on the other two. 5,000 users, made with `-create-users`. The
rate limits are off (`-rate-limit -1 -session-rate-limit -1
-tenant-rate-limit -1`) because every simulated person comes from one
address. Each step ran 30 s (120 s for `active`).

### People at a human pace (`active`, with the fixes below)

| People | ops/s | blocks MiB/s (up + down) | all ops p99 | core poll p95 / p99 | 4 MiB upload p99 | errors | server CPU (of 200%) |
|---:|---:|---:|---:|---:|---:|---:|---|
| 1,000 | 104 | 8.6 | 76 ms | 6 / 10 ms | 110 ms | 0 | |
| 2,000 | 207 | 18.7 | 95 ms | 10 / 21 ms | 165 ms | 0 | |
| 4,000 | 420 | 40.0 | 145 ms | 32 / 68 ms | 337 ms | 0 | |
| 6,000 | 614 | 52.9 | | 141 / 451 ms | 1.07 s | 0 | 165%: vaultdrive 55, Postgres 52, SeaweedFS 54 |
| 8,000 | 801 | 68.9 | | 847 ms / 1.40 s | 2.33 s | 0 | 185%: vaultdrive 62, Postgres 60, SeaweedFS 65 |

At 8,000 the queue shows: event polls p95 850 ms and p99 1.4 s, folder
listings p99 1.2 s, 4 MiB uploads p99 2.3 s. Nothing fails; everything
waits. 6,000 and 8,000 are 4,000 clients each acting 1.5 and 2 times as
often as one person (`-speed`). SeaweedFS takes a third of the CPU at that
point; with blocks on local disk or an S3 service elsewhere, the same two
cores go further.

### One path at a time, before and after the fixes

| Scenario | Clients | Before | After |
|---|---:|---|---|
| `web` (closed loop) | 10 | 259 ops/s, p50 31 ms | 732 ops/s, p50 10 ms |
| `web` | 200 | 1,020 ops/s, p99 535 ms | 1,060 ops/s, p99 495 ms |
| `signin` | 64 | 20 sign-ins/s | 29 sign-ins/s (the load generator's limit) |
| `blocks`, 16 MiB files | 48 | 132 MiB/s, upload p99 10 s, **1.4 GB RSS** | 203 MiB/s, upload p99 ~8 s, **630 MB RSS** |
| `share` | 128 | 179 share cycles/s (7 requests each), p99 1.2 s | |
| `chat` | 128 | 5,361 chat sign-ins/s, p99 64 ms | |
| `office`, rooms of 5, 2 edits/s each | 1,000 | | 1,954 edits/s in, 9,671 deliveries/s, delivery p99 1.3 ms |

- **Sign-in** costs the server about 32 ms of CPU (vaultdrive 29 ms,
  Postgres 3 ms; measured at 29.6 sign-ins a second, which is what the load
  generator could send). Nearly all of it is go-srp's constant-time
  exponentiations in `auth/info` and `auth`, which stay as they are. Two
  cores therefore sign in at most about 60 people a second: a morning rush
  of 3,600 people in one minute.
- **Chat sign-in** only signs a short token: 5,000 a second.
- **Co-edit relay** is not a limit: 1,000 editors in 200 files used 28% of
  one core and 240 MB, and deliveries stayed under 2 ms at p99.
- **Block transfer** is bounded by CPU shared with the S3 service: about
  200 MiB/s up and down together on two cores.
- **Sharing** is about 1,250 requests a second, like the web mix.

### What the load test found and fixed

| Problem | Effect | Fix |
|---|---|---|
| `database/sql` keeps 2 idle connections unless told otherwise; the pool allows 16 (Postgres) or 8 (SQLite) | under any concurrency nearly every query closed a connection and opened a new one: on Postgres a new backend process, a handshake and an empty statement cache. The forked backends' CPU never showed in the server's own numbers | keep the whole pool idle (`SetMaxIdleConns`); `TestPoolKeepsConnections`. 3 times the throughput at light load, blocks +50% |
| Every uploaded block is read into memory before it is stored, with no cap, and the buffer grew by doubling | 240 block uploads in flight (48 people sending 5 blocks each) took the server to 1.4 GB; a few hundred more would take a 4 GB server out of memory | at most 64 blocks in memory at once (`Config.MaxBlockBuffers`), further uploads wait unread; the buffer is sized from `Content-Length`; `TestBlockUploadsWaitForMemory`. 630 MB at the same load |
| The office relay capped each room's log at 64 MiB, but not all rooms together, and keeps rooms a day after the last editor leaves | a few dozen files with large unsaved edits (pasted images) could take a small server out of memory | fixed at the same time by the office relay limits (#261): all rooms' logs together capped at 512 MiB, and connections per room and per user capped |
| Each chat sign-in queued behind one process-wide lock, and while the chat server failed, every queued sign-in retried the whole organization sync in turn | a burst of chat sign-ins during a chat outage piled up goroutines that kept hitting the chat server long after | one sync per organization at a time, none for a minute after a failure; `TestChatOrganizationSyncFailureBackoff` |

### Where it breaks, in order

1. **CPU.** Every path is CPU-bound on two cores, shared about equally
   between vaultdrive, Postgres and the S3 service once uploads are in the
   mix. Moving Postgres or S3 to another machine is the first step up.
2. **Event polls** are two thirds of all requests; core polls are the
   costliest read (they rebuild the User object to compare it). They are the
   first to slow down: p95 grows from 32 ms at 4,000 people to 141 ms at
   6,000 and 850 ms at 8,000.
3. **Sign-in rush**: about 60 a second on two cores (above).
4. **Memory** is no longer the first limit: with the caps, RSS stayed under
   650 MB in every run, including 240 uploads in flight.

### What pins people to one node

Running two nodes behind a load balancer needs the per-node state in
docs/architecture.md, section 7, moved first. The load test found more of it
than was listed there: the office co-edit rooms, sign-up email codes,
second-factor failure counters, recently answered invitations and the chat
organization sync, now in that table. Until then, one node per deployment,
or session affinity at the proxy (by `x-pm-uid`, and by file for the
websockets).

### Mirrored block storage (2026-12-11)

`-scenario blocks -clients 20 -duration 20s`, in-process server on SQLite,
4-vCPU container, 16 MiB files in 4 MiB blocks; the mirror is a second
directory on the same disk (`-blocks-mirror data`):

| Block store | ops/s | MiB/s up / down | upload p99 | download p99 | errors |
|---|---:|---:|---:|---:|---:|
| one directory | 476 | 762 / 762 | 252 ms | 125 ms | 0 |
| mirrored to a second directory | 405 | 648 / 648 | 285 ms | 128 ms | 0 |

Every block is written twice (at once, to both stores), so uploads cost
about 15% more on a shared disk; downloads read one store and are
unchanged. With the stores on different disks or services the two writes
overlap and the cost is the slower store's latency.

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
