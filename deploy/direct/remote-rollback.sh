#!/usr/bin/env bash
# Runs on the dev server, as root, from /root/vd-<id>/: undoes that release's go-live, if it is the
# last one that went live. Checks everything it needs before it changes anything.
#
# The database: when the release may have changed the schema (SCHEMA_CHANGED=1), the previous server
# may not read it, so the copy made just before go-live has to come back, and everything written
# since is lost. That happens only with RESTORE_DB=1 (deploy.sh rollback --restore-db); without it
# the rollback stops and says how old the copy is. The database it replaces is kept beside it.
set -Eeuo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck disable=SC1091
source "$here/release.env" # ID PREV_IMAGE NEW_IMAGE R DO_SERVER DO_WEB SCHEMA_CHANGED KEEP
VOL="${VD_VOL:-/var/lib/docker/volumes/vaultdrive_vaultdrive-data/_data}" ROOT="${VD_ROOT:-/root}" # overridable for tests
LAST="$ROOT/vaultdrive-last-deploy"
compose() { docker compose "$@" </dev/null; }
healthy() {
    for _ in $(seq 60); do
        [ "$(docker inspect -f '{{.State.Health.Status}}' vaultdrive 2>/dev/null)" = healthy ] && return 0
        sleep 2
    done
    return 1
}

exec 9>"$ROOT/vaultdrive-deploy.lock"
flock -n 9 || { echo "another deploy or rollback is running"; exit 1; }
cd "$R"
[ "$(cat "$LAST" 2>/dev/null)" = "$ID" ] || { echo "$ID is not the last release that went live: stopping"; exit 1; }
[ "$(cat "$here/STAGE")" = live ] || { echo "$ID did not finish going live: stopping"; exit 1; }
P="$(cat "$here/WEBPREV")" C="$(cat "$here/DBCOPY")"

# --- checks ------------------------------------------------------------------------------
restore_db=0
if [ "$DO_SERVER" = 1 ]; then
    grep -qx "VAULTDRIVE_IMAGE=$NEW_IMAGE" .env || { echo "live image is not $NEW_IMAGE: stopping"; exit 1; }
    docker image inspect "$PREV_IMAGE" >/dev/null || { echo "$PREV_IMAGE is no longer on the server: stopping"; exit 1; }
    if [ "$SCHEMA_CHANGED" = 1 ]; then
        [ -n "$C" ] && [ -f "$VOL/$C" ] || { echo "the database copy $C is gone: stopping"; exit 1; }
        if [ "${RESTORE_DB:-0}" != 1 ]; then
            echo "$ID may have changed the database schema. Rolling back restores the database copy from"
            echo "$(date -r "$VOL/$C" '+%Y-%m-%d %H:%M'), and everything written since is lost (the current database is kept"
            echo "beside it). Run again with --restore-db to do that. Nothing was changed."
            exit 1
        fi
        restore_db=1
    fi
fi
if [ "$DO_WEB" = 1 ]; then
    [ -n "$P" ] && [ -d "$P" ] || { echo "the previous web apps ($P) are gone: stopping"; exit 1; }
    for a in "$P"/*/; do test -f "$a/index.html" || { echo "$a has no index.html: stopping"; exit 1; }; done
fi

# --- server ------------------------------------------------------------------------------
T=$(date +%Y%m%d%H%M%S)
if [ "$DO_SERVER" = 1 ]; then
    compose stop vaultdrive
    if [ "$restore_db" = 1 ]; then
        for e in "" -wal -shm; do
            [ ! -e "$VOL/drive.db$e" ] || mv "$VOL/drive.db$e" "$VOL/migration-backups/drive-rolledback-$ID-$T.db$e"
            [ ! -e "$VOL/$C$e" ] || cp -a "$VOL/$C$e" "$VOL/drive.db$e"
        done
        echo "database restored from $C; the one it replaced is migration-backups/drive-rolledback-$ID-$T.db"
    fi
    sed -i "s/^VAULTDRIVE_IMAGE=.*/VAULTDRIVE_IMAGE=$PREV_IMAGE/" .env
    compose up -d --no-deps --pull never vaultdrive
    healthy || { echo "ROLLBACK: $PREV_IMAGE is not healthy"; docker logs --tail 40 vaultdrive; exit 1; }
fi

# --- web ---------------------------------------------------------------------------------
if [ "$DO_WEB" = 1 ]; then
    X=web-prev/web-$T-rolledback-$ID; mkdir -p "$X"
    for a in web/*; do mv "$a" "$X/"; done
    for a in "$P"/*; do mv "$a" web/; done
    rmdir "$P"
    compose restart web
fi
echo "rolledback-$ID" >"$LAST"
echo "ROLLBACK_DONE: $PREV_IMAGE$([ "$DO_WEB" = 1 ] && echo " and the web apps before $ID")"
