#!/usr/bin/env bash
# Exercises remote-golive.sh and remote-rollback.sh in a scratch directory with a stub docker:
# success and rollback, an unhealthy new server, a failure after the server went live, and the
# database restore. Touches nothing outside the scratch directory. Needs Linux (flock, GNU sed).
#
#   deploy/direct/test-remote.sh
set -euo pipefail
src="$(cd "$(dirname "$0")" && pwd)"
t="$(mktemp -d)"; trap 'rm -rf "$t"' EXIT
fail() { echo "FAIL: $*"; exit 1; }
q() { "$@" >"$t/out" 2>&1 || { cat "$t/out"; return 1; }; } # quiet unless it fails

mkdir -p "$t/bin" "$t/stub"
cat >"$t/bin/docker" <<'EOF'
#!/usr/bin/env bash
s="$STUB"; echo "docker $*" >>"$s/log"
img() { sed -n 's/^VAULTDRIVE_IMAGE=//p' "$R/.env"; }
case "$1 ${2:-}" in
"compose up") img >"$s/running"; [ "$(img)" = vaultdrive:prev ] || echo db-migrated >"$VD_VOL/drive.db" ;;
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
    cp "$src/remote-golive.sh" "$rel/golive.sh"; cp "$src/remote-rollback.sh" "$rel/rollback.sh"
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
echo PASS
