# Storage backends

The server keeps two kinds of data, and each has a pluggable backend.

| Data | Standard | Alternative | Flag (env) |
|---|---|---|---|
| Metadata (accounts, links, revisions, events...) | Postgres 12+ (the `postgres` service in `deploy/compose.yaml`) | SQLite in `DATA/drive.db`, **being retired**: move it (below) | `-db` (`VAULTDRIVE_DB`) |
| Encrypted file blocks | files in `DATA/blocks/` | any S3-compatible bucket, optionally mirrored to a second store | `-blocks` (`VAULTDRIVE_BLOCKS`), `-blocks-mirror` |

The API behaves the same on every combination: CI runs the full contract suite on SQLite with local blocks, and again on Postgres with a real S3-compatible service (SeaweedFS) and with an in-process fake S3.

## Postgres

```sh
vaultdrive serve -db 'postgres://vault:secret@db:5432/vault?sslmode=require'
vaultdrive user add -db 'postgres://...' -name alice -email alice@example.com
```

The schema is created and migrated on start, like SQLite's (see [Schema migrations](#schema-migrations)). It uses a case-insensitive ICU collation (`CREATE COLLATION nocase`), which needs a Postgres built with ICU (the official images and most distributions are). No extensions or superuser rights are needed; the user needs `CREATE` on its schema. Use `search_path` in the URL to put the tables in a schema other than `public`.

### An ordinary database user

The server needs no superuser rights, and should not have them: a superuser can step around
row-level security and run programs on the database machine. It logs a warning on every start
when it signs in as one. The compose stack sets this up on Postgres's first start
(`deploy/postgres-init/`). An install whose database user is a superuser (one that used the old
`compose.postgres.yaml`, where that user was `vaultdrive`) demotes it with the server stopped:

```sh
docker compose stop vaultdrive
docker compose exec postgres psql -U vaultdrive -d vaultdrive -c "CREATE ROLE postgres SUPERUSER" \
  -c "ALTER ROLE vaultdrive NOSUPERUSER NOCREATEROLE NOCREATEDB NOREPLICATION NOBYPASSRLS"
docker compose exec postgres psql -U postgres -d vaultdrive -c "ALTER ROLE postgres PASSWORD NULL"
docker compose start vaultdrive
```

The superuser `postgres` then signs in only on the machine itself (`docker compose exec postgres
psql -U postgres`), and `vaultdrive` keeps its password, which goes in `postgres.env` as
`PGPASSWORD`.

Organizations are kept apart by row-level security as well (architecture.md, section 3a). On start the server creates a role named after its user with `_rls` added (no login, no `BYPASSRLS`), grants it to itself, and sets up the policies. That needs `CREATEROLE`, or an administrator who runs once:

```sql
CREATE ROLE vault_rls NOLOGIN NOBYPASSRLS;  -- vault: the server's database user
GRANT vault_rls TO vault;
```

Without either, the server starts with a warning in its log, and keeps organizations apart with the scope check alone. The log line gives the exact statements for your user.

Notes:

- Transactions run concurrently at READ COMMITTED; see "Transactions" below. Statements outside a transaction run concurrently too.
- Login names and emails compare case-insensitively under Unicode rules on Postgres, and under ASCII rules on SQLite.
- To move local blocks to S3, take a `vaultdrive backup`, point `-blocks` at the bucket and `vaultdrive restore` it ([backup-restore.md](backup-restore.md)).

## Moving from SQLite to Postgres

Postgres is the database vaultdrive supports from now on; a coming release stops starting on
SQLite. A SQLite server logs a warning on every start until it has moved. The move is a backup
of the SQLite database restored into an empty Postgres one. The rows are copied as they are, so
the secrets sealed with `secrets.key`, the audit logs and their signatures, sessions and share
links all keep working; the keys in the data directory (`secrets.key`, `audit-signing.key`)
and the blocks stay where they are. `tools/drill/compose-drill.sh` runs this procedure in CI
(`DB=move`).

On the compose stack (`deploy/compose.yaml` runs the `postgres` service, on a network of its
own that only the server joins, with an ordinary database user that owns only its database):

```sh
cd deploy
# 1. Give Postgres its password, in a file only the server and Postgres read.
(umask 077; echo "PGPASSWORD=$(openssl rand -hex 32)" > postgres.env)
docker compose up -d --wait postgres
# 2. Stop the server and back up its database, so nothing written later is lost.
#    -database-only leaves the blocks where they are: no second copy of them.
docker compose stop vaultdrive
docker compose run --rm --no-deps vaultdrive backup -out /backups/move -database-only
docker compose run --rm --no-deps vaultdrive verify-backup -from /backups/move
# 3. Point it at Postgres, in vaultdrive.env:
#    VAULTDRIVE_DB=postgres://vaultdrive@postgres:5432/vaultdrive?sslmode=disable
docker compose run --rm --no-deps vaultdrive restore -from /backups/move
docker compose up -d --wait
docker compose exec vaultdrive vaultdrive audit verify
docker compose exec vaultdrive vaultdrive secrets status
```

**Disk space.** With `-database-only` the move needs room for about two copies of the database
(`drive.db` and the backup of it, typically under 1% of the blocks; `du -sh` the data volume's
`drive.db`) plus the same again for Postgres. The blocks are not copied: `restore` checks that
every block the database names is already in the server's block store (with the right size; it
does not read them), and refuses otherwise. As the move's backup holds no blocks, check first that
a recent full backup set exists (`verify-backup -from /backups/set -deep`).
Without `-database-only`, `backup -out` copies every block too, so it needs as much free space
again as the blocks take.

**`docker compose run`** starts a second container from the `vaultdrive` service. Run it only
while the server is stopped, as above: with the operator panel (`compose.admin.yaml`, or any
file that gives the service a fixed address on a network), that address is the running
server's.

If the server is switched to Postgres before the restore, it refuses to start while
`DATA/drive.db` holds more accounts than Postgres (or cannot be read), instead of showing every
user an empty server; the error names the file and this section. On the first start with the
accounts in Postgres it renames `DATA/drive.db` to `DATA/drive.db.before-postgres` and never
looks at it again.

**Going back** to that file is only safe before anyone has used the server on Postgres: it is
the server as it was before the move, so everything since is undone without a trace, including
security changes (accounts disabled or removed, sessions and share links revoked, passwords and
second factors reset, permissions taken away) and the audit entries that recorded them. Once
people have used it, go back the other way round: `vaultdrive backup` from Postgres, then
`restore` into an empty SQLite data directory, and export the organizations' audit logs first.

**Afterwards**, once the server has run on Postgres for a few days, delete the copies the move
left: `DATA/drive.db.before-postgres` (with its `-wal` and `-shm` files),
`DATA/migration-backups/` and `/backups/move`. They hold password verifiers, sealed secrets and
audit rows, and nothing else keeps them up to date: an account deleted on Postgres is still in
them.

## Schema migrations

The database schema is built by numbered migrations in
[`internal/store/migrations/`](../internal/store/migrations):

| File | What it is |
|---|---|
| `0001_baseline.sql` | The schema as it stood when migrations were introduced. Frozen. |
| `0002_<name>.sql` to `0008_tenants.sql` | Changes made while migrations were numbered. |
| `YYYYMMDDHHMMSS_<name>.sql` | Every later change, named by the UTC time it was written. |

Each migration runs once, inside a transaction that also records it in the
`schema_migrations` table (`version`, `name`, `applied`), so a migration that fails leaves the
database as it was. Every command that opens the database (`serve`, `user add`,
`backup`, ...) brings it up to date first.

**Backup before migrating (SQLite).** When there is anything to apply to a SQLite database that already has
data, the command first writes a copy of it to `DATA/migration-backups/drive-v<old version>-<UTC
time>.db` (one consistent snapshot, made with `VACUUM INTO`) and logs the path. To undo an
upgrade, stop the server, put that file back as `DATA/drive.db` (removing `drive.db-wal` and
`drive.db-shm`), and run the previous vaultdrive version. Blocks are not copied: migrations never
touch them. Delete old copies when you no longer need them.

**On Postgres** the same migration files run, translated by `pgSchema` (see below), each in
its own transaction with `schema_migrations` in the current schema. There is no automatic
copy: take a `vaultdrive backup` (or a `pg_dump`) before upgrading ([backup-restore.md](backup-restore.md)). Adoption of pre-migration databases is SQLite-only.

**Databases from before migrations** have the baseline's tables but no `schema_migrations`.
They are adopted as version 1: missing tables and indexes are created, columns that were added
to existing tables since that database was made are added with `ALTER TABLE` (a `NOT NULL`
column without a default gets its type's zero value for old rows), and the database is
recorded at version 1. `TestUpgradeLegacyDatabase` checks this on a database made with the
schema of the project's first commit: afterwards it has exactly the tables, columns and indexes
of a new database, and its rows are intact.

**Downgrades are refused.** A database at a version newer than the binary knows is not opened
(`the database is at schema version N, but this vaultdrive only knows versions up to M`): run
the newer version, or restore the copy from `migration-backups/`.

To see where a database stands without changing it:

```sh
vaultdrive migrate -data /data            # "schema version 3 of 3", then any pending ones
vaultdrive migrate -data /data -apply     # apply now (backup first), instead of on next start
vaultdrive migrate -db postgres://...     # the same for Postgres
```

### Transactions

On SQLite a transaction holds the database's write lock from its start, so transactions run one
at a time. On Postgres they run in parallel, and each one first locks the resources it works on
(`pg_advisory_xact_lock`, held until it ends), so that read-then-write steps on the same resource
still run one after the other:

| Lock | Taken by |
|---|---|
| `user:<id>` | every transaction of a signed-in request, for its user |
| `volume:<id>` | every transaction of a request whose route names a volume, and every transaction that reads a link (`getLink`), whoever sent it |
| `org:<id>` | sharing out organization storage (`checkOrgCapacity`) and changing organization settings |
| `session:<uid>` | token refresh |
| `events:<volume>`, `user_events:<user>`, `doc_updates:<doc>` | appending to an event log, so its rows commit in ID order (readers page by ID) |
| `doc:<doc>` | writing a document's commits (the relay's commit, squash lock and commit, the first commit) and reading them to copy the document |
| `gc` | the garbage collector, so one runs at a time across nodes |
| `schema_migrations` | applying a migration, so nodes starting together take turns |

The Docs relay does not lock the volume: storing a document's updates takes `doc_updates:<doc>`
and holds the document's link and its folders with `FOR SHARE` (`lockLiveDocument`), so editing
waits only for a change to those rows (trashing, moving, deleting) and not for every write to the
volume. `deleteTree` deletes a link before the document's rows, so it waits for the relay and then
removes what the relay stored.

Rules for new code:

- Start a handler's transaction with `s.st.TxContext(c.Context(), ...)`, not `s.st.Tx`, so it takes
  the request's locks.
- If a transaction reads something, decides, then writes, and no lock above covers what it read
  (another user's rows, an organization, a share), call `store.Lock(tx, "<kind>:<id>")` before
  the read. Unique constraints are the other safe tool: insert and handle the conflict.
- Transaction functions may run more than once (a deadlock between two transactions is retried
  from the start): change only the database and the function's own variables, and reset any
  slice or map it fills at its top. `VAULTDRIVE_TEST_TX_REPLAY=1 go test ./internal/server`
  runs every transaction twice and catches functions that are not.

### Changing the schema

Never edit `0001_baseline.sql` or any migration that is on `main`: installed databases already
ran it. `TestBaselineUnchanged` fails if the baseline changes. Instead:

1. Add a file named by the current UTC time, `internal/store/migrations/YYYYMMDDHHMMSS_short_name.sql`
   (lower snake case), e.g. `20261210021600_add_audit_route.sql`; `date -u +%Y%m%d%H%M%S` prints
   the prefix. Write plain SQLite SQL that also runs on Postgres after translation (see
   "Writing SQL that runs on both" below); several statements are fine.
2. New tables: `CREATE TABLE IF NOT EXISTS ...` and `CREATE INDEX IF NOT EXISTS ...`.
3. New columns: `ALTER TABLE t ADD COLUMN c ...`. SQLite only adds a `NOT NULL` column with a
   `DEFAULT`, and cannot add a `PRIMARY KEY` or `UNIQUE` column; for those, create a new table,
   copy the rows, drop the old one and rename the new one, all in the same file.
4. Data changes (backfills) go in the same file as the schema change they need.
5. `go test ./internal/store/` checks the names (valid times, no repeated ID) and that every
   migration applies to a fresh database; with `VAULTDRIVE_TEST_POSTGRES` set,
   `make test-backends` applies them to Postgres too.

Migrations run in order of ID, and each one runs once: `schema_migrations` records the ID of every
migration a database has had, and a migration whose ID is not there runs at the next start, even
when a newer one was applied first (two branches merged in either order both apply). So a new
migration must not depend on one from a branch that is not yet on `main`. The first eight files
keep their sequence numbers (`0001_baseline.sql` to `0008_tenants.sql`); a database at schema
version 8 from before timestamp IDs has the rows 1 to 8 and runs none of them again. New
four-digit files are refused.

A database that has a migration this build does not know (it was migrated by a newer
vaultdrive) is refused at start, so an older build never runs on a schema it does not
understand; restore the backup made before the upgrade (`migration-backups/`) to go back.

CI also runs on every push to `main`, so a merge that breaks `main` is flagged at once.

## S3-compatible block storage

```sh
export VAULTDRIVE_S3_ACCESS_KEY_ID=... VAULTDRIVE_S3_SECRET_ACCESS_KEY=...
vaultdrive serve -blocks 's3://my-bucket/vaultdrive?endpoint=minio:9000&path-style=1&insecure=1'
```

URL parameters:

| Parameter | Meaning |
|---|---|
| host part | the bucket |
| path | an optional key prefix |
| `endpoint` | the service host and port; `s3.amazonaws.com` when empty. R2: `ACCOUNT.r2.cloudflarestorage.com`; B2: `s3.REGION.backblazeb2.com` |
| `region` | the bucket region, where the service needs one (`auto` for R2) |
| `path-style=1` | path-style requests, for MinIO, Ceph, Garage and most self-hosted services |
| `insecure=1` | plain HTTP, for a MinIO on a private network |
| `create=1` | create the bucket when it does not exist |

Credentials never go in the URL. Without the `VAULTDRIVE_S3_*` variables the usual AWS sources apply: `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`, the shared credentials file, then the instance or task role.

Blocks are still uploaded to and downloaded from this server (clients only know its storage URLs and tokens); the server streams them to and from the bucket. Copies (`/drive/.../copy`) are server-side copies inside the bucket. Each block is one object named by its block ID; objects hold only client-side ciphertext.

## Mirrored block storage (RAID 1)

A second block store can keep a copy of every block, so losing one disk, bucket or provider loses nothing and does not stop downloads:

```sh
export VAULTDRIVE_S3_ACCESS_KEY_ID=...        VAULTDRIVE_S3_SECRET_ACCESS_KEY=...         # first store
export VAULTDRIVE_S3_MIRROR_ACCESS_KEY_ID=... VAULTDRIVE_S3_MIRROR_SECRET_ACCESS_KEY=...  # mirror
vaultdrive serve -blocks 's3://blocks/vd?endpoint=minio:9000&path-style=1' \
                 -blocks-mirror 's3://blocks-copy/vd?endpoint=s3.eu-central-003.backblazeb2.com'
```

`-blocks-mirror` (`VAULTDRIVE_BLOCKS_MIRROR`) takes a directory or an `s3://` URL, as `-blocks` does; any pairing works (disk + S3, two S3 providers, two disks). A mirror in the same place as the first store is refused at start. An S3 mirror needs its own `VAULTDRIVE_S3_MIRROR_*` credentials: it never falls back to the first store's variables or to the AWS sources (`AWS_*`, an instance role), so neither provider is sent the other's keys.

How each operation behaves (`internal/blobstore/mirror.go`):

| Operation | Behaviour |
|---|---|
| upload (`Put`), copy, delete | sent to both stores at once, each given at most 2 minutes, so a store that hangs instead of failing cannot hold uploads. A store that timed out is passed over for 30 seconds (reads go to the other store first, writes skip it), so a hung store costs one timeout, not one per request. By default it succeeds only when both took it, so a block the client was told is stored always has two copies; while one store is down uploads fail and the client retries |
| download (`Open`) | from the first store; from the mirror when the first fails or lacks the block, or has not answered within 5 seconds (then whichever answers first with the block serves it). A read that breaks part-way through goes on from the mirror at the same offset, when its copy has the same size |
| copy of a block one store lacks | that store gets the copy from the other store's data |
| listing (garbage collection) | the blocks of both stores, each once. It fails when either store cannot be listed, so the collector never deletes from half the picture |

With `-blocks-mirror-degraded-writes` (`VAULTDRIVE_BLOCKS_MIRROR_DEGRADED_WRITES=1`) uploads, copies and deletes succeed when one store took them, and keep working while a store is down. Those blocks have a single copy until the next sync.

### Sync and repair

The server syncs every `-blocks-mirror-sync` (`VAULTDRIVE_BLOCKS_MIRROR_SYNC`, 1 hour; 0 turns it off): every block of a committed revision that one store lacks is copied from the other. Blocks of drafts wait until they are committed, since a retried upload may still rewrite them. A copy is checked against the SHA-256 the server recorded when the block arrived before it is written, so a corrupt copy is never spread. To run it by hand, or to read every copy and replace those that fail their hash (bit rot, a tampered bucket):

```sh
vaultdrive blocks sync -blocks-mirror URL [-verify] [-dry-run]
```

It prints what it found and exits with an error when a block is lost (in neither store, or only as copies that fail their hash) or conflicting (different data in both stores and no hash to tell which is right). Blocks no row names are left to the garbage collector. The metrics `vaultdrive_blocks_mirror_*` (docs/monitoring.md) count failures per store and what the last sync found.

The periodic sync trusts a copy that is present. Run `vaultdrive blocks sync -verify` regularly (weekly, say, from cron) to read every copy: it also catches a draft block whose retried upload reached only one store in strict mode, leaving that store with data that does not match the recorded hash.

Before a block is copied or reported lost, the sync checks that its row still exists. A block deleted in the instant between that check and the copy can still come back as a stray in one store, which the next collection removes (it has no row). Each sync lists both stores into memory (about 150 bytes per block); with one node per deployment it runs once. Warnings about a failing store are logged at most once every 10 seconds per store; the metrics count every failure. Neither store sees anything but client-side ciphertext, as with a single store.

The mirror costs about 15% of block throughput when both stores share one disk (docs/performance.md); downloads read one store and cost nothing extra.

## Writing SQL that runs on both

Handlers write SQLite SQL against `c.db()` (the request's `Store.DB` with its organization scope); a statement on drive data without a scope fails with `store.ErrNoScope` (`internal/store/scope.go`). On Postgres, the driver in `internal/store/postgres.go` translates each statement: `?` and `?N` placeholders, `INSERT OR IGNORE`, `INSERT OR REPLACE` (as an upsert on the primary key), `LIKE` (as a case-insensitive `ILIKE`), and the two-argument `MAX(a, b)`/`MIN(a, b)`. Each migration gets `BIGINT` for `INTEGER`, `BYTEA` for `BLOB`, identity columns for `AUTOINCREMENT`, and a `rowid` identity column on every table. Beyond that, keep to SQL both databases share:

- Qualify columns in `ON CONFLICT ... DO UPDATE SET` with the table name when the right-hand side names them (`MAX(t.col, excluded.col)`).
- `INSERT OR REPLACE` needs a column list, and replaces only on a primary-key conflict on Postgres; prefer `ON CONFLICT(...) DO UPDATE`.
- Don't rely on SQLite's loose typing: pass integers for integer columns (Go booleans are converted), and don't mix bare-column aggregates with `GROUP BY`.
- Run `VAULTDRIVE_TEST_POSTGRES=postgres://... make test-backends` before merging new queries. A local Postgres is enough: each test gets its own schema.

## Running the tests on other backends

| Variable | Effect |
|---|---|
| `VAULTDRIVE_TEST_POSTGRES=postgres://...` | metadata on Postgres; each test uses a fresh schema, dropped afterwards. The user needs `CREATEROLE` (or the `_rls` role granted, see above) for the row-level security test |
| `VAULTDRIVE_TEST_S3=fake` | blocks in an in-process fake S3 (no service needed) |
| `VAULTDRIVE_TEST_S3=mirror` | blocks mirrored to a local directory and the in-process fake S3 |
| `VAULTDRIVE_TEST_S3=s3://...` | blocks in a real bucket, with `VAULTDRIVE_S3_*` credentials; each test uses its own key prefix |

`make test-backends` runs the store, block store and contract tests with these (the fake S3 by default).
