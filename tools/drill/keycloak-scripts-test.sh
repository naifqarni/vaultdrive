#!/usr/bin/env bash
# Checks deploy/keycloak/backup.sh and restore.sh against a scratch Postgres
# holding a stand-in for Keycloak's tables (realm, user_entity): a backup
# restores into an empty database, a second restore without -replace is
# refused, -replace puts the backup back over newer rows, and a restore that
# fails leaves the current database as it was. CI runs it in the docker job;
# docs/runbook.md has the drill with a real Keycloak.
set -euo pipefail
root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/kc-scripts.XXXXXX")
db=kc-scripts-test-$$
cleanup() { docker rm -f "$db" >/dev/null 2>&1 || true; rm -rf "$work"; }
trap cleanup EXIT
pg_image=$(sed -n 's/^ *image: \(postgres:.*\)$/\1/p' "$root/deploy/compose.postgres.yaml")
docker run -d --name "$db" -e POSTGRES_USER=keycloak -e POSTGRES_PASSWORD=scratch -e POSTGRES_DB=keycloak "$pg_image" >/dev/null
for _ in $(seq 60); do docker exec "$db" pg_isready -U keycloak -d keycloak >/dev/null 2>&1 && break; sleep 1; done
sleep 1
q() { docker exec "$db" psql -U keycloak -d keycloak -v ON_ERROR_STOP=1 -Atc "$1" </dev/null; }
count() { q "select string_agg(r.name || '=' || (select count(*) from user_entity u where u.realm_id = r.id), ',' order by r.name) from realm r"; }
fail() { echo "keycloak-scripts-test: $*" >&2; exit 1; }
export KC_DB_CONTAINER=$db

q "create table realm (id text primary key, name text); create table user_entity (id text primary key, realm_id text references realm(id))"
q "insert into realm values ('m','master'),('a','acme'); insert into user_entity values ('u1','a'),('u2','a'),('u3','m')"
"$root/deploy/keycloak/backup.sh" "$work/b1"
[ "$(count)" = "acme=2,master=1" ] || fail "seeded: $(count)"
if "$root/deploy/keycloak/backup.sh" "$work/b1" 2>/dev/null; then fail "a backup into a folder that is not empty"; fi

# Newer rows, then a restore without -replace is refused.
q "insert into user_entity values ('u4','a')"
if "$root/deploy/keycloak/restore.sh" "$work/b1" 2>/dev/null; then fail "restore over realms without -replace"; fi
[ "$(count)" = "acme=3,master=1" ] || fail "after the refused restore: $(count)"

# A backup whose dump does not restore leaves the database as it was.
mkdir "$work/bad" && { head -c 200 "$work/b1/keycloak.dump"; head -c 2000 /dev/urandom; } > "$work/bad/keycloak.dump"
(cd "$work/bad" && sha256sum keycloak.dump > SHA256SUMS)
if "$root/deploy/keycloak/restore.sh" "$work/bad" -replace 2>/dev/null; then fail "a broken dump restored"; fi
[ "$(count)" = "acme=3,master=1" ] || fail "after the failed restore: $(count)"

# A changed file is caught by the checksums before anything is touched.
cp -r "$work/b1" "$work/tampered" && printf x >> "$work/tampered/keycloak.dump"
if "$root/deploy/keycloak/restore.sh" "$work/tampered" -replace 2>/dev/null; then fail "a dump that does not match SHA256SUMS"; fi

"$root/deploy/keycloak/restore.sh" "$work/b1" -replace
[ "$(count)" = "acme=2,master=1" ] || fail "after -replace: $(count)"
echo "keycloak-scripts-test: ok"
