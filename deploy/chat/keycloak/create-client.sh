#!/bin/sh
# Creates the "vaultdrive-chat" OpenID Connect client in the vaultdrive realm and
# prints its secret. Run on the server; it uses kcadm inside the Keycloak
# container and the admin login from /opt/nextcloud/.env. Safe to run again.
#   ./keycloak/create-client.sh https://chat.ranlab.dev
set -eu
chat_url=${1:?chat URL, e.g. https://chat.ranlab.dev}
kc=${KEYCLOAK_CONTAINER:-nextcloud-keycloak-1}
realm=${KEYCLOAK_REALM:-vaultdrive}
envfile=${KEYCLOAK_ADMIN_ENV:-/opt/nextcloud/.env}
user=$(grep -E '^KC_ADMIN_USER=' "$envfile" | cut -d= -f2-)
pass=$(grep -E '^KC_ADMIN_PASSWORD=' "$envfile" | cut -d= -f2-)
k() { docker exec -i "$kc" /opt/keycloak/bin/kcadm.sh "$@"; }
k config credentials --server http://localhost:8080 --realm master --user "$user" --password "$pass" >/dev/null
id=$(k get clients -r "$realm" -q clientId=vaultdrive-chat --fields id --format csv --noquotes | head -1)
if [ -z "$id" ]; then
    k create clients -r "$realm" -s clientId=vaultdrive-chat -s name="vaultdrive Chat" -s enabled=true \
        -s protocol=openid-connect -s publicClient=false -s standardFlowEnabled=true \
        -s directAccessGrantsEnabled=false -s serviceAccountsEnabled=false \
        -s "redirectUris=[\"$chat_url/_synapse/client/oidc/callback\"]" \
        -s "webOrigins=[\"$chat_url\"]" -s "attributes.\"post.logout.redirect.uris\"=$chat_url/*" >/dev/null
    id=$(k get clients -r "$realm" -q clientId=vaultdrive-chat --fields id --format csv --noquotes | head -1)
fi
k get "clients/$id/client-secret" -r "$realm" --fields value --format csv --noquotes
