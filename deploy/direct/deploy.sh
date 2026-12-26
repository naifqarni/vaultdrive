#!/usr/bin/env bash
# Direct deploy to a dev server from a developer machine: build here, send only what changed,
# swap it in, check health, keep the previous version for a one-command rollback.
#
#   deploy/direct/deploy.sh [server|web|all]     build and deploy (default: all)
#   deploy/direct/deploy.sh rollback [--restore-db]   undo the last direct deploy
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
# data volume's migration-backups/ for SQLite or /root/vaultdrive-db-copies/ for Postgres).
# Never vaultdrive.env, Chat or Keycloak. The database is only
# copied, except by "rollback --restore-db" (see remote-rollback.sh).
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
[[ "$REMOTE_DIR" =~ ^/[A-Za-z0-9/_.-]+$ ]] || { echo "deploy: REMOTE_DIR must be an absolute path" >&2; exit 1; }
[[ "$KEEP_PREVIOUS" =~ ^[1-9]$ ]] || { echo "deploy: KEEP_PREVIOUS must be 1 to 9" >&2; exit 1; }
case "$BUILD_DIR" in *..*) echo "deploy: BUILD_DIR must not contain .." >&2; exit 1 ;; "$repo"/?*) ;; *) echo "deploy: BUILD_DIR must be inside the repository" >&2; exit 1 ;; esac

# The server's own checks run there; these options make sure we only ever talk to the pinned host.
ssh_opts=(-o BatchMode=yes -o StrictHostKeyChecking=yes)
remote() { ssh "${ssh_opts[@]}" "$DEPLOY_SSH" "$@"; }

case "$cmd" in
status)
    remote "grep '^VAULTDRIVE_IMAGE=' '$REMOTE_DIR/.env'; cat /root/vaultdrive-last-deploy 2>/dev/null || true;
        docker inspect -f '{{.State.Health.Status}}' vaultdrive"
    exit 0 ;;
rollback)
    restore=0
    case "${2:-}" in "") ;; --restore-db) restore=1 ;; *) echo "usage: deploy.sh rollback [--restore-db]" >&2; exit 2 ;; esac
    id="$(remote 'cat /root/vaultdrive-last-deploy 2>/dev/null || true')"
    [[ "$id" =~ ^dev-[a-z0-9-]+$ ]] || { echo "deploy: the last deploy ('$id') is not a direct deploy that can be rolled back" >&2; exit 1; }
    echo "deploy: rolling back $id"
    remote "RESTORE_DB=$restore /root/vd-$id/rollback.sh"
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
dirty=""; [ -z "$(git -C "$repo" status --porcelain)" ] || dirty="-dirty"
id="dev-$(date +%Y%m%d%H%M%S)-$sha$dirty" # the time first, so names sort by age
new_image="vaultdrive:$id"
[ "$do_server" = 1 ] || new_image="$live_image"
echo "deploy: $id (live: $live_image)"

# A rollback has to restore the database copy when the schema may have changed since the live
# version: any change under internal/store (migrations, and the ALTERs in migrate.go), untracked
# files included, or a live version this checkout can't compare with.
schema_changed=1
live_tag="${live_image#vaultdrive:}" live_commit=""
if [[ "$live_tag" =~ ^main-([0-9a-f]+)$ ]] || [[ "$live_tag" =~ ^dev-[0-9]+-([0-9a-f]+)(-dirty)?$ ]]; then
    live_commit="${BASH_REMATCH[1]}"
fi
if [ -n "$live_commit" ] && [[ "$live_tag" != *-dirty ]] && git -C "$repo" cat-file -e "$live_commit^{commit}" 2>/dev/null &&
    git -C "$repo" diff --quiet "$live_commit" -- internal/store &&
    [ -z "$(git -C "$repo" ls-files --others --exclude-standard -- internal/store)" ]; then
    schema_changed=0
fi
[ "$schema_changed" = 0 ] || echo "deploy: the schema may have changed since $live_image: undoing this deploy will need rollback --restore-db"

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
        -ldflags="-s -w -buildid= -X github.com/naifqarni/vaultdrive/internal/server.Version=$id -X github.com/naifqarni/vaultdrive/internal/server.Commit=$(git -C "$repo" rev-parse HEAD)" \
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
        web/build.sh "$BUILD_DIR/web" all)
    cp -R "$repo/web/landing" "$BUILD_DIR/web/landing"
    (cd "$repo" && node web/help/build.mjs --strict) && cp -R "$repo/web/help/dist" "$BUILD_DIR/web/help"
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
    rsync -rlp -e "ssh ${ssh_opts[*]}" "$BUILD_DIR/image/" "$DEPLOY_SSH:$rdir/image/"
fi
if [ "$do_web" = 1 ]; then
    # web-next starts as hard links to the live files, so unchanged files cost neither upload nor
    # disk. rsync replaces a changed file with a new one (no --inplace), and without -a's owner,
    # group, perms and times it never changes the metadata the links share with the live files
    # (checked against the server). New files get the server's default mode; go-live sets the owner.
    remote "rm -rf '$REMOTE_DIR/web-next' && cp -al '$REMOTE_DIR/web' '$REMOTE_DIR/web-next'"
    for a in "${apps[@]}"; do
        rsync -rlc --delete -e "ssh ${ssh_opts[*]}" \
            "$BUILD_DIR/web/$a/" "$DEPLOY_SSH:$REMOTE_DIR/web-next/$a/"
    done
fi

# --- go live (on the server) ---------------------------------------------------------------
printf 'ID=%q PREV_IMAGE=%q NEW_IMAGE=%q R=%q DO_SERVER=%q DO_WEB=%q SCHEMA_CHANGED=%q KEEP=%q\n' \
    "$id" "$live_image" "$new_image" "$REMOTE_DIR" "$do_server" "$do_web" "$schema_changed" "$KEEP_PREVIOUS" \
    >"$BUILD_DIR/release.env"
cp "$here/remote-golive.sh" "$BUILD_DIR/golive.sh"; cp "$here/remote-rollback.sh" "$BUILD_DIR/rollback.sh"; cp "$here/remote-db.sh" "$BUILD_DIR/db.sh"
chmod 755 "$BUILD_DIR/golive.sh" "$BUILD_DIR/rollback.sh"
chmod 600 "$BUILD_DIR/release.env"
rsync -rlp -e "ssh ${ssh_opts[*]}" "$BUILD_DIR/release.env" "$DEPLOY_SSH:$rdir/"
rsync -rlp -e "ssh ${ssh_opts[*]}" "$BUILD_DIR/golive.sh" "$BUILD_DIR/rollback.sh" "$BUILD_DIR/db.sh" "$DEPLOY_SSH:$rdir/"

if [ "${DRY_RUN:-0}" = 1 ]; then
    echo "deploy: DRY_RUN=1: everything is on the server in $rdir, nothing switched. Go live with: ssh $DEPLOY_SSH $rdir/golive.sh"
    exit 0
fi
if ! remote "$rdir/golive.sh"; then
    echo "deploy: going live failed (see above: the server's own messages say what it put back)." >&2
    echo "deploy: check with: deploy/direct/deploy.sh status" >&2
    exit 1
fi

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
