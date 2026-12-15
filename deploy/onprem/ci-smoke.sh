#!/usr/bin/env bash
# CI smoke test of the on-premises installer (the "onprem" job in .github/workflows/ci.yml).
# The real web image takes 40 minutes to build, so this uses a stand-in: Caddy with
# web/Caddyfile and a placeholder page per app. Everything else is the real thing: the server
# image, compose.yaml, install.sh with an internal CA, the HTTPS health checks, a backup, a
# re-run that must keep the secrets, and a change of certificate. The full flow with Proton's
# apps in a browser is e2e/tests/onprem-install.spec.ts (docs/install.md, "Testing an install").
#
#   deploy/onprem/ci-smoke.sh            # needs Docker, run from anywhere; leaves nothing behind
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
reg=local.test/vaultdrive
tag=ci
work=$(mktemp -d)
cleanup() {
	(cd "$work/install" 2>/dev/null && docker compose down -v --remove-orphans >/dev/null 2>&1) || true
	rm -rf "$work"
}
trap cleanup EXIT

# Published ports the runner is not already using: CI runners sometimes have
# something on 80 or 443, and a fixed port then fails the install for reasons
# that have nothing to do with it. HTTPS also needs the UDP port (HTTP/3).
free_port() {
	python3 - "$@" <<'PY'
import socket, sys
taken = {int(p) for p in sys.argv[1:]}
for _ in range(100):
    t = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    t.bind(("0.0.0.0", 0))
    port = t.getsockname()[1]
    u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    try:
        u.bind(("0.0.0.0", port))
    except OSError:
        t.close()
        continue
    t.close(); u.close()
    if port not in taken:
        print(port)
        sys.exit(0)
sys.exit("no free port")
PY
}
http_port=$(free_port)
https_port=$(free_port "$http_port")
echo "ports: http $http_port, https $https_port"

echo "== images"
docker image inspect "$reg/vaultdrive:$tag" >/dev/null 2>&1 || docker build -q -t "$reg/vaultdrive:$tag" "$root"
mkdir -p "$work/web"
for app in drive account calendar docs docs-editor; do
	mkdir -p "$work/web/apps/$app/drive/signup"
	echo "<html><body>$app</body></html>" >"$work/web/apps/$app/index.html"
done
cp "$root/web/Caddyfile" "$work/web/Caddyfile"
printf 'FROM caddy:2\nCOPY apps /srv/apps\nCOPY Caddyfile /etc/caddy/Caddyfile\n' >"$work/web/Dockerfile"
docker build -q -t "$reg/vaultdrive-web:$tag" "$work/web"

echo "== install"
mkdir -p "$work/install"
cp "$root"/deploy/onprem/{compose.yaml,install.sh,vaultdrivectl,vaultdrive.env.example} "$work/install/"
cd "$work/install"
./install.sh --domain ci.test --tls internal --signup open --registry "$reg" --version "$tag" \
	--first-user ciadmin --first-email ciadmin@ci.test --skip-checks --yes \
	--http-port "$http_port" --https-port "$https_port"
./vaultdrivectl health
test -s certs/internal-root-ca.crt
grep -q '^VAULTDRIVE_ALLOW_SIGNUP=true$' vaultdrive.env
grep -q "^VAULTDRIVE_PUBLIC_URL=https://drive.ci.test:$https_port\$" vaultdrive.env
[ "$(stat -c %a vaultdrive.env)" = 600 ] || { echo "vaultdrive.env is not private"; exit 1; }

echo "== backup"
./vaultdrivectl backup ci
test -s backups/ci/drive.db

echo "== re-run keeps secrets and added settings, and applies a new certificate"
token=$(./vaultdrivectl admin-token)
echo 'VAULTDRIVE_SESSION_MAX_AGE=720h' >>vaultdrive.env
openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj "/CN=CI Root" -keyout ca.key -out ca.pem 2>/dev/null
openssl req -newkey rsa:2048 -nodes -subj "/CN=*.ci.test" -keyout key.pem -out req.csr 2>/dev/null
printf 'subjectAltName=DNS:*.ci.test\n' >ext
openssl x509 -req -in req.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 2 -extfile ext -out cert.pem 2>/dev/null
# No --http-port/--https-port: a re-run must keep the ports from .env.
./install.sh --tls custom --cert cert.pem --key key.pem --ca-root ca.pem --skip-checks --yes
[ "$(./vaultdrivectl admin-token)" = "$token" ] || { echo "the admin token changed"; exit 1; }
grep -q '^VAULTDRIVE_SESSION_MAX_AGE=720h$' vaultdrive.env || { echo "an added setting was lost"; exit 1; }
[ "$(grep -c '^VAULTDRIVE_APPS_DOMAIN=' vaultdrive.env)" = 1 ] || { echo "a setting was written twice"; exit 1; }
./vaultdrivectl health
echo | openssl s_client -connect "127.0.0.1:$https_port" -servername drive.ci.test 2>/dev/null | openssl x509 -noout -issuer | grep -q 'CI Root' \
	|| { echo "Caddy does not serve the new certificate"; exit 1; }
echo "onprem smoke test passed"
