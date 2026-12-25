# Backup, restore and update drills

The record of each drill of [runbook.md](runbook.md): what was run, where, how long each
step took, and what was wrong. Run one every 3 months and after every change to the runbook
(runbook section 5), on a test machine, never on a production host. Older drills, including
the ones with chat (since removed), are in [history/](history/backup-drill-2026-12-11-ranlab.md).

## How long a restore takes

| Step | 2026-12-25 (small data set) | 2026-12-11, ranlab.dev (3.0 GB of blocks) |
|---|---|---|
| Snapshot (`backup -dir`) | 0.3 s | 16.7 s (`backup -out`, 1028 blocks) |
| `verify-backup -deep` | 0.3 s | |
| Off-site copy (restic, first run) | 0.8 s | |
| Restore on a new machine: restic restore, verify, `restore`, audit key, start until healthy | about 10 s (start 5.9 s) | about 20 s per 3 GB to copy the blocks back (168 MB/s) |
| Restore on the same machine (`restore -replace`, stop to healthy) | 9.2 s | |
| Restore onto Postgres (empty database ready 5.9 s, then restore and start) | 14.1 s | |
| Keycloak: backup | 0.3 s (240 KB) | 1.0 s |
| Keycloak: restore into an empty Postgres and start until ready | 43 s | 65 s |
| Update from v0.1.0-alpha.2 to main, start until healthy (58 migrations) | 6.4 s | |
| Roll back to v0.1.0-alpha.2 (SQLite, file copy / Postgres, `pg_restore`) | 7.0 s / 7.6 s | |

So machine time is minutes at most; the time to restore is getting a machine and copying the
backup to it (3 GB at 100 Mbit/s is about 4 minutes). The targets in the runbook (RTO 15 minutes
on the same machine, 4 hours on a new one) leave room for people.

## Drill log

### 2026-12-25, a clean test container (not ranlab.dev): passed, with fixes

**Environment.** A 4-core Linux VM with 15 GB RAM, Docker 29 with Compose v5.8.1, nothing
installed before. Host name `drive.vaultdrive.localhost` (Caddy's own CA for `*.localhost`
instead of Let's Encrypt). Server at main `954bf14`; the previous release `v0.1.0-alpha.2` for
the update. Postgres 17.12 from `compose.postgres.yaml`; Keycloak 26.4.7 (Docker Hub
`keycloak/keycloak:26.4`). The image was built from the same source with the binary compiled
on the host: this VM's network proxy is not trusted inside `docker build`, so `docker compose
build` could not download Go modules (not a problem on a normal machine; CI builds the image
from the Dockerfile on every pull request). The web apps image (`compose.web.yaml`) was not
built: it needs 10 to 40 minutes and 8 GB on a bigger machine, so this drill covers the server
stack, which holds all the data.

**Data.** An operator account (setup code, password, authenticator code, API token), an
organization made in the operator panel ("Acme Holding", first administrator with a one-time
password because there was no SMTP), two accounts from `vaultdrive user add`, and for each of the
three accounts a volume with nested folders, random files, a renamed and a trashed file
(`tools/upgradetest seed`, through Caddy over https). Audit logs: 4, all signed.

**What was run** (runbook sections in brackets):

1. Install (1): `cp vaultdrive.env.example`, set the host and URL, `docker compose up -d`; with
   `compose.admin.yaml` for the panel. Healthy in under 15 s.
2. Back up (2): `backup -dir`, `verify-backup -deep`, the audit key out with `docker compose cp`
   and encrypted with age, a restic repository with the set and `vaultdrive.env`.
3. Destroy: `docker compose down -v`, the checkout and the secrets folder deleted.
4. Restore on a "new machine" (3.2): a new checkout, restic restore, `verify-backup -deep`,
   `restore` into the empty volume, the key put back, `up`. All three accounts signed in with
   their passwords, every folder and file was where it was with the same SHA-256, a new upload
   worked, `audit verify` 4 of 4, the operator log intact, and the operator's API token from
   before still worked.
5. Same machine (3.1): `restore -replace` from the set over a server with newer changes. The
   account made after the snapshot was gone, as it should be.
6. Postgres (3.2 with `compose.postgres.yaml`): install, accounts and files, backup, `down -v`,
   empty Postgres, restore, check: passed. Then the SQLite backup from step 2 restored into that
   Postgres with `-replace`: the organization's administrator signed in and read every file.
7. Keycloak (2.5, 3.3): a realm with a client and a user, `backup.sh`, the database container
   deleted, a new Postgres with another password, `restore.sh`, a Keycloak with no bootstrap
   admin. The master admin signed in with the old password, the realm user signed in, and the
   realm's signing key IDs were the same. A second `restore.sh` without `-replace` was refused.
8. Update (4.1): `make upgrade-test` on SQLite and on Postgres, both passed. Then by hand on
   the compose stack: a v0.1.0-alpha.2 install with two accounts, `backup -out
   /backups/before-upgrade`, `migrate` with the new image (58 pending), the image switched in
   `compose.override.yaml`, `up -d --wait`: migrated, a copy in `migration-backups/`, every file
   intact.
9. Roll back (4.2): SQLite by moving `drive.db*` aside and copying the pre-update database back,
   Postgres by `pg_restore` of the pre-update dump into a new empty database; both started on
   v0.1.0-alpha.2 with every file intact. Updating again afterwards worked; `audit verify` then
   showed the logs as rolled back, accepted as in 3.1.

**Found and fixed** (pull request "ops: tried runbook for install, backup, restore and update"):

- No single runbook a customer could follow; the backup drill was ranlab.dev's and half about
  chat. Now [runbook.md](runbook.md), with RPO/RTO, 3-2-1, the off-site copy, the audit key and
  scheduled drills; this file is the drill log.
- After restoring an older snapshot onto the same data volume (the documented "after a mistake"
  path), organizations whose audit log had grown since were refused for signing, and the only
  hint was a log line written once their log grew again. The runbook now has the step; a
  separate pull request (in security review) makes `vaultdrive audit verify` print the exact
  `VAULTDRIVE_AUDIT_ACCEPT_ROLLBACK` value.
- The restic restore in backup-restore.md gave a path that does not exist (restic keeps the
  absolute path of what it backed up): now `restic restore "latest:<path>"`.
- No documented command to save the audit key or to put it back into a volume the server's
  non-root user can read: now `docker compose cp` out, and a `tar --owner=65532` stream in.
- The rollback in releasing.md ("restore the backup") does not work: `restore` refuses a
  database at another schema version, and the old version refuses the migrated one. Now: empty
  the database first (move `drive.db`, `-wal` and `-shm` aside, or drop the Postgres database).
- The operator guide's restore (`rm -rf /data/*` and copy a backup over it) deleted the audit
  signing key, after which a server with signed logs refuses to start. Now it points here.
- No Postgres in the stack although the docs offer it: `deploy/compose.postgres.yaml`.
- `caddy:2` in `compose.yaml` was a moving tag: pinned by digest, and Dependabot now watches the
  compose files.
- `deploy/keycloak/restore.sh` dropped the database before restoring, so a failed restore left
  no database; it now restores into a scratch database and swaps it in only after success.
  `backup.sh` defaulted to ranlab.dev's container name; it now has to be named.
- `make upgrade-test` passed against whatever answered on port 18080 (another test server on the
  machine got seeded instead): it now refuses a port that is already taken.
- CI ran a backup and restore on the bare image only; it now runs `tools/drill/compose-drill.sh`
  (this runbook on the compose stack, SQLite and Postgres) and `tools/drill/keycloak-scripts-test.sh`.

**Still open** (not fixable in code):

- No release has been published: the Release workflow has never run for a tag, and
  `ghcr.io/naifqarni/vaultdrive` cannot be pulled, so the runbook's cosign step has nothing to
  verify yet. Until the first release, customers build from a tag.
- The web apps image is not published either (`web.yml` only loads it in CI), so every customer
  builds it themselves (10 to 40 minutes, 8 GB RAM).
