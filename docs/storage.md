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

The schema is created on start, like SQLite's. It uses a case-insensitive ICU collation (`CREATE COLLATION nocase`), which needs a Postgres built with ICU (the official images and most distributions are). No extensions or superuser rights are needed; the user needs `CREATE` on its schema. Use `search_path` in the URL to put the tables in a schema other than `public`.

Notes:

- Postgres runs transactions at READ COMMITTED, where SQLite takes the write lock for the whole transaction. Racing requests on the same folder can therefore interleave differently; unique constraints still hold.
- Login names and emails compare case-insensitively under Unicode rules on Postgres, and under ASCII rules on SQLite.
- There is no migration from an existing SQLite database yet.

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

Handlers write SQLite SQL against `Store.DB`. On Postgres, the driver in `internal/store/postgres.go` translates each statement: `?` and `?N` placeholders, `INSERT OR IGNORE`, `INSERT OR REPLACE` (as an upsert on the primary key), `LIKE` (as a case-insensitive `ILIKE`), and the two-argument `MAX(a, b)`/`MIN(a, b)`. The schema gets `BIGINT` for `INTEGER`, `BYTEA` for `BLOB`, identity columns for `AUTOINCREMENT`, and a `rowid` identity column on every table. Beyond that, keep to SQL both databases share:

- Qualify columns in `ON CONFLICT ... DO UPDATE SET` with the table name when the right-hand side names them (`MAX(t.col, excluded.col)`).
- `INSERT OR REPLACE` needs a column list, and replaces only on a primary-key conflict on Postgres; prefer `ON CONFLICT(...) DO UPDATE`.
- Don't rely on SQLite's loose typing: pass integers for integer columns (Go booleans are converted), and don't mix bare-column aggregates with `GROUP BY`.
- Run `VAULTDRIVE_TEST_POSTGRES=postgres://... make test-backends` before merging new queries. A local Postgres is enough: each test gets its own schema.

## Running the tests on other backends

| Variable | Effect |
|---|---|
| `VAULTDRIVE_TEST_POSTGRES=postgres://...` | metadata on Postgres; each test uses a fresh schema, dropped afterwards |
| `VAULTDRIVE_TEST_S3=fake` | blocks in an in-process fake S3 (no service needed) |
| `VAULTDRIVE_TEST_S3=s3://...` | blocks in a real bucket, with `VAULTDRIVE_S3_*` credentials; each test uses its own key prefix |

`make test-backends` runs the store, block store and contract tests with these (the fake S3 by default).
