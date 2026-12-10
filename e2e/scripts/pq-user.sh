#!/usr/bin/env bash
# Adds a fresh user for tests/post-quantum.spec.ts to a server started by start-server.sh, and
# prints the variables the spec needs. The spec needs an account without post-quantum keys, and
# its first sign-in gives it some, so each run gets a new one.
#   E2E_DATA (default /tmp/e2edata)
set -euo pipefail
data="${E2E_DATA:-/tmp/e2edata}"
user="pq-$(date +%s)"
pass="pq-$(head -c 9 /dev/urandom | base64 | tr -d '/+=')"
VAULTDRIVE_PASSWORD="$pass" "$data/vaultdrive" user add -data "$data" -name "$user" -email "$user@example.test" >/dev/null
echo "E2E_PQ_USERNAME=$user E2E_PQ_PASSWORD='$pass'"
