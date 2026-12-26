# Backups and restore

How backups work and every option. The step-by-step procedure, with RPO/RTO, the off-site copy
and the drill, is [runbook.md](runbook.md).

vaultdrive keeps its state in two places: the **database** (Postgres) and the **block store** (`blocks/` in the data directory, or an S3
bucket). The database holds accounts, the locked user and address keys, SRP verifiers, shares,
links, file and folder metadata, and the server's own signing secrets (the `meta` table). The
blocks are the encrypted file contents. A backup needs both, taken at the same moment, and
`vaultdrive backup` takes them together, on disk or S3, while the server keeps running.

The third thing a server needs is its **configuration**: `vaultdrive.env` or the `-config`
file (host name, admin token, SMTP and S3 credentials). It is not in the database. A backup
includes it only when the server reads a config file (`-config` / `VAULTDRIVE_CONFIG`); with
Docker Compose it lives on the host, so keep a copy of `deploy/vaultdrive.env` next to your
backups yourself.

The fourth is the **audit signing key** (`audit-signing.key` in the data directory, or the file
`VAULTDRIVE_AUDIT_SIGNING_KEY` names), which signs the organizations' audit logs. It is kept out
of the database and out of backups on purpose, so that someone with only the database or a
backup cannot re-sign an edited log (docs/audit-integrity.md). Keep a copy of it apart from
the backups (`docker compose cp vaultdrive:/data/audit-signing.key .`, then encrypt it), and
put it back in the data directory before you start a restored server (runbook.md, 3.2). A
server that finds signed logs but no key refuses to start, and says how to go on. If the key
is lost, `VAULTDRIVE_AUDIT_ACCEPT_NEW_KEY=1` starts a new key. The old signatures then verify
only with the old public key, listed in `VAULTDRIVE_AUDIT_TRUSTED_KEYS`.

The fifth is the **secrets key** (`secrets.key` in the data directory, the file
`VAULTDRIVE_SECRETS_KEY_FILE` names, or `VAULTDRIVE_SECRETS_KEY`). The database keeps the
server's own keys (the ones that sign sessions and block URLs), every TOTP seed and every
identity provider client secret sealed with it (AES-256-GCM, security/cryptography.md), so a
backup alone cannot mint sessions or get past anyone's second factor. Backups leave it out on
purpose, and a config file copied into a backup has its `VAULTDRIVE_SECRETS_KEY` line left
out. Keep a copy of it apart from the backups, with the audit key
(`docker compose cp vaultdrive:/data/secrets.key .`, then encrypt it), and put it back in the
data directory before you restore. **Without it a backup cannot be checked or restored**:
the key also signs each backup's manifest, `restore` refuses a backup whose signature it cannot
check, and a server that finds sealed secrets but no key refuses to start and names the key it
needs. After `vaultdrive secrets rotate`, take a new copy; the file keeps
the older keys, so backups taken before the rotation still restore with it.
If you also back up the whole data volume (a disk or volume snapshot), `DATA/secrets.key`
goes with it: point `VAULTDRIVE_SECRETS_KEY_FILE` at a file outside that volume, such as a
mounted secret, so the snapshot and the key stay apart. Prefer the file to
`VAULTDRIVE_SECRETS_KEY`: an environment variable shows in `docker inspect` and in the
process's environment to anyone who can read it. Copies of the database made before the
upgrade that sealed its secrets (`migration-backups/`, older backups) still hold them in
clear; the server warns about the first and you can delete them once you no longer need
them to roll back.

Everything in a backup is as private as the server: the keys are locked with the users'
passwords, but the database still holds everything an attacker needs to try guessing them.
Encrypt copies you move off the machine (restic and borg do).

## What a backup looks like

```
/backups/set/
  LATEST                    name of the newest snapshot
  blocks/                   every block any kept snapshot needs, shared between them
  snapshots/
    20261211T031500Z/
      manifest.json         when, schema version, every table's columns, row count, size and SHA-256, block counts, signature
      database/TABLE.copy.gz  each table's rows, in Postgres's COPY text format, gzipped
      blocks.jsonl          the blocks the rows name: ID, storage key, size, hash
      config.env            the config file, when there is one
```

The backup reads every table in one repeatable-read Postgres transaction, so the tables are one
consistent point in time and no `pg_dump` is needed. `restore` copies them back with `COPY` into
an empty database at the same schema version, in one transaction: it checks every file against
the manifest first, and the foreign keys once all rows are in. A backup restores with the
vaultdrive version that made it (or one at the same schema version); to move to a newer
version, restore with the old one and then upgrade. Blocks never change once
written, so the shared `blocks/` pool only grows by what was uploaded since the last snapshot,
and copying the set off the machine with rsync or restic only moves new blocks.

`vaultdrive backup -out DIR` writes the same thing without the set around it (one snapshot,
with its own `blocks/`), replacing the database and copying only new blocks when run again.

## Scheduled backups

`deploy/compose.yaml` turns them on: the server writes a snapshot to `/backups/set` (the
`vaultdrive-backups` volume) when it starts with no recent snapshot and then once a day, and
keeps the newest 7 plus the newest snapshot of each of the 4 weeks before them. Blocks no kept
snapshot needs are deleted from the pool. Without Compose:

```sh
vaultdrive serve -backup-dir /srv/vaultdrive-backups   # VAULTDRIVE_BACKUP_DIR
    -backup-interval 24h                               # VAULTDRIVE_BACKUP_INTERVAL
    -backup-keep 7                                     # VAULTDRIVE_BACKUP_KEEP
    -backup-keep-weekly 4                              # VAULTDRIVE_BACKUP_KEEP_WEEKLY, -1 for none
```

Put the backup set on another disk than the data when you can: the set holds a second copy of
every block, and a backup on the same disk does not survive that disk failing. With several
servers sharing one Postgres, only one of them takes each scheduled backup (a Postgres advisory
lock), so give them the same `-backup-dir` on shared storage or turn it on for one server only.

To take one by hand, for example before an upgrade:

```sh
docker compose exec vaultdrive vaultdrive backup -dir /backups/set    # adds a snapshot and prunes the set
docker compose exec vaultdrive vaultdrive backup -out /backups/before-upgrade
```

**Monitoring.** With `-backup-dir` set, the operations listener serves
`vaultdrive_backup_last_success_timestamp_seconds` (read from the set, so it also counts backups
taken by hand) and `vaultdrive_backup_runs_total{result}`. The alerts `VaultdriveBackupStale`
(no snapshot for more than 26 hours) and `VaultdriveBackupFailing` (two failed runs in 6
hours) in `deploy/monitoring` warn about both. A failed run is logged as `scheduled backup
failed` and tried again within the hour.

## Copying backups off the machine

A backup on the server's own machine protects against mistakes and a damaged database, not
against losing the machine. Copy the set somewhere else every day, after the scheduled backup
(it runs at the time of day the server started, so check the newest name in `LATEST`). With
restic, from the host:

```sh
VOL=$(docker volume inspect -f '{{ .Mountpoint }}' vaultdrive_vaultdrive-backups)
restic -r sftp:backup@example.net:/vaultdrive backup "$VOL/set" /path/to/vaultdrive/deploy/vaultdrive.env
```

restic keeps the absolute path of what it backed up, so restore the set by that path:
`restic restore "latest:$VOL/set" --target /srv/restore/set`.

rsync works the same way (`rsync -a --delete "$VOL/set/" backup@example.net:vaultdrive/`). A
snapshot is renamed into `snapshots/` only once it is complete, so a copy taken while a backup
runs holds whole snapshots only (and possibly some extra blocks).

## Checking a backup

```sh
docker compose exec vaultdrive vaultdrive verify-backup -from /backups/set          # newest snapshot
docker compose exec vaultdrive vaultdrive verify-backup -from /backups/set -deep    # also hash every block
```

It checks the manifest's signature with the secrets key (from the data directory,
`VAULTDRIVE_SECRETS_KEY_FILE` or `VAULTDRIVE_SECRETS_KEY`), every table's file and the block
list against the SHA-256, sizes and row counts in the manifest, and that every block the
database names is there with the right size
(with `-deep`, the right SHA-256 too). It exits non-zero when anything is wrong, and ends
with `ok, and signed with this server's secrets key`. Run it on the copy you keep off the
machine as well. Without the key it still checks the files against the manifest but says it
did not check the signature: such a check finds damage, not a backup someone rewrote.

The checksums alone do not prove a backup is yours: someone who can write the backup could
rewrite files and manifest to agree. The signature does, as long as the secrets key is kept
apart from the backups. Treat the backup storage as sensitive all the same (it holds everything
needed to try guessing passwords), and encrypt and authenticate copies off the machine (restic
and borg do).

## Restore

`vaultdrive restore` puts a snapshot into the database and block store the server is configured
with: Postgres, and local blocks or S3, whatever the backup came from. It creates the schema
if the database is new, refuses to write over a database that already has accounts unless
given `-replace`, checks the signature and every file against the manifest, locks every table
(it refuses while a server is using the database), copies the blocks first and the
database rows last, all in one transaction, and checks the foreign keys before it commits. The
database must be at the backup's schema version: restore with the vaultdrive version that
made the backup, then upgrade.

`-from` takes a backup set (its newest snapshot) or one snapshot directory, such as
`/backups/set/snapshots/20261209T031500Z` for an older one.

### The same machine, after a mistake

```sh
cd deploy
docker compose stop vaultdrive
docker compose run --rm --no-deps vaultdrive restore -from /backups/set -replace
docker compose start vaultdrive
```

`-replace` empties every table of the current database before it writes the backup's rows, so
everything since the snapshot is lost. Take a `vaultdrive backup -out /backups/before-restore`
first if you might want it back.

### A new machine

1. Install Docker, check out the vaultdrive version that made the backup, and put your saved
   `vaultdrive.env` in `deploy/`. Do not start the stack yet.
2. Copy the backup onto the host and give it to the container's user:
   ```sh
   VOL=/var/lib/docker/volumes/vaultdrive_vaultdrive-backups/_data   # the path the copy was taken from
   restic -r sftp:backup@example.net:/vaultdrive restore "latest:$VOL/set" --target /srv/restore/set
   sudo chown -R 65532:65532 /srv/restore
   ```
3. Put the keys back first (restore checks the backup's signature with the secrets key), then
   restore into the fresh volumes:
   ```sh
   cd deploy
   # the audit signing key and the secrets key you kept, owned by the server's user (65532):
   docker compose create
   tar -c --owner=65532 --group=65532 --mode=0600 audit-signing.key secrets.key | docker compose cp - vaultdrive:/data/
   docker compose up -d --wait postgres
   docker compose run --rm --no-deps -v /srv/restore/set:/restore:ro vaultdrive verify-backup -from /restore -deep
   docker compose run --rm --no-deps -v /srv/restore/set:/restore:ro vaultdrive restore -from /restore
   docker compose up -d
   ```
4. Sign in with a client. Sessions from before the backup still work, because the server's
   session and storage secrets come back with the database (sealed, opened with the secrets
   key). Files uploaded after the snapshot
   are gone, and clients that kept a newer copy may show sync errors for them.

With another Postgres or S3, set `VAULTDRIVE_DB` and
`VAULTDRIVE_BLOCKS` in `vaultdrive.env` first. Restore writes into an empty Postgres database
(it creates the schema) and an empty bucket. This is also how to move a server's blocks to S3:
back it up, point the config at the bucket, restore, and start the server.

### Audit logs after a restore

The server keeps its own record of the newest signed head of every audit log
(`audit-witness.log` in the data directory, not in backups), so that a database quietly
taken back to an older state is noticed. Restoring an older snapshot onto the same data
directory looks exactly like that: organizations whose log grew after the snapshot fail
`vaultdrive audit verify` ("the log was rolled back"), and the server does not sign their logs
until the operator accepts it. `audit verify` prints the setting to use (the server also logs
it when it next tries to sign such a log); put it in `vaultdrive.env` for one start and remove
it again:

```sh
docker compose exec vaultdrive vaultdrive audit verify     # prints VAULTDRIVE_AUDIT_ACCEPT_ROLLBACK=TENANT:SEQ:HASH,...
```

The acceptance is written into each organization's own audit log. A restore onto a new machine
starts without a witness and needs none of this. See [audit-integrity.md](audit-integrity.md).

### Going back to an older version

`restore` refuses a database at another schema version, and an older vaultdrive refuses a
database a newer one migrated, so a rollback restores into an empty database: drop and create
the Postgres database, then restore the backup taken before the update with the old version. [runbook.md](runbook.md), section 4.2.

## How it is tested

- `internal/backup` round-trips a database with rows in every table, checks that damaged or
  edited files are refused, and checks retention and the backup set layout.
- `TestBackupRestoreDecrypts` in `internal/server` creates an account with a real key chain and
  an encrypted file, backs the server up, restores it onto a fresh server (with S3 in the
  `backends` CI job), and checks that the account signs in,
  the old session still works, and the file decrypts to the same bytes from the password alone.
- The `docker` CI job runs the drill above on the image: backup, `verify-backup -deep`,
  restore into an empty database, a second server on the copy, and that server's first
  scheduled backup. It then runs `tools/drill/compose-drill.sh`, the runbook on the compose
  stack: install, accounts and files through Caddy, backup, copy off,
  `down -v`, restore into fresh volumes with the audit key and the secrets key put back
  (checking that the backup set holds no copy of the secrets key, and that a restored copy
  started without it refuses to start), and every account signs in and reads every file; and `tools/drill/keycloak-scripts-test.sh` for the Keycloak scripts.
- `cmd/vaultdrive`'s `TestAuditVerifyAfterRestorePrintsAcceptRollback` restores an older audit
  log under a witness and checks that the setting `audit verify` prints is accepted, and that a
  log edited in place, or restored and also edited below its signed head, is not offered as a
  rollback.

## What a backup does not cover

- The config file under Docker Compose (keep `vaultdrive.env` yourself, see above), Caddy's
  certificates (Caddy gets new ones) and the monitoring stack's history.
- Uploads in progress: a file half uploaded at backup time comes back as an unfinished draft,
  which the server deletes after `VAULTDRIVE_DRAFT_TTL` like any other.
- A block deleted between the database copy and the block copy (a file emptied from the trash
  while the backup ran). The backup notes it as missing; restore refuses such a backup unless
  given `-allow-missing`, and the files those blocks belonged to were being deleted anyway.
