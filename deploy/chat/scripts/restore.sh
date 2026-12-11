#!/bin/sh
# Restores a chat backup made by backup.sh into this folder's stack, on the
# same machine after a mistake or on a new one. Run as root from deploy/chat
# (or /opt/vaultdrive-chat):
#   ./scripts/restore.sh /srv/backups/chat/20261211T153000Z
# It refuses a database that already has Synapse tables unless given -replace
# as the second argument, which drops the current database first.
#
# Do not use this for a test restore beside a live stack on the same host:
# compose.yaml fixes the container names and joins the gateway network as
# vaultdrive-synapse, so a second copy would clash with (or answer for) the
# live one. docs/backup-drill.md restores into isolated containers instead.
set -eu
here=$(cd "$(dirname "$0")/.." && pwd)
from=${1:?usage: restore.sh BACKUP_DIR [-replace]}
replace=${2:-}
from=$(cd "$from" && pwd)
cd "$here"
(cd "$from" && sha256sum -c --quiet SHA256SUMS)

if [ ! -f .env ]; then
    cp "$from/chat.env" .env
    chmod 600 .env
fi

docker compose stop synapse < /dev/null >/dev/null 2>&1 || true
docker compose up -d --wait db < /dev/null
psql() { docker compose exec -T db psql -U synapse -v ON_ERROR_STOP=1 "$@" < /dev/null; }
tables=$(psql -d synapse -Atc "select count(*) from information_schema.tables where table_name = 'rooms'")
if [ "$tables" != 0 ]; then
    if [ "$replace" != -replace ]; then
        echo "restore.sh: the database already has Synapse tables; pass -replace to drop them" >&2
        exit 1
    fi
    psql -d postgres -c "DROP DATABASE synapse WITH (FORCE)"
    psql -d postgres -c "CREATE DATABASE synapse OWNER synapse ENCODING 'UTF8' LC_COLLATE 'C' LC_CTYPE 'C' TEMPLATE template0"
fi
docker compose exec -T db pg_restore -U synapse -d synapse --no-owner --exit-on-error < "$from/synapse.dump"

if [ -d data ] && [ -n "$(ls -A data)" ]; then
    mv data "data.before-restore.$(date -u +%Y%m%dT%H%M%SZ)"
fi
# As root, tar keeps the owners from the backup (Synapse's 991 for data and
# media, root for bot-token).
tar -C "$here" -xpf "$from/data.tar"
docker compose up -d < /dev/null
for i in $(seq 60); do
    docker compose exec -T synapse curl -fsS http://localhost:8008/health < /dev/null >/dev/null 2>&1 && break
    sleep 2
done
docker compose exec -T synapse curl -fsS http://localhost:8008/health < /dev/null; echo
psql -d synapse -Atc "select 'rooms', count(*) from rooms union all select 'events', count(*) from events union all select 'users', count(*) from users union all select 'room_keys', count(*) from e2e_room_keys"
