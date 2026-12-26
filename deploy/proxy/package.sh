#!/usr/bin/env bash
# Packages a release of the behind-a-proxy stack for a machine too small to
# build it: the server image and the web app builds, ready to copy over.
#
#   deploy/proxy/package.sh v0.1.0-alpha.1
#
# Build the web apps first (branded, if you want; see docs/deploy-behind-proxy.md):
#   cd e2e && BRAND_DOMAIN=example.com E2E_BUILD_ACCOUNT=1 E2E_BUILD_CALENDAR=1 npm run build:client
#
# Output in dist/:
#   vaultdrive-<version>-image.tar.gz   docker load < it
#   vaultdrive-<version>-deploy.tar.gz  compose.yaml, Caddyfile, examples and web/ (the apps, landing, help)
#
# E2E_CACHE_DIR points at the build cache when it is not e2e/.cache.
set -euo pipefail

version="${1:?usage: package.sh VERSION}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
cache="${E2E_CACHE_DIR:-$repo/e2e/.cache}"
out="$repo/dist"

declare -A apps=(
    [drive]="$cache/WebClients/applications/drive/dist"
    [account]="$cache/WebClients/applications/account/dist"
    [calendar]="$cache/WebClients/applications/calendar/dist"
)
for app in "${!apps[@]}"; do
    test -f "${apps[$app]}/index.html" || { echo "package: no $app build in ${apps[$app]}" >&2; exit 1; }
    # A build for the key transparency browser tests trusts a test authority (E2E_KT_TEST).
    if grep -rqs --include='*.html' 'kt-test-roots.js' "${apps[$app]}" ||
        grep -rqs --include='*.js' '__vaultdriveKTTest' "${apps[$app]}"; then
        echo "package: the $app build in ${apps[$app]} is a test build (E2E_KT_TEST=1); rebuild without it" >&2
        exit 1
    fi
done
# Every inline script is one the apps' policy (app_headers in deploy/proxy/Caddyfile) allows.
node "$repo/web/scripts/csp-inline.mjs" "$here/Caddyfile" "${apps[@]}"

stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/vaultdrive/web" "$out"
for app in "${!apps[@]}"; do
    cp -r "${apps[$app]}" "$stage/vaultdrive/web/$app"
done
# The landing page is plain files from the repository (web/landing).
cp -r "$repo/web/landing" "$stage/vaultdrive/web/landing"
# The help pages (web/help), checked and built from the repository; served at /help/.
node "$repo/web/help/build.mjs" --strict --out "$stage/vaultdrive/web/help"
cp "$here/compose.yaml" "$here/Caddyfile" "$here/nginx.conf.example" "$stage/vaultdrive/"
cp -rL "$here/postgres-init" "$stage/vaultdrive/postgres-init"
cp "$repo/deploy/vaultdrive.env.example" "$stage/vaultdrive/vaultdrive.env.example"
# The monitoring stack (docs/monitoring.md), without secrets.
cp -r "$repo/deploy/monitoring" "$stage/vaultdrive/monitoring"
echo "$version" > "$stage/vaultdrive/VERSION"
tar -C "$stage" -czf "$out/vaultdrive-$version-deploy.tar.gz" vaultdrive

docker build -t "vaultdrive:$version" --build-arg "VERSION=$version" --build-arg "COMMIT=$(git -C "$repo" rev-parse HEAD)" --label "org.opencontainers.image.version=$version" \
    --label "org.opencontainers.image.revision=$(git -C "$repo" rev-parse HEAD)" "$repo"
docker save "vaultdrive:$version" | gzip > "$out/vaultdrive-$version-image.tar.gz"

ls -lh "$out"/vaultdrive-"$version"-*
