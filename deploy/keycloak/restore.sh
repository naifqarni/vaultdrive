#!/bin/sh
# Restores a Keycloak backup made by backup.sh into a Postgres container.
# KC_DB_CONTAINER has no default: name the database container on purpose, so
# a test restore can never land on the live one by accident.
#
# The dump goes into a scratch database first (KC_DB_NAME_restore). Only when
# pg_restore succeeded is the current database dropped and the scratch one
# renamed in its place, so a failed restore leaves the current database as
# it was. Over a live database, stop Keycloak first: sign-in for every app on
# it is down until Keycloak is ready again (about 25 to 60 s after the start).
#   docker stop keycloak-1
#   KC_DB_CONTAINER=keycloak-db-1 ./restore.sh /srv/backups/keycloak/20261211T160000Z -replace
#   docker start keycloak-1
# Without -replace it refuses a database that already has realms. themes.tar,
# when there is one, goes back into the themes folder by hand (tar -C ... -xpf).
#
# The same image version (or a newer one, which migrates on start) must run
# on the restored database.
set -eu
from=${1:?usage: restore.sh BACKUP_DIR [-replace]}
replace=${2:-}
db_container=${KC_DB_CONTAINER:?set KC_DB_CONTAINER to the Postgres container to restore into}
db_user=${KC_DB_USER:-keycloak}
db_name=${KC_DB_NAME:-keycloak}
scratch="${db_name}_restore"
(cd "$from" && sha256sum -c --quiet SHA256SUMS)

psql() { docker exec "$db_container" psql -U "$db_user" -v ON_ERROR_STOP=1 "$@" < /dev/null; }
realms=$(psql -d "$db_name" -Atc "select count(*) from information_schema.tables where table_name = 'realm'")
if [ "$realms" != 0 ] && [ "$replace" != -replace ]; then
    echo "restore.sh: $db_name already has Keycloak tables; stop Keycloak and pass -replace" >&2
    exit 1
fi
psql -d postgres -c "DROP DATABASE IF EXISTS \"$scratch\" WITH (FORCE)"
psql -d postgres -c "CREATE DATABASE \"$scratch\" OWNER \"$db_user\" ENCODING 'UTF8' TEMPLATE template0"
if ! docker exec -i "$db_container" pg_restore -U "$db_user" -d "$scratch" --no-owner --exit-on-error < "$from/keycloak.dump"; then
    psql -d postgres -c "DROP DATABASE IF EXISTS \"$scratch\" WITH (FORCE)" || true
    echo "restore.sh: pg_restore failed; $db_name is unchanged" >&2
    exit 1
fi
# Connected to "postgres", not to the database being replaced.
psql -d postgres -c "DROP DATABASE \"$db_name\" WITH (FORCE)"
psql -d postgres -c "ALTER DATABASE \"$scratch\" RENAME TO \"$db_name\""
psql -d "$db_name" -Atc "select r.name, count(u.id) from realm r left join user_entity u on u.realm_id = r.id group by r.name order by r.name"
