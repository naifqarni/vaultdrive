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
WEB_OWNER="${VD_WEB_OWNER-1000:1000}" DB_OWNER="${VD_DB_OWNER-65532:65532}" # empty: no chown (tests)
LAST="$ROOT/vaultdrive-last-deploy"
# shellcheck disable=SC1091
source "$here/db.sh" # db_detect db_check db_size_kib db_restore (SQLite or Postgres)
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
case "$C" in /* | "") ;; *) C="$VOL/$C" ;; esac # releases before copies were recorded by full path
db_detect || exit 1

# A rollback that stopped partway can be run again: it records each step in ROLLBACK_DONE_STEPS
# and skips the ones already done.
steps="$here/ROLLBACK_DONE_STEPS"; touch "$steps"
did() { grep -qx "$1" "$steps"; }
mark() { echo "$1" >>"$steps"; }

# --- checks ------------------------------------------------------------------------------
restore_db=0
if [ "$DO_SERVER" = 1 ] && ! did server; then
    if ! did image; then
        grep -Fqx "VAULTDRIVE_IMAGE=$NEW_IMAGE" .env || { echo "live image is not $NEW_IMAGE: stopping"; exit 1; }
    fi
    docker image inspect "$PREV_IMAGE" >/dev/null || { echo "$PREV_IMAGE is no longer on the server: stopping"; exit 1; }
    if [ "$SCHEMA_CHANGED" = 1 ] && ! did db; then
        [ -n "$C" ] && [ -f "$C" ] || { echo "the database copy $C is gone: stopping"; exit 1; }
        if [ "${RESTORE_DB:-0}" != 1 ]; then
            echo "$ID may have changed the database schema. Rolling back restores the database copy from"
            echo "$(date -r "$C" '+%Y-%m-%d %H:%M'), and everything written since is lost (the current database is kept"
            echo "beside it). Run again with --restore-db to do that. Nothing was changed."
            exit 1
        fi
        case "$C" in *.pgdump) [ "$DB_KIND" = postgres ] ;; *) [ "$DB_KIND" = sqlite ] ;; esac ||
            { echo "the database copy $C is not of the kind this server now uses: stopping"; exit 1; }
        db_check || exit 1
        # SQLite: room for the copy put back. Postgres: room for a copy of the current database
        # (kept), the restore's SQL in the container's /tmp, and the restored database while the
        # old one is still there.
        if [ "$DB_KIND" = postgres ]; then need=$(( $(db_size_kib) * 3 + 64 * 1024 ))
        else need=$(( $(du -sk "$C" | cut -f1) + 64 * 1024 )); fi
        free=$(df -Pk "$VOL" | awk 'NR==2 {print $4}')
        [ "$free" -gt "$need" ] || { echo "not enough free disk to restore the database: stopping"; exit 1; }
        if [ "$DB_KIND" = postgres ]; then # where the replaced database is kept
            mkdir -p -m 700 "$PG_COPIES"
            free=$(df -Pk "$PG_COPIES" | awk 'NR==2 {print $4}')
            [ "$free" -gt $(( $(db_size_kib) + 64 * 1024 )) ] || { echo "not enough free disk in $PG_COPIES to keep the current database: stopping"; exit 1; }
        fi
        restore_db=1
    fi
fi
if [ "$DO_WEB" = 1 ] && ! did web; then
    [ -n "$P" ] && [ -d "$P" ] || { echo "the previous web apps ($P) are gone: stopping"; exit 1; }
    if ! did web-out; then
        for a in "$P"/*/; do test -f "$a/index.html" || { echo "$a has no index.html: stopping"; exit 1; }; done
    fi
fi

# --- server ------------------------------------------------------------------------------
T=$(date +%Y%m%d%H%M%S)
if [ "$DO_SERVER" = 1 ] && ! did server; then
    compose stop vaultdrive
    if [ "$restore_db" = 1 ]; then
        db_restore "$C" "migration-backups/drive-rolledback-$ID-$T" ||
            { echo "ROLLBACK: the database could not be restored from $C; the server is left stopped and .env still names $NEW_IMAGE. Check the database, then run the rollback again."; exit 1; }
        mark db
        echo "database restored from $C; the one it replaced is $(db_path "migration-backups/drive-rolledback-$ID-$T")"
    fi
    sed -i "s/^VAULTDRIVE_IMAGE=.*/VAULTDRIVE_IMAGE=$PREV_IMAGE/" .env; mark image
    compose up -d --no-deps --pull never vaultdrive
    healthy || { echo "ROLLBACK: $PREV_IMAGE is not healthy; fix it and run the rollback again to finish"; docker logs --tail 40 vaultdrive; exit 1; }
    mark server
fi

# --- web ---------------------------------------------------------------------------------
if [ "$DO_WEB" = 1 ] && ! did web; then
    [ -s "$here/ROLLBACK_WEB_DIR" ] || echo "web-prev/web-$T-rolledback-$ID" >"$here/ROLLBACK_WEB_DIR"
    X="$(cat "$here/ROLLBACK_WEB_DIR")"
    if ! did web-out; then
        mkdir -p "$X"
        for a in web/*; do [ -e "$a" ] && mv "$a" "$X/"; done
        mark web-out
    fi
    for a in "$P"/*; do [ -e "$a" ] && mv "$a" web/; done
    rmdir "$P"
    compose restart web
    mark web
fi
echo "rolledback-$ID" >"$LAST"
echo "ROLLBACK_DONE: $PREV_IMAGE$([ "$DO_WEB" = 1 ] && echo " and the web apps before $ID")"
