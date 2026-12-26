#!/usr/bin/env bash
# Runs the signed-in journeys (tests-prod/journeys.spec.ts) on PRODUCTION builds of the web apps
# (web/build.sh, minified, as the image and deploy/proxy/package.sh ship them) behind Caddy with
# deploy/proxy/Caddyfile's headers, behind a TLS front on port 443 as a deployment's own proxy:
# https://drive.vaultdrive.localhost and its sibling hosts. The run fails on any
# Content-Security-Policy violation or blocked load in any page or frame.
#
#   e2e/scripts/prod-run.sh [<built apps dir>]
#
# Without a directory it builds the apps first (web/build.sh <tmp> drive, which takes a while).
# Needs docker (caddy:2.11), Go, Node and Playwright's Chromium (E2E_CHROMIUM_PATH for an
# installed one), and port 443 free. ffmpeg and ImageMagick, when present, make the video and
# picture files; without ffmpeg the video preview is skipped. CADDYFILE picks another Caddyfile
# (such as an older release's, to compare).
set -euo pipefail

e2e="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
repo="$(cd "$e2e/.." && pwd)"
work="${PROD_WORK:-$(mktemp -d)}"
apps="${1:-}"
caddyfile="${CADDYFILE:-$repo/deploy/proxy/Caddyfile}"
domain=vaultdrive.localhost
pass="correct horse battery"
net="vd-prod-$$"

cleanup() {
    docker rm -f "$net-web" "$net-front" >/dev/null 2>&1 || true
    docker network rm "$net" >/dev/null 2>&1 || true
    [ -n "${server_pid:-}" ] && kill "$server_pid" 2>/dev/null || true
}
trap cleanup EXIT

if [ -z "$apps" ]; then
    apps="$work/apps"
    BRAND_DOMAIN="${BRAND_DOMAIN:-$domain}" WEB_APPS="drive account calendar" "$repo/web/build.sh" "$apps" drive
fi
for app in drive account calendar; do
    test -f "$apps/$app/index.html" || { echo "prod-run: no $app build in $apps" >&2; exit 1; }
done
# The same check as the image build and package.sh.
node "$repo/web/scripts/csp-inline.mjs" "$caddyfile" "$apps/drive" "$apps/account" "$apps/calendar"

# The server, on all addresses so that the Caddy container reaches it, trusting it as its proxy.
(cd "$repo" && go build -o "$work/vaultdrive" ./cmd/vaultdrive)
mkdir -p "$work/data"
VAULTDRIVE_PASSWORD="$pass" "$work/vaultdrive" user add -data "$work/data" -name alice -email "alice@$domain" >/dev/null
"$work/vaultdrive" serve -data "$work/data" -listen 0.0.0.0:8080 -rate-limit -1 -trusted-proxies private \
    -public-url "https://drive.$domain" >"$work/server.log" 2>&1 &
server_pid=$!
for _ in $(seq 50); do curl -fs -o /dev/null http://127.0.0.1:8080/core/v4/tests/ping && break; sleep 0.2; done

# Caddy with the shipped headers, and a TLS front for the apps' host names.
hosts=""
for h in drive account calendar office drive-api account-api calendar-api docs-rts; do
    hosts="$hosts${hosts:+, }https://$h.$domain"
done
cat >"$work/front.Caddyfile" <<EOF
{
	local_certs
	auto_https disable_redirects
	admin off
}
$hosts {
	tls internal
	reverse_proxy web:80 {
		header_up X-Forwarded-Proto https
		flush_interval -1
	}
}
EOF
chmod -R a+rX "$apps" "$work/front.Caddyfile"
docker network create "$net" >/dev/null
docker run -d --name "$net-web" --network "$net" --network-alias web --add-host vaultdrive:host-gateway \
    -v "$caddyfile:/etc/caddy/Caddyfile:ro" -v "$apps:/srv/web:ro" caddy:2.11 >/dev/null
docker run -d --name "$net-front" --network "$net" -p 127.0.0.1:443:443 -v "$work/front.Caddyfile:/etc/caddy/Caddyfile:ro" caddy:2.11 >/dev/null
for _ in $(seq 50); do
    curl -fsk -o /dev/null --resolve "drive.$domain:443:127.0.0.1" "https://drive.$domain/core/v4/tests/ping" && break
    sleep 0.3
done

# The files the journeys open.
files="$e2e/results/prod-files"
mkdir -p "$files"
if command -v convert >/dev/null; then
    convert -size 200x120 xc:skyblue -pointsize 20 -draw "text 20,60 'image'" "$files/pic.png"
    convert -size 300x200 xc:white -pointsize 24 -draw "text 30,100 'pdf page'" "$files/doc.pdf"
else
    cp "$e2e/tests/fixtures/photo-may-a.jpg" "$files/pic.png"
    printf '%s\n' '%PDF-1.4' '1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj' '2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj' \
        '3 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 300 200]>>endobj' 'trailer<</Root 1 0 R>>' '%%EOF' >"$files/doc.pdf"
fi
if command -v ffmpeg >/dev/null; then
    ffmpeg -loglevel error -y -f lavfi -i testsrc=duration=2:size=320x240:rate=15 -c:v libvpx -b:v 200k "$files/clip.webm"
fi

cd "$e2e"
E2E_USERNAME=alice E2E_PASSWORD="$pass" PROD_FILES="$files" CLIENT_DIST="$apps/drive" \
    npx playwright test -c tests-prod/playwright.config.ts tests-prod/journeys.spec.ts
