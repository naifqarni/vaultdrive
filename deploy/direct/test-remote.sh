#!/usr/bin/env bash
# Exercises remote-golive.sh and remote-rollback.sh in a scratch directory with a stub docker:
# success and rollback, an unhealthy new server, a failure after the server went live, and the
# database restore, first on SQLite, then on a throwaway Postgres when its programs are found
# (initdb, pg_ctl, postgres, psql, pg_dump, pg_restore on PATH, or in PG_BIN). Touches nothing
# outside the scratch directory. Needs flock, GNU coreutils and GNU-style sed -i.
#
#   deploy/direct/test-remote.sh
set -euo pipefail
src="$(cd "$(dirname "$0")" && pwd)"
t="$(mktemp -d)"
pg_stop() { [ ! -d "$t/pgdata" ] || pg_ctl -D "$t/pgdata" -m immediate stop >/dev/null 2>&1 || true; }
trap 'pg_stop; rm -rf "$t"' EXIT
fail() { echo "FAIL: $*"; exit 1; }
q() { "$@" >"$t/out" 2>&1 || { cat "$t/out"; return 1; }; } # quiet unless it fails

mkdir -p "$t/bin" "$t/stub"
cat >"$t/bin/docker" <<'EOF'
#!/usr/bin/env bash
s="$STUB"; echo "docker $*" >>"$s/log"
img() { sed -n 's/^VAULTDRIVE_IMAGE=//p' "$R/.env"; }
case "$1 ${2:-}" in
"compose up")
    img >"$s/running"
    if [ "$(img)" != vaultdrive:prev ]; then
        if [ -e "$s/pg" ]; then psql -X -q -v ON_ERROR_STOP=1 -U vaultdrive -d vaultdrive \
            -c "UPDATE things SET note = 'migrated'; CREATE TABLE added_by_new (x int);" >/dev/null
        else echo db-migrated >"$VD_VOL/drive.db"; fi
    fi ;;
"compose ps") [ -e "$s/pg_down" ] || echo pg-container-id ;;
"compose exec") shift 3; [ "$1" = "$PG_SERVICE_WANT" ] || exit 99; shift
    [ "$1" != sh ] || [ ! -e "$s/restore_fails" ] || exit 1
    exec "$@" ;;
"compose stop") echo stopped >"$s/running" ;;
"compose restart") [ ! -e "$s/fail_web" ] || exit 1 ;;
"inspect -f")
    r="$(cat "$s/running")"
    if [ "$r" = stopped ]; then echo exited; elif [ "$r" = "$(cat "$s/bad_image" 2>/dev/null)" ]; then echo unhealthy; else echo healthy; fi ;;
"images --format") printf 'vaultdrive:old1\nvaultdrive:prev\n' ;;
esac
exit 0
EOF
printf '#!/bin/sh\nexit 0\n' >"$t/bin/sleep"
chmod +x "$t/bin/"*
export PATH="$t/bin:$PATH" STUB="$t/stub" VD_ROOT="$t/root" VD_VOL="$t/vol" VD_WEB_OWNER="" VD_DB_OWNER=""

setup() { # fresh live install: image vaultdrive:prev, web apps "old"
    rm -rf "$t/root" "$t/vol" "$t/opt" "$t/stub"/*; mkdir -p "$t/root" "$t/vol" "$t/opt/web/drive" "$t/opt/web-next/drive"
    export R="$t/opt"
    echo VAULTDRIVE_IMAGE=vaultdrive:prev >"$R/.env"; echo SECRET=x >"$R/vaultdrive.env"; touch "$R/compose.yaml" "$R/Caddyfile"
    echo old >"$R/web/drive/index.html"; echo new >"$R/web-next/drive/index.html"
    echo db-before >"$t/vol/drive.db"; echo vaultdrive:prev >"$t/stub/running"
    rel="$t/root/vd-dev-abc-1"; mkdir -p "$rel/image"
    cp "$src/remote-golive.sh" "$rel/golive.sh"; cp "$src/remote-rollback.sh" "$rel/rollback.sh"; cp "$src/remote-db.sh" "$rel/db.sh"
    printf 'ID=%q PREV_IMAGE=%q NEW_IMAGE=%q R=%q DO_SERVER=1 DO_WEB=1 SCHEMA_CHANGED=%q KEEP=1\n' \
        dev-abc-1 vaultdrive:prev vaultdrive:dev-abc-1 "$R" "$1" >"$rel/release.env"
}
image() { sed -n 's/^VAULTDRIVE_IMAGE=//p' "$R/.env"; }

# 1. success, then rollback (no schema change: the database stays)
setup 0
q "$rel/golive.sh" || fail "golive"
[ "$(image)" = vaultdrive:dev-abc-1 ] && [ "$(cat "$R/web/drive/index.html")" = new ] || fail "not live after golive"
[ "$(cat "$t/root/vaultdrive-last-deploy")" = dev-abc-1 ] || fail "last deploy not recorded"
ls "$t"/vol/migration-backups/drive-pre-*-dev-abc-1.db >/dev/null || fail "no database copy"
echo db-after >"$t/vol/drive.db"
q "$rel/rollback.sh" || fail "rollback"
[ "$(image)" = vaultdrive:prev ] && [ "$(cat "$R/web/drive/index.html")" = old ] || fail "not back after rollback"
[ "$(cat "$t/vol/drive.db")" = db-after ] || fail "rollback touched the database without a schema change"
! "$rel/rollback.sh" >/dev/null 2>&1 || fail "a second rollback ran"
echo "ok   success and rollback"

# 2. the new server is unhealthy: everything stays as it was
setup 0; echo vaultdrive:dev-abc-1 >"$t/stub/bad_image"
! "$rel/golive.sh" >/dev/null 2>&1 || fail "unhealthy golive succeeded"
[ "$(image)" = vaultdrive:prev ] && [ "$(cat "$t/stub/running")" = vaultdrive:prev ] || fail "old server not back"
[ "$(cat "$R/web/drive/index.html")" = old ] || fail "web changed"
[ ! -e "$t/root/vaultdrive-last-deploy" ] || fail "last deploy recorded for a failed go-live"
echo "ok   unhealthy new server"

# 3. a failure after the server went live (web restart fails), with a schema change
setup 1; touch "$t/stub/fail_web"
! "$rel/golive.sh" >/dev/null 2>&1 || fail "golive with failing web succeeded"
[ "$(image)" = vaultdrive:prev ] && [ "$(cat "$t/stub/running")" = vaultdrive:prev ] || fail "old server not back"
[ "$(cat "$R/web/drive/index.html")" = old ] || fail "old web not back"
[ "$(cat "$t/vol/drive.db")" = db-before ] || fail "database copy not restored"
[ -f "$t/vol/migration-backups/drive-failed-dev-abc-1.db" ] || fail "failed version's database not kept"
echo "ok   failure after the server went live"

# 4. schema change: rollback refuses without RESTORE_DB, restores with it and keeps the replaced one
setup 1
q "$rel/golive.sh" || fail "golive"
echo db-after >"$t/vol/drive.db"
! "$rel/rollback.sh" >/dev/null 2>&1 || fail "rollback restored the database without RESTORE_DB"
[ "$(image)" = vaultdrive:dev-abc-1 ] || fail "refused rollback changed something"
RESTORE_DB=1 q "$rel/rollback.sh" || fail "rollback with RESTORE_DB"
[ "$(cat "$t/vol/drive.db")" = db-before ] || fail "database not restored"
grep -qx db-after "$t"/vol/migration-backups/drive-rolledback-dev-abc-1-*.db || fail "replaced database not kept"
echo "ok   database restore on rollback"

# 5. a rollback that stops partway (old server unhealthy at first) finishes when run again
setup 0
q "$rel/golive.sh" || fail "golive"
echo vaultdrive:prev >"$t/stub/bad_image"
! "$rel/rollback.sh" >/dev/null 2>&1 || fail "rollback with an unhealthy old server succeeded"
rm "$t/stub/bad_image"
q "$rel/rollback.sh" || fail "resumed rollback"
[ "$(image)" = vaultdrive:prev ] && [ "$(cat "$R/web/drive/index.html")" = old ] || fail "not back after resumed rollback"
echo "ok   resumed rollback"

# --- Postgres -------------------------------------------------------------------------------
[ -z "${PG_BIN:-}" ] || export PATH="$PG_BIN:$PATH"
for p in initdb pg_ctl postgres psql pg_dump pg_restore; do
    command -v "$p" >/dev/null || { echo "skip Postgres: $p not found (set PG_BIN)"; echo PASS; exit 0; }
done
export PGHOST="$t/pgsock" PGPORT=55432 PG_SERVICE_WANT=postgres
mkdir -p "$PGHOST"
q initdb -D "$t/pgdata" -U postgres --auth=trust --encoding=UTF8 --locale=C
q pg_ctl -D "$t/pgdata" -w -o "-k $PGHOST -c listen_addresses= -p $PGPORT" -l "$t/pg.log" start
sup() { psql -X -q -At -v ON_ERROR_STOP=1 -U postgres "$@"; }
q sup -d postgres -c "CREATE ROLE vaultdrive LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS;
    CREATE ROLE vaultdrive_rls NOLOGIN NOBYPASSRLS NOINHERIT; GRANT vaultdrive_rls TO vaultdrive;"
q sup -d postgres -c "CREATE DATABASE vaultdrive OWNER vaultdrive;"
q sup -d vaultdrive -c "ALTER SCHEMA public OWNER TO vaultdrive;"
vq() { psql -X -q -At -v ON_ERROR_STOP=1 -U vaultdrive -d vaultdrive "$@"; }
pw=pw-must-never-show-9f3c
pg_setup() { # <schema_changed>: the SQLite setup, then the server on Postgres with test data
    setup "$1"; rm -f "$t/vol/drive.db"; touch "$t/stub/pg"
    echo "VAULTDRIVE_DB=postgres://vaultdrive:$pw@postgres:5432/vaultdrive?sslmode=disable" >>"$R/vaultdrive.env"
    q sup -d vaultdrive -c "DROP SCHEMA public CASCADE; CREATE SCHEMA public AUTHORIZATION vaultdrive;"
    q vq -c "CREATE TABLE things (id int PRIMARY KEY, org int, note text);
        INSERT INTO things VALUES (1, 1, 'before');
        ALTER TABLE things ENABLE ROW LEVEL SECURITY;
        CREATE POLICY by_org ON things TO vaultdrive_rls USING (org = 1);
        GRANT SELECT ON things TO vaultdrive_rls;"
}
note() { vq -c "SELECT note FROM things WHERE id = 1"; }
has_added() { [ "$(vq -c "SELECT count(*) FROM pg_tables WHERE tablename = 'added_by_new'")" = 1 ]; }
rls_kept() { # owner, row-level security, the policy and the grant all came back
    [ "$(vq -c "SELECT tableowner FROM pg_tables WHERE tablename = 'things'")" = vaultdrive ] &&
    [ "$(vq -c "SELECT relrowsecurity FROM pg_class WHERE relname = 'things'")" = t ] &&
    [ "$(vq -c "SELECT count(*) FROM pg_policies WHERE policyname = 'by_org'")" = 1 ] &&
    [ "$(vq -c "SELECT has_table_privilege('vaultdrive_rls', 'things', 'SELECT')")" = t ]
}
# The password may only be where it already was: vaultdrive.env, and golive's root-only copy of it.
where_pw() { grep -rlF "$pw" "$t/root" "$t/vol" "$t/stub" "$t/out" 2>/dev/null | grep -v '/vaultdrive\.env$'; }
no_pw() { ! where_pw >/dev/null; }

# P1. success and rollback without a schema change: a readable dump, the database left alone
pg_setup 0
q "$rel/golive.sh" || fail "pg golive"
c="$(ls "$t"/root/vaultdrive-db-copies/migration-backups/drive-pre-*-dev-abc-1.pgdump)" || fail "pg: no dump"
pg_restore -l "$c" | grep -q "TABLE DATA public things" || fail "pg: dump has no data"
[ "$(note)" = migrated ] || fail "pg: test migration did not run"
q vq -c "UPDATE things SET note = 'after'"
q "$rel/rollback.sh" || fail "pg rollback"
[ "$(image)" = vaultdrive:prev ] && [ "$(note)" = after ] || fail "pg: rollback touched the database without a schema change"
no_pw || { where_pw; fail "pg: the database password was written somewhere"; }
echo "ok   postgres: success and rollback"

# P2. a failure after the server went live, with a schema change: the dump comes back
pg_setup 1; touch "$t/stub/fail_web"
! "$rel/golive.sh" >"$t/out" 2>&1 || fail "pg golive with failing web succeeded"
[ "$(image)" = vaultdrive:prev ] && [ "$(note)" = before ] && ! has_added || { cat "$t/out"; fail "pg: database not restored after a failed go-live"; }
rls_kept || fail "pg: owner, row-level security or grants lost in the restore"
pg_restore -l "$t/root/vaultdrive-db-copies/migration-backups/drive-failed-dev-abc-1.pgdump" | grep -q added_by_new || fail "pg: failed version's database not kept"
no_pw || { where_pw; fail "pg: the database password was written somewhere"; }
echo "ok   postgres: failure after the server went live"

# P3. an unhealthy new server after it migrated: the dump comes back
pg_setup 1; echo vaultdrive:dev-abc-1 >"$t/stub/bad_image"
! "$rel/golive.sh" >/dev/null 2>&1 || fail "pg unhealthy golive succeeded"
[ "$(image)" = vaultdrive:prev ] && [ "$(note)" = before ] && ! has_added || fail "pg: database not restored for an unhealthy server"
echo "ok   postgres: unhealthy new server"

# P4. schema change: rollback refuses without RESTORE_DB, restores with it, keeps the replaced one
pg_setup 1
q "$rel/golive.sh" || fail "pg golive"
q vq -c "UPDATE things SET note = 'after'"
! "$rel/rollback.sh" >/dev/null 2>&1 || fail "pg rollback restored without RESTORE_DB"
[ "$(note)" = after ] || fail "pg: refused rollback changed the database"
RESTORE_DB=1 q "$rel/rollback.sh" || fail "pg rollback with RESTORE_DB"
[ "$(image)" = vaultdrive:prev ] && [ "$(note)" = before ] && ! has_added || fail "pg: database not restored on rollback"
rls_kept || fail "pg: owner, row-level security or grants lost on rollback"
k="$(ls "$t"/root/vaultdrive-db-copies/migration-backups/drive-rolledback-dev-abc-1-*.pgdump)" || fail "pg: replaced database not kept"
pg_restore -f - "$k" | grep -q "after" || fail "pg: kept database is not the replaced one"
no_pw || { where_pw; fail "pg: the database password was written somewhere"; }
echo "ok   postgres: database restore on rollback"

# P5. Postgres not running: nothing changes
pg_setup 1; touch "$t/stub/pg_down"
! "$rel/golive.sh" >"$t/out" 2>&1 || fail "pg golive without Postgres succeeded"
grep -q "is not running" "$t/out" && [ "$(image)" = vaultdrive:prev ] && [ "$(cat "$R/web/drive/index.html")" = old ] || fail "pg: something changed without Postgres"
! grep -q "compose stop" "$t/stub/log" || fail "pg: the server was stopped without Postgres"
echo "ok   postgres: refuses when Postgres is down"

# P6. a damaged copy: the restore fails as a whole and the database stays as it was
pg_setup 1
q "$rel/golive.sh" || fail "pg golive"
q vq -c "UPDATE things SET note = 'after'"
c="$(ls "$t"/root/vaultdrive-db-copies/migration-backups/drive-pre-*-dev-abc-1.pgdump)"; head -c 600 "$c" >"$c.cut"; mv "$c.cut" "$c"
! RESTORE_DB=1 "$rel/rollback.sh" >/dev/null 2>&1 || fail "pg rollback from a damaged copy succeeded"
[ "$(note)" = after ] && has_added && rls_kept || fail "pg: a failed restore changed the database"
echo "ok   postgres: a damaged copy changes nothing"

# P7. copies are root-only and outside the data volume the server mounts
pg_setup 0
q "$rel/golive.sh" || fail "pg golive"
! ls "$t"/vol/migration-backups/*.pgdump >/dev/null 2>&1 || fail "pg: a copy is in the data volume"
for d in "$t/root/vaultdrive-db-copies" "$t/root/vaultdrive-db-copies/migration-backups"; do
    [ "$(stat -c %a "$d")" = 700 ] || fail "pg: $d is not root-only"
done
c="$(ls "$t"/root/vaultdrive-db-copies/migration-backups/drive-pre-*-dev-abc-1.pgdump)"
[ "$(stat -c %a "$c")" = 600 ] || fail "pg: the copy is readable by others"
grep -qx "$c" "$rel/DBCOPY" || fail "pg: DBCOPY does not hold the copy's full path"
echo "ok   postgres: copies are root-only, outside the data volume"

# P8. an address that is not the stack's own Postgres: nothing changes
pg_setup 0; sed -i 's/@postgres:5432/@db.example.net:5432/' "$R/vaultdrive.env"
! "$rel/golive.sh" >"$t/out" 2>&1 || fail "pg golive with another host succeeded"
grep -q "stack's own Postgres" "$t/out" && [ "$(image)" = vaultdrive:prev ] || fail "pg: another host was not refused"
! grep -qs "compose stop" "$t/stub/log" || fail "pg: the server was stopped for another host"
pg_setup 0; sed -i 's/?sslmode=disable/?sslmode=disable\&host=db.example.net/' "$R/vaultdrive.env"
! "$rel/golive.sh" >"$t/out" 2>&1 || fail "pg golive with host= in the query succeeded"
grep -q "may carry only" "$t/out" || fail "pg: host= in the query was not refused"
echo "ok   postgres: refuses a database outside the stack"

# P9. the undo cannot restore the database: the server is left stopped, not started on it
pg_setup 1; touch "$t/stub/fail_web" "$t/stub/restore_fails"
! "$rel/golive.sh" >"$t/out" 2>&1 || fail "pg golive with failing web succeeded"
grep -q "left stopped" "$t/out" && [ "$(cat "$t/stub/running")" = stopped ] || { cat "$t/out"; fail "pg: a server was started on a database that was not restored"; }
[ "$(cat "$rel/STAGE")" = failed-db-not-restored ] || fail "pg: stage not recorded"
[ "$(image)" = vaultdrive:dev-abc-1 ] || fail "pg: .env names the previous image over a database it may not read"
echo "ok   postgres: an undo that cannot restore leaves the server stopped"

# P10. a rollback whose restore fails stops, with the server stopped
pg_setup 1
q "$rel/golive.sh" || fail "pg golive"
touch "$t/stub/restore_fails"
! RESTORE_DB=1 "$rel/rollback.sh" >"$t/out" 2>&1 || fail "pg rollback with a failing restore succeeded"
grep -q "left stopped" "$t/out" && [ "$(cat "$t/stub/running")" = stopped ] && [ "$(image)" = vaultdrive:dev-abc-1 ] || { cat "$t/out"; fail "pg: rollback went on after a failed restore"; }
echo "ok   postgres: a rollback whose restore fails stops"
echo PASS
