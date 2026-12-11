#!/bin/sh
# Restores a chat backup made by backup.sh into this folder's stack.
# Run on the host from deploy/chat (or /opt/vaultdrive-chat) with the stack
# stopped and its database volume new or empty:
#   ./scripts/restore.sh /srv/backups/chat/20261211T153000Z
# It refuses a database that already has rooms unless given -replace as the
# second argument, which drops the current database first.
#
# A copy of the stack on another machine (or a scratch project on the same
# one: COMPOSE_PROJECT_NAME=chat-drill) restores the same way; Synapse needs
# the same server name and signing key, which come back from the backup.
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

docker compose stop synapse >/dev/null 2>&1 || true
docker compose up -d --wait db
psql() { docker compose exec -T db psql -U synapse -v ON_ERROR_STOP=1 "$@"; }
rooms=$(psql -d synapse -Atc "select count(*) from information_schema.tables where table_name = 'rooms'")
if [ "$rooms" != 0 ]; then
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
tar -C "$here" -xf "$from/data.tar"
chown -R 991:991 data
docker compose up -d
for i in $(seq 60); do
    docker compose exec -T synapse curl -fsS http://localhost:8008/health >/dev/null 2>&1 && break
    sleep 2
done
docker compose exec -T synapse curl -fsS http://localhost:8008/health; echo
psql -d synapse -Atc "select 'rooms', count(*) from rooms union all select 'events', count(*) from events union all select 'users', count(*) from users union all select 'room_keys', count(*) from e2e_room_keys"
