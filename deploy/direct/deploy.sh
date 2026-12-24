#!/usr/bin/env bash
# Direct deploy to a dev server from a developer machine: build here, send only what changed,
# swap it in, check health, keep the previous version for a one-command rollback.
#
#   deploy/direct/deploy.sh [server|web|all]     build and deploy (default: all)
#   deploy/direct/deploy.sh rollback             go back to the version before the last deploy
#   deploy/direct/deploy.sh status               show what is live
#
# For a dev server only (ranlab.dev): it skips the tests (CI runs them on every PR) and deploys
# the working tree as it is, uncommitted changes included. Production goes through CI's images.
# See deploy/direct/README.md.
#
# Settings come from deploy/direct/deploy.env (not committed; start from deploy.env.example).
# WEB_APPS="drive" (see web/build.sh) builds and sends only those web apps.
#
# What it touches on the server: the vaultdrive image and container, the web/ folder served by
# vaultdrive-web, and copies it makes itself (/root/vd-<id>/, web-prev/, a database copy in the
# data volume's migration-backups/). Never vaultdrive.env, the data itself, Chat or Keycloak.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
cmd="${1:-all}"

[ -f "$here/deploy.env" ] || { echo "deploy: copy deploy/direct/deploy.env.example to deploy/direct/deploy.env first" >&2; exit 1; }
# shellcheck disable=SC1091
source "$here/deploy.env"
: "${DEPLOY_SSH:?set DEPLOY_SSH in deploy.env}" "${REMOTE_DIR:=/opt/vaultdrive}" "${HEALTH_URLS:=}"
: "${BUILD_DIR:=$repo/deploy/direct/.build}" "${KEEP_PREVIOUS:=1}"
[ -z "${EXTRA_PATH:-}" ] || export PATH="$EXTRA_PATH:$PATH"

# The server's own checks run there; these options make sure we only ever talk to the pinned host.
ssh_opts=(-o BatchMode=yes -o StrictHostKeyChecking=yes)
remote() { ssh "${ssh_opts[@]}" "$DEPLOY_SSH" "$@"; }

case "$cmd" in
status)
    remote "grep '^VAULTDRIVE_IMAGE=' '$REMOTE_DIR/.env'; cat /root/vaultdrive-last-deploy 2>/dev/null || true;
        docker inspect -f '{{.State.Health.Status}}' vaultdrive"
    exit 0 ;;
rollback)
    id="$(remote 'cat /root/vaultdrive-last-deploy')"
    [[ "$id" =~ ^[a-z0-9-]+$ ]] || { echo "deploy: no direct deploy to roll back" >&2; exit 1; }
    echo "deploy: rolling back $id"
    remote "/root/vd-$id/rollback.sh"
    exit 0 ;;
server | web | all) ;;
*) echo "usage: deploy/direct/deploy.sh [server|web|all|rollback|status]" >&2; exit 2 ;;
esac

do_server=0 do_web=0
[ "$cmd" = web ] || do_server=1
[ "$cmd" = server ] || do_web=1

# --- what is live, and what we deploy ------------------------------------------------------
live_image="$(remote "sed -n 's/^VAULTDRIVE_IMAGE=//p' '$REMOTE_DIR/.env'")"
[[ "$live_image" =~ ^vaultdrive:[a-z0-9.-]+$ ]] || { echo "deploy: unexpected live image '$live_image'" >&2; exit 1; }
sha="$(git -C "$repo" rev-parse --short=7 HEAD)"
dirty=""; [ -z "$(git -C "$repo" status --porcelain --untracked-files=no)" ] || dirty="-dirty"
id="dev-$sha$dirty-$(date +%Y%m%d%H%M%S)"
new_image="vaultdrive:$id"
[ "$do_server" = 1 ] || new_image="$live_image"
echo "deploy: $id (live: $live_image)"

# A rollback restores the database copy only when the schema changed since the live version.
schema_changed=1
live_commit="${live_image#vaultdrive:}"; live_commit="${live_commit#main-}"; live_commit="${live_commit#dev-}"; live_commit="${live_commit%%-*}"
if git -C "$repo" cat-file -e "$live_commit^{commit}" 2>/dev/null &&
    git -C "$repo" diff --quiet "$live_commit" -- internal/store/migrations; then
    schema_changed=0
fi
[ "$schema_changed" = 0 ] || echo "deploy: the schema may have changed since $live_image: a rollback will restore the database copy too"

# The proxy's Caddyfile on the server is its own; say so when the repository's differs.
if ! remote "cat '$REMOTE_DIR/Caddyfile'" | cmp -s - "$repo/deploy/proxy/Caddyfile"; then
    echo "deploy: note: the server's Caddyfile differs from deploy/proxy/Caddyfile; it is left as it is"
fi

# --- build ---------------------------------------------------------------------------------
# web/build.sh is written for Linux: on macOS, GNU-style "sed -i" and "sha512sum --status" are
# mapped onto the system's sed and shasum for this run only.
if [ "$(uname -s)" = Darwin ]; then
    shims="$BUILD_DIR.shims"; mkdir -p "$shims"
    printf '%s\n' '#!/bin/bash' 'a=(); for x in "$@"; do if [ "$x" = -i ]; then a+=(-i ""); else a+=("$x"); fi; done' \
        'exec /usr/bin/sed "${a[@]}"' >"$shims/sed"
    printf '%s\n' '#!/bin/bash' 'a=(); for x in "$@"; do case "$x" in --status) a+=(-s);; *) a+=("$x");; esac; done' \
        'exec /usr/bin/shasum -a 512 "${a[@]}"' >"$shims/sha512sum"
    chmod +x "$shims/sed" "$shims/sha512sum"; export PATH="$shims:$PATH"
fi
rm -rf "$BUILD_DIR"; mkdir -p "$BUILD_DIR"
if [ "$do_server" = 1 ]; then
    echo "deploy: building the server (linux/amd64)"
    mkdir -p "$BUILD_DIR/image/data" "$BUILD_DIR/image/backups"
    (cd "$repo" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false \
        -ldflags="-s -w -buildid= -X github.com/naifqarni/vaultdrive/internal/server.Version=$id" \
        -o "$BUILD_DIR/image/vaultdrive" ./cmd/vaultdrive)
    # The final stage of the repository's Dockerfile, built on the server from the same base.
    base="$(sed -n 's/^FROM \(gcr.io\/distroless\/static[^ ]*\).*/\1/p' "$repo/Dockerfile")"
    [ -n "$base" ] || { echo "deploy: no distroless base in Dockerfile" >&2; exit 1; }
    cat >"$BUILD_DIR/image/Dockerfile" <<EOF
FROM $base
COPY vaultdrive /usr/local/bin/vaultdrive
COPY --chown=65532:65532 data /data
COPY --chown=65532:65532 backups /backups
ENV VAULTDRIVE_DATA=/data VAULTDRIVE_LISTEN=0.0.0.0:8080
VOLUME /data
EXPOSE 8080
USER 65532:65532
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/usr/local/bin/vaultdrive", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/vaultdrive"]
CMD ["serve"]
EOF
fi
apps=()
if [ "$do_web" = 1 ]; then
    echo "deploy: building the web apps"
    (cd "$repo" && BRAND_DOMAIN="${BRAND_DOMAIN:-}" BRAND_NAME="${BRAND_NAME:-}" \
        BRAND_TERMS_URL="${BRAND_TERMS_URL:-}" BRAND_PRIVACY_URL="${BRAND_PRIVACY_URL:-}" \
        web/build.sh "$BUILD_DIR/web" drive)
    cp -R "$repo/web/landing" "$BUILD_DIR/web/landing"
    for d in "$BUILD_DIR"/web/*/; do
        a="$(basename "$d")"
        [ -f "$d/index.html" ] || { echo "deploy: $a has no index.html" >&2; exit 1; }
        apps+=("$a")
    done
fi

# --- send ----------------------------------------------------------------------------------
rdir="/root/vd-$id"
remote "mkdir -m 700 '$rdir'"
if [ "$do_server" = 1 ]; then
    rsync -a -e "ssh ${ssh_opts[*]}" "$BUILD_DIR/image/" "$DEPLOY_SSH:$rdir/image/"
fi
if [ "$do_web" = 1 ]; then
    # web-next starts as hard links to the live files, so unchanged files cost neither upload nor
    # disk; rsync replaces a changed file with a new one and never writes into a linked file.
    remote "rm -rf '$REMOTE_DIR/web-next' && cp -al '$REMOTE_DIR/web' '$REMOTE_DIR/web-next'"
    for a in "${apps[@]}"; do
        rsync -a --delete --checksum -e "ssh ${ssh_opts[*]}" \
            "$BUILD_DIR/web/$a/" "$DEPLOY_SSH:$REMOTE_DIR/web-next/$a/"
    done
fi

# --- go live (on the server) ---------------------------------------------------------------
golive="$BUILD_DIR/golive.sh"
{
    echo '#!/usr/bin/env bash'
    echo "# Direct deploy $id from $(hostname -s): server=$do_server web=$do_web. Undo: ./rollback.sh."
    echo 'set -euo pipefail'
    printf 'ID=%q PREV_IMAGE=%q NEW_IMAGE=%q R=%q DO_SERVER=%q DO_WEB=%q SCHEMA_CHANGED=%q KEEP=%q\n' \
        "$id" "$live_image" "$new_image" "$REMOTE_DIR" "$do_server" "$do_web" "$schema_changed" "$KEEP_PREVIOUS"
    cat <<'EOF'
here="$(cd "$(dirname "$0")" && pwd)"
cd "$R"
grep -qx "VAULTDRIVE_IMAGE=$PREV_IMAGE" .env || { echo "live version is not $PREV_IMAGE: stopping"; exit 1; }
VOL=/var/lib/docker/volumes/vaultdrive_vaultdrive-data/_data
T=$(date +%Y%m%d%H%M%S)
B=/root/backup-vaultdrive-$T-$ID; mkdir -m 700 "$B"; cp -a .env vaultdrive.env compose.yaml Caddyfile "$B/"
echo "$B" > "$here/BACKUP"; : > "$here/DBCOPY"; : > "$here/WEBPREV"
if [ "$DO_SERVER" = 1 ]; then
  docker build -q -t "$NEW_IMAGE" "$here/image" </dev/null
  docker compose stop vaultdrive </dev/null
  C=migration-backups/drive-pre-$ID.db
  cp -a "$VOL/drive.db" "$VOL/$C"; for e in -wal -shm; do [ ! -e "$VOL/drive.db$e" ] || cp -a "$VOL/drive.db$e" "$VOL/$C$e"; done
  echo "$C" > "$here/DBCOPY"
  sed -i "s/^VAULTDRIVE_IMAGE=.*/VAULTDRIVE_IMAGE=$NEW_IMAGE/" .env
  docker compose up -d vaultdrive </dev/null
  ok=; for i in $(seq 60); do [ "$(docker inspect -f '{{.State.Health.Status}}' vaultdrive)" = healthy ] && { ok=1; break; }; sleep 2; done
  if [ -z "$ok" ]; then
    echo "UNHEALTHY: going back to $PREV_IMAGE (web not changed)"; docker logs --tail 40 vaultdrive
    cp -a "$B/.env" .env; docker compose up -d vaultdrive </dev/null; rm -rf "$R/web-next"; exit 1
  fi
fi
if [ "$DO_WEB" = 1 ]; then
  for a in web-next/*/; do test -f "$a/index.html"; done
  chown -R 1000:1000 web-next
  P=web-prev/web-$T-before-$ID; mkdir -p "$P"; echo "$P" > "$here/WEBPREV"
  for a in web/*; do mv "$a" "$P/"; done
  for a in web-next/*; do mv "$a" web/; done
  rmdir web-next
  docker compose restart web </dev/null
fi
echo "$ID" > /root/vaultdrive-last-deploy
# Keep only the previous version: older web copies and vaultdrive images go (8 GB disk).
ls -1d web-prev/*/ 2>/dev/null | sort | head -n -"$KEEP" | while read -r d; do echo "removing old $d"; rm -rf "$d"; done
keep_images="$NEW_IMAGE $PREV_IMAGE"
[ "$DO_SERVER" = 1 ] && docker images --format '{{.Repository}}:{{.Tag}}' vaultdrive | while read -r i; do
  case " $keep_images " in *" $i "*) ;; *) echo "removing old image $i"; docker rmi "$i" >/dev/null || true ;; esac
done
echo "GOLIVE_OK id=$ID image=$NEW_IMAGE backup=$B web-prev=$(cat "$here/WEBPREV") dbcopy=$(cat "$here/DBCOPY")"
EOF
} >"$golive"

rollback="$BUILD_DIR/rollback.sh"
{
    echo '#!/usr/bin/env bash'
    echo "# Back to $live_image and the web apps before $id."
    echo 'set -euo pipefail'
    printf 'ID=%q PREV_IMAGE=%q R=%q SCHEMA_CHANGED=%q\n' "$id" "$live_image" "$REMOTE_DIR" "$schema_changed"
    cat <<'EOF'
here="$(cd "$(dirname "$0")" && pwd)"; B=$(cat "$here/BACKUP"); P=$(cat "$here/WEBPREV"); C=$(cat "$here/DBCOPY")
cd "$R"
VOL=/var/lib/docker/volumes/vaultdrive_vaultdrive-data/_data
if [ -n "$C" ]; then
  docker compose stop vaultdrive </dev/null
  if [ "$SCHEMA_CHANGED" = 1 ]; then
    # The new version may have changed the schema: back to the copy made before it went live.
    for e in "" -wal -shm; do rm -f "$VOL/drive.db$e"; [ ! -e "$VOL/$C$e" ] || cp -a "$VOL/$C$e" "$VOL/drive.db$e"; done
    echo "database restored from $C"
  fi
  cp -a "$B/.env" .env
  docker compose up -d vaultdrive </dev/null
  ok=; for i in $(seq 60); do [ "$(docker inspect -f '{{.State.Health.Status}}' vaultdrive)" = healthy ] && { ok=1; break; }; sleep 2; done
  [ -n "$ok" ] || { echo "ROLLBACK: vaultdrive is not healthy"; docker logs --tail 40 vaultdrive; exit 1; }
fi
if [ -n "$P" ]; then
  X=web-prev/web-$(date +%Y%m%d%H%M%S)-rolledback-$ID; mkdir -p "$X"
  for a in web/*; do mv "$a" "$X/"; done
  for a in "$P"/*; do mv "$a" web/; done
  rmdir "$P"
  docker compose restart web </dev/null
fi
echo "-" > /root/vaultdrive-last-deploy
echo ROLLBACK_DONE
EOF
} >"$rollback"
chmod +x "$golive" "$rollback"
rsync -a -e "ssh ${ssh_opts[*]}" "$golive" "$rollback" "$DEPLOY_SSH:$rdir/"

if [ "${DRY_RUN:-0}" = 1 ]; then
    echo "deploy: DRY_RUN=1: everything is on the server in $rdir, nothing switched. Go live with: ssh $DEPLOY_SSH $rdir/golive.sh"
    exit 0
fi
remote "$rdir/golive.sh"

# --- check from outside --------------------------------------------------------------------
fail=0
for u in $HEALTH_URLS; do
    code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 15 "$u" || true)"
    echo "deploy: $u -> $code"
    [ "$code" = 200 ] || fail=1
done
if [ "$fail" = 1 ]; then
    echo "deploy: a health check failed; roll back with: deploy/direct/deploy.sh rollback" >&2
    exit 1
fi
echo "deploy: $id is live. Roll back with: deploy/direct/deploy.sh rollback"
