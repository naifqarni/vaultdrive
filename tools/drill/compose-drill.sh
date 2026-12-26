#!/usr/bin/env bash
# Backup and restore drill on the Docker Compose stack, following
# docs/runbook.md step by step: install, create accounts and
# files, back up with the documented commands, copy the backup and the
# secrets off the stack, destroy every volume, restore into a fresh install,
# and check that every account signs in and every file reads back the same.
# CI runs it on every pull request that touches the server or deploy/ (the
# docker job); run it before a customer install, or on a test machine after
# changing the runbook.
#
#   tools/drill/compose-drill.sh
#
# Needs Docker with the compose plugin, Go (for tools/upgradetest), curl, and
# ports 80 and 443 free on 127.0.0.1. The image is vaultdrive:local (build it first with
# `docker compose build` or `docker build -t vaultdrive:local .`). Works in a
# copy of deploy/ under a temporary folder and a compose project of its own
# (vaultdrive-drill), so an installed stack on the same machine is not touched.
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
project=${PROJECT:-vaultdrive-drill}
host=drive.vaultdrive.localhost
work=$(mktemp -d "${TMPDIR:-/tmp}/vaultdrive-drill.XXXXXX")
export COMPOSE_PROJECT_NAME=$project
export NO_PROXY="${NO_PROXY:+$NO_PROXY,}localhost,.localhost,127.0.0.1"
password='drill user passphrase'

cleanup() {
	if [ -d "$work/deploy" ]; then
		(cd "$work/deploy" && docker compose down -v --remove-orphans >/dev/null 2>&1) || true
	fi
	[ -n "${KEEP:-}" ] || rm -rf "$work"
}
trap cleanup EXIT
step() { echo "== $*"; }
t0=$(date +%s)
elapsed() { echo "$(($(date +%s) - t0))s"; }

if ! getent hosts "$host" >/dev/null; then
	echo "drill: $host does not resolve; add \"127.0.0.1 $host\" to /etc/hosts" >&2
	exit 1
fi
go build -o "$work/upgradetest" "$root/tools/upgradetest"

install() {
	rm -rf "$work/deploy"
	cp -r "$root/deploy" "$work/deploy"
	cd "$work/deploy"
	rm -f compose.override.yaml .env
	files=compose.yaml
	# Caddy on 127.0.0.1 only: the drill talks to it there, and another listener on a
	# different loopback address (GitHub's runners have an outbound proxy on
	# 127.0.0.2:443) then doesn't stop it from starting, as 0.0.0.0:443 would.
	cat > compose.drill.yaml <<'YAML'
services:
  caddy:
    ports: !override
      - "127.0.0.1:80:80"
      - "127.0.0.1:443:443"
      - "127.0.0.1:443:443/udp"
YAML
	echo "COMPOSE_FILE=$files:compose.drill.yaml" > .env
}

step "install"
install
cp vaultdrive.env.example vaultdrive.env
sed -i "s#^VAULTDRIVE_HOST=.*#VAULTDRIVE_HOST=$host#; s#^VAULTDRIVE_PUBLIC_URL=.*#VAULTDRIVE_PUBLIC_URL=https://$host#" vaultdrive.env
# The stack's Postgres, with its password in postgres.env.
(umask 077; echo "PGPASSWORD=$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')" > postgres.env)
docker compose up -d --wait
caddy_ca() {
	docker compose exec -T caddy cat /data/caddy/pki/authorities/local/root.crt > "$work/caddy-root.crt"
}
api() { # the Caddy front door, with Caddy's own CA for *.localhost
	SSL_CERT_FILE=$work/caddy-root.crt "$work/upgradetest" "$@" -url "https://$host"
}
caddy_ca
curl -fsS --cacert "$work/caddy-root.crt" --resolve "$host:443:127.0.0.1" "https://$host/tests/ping"
echo

step "accounts and files"
for u in alice bob; do
	docker compose exec -T -e VAULTDRIVE_PASSWORD="$password" vaultdrive vaultdrive user add -name "$u" -email "$u@drill.example" >/dev/null
done
api seed -users alice,bob -password "$password" -state "$work/state.json"

step "back up"
docker compose exec -T vaultdrive vaultdrive backup -dir /backups/set
docker compose exec -T vaultdrive vaultdrive verify-backup -from /backups/set -deep
mkdir -m 700 "$work/offsite"
# What the runbook copies off the machine: the backup set, vaultdrive.env and
# (apart from them) the audit signing key and the secrets key.
docker compose cp vaultdrive:/backups/set "$work/offsite/set"
cp vaultdrive.env postgres.env "$work/offsite/"
# The keys are kept apart from the backups: the secrets key signs them.
mkdir -m 700 "$work/keys"
docker compose cp vaultdrive:/data/audit-signing.key "$work/keys/audit-signing.key"
docker compose cp vaultdrive:/data/secrets.key "$work/keys/secrets.key"
# The backup must not hold the secrets key, in any file.
if grep -rqF "$(grep -v '^#' "$work/keys/secrets.key" | head -1)" "$work/offsite/set"; then
	echo "drill: the backup set holds the secrets key" >&2
	exit 1
fi
(cd "$work/offsite/set" && find . -type f ! -name SHA256SUMS -print0 | sort -z | xargs -0 sha256sum > SHA256SUMS)
key_before=$(docker compose exec -T vaultdrive vaultdrive audit pubkey)

step "destroy"
docker compose down -v
cd "$root"

step "restore into a fresh install"
install
cp "$work/offsite/vaultdrive.env" "$work/offsite/postgres.env" .
(cd "$work/offsite/set" && sha256sum --quiet -c SHA256SUMS)
# The container's user (65532) reads the copy.
chmod -R a+rX "$work/offsite/set"
docker compose up -d --wait postgres
# The keys go into the data volume first: restore checks the backup's
# signature with the secrets key.
docker compose create vaultdrive
tar -C "$work/keys" -c --owner=65532 --group=65532 --mode=0600 audit-signing.key secrets.key | docker compose cp - vaultdrive:/data/
docker compose run --rm --no-deps -v "$work/offsite/set:/restore:ro" vaultdrive verify-backup -from /restore -deep | tee "$work/verify.txt"
grep -q 'signed with this server' "$work/verify.txt"
docker compose run --rm --no-deps -v "$work/offsite/set:/restore:ro" vaultdrive restore -from /restore
docker compose up -d --wait
caddy_ca

step "check"
api check -state "$work/state.json"
docker compose exec -T vaultdrive vaultdrive audit verify
if docker compose exec -T vaultdrive vaultdrive secrets status | grep -E 'missing|in clear'; then
	echo "drill: the restored server's secrets are not all sealed with its key" >&2
	exit 1
fi
key_after=$(docker compose exec -T vaultdrive vaultdrive audit pubkey)
if [ "$key_before" != "$key_after" ]; then
	echo "drill: the restored server signs with another audit key: $key_after, not $key_before" >&2
	exit 1
fi
# The server's database user is an ordinary one, and the superuser has no
# password to sign in with.
roles=$(docker compose exec -T postgres psql -U postgres -d vaultdrive -Atc \
	"SELECT rolname, rolsuper, rolcreaterole, rolbypassrls, rolpassword IS NULL FROM pg_authid WHERE rolname IN ('postgres','vaultdrive') ORDER BY 1")
if [ "$roles" != "$(printf 'postgres|t|t|t|t\nvaultdrive|f|f|f|f')" ]; then
	echo "drill: database roles are not as the stack sets them up: $roles" >&2
	exit 1
fi
n=$(docker compose exec -T postgres psql -U vaultdrive -d vaultdrive -Atc 'SELECT COUNT(*) FROM users')
if [ "$n" -lt 2 ]; then
	echo "drill: Postgres holds $n accounts, not the 2 the drill made" >&2
	exit 1
fi
step "drill passed in $(elapsed)"
