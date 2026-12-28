# Running more than one server

One server is the standard install, and nothing below is needed for it.
This page says what the server does so that two or more can run behind one
load balancer, on one Postgres database and one S3-compatible block store,
and what is still missing. It grows as each part lands.

## What is shared, and how

| What | Where it lives | Since |
|---|---|---|
| Accounts, files' metadata, settings, sessions | Postgres | always |
| File blocks | S3-compatible storage (`VAULTDRIVE_S3_*`), not a server's disk | always |
| Sign-in state: failed attempts, SRP challenges, used security-key challenges, email and phone codes, the hourly text message budget | Postgres (`store/auth_state.go`) | PR 479 |
| Background jobs | each runs on one server at a time (below) | this page |

## Background jobs

Every server starts every background job. Each round of a job first takes
a Postgres advisory lock named after the job (`store.TryJob`); a server
that cannot take it skips that round. If the server holding it stops,
Postgres releases the lock with its connection, and another server runs the
job on its next round. The jobs and their locks:

| Job | Lock | Round |
|---|---|---|
| Cleanup of abandoned uploads, retention, scheduled organization deletion, expired sign-in state | `gc` | `VAULTDRIVE_GC_INTERVAL` (10 minutes) |
| Activity emails | `activity-mail` | its interval |
| Audit log signing and checkpoints | `audit-chain` | its interval |
| Calendar subscriptions | `calendar-subscriptions` | its interval |
| Company sign-in (Keycloak realm) sync | `realm-sync` | its interval |
| Custom domain checks | `domain-checks` | its interval |
| Mirrored block store sync | `mirror-sync` | its interval |

The mail outbox runs on every server: each message is claimed by one
before it is sent. Key transparency epochs are made by one server at a time
already. The Certificate Transparency log list is fetched by every server;
storing it only ever moves forward, so a second fetch changes nothing.

## Settings each server keeps a copy of

Organizations' network allow-lists and session rules (10 s) and the
verified custom domains (30 s) are kept by each server for a moment. The
server that changes one tells the others over Postgres `NOTIFY`
(`vaultdrive_cache`), and each drops its copy at once (`RunCacheSync`, one
listening connection per server). The time limits stay as a backstop for
a message missed while a server was reconnecting; a server that reconnects
drops every copy it has.

## Still missing

Until these land, run one server:

- the lock that puts one account's sign-ins in order is per server;
- every server needs the same `secrets.key` and audit signing key, with no
  check yet that they match;
- rate limits for sign-up mail, text messages and anonymous sign-in are
  per server;
- live document editing works only when everyone editing a document is on
  the same server.
