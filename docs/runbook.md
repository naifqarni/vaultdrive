# Runbook: install, back up, restore, update

The four procedures a customer's IT team or our operator needs to run vaultdrive on one
machine with Docker Compose: **Install**, **Back up**, **Restore** and **Update / roll back**.
Every command here was run, in this order, in the drill of 2026-12-25 on a fresh machine
([backup-drill.md](backup-drill.md)), and `tools/drill/compose-drill.sh` runs the backup and
restore part on every pull request (CI, `docker` job), on SQLite and on Postgres.

Background and every setting: [self-hosting.md](self-hosting.md),
[backup-restore.md](backup-restore.md), [releasing.md](releasing.md),
[configuration.md](configuration.md). Behind a reverse proxy you already run:
[deploy-behind-proxy.md](deploy-behind-proxy.md).

Conventions: commands run as root (or a user in the `docker` group) on the server, from
`/opt/vaultdrive/deploy` unless a step says otherwise. `vaultdrive` below is the compose
project name (from `deploy/compose.yaml`); the volumes are therefore
`vaultdrive_vaultdrive-data`, `vaultdrive_vaultdrive-backups` and so on.

## 0. What to protect, and the targets

| What | Where | In the backup set? | How it is kept |
|---|---|---|---|
| Database (accounts, locked keys, SRP verifiers, files' metadata, the server's own secrets) | `drive.db` in `vaultdrive_vaultdrive-data`, or Postgres | yes | `vaultdrive backup` (daily on its own, see 2.1) |
| Encrypted file blocks | `blocks/` in the data volume, or S3 | yes | the same |
| Settings and passwords (`vaultdrive.env`) | `deploy/vaultdrive.env` on the host | no | copy it with the off-site copy (2.3) and into the password manager |
| Audit signing key (`audit-signing.key`) | the data volume | **no, on purpose** | its own encrypted copy, apart from the backups (2.4) |
| Secrets key (`secrets.key`): seals the server's own keys, TOTP seeds and IdP client secrets in the database | the data volume | **no, on purpose** | its own encrypted copy with the audit key (2.4); **without it the backups cannot be used** |
| Audit witness (`audit-witness.log`, `audit-adopted`) | the data volume | no | nothing to do: a fresh install starts without it |
| Keycloak (if we host company sign-in) | Keycloak's Postgres | no | `deploy/keycloak/backup.sh` (2.5) |
| Caddy's certificates | `vaultdrive_caddy-data` | no | not needed: Caddy gets new ones |
| Off-site repository password, age key | the people who run it | no | password manager and a sealed paper copy, two people |

**3-2-1.** Three copies of the data (the live volume, the backup set, the off-site copy), on two
kinds of storage (the backup set on a second disk, the off-site copy elsewhere), one of them
off the site and encrypted (restic encrypts with AES-256 before anything leaves the machine).

**Targets** (state them in the customer's contract; they hold with the defaults below):

| | Default | How to tighten |
|---|---|---|
| RPO (data that can be lost) | 24 hours: one snapshot a day, copied off the machine after it | `VAULTDRIVE_BACKUP_INTERVAL=1h` and an hourly off-site copy give 1 hour; blocks are copied once, so hourly snapshots cost little more than the database size each |
| RTO, same machine (a mistake, a damaged database) | 15 minutes | measured: under 10 seconds of machine time for a small install, about 20 s per 3 GB of blocks |
| RTO, new machine (the machine is lost) | 4 hours, most of it getting a machine and copying the backup | measured: install plus restore under 2 minutes; add the copy (3 GB at 100 Mbit/s is about 4 minutes) |
| Restore drill | every 3 months, and after every change to this runbook | section 5 |

## 1. Install

### 1.1 Before you start

- A Linux machine (4 cores, 8 GB RAM, disk for the data plus as much again for the backup set:
  [sizing.md](sizing.md)), with Docker Engine and the Compose plugin
  (`docker compose version` shows v2 or newer), and the clock synced (NTP).
- A second disk or mount for the backup set, if you can (`/srv/vaultdrive-backups` below).
- A host name, such as `drive.example.gov`, whose DNS record points at the machine, and
  ports 80 and 443 open to the users. For the web apps, the sibling host names in
  [self-hosting.md, "Proton's web apps"](self-hosting.md#protons-web-apps) (a wildcard
  record covers them).
- Docker's log rotation, so container logs cannot fill the disk. In `/etc/docker/daemon.json`:
  `{"log-driver": "json-file", "log-opts": {"max-size": "50m", "max-file": "5"}}`, then
  `systemctl restart docker`.
- For off-site copies: [restic](https://restic.net) on the host and a repository somewhere
  else (SFTP, S3-compatible storage), and [age](https://age-encryption.org) for the audit key and the secrets key.

### 1.2 Get a verified version

Use a release tag, never a branch. With a published release, verify the image signature and
pin it by digest (the release notes print these commands with the digests filled in):

```sh
V=v0.2.0                                           # the release you install
ID="https://github.com/naifqarni/vaultdrive/.github/workflows/release.yml@refs/tags/$V"
cosign verify ghcr.io/naifqarni/vaultdrive:${V#v} \
  --certificate-identity "$ID" --certificate-oidc-issuer https://token.actions.githubusercontent.com
docker buildx imagetools inspect ghcr.io/naifqarni/vaultdrive:${V#v} --format '{{.Manifest.Digest}}'
```

```sh
git clone https://github.com/naifqarni/vaultdrive.git /opt/vaultdrive
cd /opt/vaultdrive && git checkout "$V" && cd deploy
```

Then pin the image in `deploy/compose.override.yaml` (compose reads it by itself):

```yaml
services:
  vaultdrive:
    image: ghcr.io/naifqarni/vaultdrive:0.2.0@sha256:<the digest cosign verified>
    build: !reset null
```

Without a published release (none exists as of 2026-12-25), build the image from the tag on
the machine (`docker compose build`, a few minutes; it needs the Go module proxy) or on a
build machine with `deploy/proxy/package.sh <version>` and `docker load` the archive on an
offline server. Write the image ID (`docker image inspect vaultdrive:local -f '{{.Id}}'`)
in the install record.

### 1.3 Configure

```sh
cp vaultdrive.env.example vaultdrive.env
chmod 600 vaultdrive.env
$EDITOR vaultdrive.env
```

Set at least `VAULTDRIVE_HOST`, `VAULTDRIVE_PUBLIC_URL` (`https://` plus the host) and
`VAULTDRIVE_DOMAIN`. For email (invitations, alerts) the `VAULTDRIVE_SMTP_*` settings, and check
them later with `docker compose exec vaultdrive vaultdrive mail-test -to you@example.gov`.

The database is Postgres ([storage.md](storage.md)):

- **Postgres in the stack** (standard): `vaultdrive.env` already points at it
  (`VAULTDRIVE_DB=postgres://vaultdrive@postgres:5432/vaultdrive?sslmode=disable`). Give it a
  password in `postgres.env`, which only the server and Postgres read (not Caddy):

  ```sh
  (umask 077; echo "PGPASSWORD=$(openssl rand -hex 32)" > postgres.env)
  ```

  Keep `postgres.env` with `vaultdrive.env` in the install record. On its first start Postgres
  makes the server's database user (not a superuser) with that password and switches off
  password sign-in for its superuser; `docker compose exec postgres psql -U postgres` still works
  on the machine.

- **Your own Postgres**: `VAULTDRIVE_DB` pointing at it, with `sslmode=verify-full`, a database
  user that is not a superuser and owns the database, its password as `PGPASSWORD` in
  `postgres.env`, and the stack's own `postgres` service turned off in `compose.override.yaml`:

  ```yaml
  services:
    postgres:
      profiles: [off]
    vaultdrive:
      depends_on: !reset {}
  ```

SQLite (`VAULTDRIVE_DB` empty) is being retired: do not use it for a new install. An existing
SQLite server moves with [storage.md, "Moving from SQLite to Postgres"](storage.md#moving-from-sqlite-to-postgres).

List the compose files in `deploy/.env`, so that every `docker compose` command below uses the
same set (leave out what you do not use):

```sh
echo 'COMPOSE_FILE=compose.yaml:compose.admin.yaml' > .env
```

`compose.yaml` runs the server, Postgres and Caddy; `compose.admin.yaml` adds the operator panel on
`127.0.0.1:8081` (no other container can reach it, [admin.md](admin.md#turning-it-on)), `compose.web.yaml` the web apps (build them first:
[self-hosting.md](self-hosting.md#protons-web-apps), 10 to 40 minutes and about 8 GB RAM).

To keep the backup set on the second disk, add to `compose.override.yaml`:

```yaml
services:
  vaultdrive:
    volumes:
      - /srv/vaultdrive-backups:/backups
```

and `mkdir -p /srv/vaultdrive-backups && chown 65532:65532 /srv/vaultdrive-backups`
(65532 is the server's user in the image). The commands below then read the set from
`/srv/vaultdrive-backups/set` instead of the volume.

### 1.4 Start and check

```sh
docker compose up -d --wait              # returns when every service is healthy
docker compose ps                        # vaultdrive: (healthy)
curl https://drive.example.gov/tests/ping   # {"Code":1000}
docker compose logs vaultdrive | head    # "listening", "scheduled backups", one "backup written"
```

### 1.5 First accounts

The operator account for the panel (prints a setup code, valid 24 hours; open the panel through
`ssh -L 8081:127.0.0.1:8081 <server>` and choose **Set up an account**):

```sh
docker compose exec vaultdrive vaultdrive operator add -name <your-name>
```

In the panel, **Organizations, Create organization** makes the customer's organization and its
first administrator ([guides/operator-guide.md](guides/operator-guide.md#3-onboarding-a-customer)).
Single accounts from the command line:

```sh
docker compose exec vaultdrive vaultdrive user add -name alice -email alice@example.gov
```

### 1.6 Write down

In the customer's install record: the version and image digest, the host names, which
database, where the backup set and the off-site repository are, who holds which secret, and
the audit key's public key and ID, and the secrets key's ID:

```sh
docker compose exec vaultdrive vaultdrive audit pubkey
docker compose exec vaultdrive vaultdrive secrets status
```

Then do section 2.4 (save the audit key and the secrets key) before any customer data goes in.

## 2. Back up

### 2.1 The daily snapshot (automatic)

The server writes a snapshot to `/backups/set` when it starts and then every 24 hours
(`VAULTDRIVE_BACKUP_INTERVAL`), keeping 7 daily and 4 weekly ones. It is consistent while the
server runs, on SQLite and on Postgres alike (no `pg_dump` needed). Check it:

```sh
docker compose exec vaultdrive vaultdrive verify-backup -from /backups/set -deep
```

The alerts `VaultdriveBackupStale` and `VaultdriveBackupFailing` ([monitoring.md](monitoring.md))
warn when it stops. A snapshot by hand (before an update, before a risky change):

```sh
docker compose exec vaultdrive vaultdrive backup -dir /backups/set
```

### 2.2 First run of the off-site repository (once)

```sh
export RESTIC_REPOSITORY=sftp:backup@offsite.example.gov:/vaultdrive   # or s3:https://...
export RESTIC_PASSWORD_FILE=/root/.restic-vaultdrive                     # chmod 600; also in the password manager
restic init
```

### 2.3 The off-site copy (daily, after the snapshot)

From cron or a systemd timer, an hour after the server's start time of day (the snapshot's
name in `LATEST` says when it runs):

```sh
SET=$(docker volume inspect -f '{{ .Mountpoint }}' vaultdrive_vaultdrive-backups)/set   # or /srv/vaultdrive-backups/set
restic backup --tag vaultdrive "$SET" /opt/vaultdrive/deploy/vaultdrive.env /opt/vaultdrive/deploy/.env
restic forget --tag vaultdrive --keep-daily 14 --keep-weekly 8 --keep-monthly 12 --prune
restic check --read-data-subset 5%
```

A snapshot is renamed into `snapshots/` only once it is complete, so a copy taken while a backup
runs holds whole snapshots only. Blocks never change, so each run moves only new blocks.
Run `verify-backup -deep` on a copy restored from the repository during each drill (section 5).

### 2.4 The audit signing key and the secrets key (once, and after a key rotation)

Backups leave both out: the audit key so that a backup alone cannot re-sign an edited audit
log, the secrets key so that a backup alone cannot mint sessions, forge block URLs or get past
anyone's second factor (security/cryptography.md, "Server secrets at rest"). A restore needs
both. Keep one copy of each, encrypted, apart from the backups, readable by two named people:

```sh
docker compose cp vaultdrive:/data/audit-signing.key /root/audit-signing.key
docker compose cp vaultdrive:/data/secrets.key /root/secrets.key
age -r <age public key of the key holders> -o audit-signing.key.age /root/audit-signing.key
age -r <age public key of the key holders> -o secrets.key.age /root/secrets.key
sha256sum /root/audit-signing.key /root/secrets.key   # write the hashes in the install record
shred -u /root/audit-signing.key /root/secrets.key
```

Store the `.age` files somewhere other than the restic repository (the password manager, or
offline media in a safe). The age secret key stays with its holders.

To rotate the secrets key (a key holder left, or once a year): run
`docker compose exec vaultdrive vaultdrive secrets rotate` and take a new copy as above. A
running server reads the key file again when it meets the new key. Servers that share one
Postgres database but not the key file: stop them, rotate on one, copy the new file to the
others, start them. The file keeps the older keys after the new one, so backups taken before still restore;
`vaultdrive secrets status` shows how many values each key sealed. With
`VAULTDRIVE_SECRETS_KEY` instead of the file, put a new key from `vaultdrive secrets new-key`
first in the list, then rotate.

### 2.5 Keycloak (only where we host company sign-in)

```sh
KC_DB_CONTAINER=<keycloak postgres container> KC_THEMES=<themes folder, if any> \
  /opt/vaultdrive/deploy/keycloak/backup.sh /srv/backups/keycloak/$(date -u +%Y%m%dT%H%M%SZ)
restic backup --tag keycloak /srv/backups/keycloak
```

It writes `keycloak.dump`, `themes.tar` and `SHA256SUMS`. Keycloak's database password and admin
account stay in the password manager. Without this backup a restored server has organizations
whose sign-in realms are gone.

## 3. Restore

Decide first which case it is. Anything written after the snapshot you restore is lost.

### 3.1 Same machine (a mistake, a damaged database)

```sh
cd /opt/vaultdrive/deploy
docker compose exec vaultdrive vaultdrive backup -out /backups/before-restore   # keep the current state, if the server runs
docker compose stop vaultdrive
docker compose run --rm --no-deps vaultdrive restore -from /backups/set -replace
# an older snapshot: -from /backups/set/snapshots/20261225T113153Z
docker compose up -d --wait
docker compose exec vaultdrive vaultdrive audit verify
```

The audit key and witness stay in the data volume. Organizations whose audit log had grown
since the snapshot now fail `audit verify` with "rolled back": the server remembers the newer
signed head and will not sign on top of the older one. `audit verify` prints the setting that
accepts it. Put it in `vaultdrive.env` for one start, then take it out again:

```sh
echo 'VAULTDRIVE_AUDIT_ACCEPT_ROLLBACK=<the value audit verify printed>' >> vaultdrive.env
docker compose up -d --wait vaultdrive
docker compose exec vaultdrive vaultdrive audit verify          # 0 failed
sed -i '/^VAULTDRIVE_AUDIT_ACCEPT_ROLLBACK=/d' vaultdrive.env
docker compose up -d --wait vaultdrive
```

The acceptance is recorded in each organization's own audit log, so its administrators see it.

### 3.2 New machine (the machine or its disks are lost)

1. Do **Install** 1.1 to 1.3 on the new machine with the **same version** (or a newer one; never
   older), without starting the stack. Take `vaultdrive.env` and `.env` from the off-site copy
   instead of writing new ones.
2. Get the backup set and the settings back:

   ```sh
   export RESTIC_REPOSITORY=... RESTIC_PASSWORD_FILE=...
   restic snapshots --tag vaultdrive
   OLD=/var/lib/docker/volumes/vaultdrive_vaultdrive-backups/_data/set   # the path the copy was taken from (restic snapshots shows it)
   restic restore "latest:$OLD" --target /srv/restore/set
   restic restore latest --target /srv/restore --include /opt/vaultdrive/deploy/vaultdrive.env --include /opt/vaultdrive/deploy/.env
   cp /srv/restore/opt/vaultdrive/deploy/{vaultdrive.env,.env} /opt/vaultdrive/deploy/
   chown -R 65532:65532 /srv/restore/set
   ```

3. Check it and restore it into the empty volumes (with Postgres, start the empty database
   first):

   ```sh
   cd /opt/vaultdrive/deploy
   docker compose up -d --wait postgres                   # not with your own Postgres
   docker compose run --rm --no-deps -v /srv/restore/set:/restore:ro vaultdrive verify-backup -from /restore -deep
   docker compose run --rm --no-deps -v /srv/restore/set:/restore:ro vaultdrive restore -from /restore
   ```

   `restore` names the keys it needs: `put the audit signing key (key 2d68afea1e3df5f4) at
   /data/audit-signing.key before starting the server` and `put the secrets key (key 5c8d44e4)
   at /data/secrets.key ...`.
4. Put both keys back, owned by the server's user, then start:

   ```sh
   age -d -i <age secret key> -o /root/audit-signing.key audit-signing.key.age
   age -d -i <age secret key> -o /root/secrets.key secrets.key.age
   docker compose create
   tar -C /root -c --owner=65532 --group=65532 --mode=0600 audit-signing.key secrets.key | docker compose cp - vaultdrive:/data/
   shred -u /root/audit-signing.key /root/secrets.key
   docker compose up -d --wait
   docker compose exec vaultdrive vaultdrive audit pubkey   # the key ID in the install record
   docker compose exec vaultdrive vaultdrive audit verify   # 0 failed
   ```

   A server started without the secrets key refuses to start and names the key it needs; it
   never makes a new one over sealed data. There is no way around a lost secrets key: keep
   the copies. If the audit key is lost for good, start with `VAULTDRIVE_AUDIT_ACCEPT_NEW_KEY=1` once; old
   signatures then verify only with the old public key in `VAULTDRIVE_AUDIT_TRUSTED_KEYS`
   ([audit-integrity.md](audit-integrity.md)).
5. Check as in section 3.4, then point DNS at the new machine.

A backup restores onto either database: a SQLite backup into Postgres and the other way round
(the drill did both). This is also how to move from SQLite to Postgres.

### 3.3 Keycloak

On a new machine, start an empty Keycloak Postgres of the same major version, then:

```sh
KC_DB_CONTAINER=<its container> /opt/vaultdrive/deploy/keycloak/restore.sh /srv/backups/keycloak/<dir>
tar -C <themes folder> -xpf /srv/backups/keycloak/<dir>/themes.tar      # if there is one
```

Over the running one, stop Keycloak first and pass `-replace`; take a fresh `backup.sh` before.
The script checks `SHA256SUMS`, restores into a scratch database and only then swaps it in, so a
failed restore leaves the current database as it was. Start the same Keycloak version or a
newer one. The realms keep their signing keys, users and password hashes, so sign-in and the
server's realm links work again at once (the drill compared key IDs and signed a user in).

### 3.4 Check after any restore

- `docker compose ps`: `(healthy)`; `docker compose logs vaultdrive` has no `ERROR`.
- `vaultdrive audit verify`: 0 failed; `vaultdrive operator verify-log`: intact;
  `vaultdrive secrets status`: no values "in clear" or sealed with a "missing" key.
- Sign in with the web app as a test user and as an organization administrator; open a file
  uploaded before the snapshot; upload one.
- Tell users that anything since the snapshot's time is gone. Sessions from before the snapshot
  still work.

## 4. Update / roll back

### 4.1 Update

1. Read the release notes of every version between yours and the target, above all **Upgrade
   notes** (CHANGELOG.md). Skipping versions is fine.
2. Verify and pin the new image as in 1.2 (or build the new tag). `git fetch --tags && git
   checkout <new tag>` in `/opt/vaultdrive`, keeping `vaultdrive.env`, `.env` and
   `compose.override.yaml`.
3. Back up, and keep the old version's image:

   ```sh
   docker compose exec vaultdrive vaultdrive backup -out /backups/before-<new version>
   docker compose exec vaultdrive vaultdrive verify-backup -from /backups/before-<new version>
   docker compose exec -T postgres pg_dump -U vaultdrive -d vaultdrive -Fc > /srv/before-<new version>.pgdump   # Postgres: also this
   docker compose exec vaultdrive vaultdrive version          # write down the old version
   ```

   v0.1.0-alpha.2 and older have no `version` or `restore` command, and their `backup` refuses
   Postgres: on Postgres the `pg_dump` is then the backup.
4. See what will migrate (it changes nothing):
   `docker run --rm -v vaultdrive_vaultdrive-data:/data <new image> migrate`
   (with Postgres add `--network vaultdrive_default -e VAULTDRIVE_DB=...`).
5. Switch: change the image in `compose.override.yaml` (or rebuild), then
   `docker compose up -d --wait`. The server migrates on start; on SQLite it first writes a copy
   of the old database to `/data/migration-backups/` and logs its name.
6. Check: `docker compose exec vaultdrive vaultdrive migrate` says every migration is applied,
   `vaultdrive version` names the new version, then section 3.4.

In the drill the update from v0.1.0-alpha.2 to main (58 migrations) took 6 seconds to healthy.

### 4.2 Roll back

An older version refuses a database a newer one migrated, and `restore` refuses a database at
another schema version. So a rollback puts the pre-update database back into an **empty**
database and starts the old image. Everything written since the update is lost: decide
within the first hour, and take a `backup -out /backups/after-<new version>` first if you
might want it.

SQLite:

```sh
docker compose stop vaultdrive
docker run --rm -u 65532:65532 -v vaultdrive_vaultdrive-data:/data -v vaultdrive_vaultdrive-backups:/backups \
  busybox sh -c 'mkdir -p /data/rolled-back && mv /data/drive.db /data/drive.db-wal /data/drive.db-shm /data/rolled-back/ 2>/dev/null; \
                 cp /backups/before-<new version>/drive.db /data/drive.db'
# set the old image in compose.override.yaml (or git checkout the old tag)
docker compose up -d --wait
```

Move the `-wal` and `-shm` files too: the new version's write-ahead log on top of the old
database would damage it. Blocks need nothing: a newer version only adds blocks. When the old
version has a `restore` command, `docker compose run --rm --no-deps vaultdrive restore -from
/backups/before-<new version>` after moving the files aside does the same and checks the copy.

Postgres:

```sh
docker compose stop vaultdrive
docker compose exec -T postgres psql -U vaultdrive -d postgres -v ON_ERROR_STOP=1 \
  -c 'DROP DATABASE vaultdrive WITH (FORCE)' -c 'CREATE DATABASE vaultdrive OWNER vaultdrive'
docker compose exec -T postgres pg_restore -U vaultdrive -d vaultdrive --no-owner --exit-on-error < /srv/before-<new version>.pgdump
# set the old image, then
docker compose up -d --wait
```

Then section 3.4. When you update again later, `audit verify` may show "rolled back" for
organizations whose logs grew during the short-lived update: accept them as in 3.1.

## 5. Restore drill (every 3 months)

On a separate test machine or VM, never on the production host:

1. Restore the newest off-site copy as in 3.2, with a scratch host name.
2. `verify-backup -deep`, `audit verify`, sign in as a test user, open a file.
3. Note the times (copy, restore, start) and compare them with the RTO in section 0.
4. Record it in [backup-drill.md](backup-drill.md): date, version, data size, times, problems,
   and who ran it. Then destroy the test machine and its copy.

`tools/drill/compose-drill.sh` (and `DB=postgres`) runs the whole cycle on one machine with test
data in about half a minute; run it after changing this runbook or the compose files.
