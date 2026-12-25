#!/bin/sh
# Backs up Keycloak (company sign-in: realms, users, password hashes, clients,
# keys) while it runs:
#   keycloak.dump  the Keycloak database (pg_dump custom format, one snapshot)
#   themes.tar     custom login themes, when KC_THEMES names a folder
#   SHA256SUMS
# Keycloak keeps everything else in its database. Keep its settings
# (KC_DB_PASSWORD, the bootstrap admin) with your other secrets: this script
# does not copy them.
#
#   KC_DB_CONTAINER=keycloak-db-1 KC_THEMES=/srv/keycloak/themes \
#     ./backup.sh /srv/backups/keycloak/$(date -u +%Y%m%dT%H%M%SZ)
# Restore with restore.sh. Runbook and drill: docs/runbook.md.
set -eu
out=${1:?usage: backup.sh OUT_DIR}
db_container=${KC_DB_CONTAINER:?set KC_DB_CONTAINER to the Postgres container of Keycloak}
db_user=${KC_DB_USER:-keycloak}
db_name=${KC_DB_NAME:-keycloak}
umask 077
mkdir -p "$out"
[ -z "$(ls -A "$out")" ] || { echo "backup.sh: $out is not empty" >&2; exit 1; }

# </dev/null keeps docker from reading the script's own stdin when the
# script is piped in over ssh.
docker exec "$db_container" pg_dump -U "$db_user" -d "$db_name" -Fc --no-owner < /dev/null > "$out/keycloak.dump.tmp"
mv "$out/keycloak.dump.tmp" "$out/keycloak.dump"
files=keycloak.dump
if [ -n "${KC_THEMES:-}" ]; then
    tar -C "$KC_THEMES" -cf "$out/themes.tar" .
    files="$files themes.tar"
fi
# shellcheck disable=SC2086
(cd "$out" && sha256sum $files > SHA256SUMS)
du -sh "$out" | sed 's/^/backup.sh: /'
