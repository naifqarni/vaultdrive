# Storage backends

The server keeps two kinds of data, and each has a pluggable backend. The defaults need nothing but a data directory.

| Data | Default | Alternative | Flag (env) |
|---|---|---|---|
| Metadata (accounts, links, revisions, events...) | SQLite in `DATA/drive.db` | Postgres 12+ | `-db` (`VAULTDRIVE_DB`) |
| Encrypted file blocks | files in `DATA/blocks/` | any S3-compatible bucket | `-blocks` (`VAULTDRIVE_BLOCKS`) |

The API behaves the same on every combination: CI runs the full contract suite on SQLite with local blocks, and again on Postgres with a real S3-compatible service (SeaweedFS) and with an in-process fake S3.

## Postgres

```sh
vaultdrive serve -db 'postgres://vault:secret@db:5432/vault?sslmode=require'
vaultdrive user add -db 'postgres://...' -name alice -email alice@example.com
```

The schema is created and migrated on start, like SQLite's (see [Schema migrations](#schema-migrations)). It uses a case-insensitive ICU collation (`CREATE COLLATION nocase`), which needs a Postgres built with ICU (the official images and most distributions are). No extensions or superuser rights are needed; the user needs `CREATE` on its schema. Use `search_path` in the URL to put the tables in a schema other than `public`.

Organizations are kept apart by row-level security as well (architecture.md, section 3a). On start the server creates a role named after its user with `_rls` added (no login, no `BYPASSRLS`), grants it to itself, and sets up the policies. That needs `CREATEROLE`, or an administrator who runs once:

```sql
CREATE ROLE vault_rls NOLOGIN NOBYPASSRLS;  -- vault: the server's database user
GRANT vault_rls TO vault;
```

Without either, the server starts with a warning in its log, and keeps organizations apart with the scope check alone. The log line gives the exact statements for your user.

Notes:

- Transactions run concurrently at READ COMMITTED; see "Transactions" below. Statements outside a transaction run concurrently too.
- Login names and emails compare case-insensitively under Unicode rules on Postgres, and under ASCII rules on SQLite.
- To move an existing SQLite server to Postgres (or local blocks to S3), take a `vaultdrive backup`, point `-db` and `-blocks` at the new backends and `vaultdrive restore` it ([backup-restore.md](backup-restore.md)).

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
| `gc` | the garbage collector, so one runs at a time across nodes |
| `schema_migrations` | applying a migration, so nodes starting together take turns |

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
| `VAULTDRIVE_TEST_S3=s3://...` | blocks in a real bucket, with `VAULTDRIVE_S3_*` credentials; each test uses its own key prefix |

`make test-backends` runs the store, block store and contract tests with these (the fake S3 by default).
