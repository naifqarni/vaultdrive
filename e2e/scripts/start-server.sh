#!/usr/bin/env bash
# Builds the server, creates the test account (once) and starts it in the background on
# 127.0.0.1:$E2E_PORT (default 8080). Prints the variables to pass to `npm test`.
#   VAULTDRIVE_DB (required: the database, a postgres:// address; make test-db starts one),
#   E2E_DATA (default /tmp/e2edata), E2E_USERNAME (alice), E2E_PASSWORD (correct horse battery)
set -euo pipefail
: "${VAULTDRIVE_DB:?set VAULTDRIVE_DB to the postgres:// address of the server database}"
export VAULTDRIVE_DB
repo="$(cd "$(dirname "$0")/../.." && pwd)"
data="${E2E_DATA:-/tmp/e2edata}"
user="${E2E_USERNAME:-alice}"
pass="${E2E_PASSWORD:-correct horse battery}"
bin="$data/vaultdrive"
port="${E2E_PORT:-8080}"

mkdir -p "$data"
(cd "$repo" && go build -o "$bin" ./cmd/vaultdrive)
if [ ! -f "$data/.user-$user" ]; then
  VAULTDRIVE_PASSWORD="$pass" "$bin" user add -data "$data" -name "$user" -email "$user@example.test"
  touch "$data/.user-$user"
fi
if ! curl -fs -o /dev/null http://127.0.0.1:$port/core/v4/auth/modulus; then
  # Every test signs in again from the same address: no per-address limit.
  setsid nohup "$bin" serve -data "$data" -listen 127.0.0.1:$port -rate-limit -1 </dev/null >"$data/server.log" 2>&1 &
  for _ in $(seq 50); do
    curl -fs -o /dev/null http://127.0.0.1:$port/core/v4/auth/modulus && break
    sleep 0.2
  done
fi
echo "server up, log in $data/server.log"
echo "API_TARGET=http://127.0.0.1:$port E2E_USERNAME=$user E2E_PASSWORD='$pass' E2E_SQL_DB=\"\$VAULTDRIVE_DB\""
