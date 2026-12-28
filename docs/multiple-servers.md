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
| Live document editing (Docs) | rooms on each server, relayed through Postgres (below) | this page |
| Office co-editing (.docx, .xlsx, .pptx) | rooms, their log and members in Postgres (below) | this page |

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

## Live document editing

People editing one document (Docs) can be connected to different servers.
Each server keeps a room for the document, and the rooms relay to each
other over Postgres `NOTIFY` (`vaultdrive_docs`, `RunDocsSync`), as
Hocuspocus does over Redis. No sticky load balancing is needed.

- A room that opens says hello. A server with a room for the same document
  answers. From then on both send what the other needs, and nothing is
  sent while only one server has the room.
- Updates are announced in the transaction that stores them, so another
  server hears them only once they are stored, and in order. An update too
  large for one message (8000 bytes) is read back from the database.
- When two rooms find each other, each sends its editors the pending updates
  they have not had. That covers updates stored before the other server knew
  to send them. Each update carries its sequence number, so an editor
  never gets one twice.
- While both servers have the room, a commit leaves the last 5 seconds of
  updates pending, so that the other server can still read back a large
  one.
- Presence and comments wait in a queue of their own and are dropped when
  it is full, so a flood of them cannot hold up the messages that keep
  rooms in step.
- Presence, comments and new commits are relayed the same way. Presence
  too large for one message reaches only the editors on the same server.
- A server whose listening connection drops may have missed messages. When it
  reconnects, it closes its shared rooms' connections. The editors
  reconnect and catch up from the database, or reload if a commit made their
  copy stale.

Rights are read again from the database by whichever server holds the
connection, so access taken away ends every server's connections within
30 seconds, as before.

## Office co-editing

An office file's room (its members, the order of edits, the last
checkpoint and the edits since) is kept in Postgres (`office_rooms`,
`office_log`, `office_members`), and each server holds its own
connections. Every change locks the room's row and is announced over
`NOTIFY` (`vaultdrive_office`, `RunOfficeSync`) in the same transaction, so
every server hears every change once, in the room's order, its own
included. An edit too large for one message is read back from the log.

Each server touches its connections every 10 seconds. A member nobody has
touched for 45 seconds (its server stopped) is dropped as if it had left,
by whichever server sweeps first, so the others' edit lock moves on. A
connection whose member was dropped is closed, and its editor joins again.
A server whose listening connection drops closes its office connections;
the editors reconnect to the same room. A server refuses office
connections (503) until it listens. Presence too large for one message
(about 5.9 KB) reaches only the editors on the same server.

## Still missing

Until these land, run one server:

- the lock that puts one account's sign-ins in order is per server;
- every server needs the same `secrets.key` and audit signing key, with no
  check yet that they match;
- rate limits for sign-up mail, text messages and anonymous sign-in are
  per server;
