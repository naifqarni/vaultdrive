> **History.** The drill of 2026-12-11 on our dev server, kept as it was run. Chat
> (Conversations) has since been taken out of vaultdrive, and the ranlab.dev paths and
> container names are that server's. The current procedure is [../runbook.md](../runbook.md);
> drills are recorded in [../backup-drill.md](../backup-drill.md).

# Backup and restore drill (2026-12-11, ranlab.dev)

A tested runbook for backing up a vaultdrive install with Conversations (chat) and restoring it,
plus a record of each drill. The commands are the ones that ran on ranlab.dev. General backup
documentation is in [self-hosting.md](../self-hosting.md#backups).

## What has to be saved

| Part | Where (Docker Compose) | How |
| --- | --- | --- |
| Drive database and encrypted blocks | volume `vaultdrive_vaultdrive-data`: `drive.db`, `blocks/` | `vaultdrive backup -out DIR` |
| Drive settings | `deploy/vaultdrive.env` on the host | copy the file; it is not in the backup |
| Chat database | volume `vaultdrive-chat_db` (Postgres) | `deploy/chat/scripts/backup.sh` (pg_dump) |
| Chat signing key, bot token, media, homeserver.yaml | `deploy/chat/data/` | the same script (`data.tar`) |
| Chat settings | `deploy/chat/.env` | the same script (`chat.env`) |
| Keycloak (company sign-in: realms, users, password hashes, clients, signing keys) | its Postgres (`nextcloud-kcdb-1` on ranlab.dev) | `deploy/keycloak/backup.sh` (pg_dump) |
| Keycloak login theme | `/opt/nextcloud/zt/keycloak-themes` on ranlab.dev | the same script (`themes.tar`, with `KC_THEMES`) |
| Keycloak settings (`KC_DB_PASSWORD`, admin user) | `/opt/nextcloud/.env` on ranlab.dev, shared with other services | keep these values with your other secrets; the script does not copy that file |

The Drive server's signing secrets and every user's locked keys are in `drive.db`, so a server
started on a restored copy needs no secrets from `vaultdrive.env` to sign people in and serve
their files: the drill below ran with only `VAULTDRIVE_DATA` and `VAULTDRIVE_LISTEN` set. The one
file it needs beside the backup is the audit signing key (`audit-signing.key`), which backups
leave out on purpose ([backup-restore.md](../backup-restore.md)). You still
want `vaultdrive.env` back for mail, the domain, chat and Keycloak links.

## Back up

On the host, as root:

```sh
# Drive: a consistent snapshot while the server runs (about 17 s for 3 GB on ranlab.dev)
docker exec vaultdrive vaultdrive backup -out /backups/$(date -u +%Y%m%d)
cp /opt/vaultdrive/vaultdrive.env /safe/place/

# Chat (about 2 s; under 1 MB today)
cd /opt/vaultdrive-chat && ./scripts/backup.sh /root/backups/chat/$(date -u +%Y%m%dT%H%M%SZ)

# Keycloak (about 1 s; 350 KB today)
KC_DB_CONTAINER=nextcloud-kcdb-1 KC_THEMES=/opt/nextcloud/zt/keycloak-themes \
  deploy/keycloak/backup.sh /root/backups/keycloak/$(date -u +%Y%m%dT%H%M%SZ)
```

`backup -out` writes a full copy of the blocks the first time and only new blocks when run again
into the same directory. Copy both outputs off the machine; a backup on the server's own disk
does not survive losing that disk.

## Restore

### Drive, onto a fresh data volume

```sh
cd /opt/vaultdrive
docker compose stop vaultdrive
docker run --rm -v vaultdrive_vaultdrive-data:/data -v /path/to/backup:/backup:ro \
  alpine sh -c 'rm -rf /data/* && cp -a /backup/. /data/ && chown -R 65532:65532 /data'
docker compose up -d
```

Use the same image (or a newer one) that took the backup: a newer server migrates the database
on start, an older one refuses it.

### Chat

```sh
cd /opt/vaultdrive-chat
./scripts/restore.sh /root/backups/chat/20261211T154430Z            # empty database
./scripts/restore.sh /root/backups/chat/20261211T154430Z -replace   # over the current one
```

It checks the SHA-256 sums, restores the database (refusing one that already has Synapse
tables unless given `-replace`), puts `data/` back with its owners, starts the stack and prints
room and event counts.

### Keycloak

Sign-in for Drive, chat and every other app on the same Keycloak is down from the stop until
Keycloak is ready again (about 25 s after the start). Take a fresh backup first: a failed restore
leaves an empty database.

```sh
docker stop nextcloud-keycloak-1
KC_DB_CONTAINER=nextcloud-kcdb-1 deploy/keycloak/restore.sh /root/backups/keycloak/<dir> -replace
tar -C /opt/nextcloud/zt/keycloak-themes -xpf /root/backups/keycloak/<dir>/themes.tar
docker start nextcloud-keycloak-1
```

`KC_DB_CONTAINER` has no default in `restore.sh`, so a test restore cannot land on the live
database by mistake. Run the same Keycloak version (26.0.7 on ranlab.dev) or a newer one, which
migrates the database on start.

## Test restore beside the live server

This is the drill. It proves the backup restores without touching the live stack. Everything
lives in `/root/drill` and in containers named `drill-*`. Keep 2 GB free on the disk throughout.

```sh
B=/var/lib/docker/volumes/vaultdrive_vaultdrive-backups/_data/drill
docker exec vaultdrive vaultdrive backup -out /backups/drill

# Drive: hard-link the blocks (they never change) and copy the database
mkdir -p /root/drill/drive-data && chmod 700 /root/drill
cp -al $B/blocks /root/drill/drive-data/blocks && cp $B/drive.db /root/drill/drive-data/
# the audit signing key is never in a backup: bring it from the live data volume
docker cp vaultdrive:/data/audit-signing.key /root/drill/drive-data/
chown -R 65532:65532 /root/drill/drive-data
printf 'VAULTDRIVE_DATA=/data\nVAULTDRIVE_LISTEN=0.0.0.0:8080\n' > /root/drill/scratch.env
docker network create drill-net
docker run -d --name drill-vaultdrive --network drill-net --memory 384m \
  --env-file /root/drill/scratch.env -v /root/drill/drive-data:/data \
  -p 127.0.0.1:18080:8080 vaultdrive:<live tag> serve
docker exec drill-vaultdrive vaultdrive healthcheck
```

The scratch server has no mail, chat, Keycloak or public URL settings, so it cannot email anyone
or change the chat server, and it is reachable only from the host. To use it with the web client,
tunnel the port (`ssh -N -L 18080:127.0.0.1:18080 root@server`) and point the e2e rig's
`scripts/serve-client.mjs` at it (`API_TARGET=http://127.0.0.1:18080`).

Chat, in an internal network with no gateway aliases (never with `compose.yaml`, whose fixed
container names and `vaultdrive-synapse` alias would clash with the live stack):

```sh
cd /opt/vaultdrive-chat && mkdir -p /root/drill/chat-restore
docker compose exec -T db pg_dump -U synapse -d synapse -Fc --no-owner </dev/null > /root/drill/chat.dump
tar -C /opt/vaultdrive-chat -cf - data | tar -C /root/drill/chat-restore -xpf -
docker network create --internal drill-chat
docker run -d --name drill-chat-db --network drill-chat --network-alias db \
  -e POSTGRES_USER=synapse -e POSTGRES_DB=synapse -e POSTGRES_PASSWORD="$(grep ^DB_PASSWORD= .env | cut -d= -f2-)" \
  -e POSTGRES_INITDB_ARGS="--encoding=UTF8 --locale=C" postgres:17.12-alpine
until docker exec drill-chat-db pg_isready -U synapse; do sleep 1; done
docker exec -i drill-chat-db pg_restore -U synapse -d synapse --no-owner --exit-on-error < /root/drill/chat.dump
docker run -d --name drill-synapse --network drill-chat --memory 384m \
  -v /root/drill/chat-restore/data:/data -v /opt/vaultdrive-chat/synapse/log.yaml:/config/log.yaml:ro \
  -e SYNAPSE_CONFIG_PATH=/data/homeserver.yaml ghcr.io/element-hq/synapse:v1.167.0
docker exec drill-synapse curl -fsS http://localhost:8008/health
```

On the internal network Synapse logs an `OidcDiscoveryError` for the Keycloak address. That is
expected and does not stop it. Check rooms with the restored bot token
(`/_synapse/admin/v1/rooms`) and compare table counts with the live database.

Keycloak, also on an internal network, with a new database password and no bootstrap admin (the
admin account must come back from the database). On ranlab.dev it used about 410 MB:

```sh
KC_DB_CONTAINER=nextcloud-kcdb-1 KC_THEMES=/opt/nextcloud/zt/keycloak-themes deploy/keycloak/backup.sh /root/drill/kc
mkdir -p /root/drill/kc-themes && tar -C /root/drill/kc-themes -xpf /root/drill/kc/themes.tar
docker network create --internal drill-kc
docker run -d --name drill-kcdb --network drill-kc --network-alias kcdb \
  -e POSTGRES_DB=keycloak -e POSTGRES_USER=keycloak -e POSTGRES_PASSWORD="$SCRATCH_PW" postgres:17-alpine
until docker exec drill-kcdb pg_isready -U keycloak; do sleep 1; done
KC_DB_CONTAINER=drill-kcdb deploy/keycloak/restore.sh /root/drill/kc
docker run -d --name drill-keycloak --network drill-kc --memory 768m -e JAVA_OPTS_KC_HEAP="-Xms128m -Xmx384m" \
  -e KC_DB=postgres -e KC_DB_URL=jdbc:postgresql://kcdb/keycloak -e KC_DB_USERNAME=keycloak -e KC_DB_PASSWORD="$SCRATCH_PW" \
  -e KC_HOSTNAME=http://drill-keycloak:8080 -e KC_HTTP_ENABLED=true -e KC_HEALTH_ENABLED=true \
  -v /root/drill/kc-themes/ranlab:/opt/keycloak/themes/ranlab:ro quay.io/keycloak/keycloak:26.0.7 start
```

Then, from a container on `drill-kc`: wait for `http://drill-keycloak:9000/health/ready`, get an
admin token from `/realms/master/protocol/openid-connect/token` with the live admin password,
compare `/admin/realms/<realm>/users/count` with the live database (the API leaves out service
account users), sign in a realm user, and check that `/realms/<realm>/protocol/openid-connect/certs`
has the same key ids as the live realm. Use `--data-urlencode @file` for passwords, and never
`docker run -i` or `docker exec -i` without input in a script piped over ssh: it reads the rest
of the script as its input.

Clean up:

```sh
docker rm -f drill-vaultdrive drill-synapse drill-chat-db drill-keycloak drill-kcdb
docker network rm drill-net drill-chat drill-kc
rm -rf /root/drill/drive-data /root/drill/chat-restore /root/drill/chat.dump /root/drill/kc /root/drill/kc-themes \
  /var/lib/docker/volumes/vaultdrive_vaultdrive-backups/_data/drill
```

## Time to restore

Measured on ranlab.dev (2 vCPU, 3.7 GB RAM, 38 GB disk) with 3.0 GB of blocks:

| Step | Time |
| --- | --- |
| Drive backup (`backup -out`, 1028 blocks, 3.1 GB) | 16.7 s |
| Chat backup (dump 0.4 MB, data 0.1 MB) | 2.0 s |
| Copying blocks back (measured 168 MB/s, cold cache) | about 20 s for 3 GB |
| Drive server start on the copy until healthy | 0.9 s |
| Chat Postgres ready + `pg_restore` | 8.0 s + 2.9 s |
| Synapse start until healthy | 19.5 s |
| Keycloak backup (dump 250 KB, theme 90 KB) | 1.0 s |
| Keycloak Postgres ready + restore | 7.8 s + 2.2 s |
| Keycloak start until ready (22 s of it Keycloak itself, the rest a one-time rebuild for the health setting) | 65 s |

So a full restore on the same machine takes about one to two minutes of machine time, plus the time to
get the backup onto the machine. Onto a new machine, add copying the backup over the network
(3 GB at 100 Mbit/s is about 4 minutes) and installing Docker and the stacks.

## Drill log

### 2026-12-11, ranlab.dev, image `vaultdrive:main-11f942f`: passed

Seeded on live as a new password user `drill1211`, through the real web client: two files
(`drill-note.txt` and 8 MiB of random bytes), a Calendar event, and a message in Conversations.
Then backed up, restored Drive and chat into scratch containers as above, and checked:

- Drive: all 107 tables have the same row counts in the live database, the backup and the
  restored copy. The restored server started with no secrets in its environment.
- Sign-in and decryption: the Proton Drive web client signed in to the restored server with the
  password, listed both files, and downloaded them; the SHA-256 of each matched the original,
  and the note's preview showed its text.
- Calendar: the restored account has its calendar and the one event (with both parts) through
  the signed-in API. The Calendar web app was not part of this run (the rig had no Calendar
  build); on live it showed the event.
- Conversations: rooms 5, events 60, users 4, room keys 3 and media 1 on live and restored; the
  admin room list is identical, and the encrypted drill message is in its room.
- Clean-up: scratch containers, networks, copies and the drill backup removed; disk back to
  7.4 GB free. The drill user was deleted from Drive; its chat account stays (Drive removes
  people from organization rooms, not chat accounts).

Keycloak, the same afternoon, image `quay.io/keycloak/keycloak:26.0.7`: passed.

- Backed up with `deploy/keycloak/backup.sh`, restored into a scratch Postgres with
  `restore.sh` (a second run without `-replace` was refused; with `-replace` it worked), and
  started a scratch Keycloak with no bootstrap admin.
- The master admin signed in with the live password, and `chattest` signed in to the
  `vaultdrive` realm: the password hashes came back.
- Realms (4), users per realm, clients (35), credentials (7), components (49), roles (179),
  role mappings (18) and client scopes (53) match live, and the realm signing key ids are the
  same as live, so tokens and clients keep working after a restore.

Gaps found:

- ranlab.dev had no scheduled backups of any kind and nothing off the machine. Scheduled
  backups are in #175 (batch #240), not yet merged or deployed. On this 38 GB disk a backup
  set doubles the 3 GB of blocks; keep at least 4 GB free or put the set on another disk.
- Conversations had no backup at all. Fixed: `deploy/chat/scripts/backup.sh` and `restore.sh`.
- Keycloak's database (company sign-in realms) had no backup. Fixed: `deploy/keycloak/backup.sh`
  and `restore.sh`.
- `vaultdrive.env`, the chat `.env` and `/opt/nextcloud/.env` (Keycloak's database and admin
  passwords) live only on the host. Keep copies with your other secrets, off the machine.
- The backups volume holds 1.7 GB of manual copies from 2026-12-10 that nothing prunes.
