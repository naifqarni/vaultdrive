#!/bin/sh
# Restores a Keycloak backup made by backup.sh into a Postgres container.
# Stop Keycloak first (it must not write while the database is replaced),
# then start it again; on ranlab.dev:
#   docker stop nextcloud-keycloak-1
#   KC_DB_CONTAINER=nextcloud-kcdb-1 ./restore.sh /root/backups/keycloak/20261211T160000Z -replace
#   docker start nextcloud-keycloak-1
# Without -replace it refuses a database that already has realms. themes.tar,
# when there is one, goes back into KC_THEMES by hand (tar -C ... -xpf).
#
# The same image version (or a newer one, which migrates on start) must run
# on the restored database.
set -eu
from=${1:?usage: restore.sh BACKUP_DIR [-replace]}
replace=${2:-}
db_container=${KC_DB_CONTAINER:-nextcloud-kcdb-1}
db_user=${KC_DB_USER:-keycloak}
db_name=${KC_DB_NAME:-keycloak}
(cd "$from" && sha256sum -c --quiet SHA256SUMS)

psql() { docker exec "$db_container" psql -U "$db_user" -v ON_ERROR_STOP=1 "$@" < /dev/null; }
realms=$(psql -d "$db_name" -Atc "select count(*) from information_schema.tables where table_name = 'realm'")
if [ "$realms" != 0 ]; then
    if [ "$replace" != -replace ]; then
        echo "restore.sh: $db_name already has Keycloak tables; stop Keycloak and pass -replace" >&2
        exit 1
    fi
    psql -d postgres -c "DROP DATABASE \"$db_name\" WITH (FORCE)"
    psql -d postgres -c "CREATE DATABASE \"$db_name\" OWNER \"$db_user\""
fi
docker exec -i "$db_container" pg_restore -U "$db_user" -d "$db_name" --no-owner --exit-on-error < "$from/keycloak.dump"
psql -d "$db_name" -Atc "select r.name, count(u.id) from realm r left join user_entity u on u.realm_id = r.id group by r.name order by r.name"
