#!/bin/sh
# Lets the vaultdrive realm's sign-in page show inside Drive's Chat page (Drive frames chat,
# and chat sends people to Keycloak to sign in). Only the given Drive origin may frame it.
# Run on the server; same admin login as create-client.sh. Safe to run again.
#   ./keycloak/allow-drive-frame.sh https://drive.ranlab.dev
set -eu
drive_url=${1:?Drive URL, e.g. https://drive.ranlab.dev}
kc=${KEYCLOAK_CONTAINER:-nextcloud-keycloak-1}
realm=${KEYCLOAK_REALM:-vaultdrive}
envfile=${KEYCLOAK_ADMIN_ENV:-/opt/nextcloud/.env}
user=$(grep -E '^KC_ADMIN_USER=' "$envfile" | cut -d= -f2-)
pass=$(grep -E '^KC_ADMIN_PASSWORD=' "$envfile" | cut -d= -f2-)
k() { docker exec -i "$kc" /opt/keycloak/bin/kcadm.sh "$@"; }
k config credentials --server http://localhost:8080 --realm master --user "$user" --password "$pass" >/dev/null
# Browsers ignore X-Frame-Options when the policy has frame-ancestors.
k update "realms/$realm" -s "browserSecurityHeaders.contentSecurityPolicy=frame-src 'self'; frame-ancestors 'self' $drive_url; object-src 'none';"
k get "realms/$realm" | grep -A3 '"browserSecurityHeaders"'
