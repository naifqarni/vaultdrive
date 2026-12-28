# Architecture

This page describes what vaultdrive is built to be, how far the code is from
it, and the order in which the gaps get closed. It is the reference for any
change that touches sessions, data access, the schema, scaling or operations.
The [protocol notes](#what-the-clients-expect) at the end describe what the
Proton clients expect and do not change with the design.

How the product's parts relate (accounts, organizations, administrators,
sharing, logs, email, the web apps), and the organization-first target, are in
[system-map.md](system-map.md).

vaultdrive started route by route: every call the web, Android, Windows and
SDK clients make has a handler and a contract test. That made the clients work,
but the server around those handlers was never designed as a whole. The result
shows in production as bugs that no single route explains: sessions that end for
no visible reason, Docs asking for a sign-in that Drive already has, and Drive
breaking after signing in again. This document fixes the design first and then
the code.

## 1. Target

### Scale

The design point is **one million registered accounts** on one deployment,
with headroom to ten million by adding nodes rather than by redesigning.

| Quantity | Design value | Reasoning |
|---|---:|---|
| Registered accounts | 1,000,000 | |
| Daily active | 150,000 | 15% |
| Concurrent signed-in clients at peak | 40,000 | web tabs, desktop sync, phones |
| Event polls | 2,700 req/s | each client polls core and volume events about every 30 s |
| Interactive API calls | 1,500 req/s | browsing, renames, shares, Docs |
| Block uploads and downloads | 800 req/s, 3 Gbit/s | 4 MiB blocks, mostly photos and sync |
| Links (files and folders) | 2 billion | 2,000 per account on average |
| Metadata | ~2 TB | ~1 KB of ciphertext per link, plus revisions and blocks |
| Blobs | ~5 PB | 5 GB per account on average |

These are planning numbers, not measurements. The load tests (section 9) are
written to reproduce this mix at 1/20 scale on one node, so that each node's
share is measured, and the total is reached by adding nodes.

### Service levels

| Objective | Target |
|---|---|
| Metadata reads (listings, events, user, keys), p99 | < 100 ms at the server |
| Metadata writes (create, rename, move, commit), p99 | < 250 ms |
| Session check per request | one indexed read, or a cache hit |
| Availability of the API | 99.9% per month |
| Signed-in session survives | until the user signs out, revokes it, or it is idle longer than its lifetime; never because of a race, a restart, a deploy, or a second tab |
| Data durability | committed metadata survives the loss of any one node; blobs live in S3 with its durability |

### Principles

1. **Stateless API nodes.** Any node can serve any request. Nothing a client
   depends on lives only in one process's memory.
2. **Postgres is the system of record.** It is the only database (SQLite
   was removed in December 2026).
3. **Blobs never touch the database.** Blocks go to S3-compatible storage
   (or a directory in single-node mode).
4. **Every request carries a context.** Its deadline and cancellation reach
   every query, and its request ID reaches every log line.
5. **Data access goes through one layer.** Handlers say what they need;
   the layer owns the SQL, the transactions and the caching.
6. **Measured, not assumed.** Every route has latency and error metrics, and
   the load tests run in CI at a small scale and on demand at full scale.

## 2. Where the code is today

| Area | Today | Gap to the target |
|---|---|---|
| Process model | one binary, one process | in-memory state (below) pins clients to a process |
| Metadata | Postgres (`-db`); handlers still write `?` placeholders, which the store numbers `$1, $2, ...` (`internal/store/postgres.go`); schema in versioned migrations | Postgres-first schema and indexes |
| Blobs | files in `data/blocks/` by default, or any S3-compatible bucket (`-blocks`, `internal/blobstore`) | none |
| Data access | ~580 SQL statements inline in handlers | no layer, no reuse, no unit seam |
| Context | no request context reaches the database (`noctx`: 425 call sites) | cancellations and deadlines are lost |
| Sessions | idempotent refresh with a grace window, reuse detection, idle lifetime, forks that outlive an expired parent (migration 0004) | session list metadata (client name), shared SRP state |
| In-memory state | SRP challenges, sign-in failure counters, rate-limit buckets, used WebAuthn challenges, Docs rooms | breaks with two nodes |
| Quota | `SUM(size)` over every block of the user on every `GET /core/v4/users` | linear in a user's data, on a hot route |
| Background work | garbage collector ticker in every process | duplicated work with several nodes |
| Observability | `slog` text logs of internal errors only | no request ID, no access log, no metrics, no tracing |
| Rate limiting | per-address token bucket for routes without a session, per-process | no per-session or per-user limits; not shared across nodes |
| Load tests | none | no numbers |

## 3. Sessions and authentication

### What goes wrong today

The live alpha shows three symptoms. Each has a cause in the session code:

1. **Random sign-outs.** `authRefresh` and `setCookies` replace the access and
   refresh hashes on every refresh, and the old refresh token stops working at
   once. A web client refreshes from every tab, and Drive and Docs on the same
   host share the `REFRESH-<uid>` cookie. When two refreshes overlap, the
   second one presents a token that was valid a moment ago, gets
   `10013 Invalid refresh token`, and the client signs the user out. Any
   network failure between the server's rotation and the client storing the
   new cookie has the same effect: the client is left holding only the old
   token.
2. **Docs asks for the username again.** Docs and Drive on their own hosts each
   need a session of their own, handed over by a fork from the Account app.
   When that hand-over is missing or fails, the client falls back to its own
   sign-in page. (The SSO hand-over landed in PR 56; the deploy thread is
   rolling it out.)
3. **Drive broken after signing in again.** `endSession` deletes a session
   *and every session forked from it*. Signing out on one host, or a parent
   session reaching its absolute lifetime, silently ends the Drive and Docs
   sessions forked from it on the other hosts. Those apps keep their stored
   UID and key blob, call the API with a dead session, and get errors instead
   of a clean sign-in.

### Target model

A **session** is one signed-in client: one browser app on one host, one
desktop install, one phone. It has:

| Field | Meaning |
|---|---|
| `uid` | public identifier, sent as `x-pm-uid` |
| `user_id` | the account; empty for a guest session used during sign-up |
| `access_hash`, `access_expires` | SHA-256 of the current access token and its expiry (24 h) |
| `refresh_hash` | SHA-256 of the current refresh token |
| `prev_access_hash`, `prev_refresh_hash`, `rotated_at` | the pair replaced by the last refresh, accepted for a **grace window** after `rotated_at` |
| `family` | the sign-in this session descends from; forks share the parent's family |
| `parent_uid` | the session this one was forked from, if any |
| `scopes` | `full`, or a limited scope (`twofactor`, `mnemonic`, guest) |
| `created`, `last_used` | for the absolute and idle lifetimes |
| `client` | app version and user agent from the first request, for the session list |

**Lifetimes.**

| Token | Lifetime | Notes |
|---|---|---|
| Access token | 24 h | refreshed by the client on 401 |
| Refresh token | until the session ends | rotated on each use |
| Idle lifetime | 90 days without a refresh | `SessionIdleTimeout`; a client in use refreshes at least daily |
| Absolute lifetime | 180 days from the sign-in | refreshing cannot extend it; forks keep the sign-in time of their parent; `SessionMaxAge` |
| Refresh grace window | 2 minutes | see below |
| Password scope | 10 minutes | after re-entering the password |
| Fork selector | 10 minutes, single use | |

**Idempotent refresh.** The new token pair is an HMAC, under a server key,
of the refresh token presented. Every caller that presents the same refresh
token therefore gets the *same* new pair: two tabs, Drive and Docs sharing the
`REFRESH-` cookie, or a client retrying after a lost response all end with
tokens that work, and with cookies it does not matter which response the
browser stores last. The replaced pair is kept as `prev_*`. The previous
access token works for the 2-minute grace window, so requests in flight when
the refresh lands do not fail. The previous refresh token can be replayed
during the window, or later as long as the new pair has never been used
(`current_used`), which covers a response that never reached the client.

**Reuse detection.** The previous refresh token presented after the window,
once the new pair has been used, means someone else holds a copy. The session
and the sessions forked from it end, and the client gets `10013`. This is the
refresh-rotation rule of the OAuth 2.0 Security BCP (section 4.14), made safe
for real clients by the replay rule above. A token that was never issued is
refused with `10013` and changes nothing.

**Forks.** A fork creates an independent session with its own tokens. Ending
a session ends its forks only when the user asked for it: signing out
(`DELETE /auth/v4`) and revoking a session in the session list end the session
and its descendants, because the user means "sign me out here and in the apps
I opened from here". A session that expires, idles out or fails its second
factor ends alone, and its forks are detached and keep working.

**Revocation** is immediate: the session row is deleted, and every node checks
the row on each request (or a cache entry that is invalidated on delete, see
below), so a revoked token stops working on the next request.

**Cross-host.** Each host (account., drive., docs.) holds its own session,
created by a fork from the Account app, with cookies scoped to its own host.
No cookie is shared between hosts. Signing in on one host and opening another
goes through the fork hand-over, never through a second password prompt.

**Per-request cost.** The session check is one primary-key read of `sessions`
joined with `session_limits`, plus one write per refresh the first time the
new pair is used. At the target
rate (~4,000 req/s) that is one indexed read per request, which Postgres serves
from memory. A per-node cache of verified sessions (5 s TTL, keyed by UID and
token hash) is added only if the load tests show the read matters; revocation
latency is then at most the TTL.

## 3a. Organizations and tenant isolation

vaultdrive is sold mainly to organizations. An **organization is the tenant**:
every user belongs to exactly one tenant (a user who signs up alone gets a
tenant of one), and no request may read or change another tenant's data unless
a share explicitly crosses the boundary.

### What isolates tenants today

The encryption model already does most of the work. Every file, folder name
and key is ciphertext under keys only the members hold, so a server bug that
leaked a row from another tenant would leak ciphertext, not content. The
server's access checks (`checkVolume`, share membership, public-link sessions)
decide who may *read and change* those rows. They are correct per route and
pinned by the contract tests, but they are written once per handler, and
nothing below the handler enforces them. That is the gap.

### Target

1. **A tenant ID on every row.** `users` gets `tenant_id`; every table that
   holds tenant data (`volumes`, `shares`, `links`, `revisions`, `blocks`,
   `events`, `members`, `invitations`, `share_urls`, Docs tables, sessions)
   carries `tenant_id`, set on insert from the owning volume or user and never
   changed. Existing data is backfilled from the volume owner's organization.
2. **Enforced in the data-access layer.** Every store method takes a `Scope`
   (tenant ID, user ID) from the authenticated session and adds
   `tenant_id = $scope` to its queries. A handler cannot reach the database
   without one; the few cross-tenant reads (a share to a user of another
   tenant, public links, public keys of an address) are separate, named
   methods that check the share or link first, so every crossing is in one
   reviewable place.
3. **Postgres row-level security as a second guard.** Each connection runs
   `SET LOCAL app.tenant_id = ...` at the start of its transaction, and every
   tenant table has a policy `USING (tenant_id = current_setting('app.tenant_id'))`.
   The application role is not the table owner and has no `BYPASSRLS`, so a
   query that forgot its tenant filter returns nothing instead of another
   tenant's rows. Cross-tenant methods run as a separate role whose policies
   allow only the share and link joins they need.
4. **Per-tenant storage.** Block object keys are prefixed with the tenant ID
   (`t/<tenant>/<block>`), so a tenant's data can be listed, exported, moved or
   deleted as a unit. A tenant can be given its own bucket, and its own
   server-side encryption key (S3 SSE-KMS key ID per tenant), for customers
   that require it. Blocks are already client-side encrypted, so this is
   defence in depth and data-residency control, not the primary protection.
5. **Per-tenant quotas and rate limits.** The organization's storage pool
   (already `OrgMaxSpace`) is enforced from the used-space counters of its
   volumes, in the same transaction as each commit. Rate limits gain a tenant
   key (section 8), so one tenant's runaway sync client cannot starve the
   others.
6. **A tenant-scoped audit log.** An append-only `audit_events` table
   (tenant, time, actor user and session, action, target IDs, client address,
   request ID) records security-relevant actions: sign-in and sign-out,
   session revocation, password and 2FA changes, member invite and removal,
   role changes, sharing and public-link changes, and deletions. Organization
   admins read their own tenant's log through an admin route; nobody reads
   another tenant's. Names and contents stay encrypted, so the log holds IDs,
   not file names. Retention is per tenant (default one year, chosen by the organization's
   administrators, docs/retention.md).
7. **Dedicated deployments.** Because every query is tenant-scoped and every
   object key is tenant-prefixed, a large or regulated customer can be moved to
   its own database and bucket by copying its rows and objects and pointing a
   routing table (`tenant_id -> database URL, bucket`) at the new place. The
   API nodes stay shared or are dedicated too; the clients see no difference,
   since a tenant's users all sign in on the same host names.
8. **Cross-tenant isolation tests.** A test suite creates two tenants with
   members, shares, public links, Docs and photos, then calls every route as a
   member of tenant A with the IDs of tenant B's objects, and asserts each call
   is refused with the same answer as for an ID that does not exist (no
   existence oracle). The route list comes from the server, so a new route is
   covered automatically, and the suite runs again on Postgres with RLS on and
   the application's own filters stubbed out, to prove the second guard holds
   by itself.

### Status

- `users.tenant_id` and `volumes.tenant_id` exist (schema in
  `internal/store/migrations/20261227000000_schema.sql`). Database
  triggers set them on insert and move a user and all of their volumes when
  they join, change or leave an organization, whichever code path does it.
  Every drive row belongs to one volume, so the volume's tenant is the row's.
  An account outside any organization is its own tenant until the server
  creates its organization of one; that, like joining an organization, is a
  tenant move done in the membership's transaction.
- The authenticated request carries its tenant (`ctx.tenantID`), read in the
  same query as the session, at no extra cost.
- The per-tenant rate limit (section 8) is on.
- The audit log records sign-in, sign-out, the second factor, session
  revocation, password, key and recovery changes, 2FA changes, member
  creation, deletion, invitation, role, quota and state changes, admin
  sign-in as a member, joining and leaving an organization, sharing,
  public links and permanent deletion. Audited routes are one table in
  `internal/server/audit.go`, recorded after the handler succeeds, and a test
  checks every entry is a registered route.
- Quotas: an organization's pool (`OrgMaxSpace`) is shared out as per-member
  quotas whose sum is checked on every assignment, and each upload is checked
  against its member's quota, so the pool cannot be exceeded.
- Isolation tests (item 8): `TestCrossOrganizationSweep` calls every route as
  another organization's administrator with a real organization's IDs, and
  fails when a route has a path parameter it cannot fill. It runs on
  Postgres, with the scope check and RLS below on. What separates
  organizations today, and what does not yet, is summed up for buyers in
  [isolation.md](isolation.md).
- Item 2, built differently: the scope is enforced by the database driver,
  not by store method signatures, so the ~1,250 existing queries keep their
  SQL. `store.Scope` is either the tenants a request may touch or a named
  system crossing, carried by the context of the statement or of its
  transaction (`internal/store/scope.go`). The driver wrapper
  (`internal/store/guard.go`) fails any statement that names a table in
  `store.ScopedTables` (every table holding a volume's, share's, link's or
  public link's rows) without a scope, with `store.ErrNoScope`. Handlers query through
  `c.db()` and `c.bg()`, which carry the request's scope: the caller's
  tenant plus, on Postgres, the tenants of shares they are a member of or
  invited to; for a public link, the link owner's tenant. Every crossing is
  a `store.System(ctx, reason)` or `st.SystemQ(reason)` call, so
  `grep -rn 'SystemQ(\|store.System('` lists them. Rows keep their tenant
  through their volume rather than a `tenant_id` column of their own (item
  1 is not built): volume IDs are fixed for a row's life and indexed.
- Item 3: on Postgres the server creates a role `<db user>_rls` (no login,
  no `BYPASSRLS`), grants it to its own user, and gives every scoped table a
  policy (`vd_scope_v1`, `internal/store/rls.go`): a volume is visible when
  its `tenant_id` is in the `app.tenants` setting, any other row when its
  volume, share or link is visible. Tenant-scoped statements run as that
  role; the guard sets the role and `app.tenants` on the connection only when
  they differ from the connection's last ones (`SET LOCAL` equivalents
  inside a transaction), so a connection kept by one tenant costs nothing
  more per statement. System-scoped statements and migrations run as the
  owner. Trigger functions run as their owner (`SECURITY DEFINER`, fixed
  `search_path`), so tenant moves still update every volume. If the user
  may not create or take on the role, or the role bypasses RLS, the store
  does not open and the server does not start (fail closed; the error
  names the statements an administrator runs).
  `TestPostgresRowLevelSecurity` shows a query without any filter seeing
  only its tenant's rows. Not yet done from item 8: running the sweep with
  the application's own filters stubbed out.

## 4. Request pipeline

Every request goes through the same middleware, in this order:

1. **Recover** a handler panic into a logged JSON 500 (exists).
2. **Request ID**: take `X-Request-ID` from a trusted proxy or make one; echo
   it in the response header; put it in the context and the logger.
3. **Access log**: one structured line per request at the end, with method,
   route pattern (not the raw path, which holds IDs), status, API code,
   duration, bytes, user ID and session UID hash. Off by default in
   single-node mode, on in production.
4. **Metrics**: per route pattern, a request counter by status class and API
   code, and a latency histogram.
5. **Deadline**: JSON routes get a 30 s context deadline; block transfers and
   WebSockets none.
6. **Rate limit**: per address without a session (exists), per session and per
   user with one (section 8).
7. **Authenticate** and put the session in the context.
8. **Handler**, which passes `ctx.Context()` to every query.

## 5. Data access

All SQL moves out of the handlers into `internal/store`, area by area, behind
the existing contract tests:

```
internal/store
  store.go          Open, Tx, ID helpers, dialect
  sessions.go       Sessions: Get, Create, Rotate, End, EndFamily, List
  users.go          Users, keys, addresses, settings
  links.go          Links: Get, Children, Create, Move, Rename, Trash
  revisions.go      Revisions and blocks
  shares.go         Shares, members, invitations, URLs
  events.go         Volume and user event logs
  quota.go          Used space counters
```

Rules (`internal/store/querier.go`; bookmarks are the first area moved):

- Every function takes a `context.Context` first and uses `QueryContext` and
  `ExecContext`. Reads stop when the context is cancelled; writes run with
  `context.WithoutCancel`, so a client that goes away never leaves half a
  change.
- Functions take a `store.Querier` (the request's `c.db()`, or a `*sql.Tx`),
  so a handler can compose several in one transaction.
- `noctx`, `errcheck` and `sqlclosecheck` are enforced on each file as its
  area moves (`.golangci.yml`).
- Methods return typed structs, not `map[string]any`; the JSON shape the
  clients expect stays in the handlers.
- A not-found result is `store.ErrNotFound`, mapped to `2501` in one place.
- A method that every request needs (the session check, the user's volume)
  is measured by the load tests before anyone adds a cache.

The session store goes first, because the session fixes need it; then links,
revisions and blocks, which carry most of the traffic.

## 6. Schema

Schema changes are versioned migrations in `internal/store/migrations/`
(`YYYYMMDDHHMMSS_name.sql`), in plain Postgres SQL. `20261227000000_schema.sql`
holds the whole schema as it stood then.

### Indexes the hot paths need

| Query | Index today | Needed |
|---|---|---|
| Sessions of a user (session list, revoke all) | none, full scan | `sessions(user_id)` |
| Forks of a session (`endSession`) | none, full scan of `session_info` | `session_info(parent_uid)` |
| Volumes of a user (quota, every Drive bootstrap) | none | `volumes(user_id)` |
| Addresses and keys of a user (every sign-in and bootstrap) | none | `addresses(user_id)`, `address_keys(address_id)`, `user_keys(user_id)` |
| Blocks of a volume (quota, GC) | none | `blocks(volume_id, uploaded)` |
| Invitations of a user ("shared with me") | none | `invitations(invitee_user_id)` |
| Events cleanup by time | none | `events(created)`, `user_events(created)` |

### Used space

`GET /core/v4/users` sums the size of every uploaded block of the user. At
5,000 blocks per user that is a 5,000-row scan on one of the most frequent
calls. Target: a `used_space` counter per volume, changed in the same
transaction that commits or deletes a revision, and a periodic reconciliation
job that recomputes it and logs any drift.

### Event logs

`events` and `user_events` keep 90 days (docs/retention.md): older rows are
deleted in batches, the highest deleted ID of each stream is kept as its
floor, and a cursor below it is told to reload everything (Refresh, or 2061
on the legacy drive route). Target at larger deployments: on Postgres,
partition `events` by month so deleting is dropping a partition.

### Postgres specifics

- Identifiers stay text (the clients see them); primary keys are B-tree on
  text, which is fine at this size.
- Connections: direct, or through a session-mode pooler only. Transaction-mode
  pooling breaks the guard's per-connection RLS settings, session advisory
  locks and `LISTEN` (storage.md, "Connection poolers"; sizing in
  multiple-servers.md, "Database connections").
- Read replicas are not needed at the target scale; the design keeps them
  possible by routing read-only store methods through a separate `Querier`.

## 7. Horizontal scaling

With the session fixes, Postgres and S3 in place, these are what still pin a
client to one node, and where each moves:

| State | Today | Target |
|---|---|---|
| SRP challenge between `auth/info` and `auth` | memory, 5 min | `srp_challenges` table, deleted on use or expiry. The challenge is the server's ephemeral secret, so it is stored encrypted with the server key |
| Sign-in failure counters | memory | `auth_failures` table keyed by address and account, with a window |
| Rate-limit buckets | memory | stay per node, with the per-node rate divided by the node count (good enough for abuse control); a shared store only if needed |
| Used WebAuthn challenges | memory | table with expiry |
| Docs real-time rooms | memory, one hub | route a document's WebSocket to one node by consistent hashing on the document ID at the proxy, and fan updates out through Postgres `LISTEN/NOTIFY` so a second node can join |
| Office co-edit rooms (`internal/officerelay`) | memory, one hub, kept a day after the last editor leaves | as Docs rooms: route `/drive/v2/office/ws` by the file's link ID at the proxy. The unsaved log is lost when the node restarts; editors reload the saved file |
| Sign-up email codes | memory, by address | `email_codes` table with expiry; until then sign-up must reach the node that sent the code |
| Wrong second factors per session | memory | `auth_failures` table, with the sign-in failure counters |
| Recently answered invitations (2 min grace, `invitation_answered.go`) | memory | read from the invitation row (kept with its answer and time) instead; until then a client that lands on another node may see "Some invitations could not be loaded" right after accepting |
| Organization sync to the chat server | one per organization per node | an advisory lock per organization, so two nodes do not sync one organization at once |
| Block upload buffers (`MaxBlockBuffers`) | per node, by design | stays per node: it bounds that node's memory |
| Garbage collector | ticker in every process | one leader per run, chosen with a Postgres advisory lock (`pg_try_advisory_lock`) |
| Storage-token key, Docs token key | `meta` table | shared already |

After that, nodes sit behind any HTTP load balancer with no session affinity,
and a deploy is a rolling restart.

**Event fan-out.** Clients poll; there is no push to fan out except Docs. The
poll is one indexed range read (`events(volume_id, id)`), which scales with
Postgres. A per-volume "latest event ID" cache is added if the load tests show
polling dominates.

## 8. Rate limiting

| Limit | Key | Default | Answer |
|---|---|---|---|
| Requests without a session | client address | 120/min | `422 2028` (exists) |
| Failed sign-ins | address, account | 30 and 100 per 15 min (exists) | `422 2028` |
| Requests with a session | session | 1,200/min, burst 600 (`-session-rate-limit`), per node | `429` with `Retry-After` |
| Requests per tenant | organization (or an account outside one) | 30,000/min, burst 15,000 (`-tenant-rate-limit`), per node | `429` with `Retry-After` |
| Writes per user | user | 120/min | `429` with `Retry-After` |
| Block uploads per user | user | 50 GB/day | `422` quota code |

The web and Android clients back off on `429` with `Retry-After`; the Windows
client blocks the host on a 429, which is why the unauthenticated limits answer
`422`. The session and user limits are high enough that only a runaway client
reaches them.

## 9. Observability

- **Logs**: JSON (`-log-format json`) in production, text locally. Every line
  carries the request ID.
- **Metrics**: Prometheus on a separate listener (`-metrics-addr`, off by
  default): `vaultdrive_http_requests_total{route,status,code}`,
  `vaultdrive_http_request_duration_seconds{route}`,
  `vaultdrive_http_in_flight`, database pool stats, block bytes in and out,
  sign-ins, refreshes, refresh-grace hits and reuse detections, sessions
  ended by reason, totals (users, sessions, stored bytes, data disk), Go
  runtime, internal errors and panics by route. The refresh and session-end
  counters are what would have shown the logout bug in production. The
  monitoring stack, dashboard and alerts are in docs/monitoring.md.
- **Tracing**: OpenTelemetry spans per request and per store method, exported
  over OTLP when `OTEL_EXPORTER_OTLP_ENDPOINT` is set; a no-op otherwise.
- **Health**: `/healthz` (process up) and `/readyz` (database and blob store
  reachable) for the load balancer.

## 10. Load tests

`tools/loadtest` drives the server with simulated clients doing what the web
client does, in the proportions of section 1: sign in, poll events every 30 s,
list folders, upload and download blocks, rename, share. It reports
throughput and p50/p95/p99 per route, and fails if a route exceeds the
service levels. CI runs it at a small scale against Postgres to catch
regressions; the full run is manual, against Postgres and S3, and its
results are recorded in [performance.md](performance.md).

## 11. Delivery

Each step is one pull request with tests, merged when CI passes.

| # | Step | Depends on |
|---|---|---|
| 1 | This document | |
| 2 | Request pipeline: request IDs, access log, JSON logs, Prometheus metrics, health and readiness | |
| 3 | Context propagation through the store (`ctx.Context()`, `*Context` calls), first for sessions | |
| 4 | Session model: idempotent refresh, grace window, reuse detection, idle lifetime, forks that end alone on expiry, one-read session check, session indexes | PR 52 (migrations) |
| 5 | Shared ephemeral state: SRP challenges, failure counters, WebAuthn challenges in the database | PR 52 |
| 6 | Used-space counter and missing indexes | PR 52 |
| 7 | Per-session and per-user rate limits | 2 |
| 8 | Load-test tool and baseline numbers | 2 |
| 9 | Data-access layer for links, revisions and blocks | 3 |
| 10 | GC leader lock, event retention | PR 28 (Postgres) |
| 11 | Docs relay across nodes | PR 28 |
| 12 | Tracing | 2, 3 |
| 13 | Cross-tenant isolation test suite over every route | |
| 14 | Tenant ID on users and volumes, kept by triggers (done); scoped store methods and the column on the remaining tables | 9 |
| 15 | Postgres row-level security policies | 14, PR 28 |
| 16 | Tenant-prefixed block keys, per-tenant bucket and SSE key | PR 28 |
| 17 | Audit log (recording done); its admin route | 14 |
| 18 | Tenant routing for dedicated deployments | 14, 16 |

Ownership: the storage thread owns the Postgres driver and S3 (PR 28) and the
migration runner (PR 52); this plan builds on both and does not change them.

## What the clients expect

The open-source Drive clients talk to one JSON API over HTTPS. Every response is a JSON object with a numeric `Code` (1000 for success, 1001 for a batch of per-item results). Errors use HTTP 422 with a `Code`, an `Error` text and sometimes `Details`. A session is identified by two headers: `x-pm-uid` and `Authorization: Bearer <access token>`, or, for the web apps, by HttpOnly `AUTH-<uid>` and `REFRESH-<uid>` cookies.

The API has two parts:

- **Account** (`/core/v4/...`, `/auth/v4/...`): SRP login, token refresh, the user's keys, addresses and key salts, and public keys of other users.
- **Drive** (`/drive/...`): volumes, shares, links (files and folders), revisions, blocks, trash, sharing and events.

File data does not go through the JSON API. The server hands out a URL and a short-lived token per block (1 hour to download, 2 hours to upload, and only while the session that asked for it lasts), and the client sends or fetches the encrypted block there with a `pm-storage-token` header.

### The encryption model, from the server's side

All of this is done by the client. The server stores the results as opaque text.

| Thing | Encrypted with | Stored by the server |
|---|---|---|
| Login password | never sent (SRP) | SRP salt and verifier |
| User key | passphrase derived from the password with bcrypt and a key salt | locked private key, key salt |
| Address key | random token, itself encrypted to the user key | locked private key, encrypted token, token signature |
| Share key | passphrase encrypted to the address key | locked key, encrypted passphrase, signature |
| Node key (each file and folder) | passphrase encrypted to the parent node key (the share key for the root) | locked key, encrypted passphrase, signature |
| Name | parent node key | ciphertext, plus an HMAC of the name ("hash") used to detect duplicates |
| Folder hash key | the folder's node key | ciphertext |
| File content key | the file's node key | the content key packet |
| File blocks | content key | ciphertext blocks, SHA-256 of each |
| Extended attributes (size, times) | node key | ciphertext |

The one check the server makes on file data is the block verifier: the client XORs the last 32 bytes of the content key packet with the first 32 bytes of each encrypted block and sends the result. A match shows the block was produced for this file. The server learns nothing from it.

Unmodified clients verify the SRP modulus against a signature key that is compiled into them, so the server serves the same publicly known signed modulus that the upstream service does.

### Data model

`users`, `user_keys`, `addresses`, `address_keys`, `sessions` hold accounts. `volumes` and `shares` hold the entry points into a tree. `links` holds every file and folder with its encrypted metadata and a state (draft, active, trashed). `revisions` holds the versions of a file, `blocks` holds the content blocks and thumbnails of a revision, and `events` is the change log.

### Upload, step by step

1. `POST /drive/v2/volumes/{v}/files` creates a draft link and a draft revision.
2. `GET .../verification` returns the verification code.
3. `POST /drive/blocks` registers block indexes and returns an upload URL and token for each.
4. The client posts each encrypted block to its URL.
5. `PUT .../revisions/{r}` commits: the revision becomes active and the file appears in its folder.

Small files can do all of this in one multipart request (`.../files/small`).

### Access control

The owner of a volume reaches everything in it. Other users reach a share
through membership (`members`, with permissions), and anonymous visitors
reach a public link through its own SRP password login (`public_sessions`).
