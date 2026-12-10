# Storage

The server keeps its metadata (accounts, keys, links, revisions, events, ...) in SQLite at
`DATA/drive.db`, and the encrypted file blocks in `DATA/blocks/`.

## Schema migrations

The database schema is built by numbered migrations in
[`internal/store/migrations/`](../internal/store/migrations):

| File | What it is |
|---|---|
| `0001_baseline.sql` | The schema as it stood when migrations were introduced. Frozen. |
| `0002_<name>.sql`, ... | Every later change, applied in order. |

Each migration runs once, inside a transaction that also records it in the
`schema_migrations` table (`version`, `name`, `applied`), so a migration that fails leaves the
database at the version before it. Every command that opens the database (`serve`, `user add`,
`backup`, ...) brings it up to date first.

**Backup before migrating.** When there is anything to apply to a database that already has
data, the command first writes a copy of it to `DATA/migration-backups/drive-v<old version>-<UTC
time>.db` (one consistent snapshot, made with `VACUUM INTO`) and logs the path. To undo an
upgrade, stop the server, put that file back as `DATA/drive.db` (removing `drive.db-wal` and
`drive.db-shm`), and run the previous vaultdrive version. Blocks are not copied: migrations never
touch them. Delete old copies when you no longer need them.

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
```

### Changing the schema

Never edit `0001_baseline.sql` or any migration that is on `main`: installed databases already
ran it. `TestBaselineUnchanged` fails if the baseline changes. Instead:

1. Add the next file, `internal/store/migrations/NNNN_short_name.sql` (four digits, lower snake
   case). Write plain SQLite SQL; several statements are fine.
2. New tables: `CREATE TABLE IF NOT EXISTS ...` and `CREATE INDEX IF NOT EXISTS ...`.
3. New columns: `ALTER TABLE t ADD COLUMN c ...`. SQLite only adds a `NOT NULL` column with a
   `DEFAULT`, and cannot add a `PRIMARY KEY` or `UNIQUE` column; for those, create a new table,
   copy the rows, drop the old one and rename the new one, all in the same file.
4. Data changes (backfills) go in the same file as the schema change they need.
5. `go test ./internal/store/` checks the numbering (no duplicates or gaps) and that every
   migration applies to a fresh database.

Two branches that each add "the next" migration end up with the same number after a merge, and
the server refuses to start (`numbers must be unique and without gaps`). The branch that merges
second renumbers its file.
