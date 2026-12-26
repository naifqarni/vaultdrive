#!/usr/bin/env bash
# Runs on the dev server, as root, from /root/vd-<id>/ (deploy/direct/deploy.sh puts it there with
# release.env beside it). Puts the release live, all or nothing: if any step fails after the live
# version was touched, the ERR trap puts the previous server image, database and web apps back.
# Undo a successful go-live with rollback.sh in the same directory. See deploy/direct/README.md.
set -Eeuo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck disable=SC1091
source "$here/release.env" # ID PREV_IMAGE NEW_IMAGE R DO_SERVER DO_WEB SCHEMA_CHANGED KEEP
VOL="${VD_VOL:-/var/lib/docker/volumes/vaultdrive_vaultdrive-data/_data}" ROOT="${VD_ROOT:-/root}" # overridable for tests
WEB_OWNER="${VD_WEB_OWNER-1000:1000}" DB_OWNER="${VD_DB_OWNER-65532:65532}" # empty: no chown (tests)
LAST="$ROOT/vaultdrive-last-deploy"
# shellcheck disable=SC1091
source "$here/db.sh" # db_detect db_check db_size_kib db_path db_copy db_restore (SQLite or Postgres)
compose() { docker compose "$@" </dev/null; }
stage() { echo "$1" >"$here/STAGE"; }
healthy() { # wait up to 120 s
    for _ in $(seq 60); do
        [ "$(docker inspect -f '{{.State.Health.Status}}' vaultdrive 2>/dev/null)" = healthy ] && return 0
        sleep 2
    done
    return 1
}
set_image() { sed -i "s/^VAULTDRIVE_IMAGE=.*/VAULTDRIVE_IMAGE=$1/" "$R/.env"; }

exec 9>"$ROOT/vaultdrive-deploy.lock"
flock -n 9 || { echo "another deploy or rollback is running"; exit 1; }
cd "$R"
grep -Fqx "VAULTDRIVE_IMAGE=$PREV_IMAGE" .env || { echo "live version is not $PREV_IMAGE: stopping"; exit 1; }
db_detect || exit 1
prev_last="$(cat "$LAST" 2>/dev/null || true)"
if [ -n "$prev_last" ] && [ -s "$ROOT/vd-$prev_last/ROLLBACK_DONE_STEPS" ]; then
    echo "a rollback of $prev_last stopped partway: finish it (deploy.sh rollback) before deploying"; exit 1
fi
T=$(date +%Y%m%d%H%M%S)
: >"$here/DBCOPY"; : >"$here/WEBPREV"; stage started

# --- checks before anything live changes --------------------------------------------------
if [ "$DO_SERVER" = 1 ]; then
    db_check || exit 1
    # KiB: the copy, the image and headroom; for Postgres also what a failed go-live's undo needs
    # (a copy of the failed database and the restore's SQL in the container's /tmp).
    if [ "$DB_KIND" = postgres ]; then need=$(( $(db_size_kib) * 5 + 512 * 1024 ))
    else need=$(( $(db_size_kib) * 3 + 512 * 1024 )); fi
    free=$(df -Pk "$VOL" | awk 'NR==2 {print $4}')
    [ "$free" -gt "$need" ] || { echo "not enough free disk: ${free} KiB free, ${need} KiB needed"; exit 1; }
    if [ "$DB_KIND" = postgres ]; then # the copies' folder may be on another disk than the volume
        mkdir -p -m 700 "$PG_COPIES"
        free=$(df -Pk "$PG_COPIES" | awk 'NR==2 {print $4}') need=$(( $(db_size_kib) * 2 + 64 * 1024 ))
        [ "$free" -gt "$need" ] || { echo "not enough free disk for the database copies in $PG_COPIES: ${free} KiB free, ${need} KiB needed"; exit 1; }
    fi
    docker build -q -t "$NEW_IMAGE" "$here/image"
fi
if [ "$DO_WEB" = 1 ]; then
    for a in web-next/*/; do test -f "$a/index.html" || { echo "web-next/$a has no index.html"; exit 1; }; done
    [ -z "$WEB_OWNER" ] || chown -R "$WEB_OWNER" web-next
fi
B=$ROOT/backup-vaultdrive-$T-$ID; mkdir -m 700 "$B"; cp -a .env vaultdrive.env compose.yaml Caddyfile "$B/"
echo "$B" >"$here/BACKUP"

# --- undo on any failure from here on ----------------------------------------------------
stopped=0 started_new=0 web_moved=0 P=""
undo() {
    trap - ERR
    set +e
    echo "GOLIVE FAILED at stage $(cat "$here/STAGE"): putting $PREV_IMAGE back"
    if [ "$web_moved" = 1 ]; then
        mkdir -p "web-prev/web-$T-failed-$ID"
        for a in web/*; do [ -e "$a" ] && mv "$a" "web-prev/web-$T-failed-$ID/"; done
        for a in "$P"/*; do mv "$a" web/; done
        rmdir "$P"; : >"$here/WEBPREV"
        compose restart web
    fi
    if [ "$stopped" = 1 ]; then
        compose stop vaultdrive
        C="$(cat "$here/DBCOPY")"
        if [ "$started_new" = 1 ] && [ "$SCHEMA_CHANGED" = 1 ] && [ -n "$C" ]; then
            # The new server may have migrated the database: back to the copy made just before it.
            if db_restore "$C" "migration-backups/drive-failed-$ID"; then
                echo "database restored from $C (the database as the failed version left it: $(db_path "migration-backups/drive-failed-$ID"))"
            else
                # The previous server may not read the database the failed one migrated: leave it stopped.
                # .env stays on the new image, so the next deploy refuses until this is sorted out.
                echo "WARNING: the database could not be restored from $C. The server is left stopped, on $NEW_IMAGE's"
                echo "database (.env still names $NEW_IMAGE); restore $C by hand before starting $PREV_IMAGE."
                if [ -n "$prev_last" ]; then echo "$prev_last" >"$LAST"; else rm -f "$LAST"; fi
                stage failed-db-not-restored
                exit 1
            fi
        fi
        set_image "$PREV_IMAGE"
        compose up -d --no-deps --pull never vaultdrive
        if healthy; then echo "$PREV_IMAGE is back and healthy"; else echo "WARNING: $PREV_IMAGE is not healthy"; docker logs --tail 40 vaultdrive; fi
    fi
    if [ -n "$prev_last" ]; then echo "$prev_last" >"$LAST"; else rm -f "$LAST"; fi
    stage failed
    exit 1
}
trap undo ERR

# --- server ------------------------------------------------------------------------------
if [ "$DO_SERVER" = 1 ]; then
    mkdir -p "$VOL/migration-backups"; [ -z "$DB_OWNER" ] || chown "$DB_OWNER" "$VOL/migration-backups"; chmod 700 "$VOL/migration-backups"
    stopped=1; compose stop vaultdrive; stage server-stopped
    # The time in the name orders the copies; --preserve without timestamps gives each its own time.
    db_copy "migration-backups/drive-pre-$T-$ID"
    db_path "migration-backups/drive-pre-$T-$ID" >"$here/DBCOPY"
    set_image "$NEW_IMAGE"
    started_new=1
    compose up -d --no-deps --pull never vaultdrive
    if ! healthy; then echo "UNHEALTHY: $NEW_IMAGE"; docker logs --tail 40 vaultdrive; false; fi
    stage server-live
fi

# --- web: the old apps move to web-prev/, the new ones in ------------------------------------
if [ "$DO_WEB" = 1 ]; then
    P=web-prev/web-$T-before-$ID; mkdir -p "$P"; echo "$P" >"$here/WEBPREV"
    web_moved=1
    for a in web/*; do mv "$a" "$P/"; done
    for a in web-next/*; do mv "$a" web/; done
    rmdir web-next
    compose restart web
    stage web-live
fi
trap - ERR
stage live
echo "$ID" >"$LAST"

# --- keep only what the rollback of this release needs, plus one older of each --------------
# The release is live: a failure while cleaning up is reported, not fatal.
set +e
prune() { # <keep> <glob...>: newest first by the time in the name; never this release's own files
    local keep="$1"; shift
    [ "$#" -gt 0 ] || return 0
    printf '%s\n' "$@" | { grep -vF -e "$here" -e "$ID" || true; } | sort -r | tail -n +"$keep" | while read -r p; do
        echo "removing old $p"; rm -rf "$p" "$p-wal" "$p-shm"
    done
}
shopt -s nullglob
prune "$KEEP" web-prev/*/
prune 2 "$ROOT"/vd-dev-*/
prune 2 "$ROOT"/backup-vaultdrive-*-dev-*/
prune 2 "$VOL"/migration-backups/drive-pre-2*-dev-*.db
prune 2 "$PG_COPIES"/migration-backups/drive-pre-2*-dev-*.pgdump
prune 2 "$VOL"/migration-backups/drive-failed-dev-*.db "$VOL"/migration-backups/drive-rolledback-dev-*.db
prune 2 "$VOL"/migration-backups/drive-pre-2*-dev-*.pgdump # copies made before they moved to $PG_COPIES
prune 2 "$PG_COPIES"/migration-backups/drive-failed-dev-*.pgdump "$PG_COPIES"/migration-backups/drive-rolledback-dev-*.pgdump
if [ "$DO_SERVER" = 1 ]; then
    # Keep the new image, the previous one and the newest other one (newest first in the list).
    extra=1
    docker images --format '{{.Repository}}:{{.Tag}}' vaultdrive | while read -r i; do
        case "$i" in "$NEW_IMAGE" | "$PREV_IMAGE") continue ;; esac
        if [ "$extra" -gt 0 ]; then extra=$((extra - 1)); continue; fi
        echo "removing old image $i"; docker rmi "$i" >/dev/null || true
    done
fi
echo "GOLIVE_OK id=$ID image=$NEW_IMAGE backup=$B web-prev=$(cat "$here/WEBPREV") dbcopy=$(cat "$here/DBCOPY")"
