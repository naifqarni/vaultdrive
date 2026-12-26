#!/usr/bin/env bash
# Runs the real Caddy (the image's version) with each Caddyfile and checks the fonts' CORS
# header in (app_headers): the challenge frame on <app>-api.<domain> may load the app's fonts
# from drive., account. and calendar.<domain>, and no other origin gets the header
# (docs/security/web-headers.md, font-src). Needs docker.
#
#   tools/drill/font-cors-test.sh
set -euo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
image="${CADDY_IMAGE:-caddy:2.11}"
work="$(mktemp -d)"
name="font-cors-$$"
trap 'docker rm -f "$name" >/dev/null 2>&1 || true; rm -rf "$work"' EXIT

for app in drive account calendar; do
    mkdir -p "$work/srv/$app/assets"
    echo font > "$work/srv/$app/assets/plex.woff2"
    echo 'body{}' > "$work/srv/$app/assets/app.css"
done
chmod -R a+rX "$work"

fail=0
# check FILE HOST ORIGIN PATH WANT: WANT is the Access-Control-Allow-Origin wanted, or "-" for none.
check() {
    local file="$1" host="$2" origin="$3" path="$4" want="$5" got
    got="$(curl -s -o /dev/null -D - -H "Host: $host" ${origin:+-H "Origin: $origin"} "http://127.0.0.1:$port$path" |
        tr -d '\r' | sed -n 's/^[Aa]ccess-[Cc]ontrol-[Aa]llow-[Oo]rigin: //p')"
    if [ "${got:--}" != "$want" ]; then
        echo "font-cors: $file: Host $host, Origin ${origin:-none}, $path: Access-Control-Allow-Origin '${got:--}', want '$want'" >&2
        fail=1
    fi
}

run() {
    local file="$1"
    shift
    docker rm -f "$name" >/dev/null 2>&1 || true
    docker run -d --name "$name" -p 127.0.0.1::80 "$@" \
        -v "$repo/$file:/etc/caddy/Caddyfile:ro" "$image" >/dev/null
    port="$(docker port "$name" 80/tcp | head -1 | sed 's/.*://')"
    for _ in $(seq 50); do
        curl -s -o /dev/null "http://127.0.0.1:$port/" && break
        sleep 0.2
    done
}

cases() {
    local file="$1" path="$2"
    check "$file" account.example.com https://account-api.example.com "$path" https://account-api.example.com
    check "$file" drive.example.com https://calendar-api.example.com "$path" https://calendar-api.example.com
    check "$file" account.localhost:8443 http://account-api.localhost:8443 "$path" http://account-api.localhost:8443
    check "$file" account.example.com https://account-api.evil.com "$path" -
    check "$file" account.example.com https://account-api.example.com.evil.com "$path" -
    check "$file" account.example.com https://evil.com "$path" -
    check "$file" account.example.com https://evil-api.example.com "$path" -
    check "$file" account.localhost:8443 http://account-api.localhost:9443 "$path" -
    check "$file" vault.example.com https://drive-api.example.com "$path" -
    check "$file" account.example.com "" "$path" -
    # Not a font: no CORS.
    check "$file" account.example.com https://account-api.example.com "${path%plex.woff2}app.css" -
}

# deploy/proxy/Caddyfile: plain HTTP on :80, the apps in /srv/web/<app>.
run deploy/proxy/Caddyfile -v "$work/srv:/srv/web:ro"
cases deploy/proxy/Caddyfile /assets/plex.woff2

# web/Caddyfile and deploy/Caddyfile serve on TLS host names: check that they load with the
# snippet (caddy validate compiles the expression), the proxy run above checks what it answers.
for file in web/Caddyfile deploy/Caddyfile; do
    if ! docker run --rm -e VAULTDRIVE_APPS_DOMAIN=example.com -e VAULTDRIVE_HOST=drive.example.com \
        -v "$repo/$file:/etc/caddy/Caddyfile:ro" "$image" caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile >"$work/validate.log" 2>&1; then
        echo "font-cors: $file does not validate:" >&2
        tail -5 "$work/validate.log" >&2
        fail=1
    fi
done

if [ "$fail" = 0 ]; then
    echo "font-cors: fonts answer CORS to the apps' sibling hosts only"
fi
exit "$fail"
