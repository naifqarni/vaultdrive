#!/usr/bin/env bash
# Prepares a fresh Keycloak for the tests that need a real one, and prints the variables they
# read (eval its output). Keycloak must be running with a bootstrap admin, for example:
#
#   docker run -d -p 127.0.0.1:8180:8080 -e KC_BOOTSTRAP_ADMIN_USERNAME=admin \
#       -e KC_BOOTSTRAP_ADMIN_PASSWORD=admin quay.io/keycloak/keycloak:26.4 start-dev
#   eval "$(e2e/scripts/keycloak-setup.sh)"
#   go test ./internal/keycloak/ ./internal/server/ -run 'Keycloak'
#
# It makes, idempotently:
#   - in the master realm, the confidential client vaultdrive-operator with a service account
#     holding the admin role: the server's own Keycloak account for "our single sign-on"
#     (VAULTDRIVE_KEYCLOAK_*, docs/admin.md) and TestAgainstKeycloak's;
#   - the realm acme with the client vaultdrive (secret kc-test-secret, any redirect address)
#     and the user bob (bob@acme.test, verified, password bob-password): TestKeycloakSignIn's.
#
#   KC_URL        default http://127.0.0.1:8180
#   KC_ADMIN, KC_ADMIN_PASSWORD   the bootstrap admin (default admin / admin)
set -euo pipefail
kc="${KC_URL:-http://127.0.0.1:8180}"
admin="${KC_ADMIN:-admin}"
admin_pass="${KC_ADMIN_PASSWORD:-admin}"
op_secret="kc-operator-secret-0123456789"

for _ in $(seq 120); do
    curl -fs -o /dev/null "$kc/realms/master" && break
    sleep 1
done

token=$(curl -fsS "$kc/realms/master/protocol/openid-connect/token" \
    --data-urlencode grant_type=password --data-urlencode client_id=admin-cli \
    --data-urlencode "username=$admin" --data-urlencode "password=$admin_pass" | jq -r .access_token)
api() {
    local method=$1 path=$2
    shift 2
    curl -fsS -X "$method" "$kc/admin/realms$path" -H "Authorization: Bearer $token" -H 'Content-Type: application/json' "$@"
}
# create METHOD PATH BODY: a POST that may already have been done (409).
create() {
    local code
    code=$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$kc/admin/realms$1" -H "Authorization: Bearer $token" \
        -H 'Content-Type: application/json' -d "$2")
    case "$code" in 2* | 409) ;; *) echo "keycloak-setup: POST $1 answered $code" >&2; exit 1 ;; esac
}
client_uuid() { api GET "/$1/clients?clientId=$2" | jq -r '.[0].id'; }

# The operator's service account in master, with the admin role.
create /master/clients "{\"clientId\":\"vaultdrive-operator\",\"enabled\":true,\"publicClient\":false,
    \"serviceAccountsEnabled\":true,\"standardFlowEnabled\":false,\"directAccessGrantsEnabled\":false,
    \"clientAuthenticatorType\":\"client-secret\",\"secret\":\"$op_secret\"}"
op=$(client_uuid master vaultdrive-operator)
sa=$(api GET "/master/clients/$op/service-account-user" | jq -r .id)
role=$(api GET /master/roles/admin)
api POST "/master/users/$sa/role-mappings/realm" -d "[$role]" -o /dev/null

# The test realm, its client and its user.
create "" '{"realm":"acme","enabled":true}'
create /acme/clients '{"clientId":"vaultdrive","enabled":true,"publicClient":false,"standardFlowEnabled":true,
    "clientAuthenticatorType":"client-secret","secret":"kc-test-secret","redirectUris":["*"],"webOrigins":["*"]}'
create /acme/users '{"username":"bob","email":"bob@acme.test","emailVerified":true,"enabled":true,
    "firstName":"Bob","lastName":"Acme","credentials":[{"type":"password","value":"bob-password","temporary":false}]}'

echo "export VAULTDRIVE_TEST_KEYCLOAK_ADMIN_URL=$kc"
echo "export VAULTDRIVE_TEST_KEYCLOAK_ADMIN_CLIENT_ID=vaultdrive-operator"
echo "export VAULTDRIVE_TEST_KEYCLOAK_ADMIN_CLIENT_SECRET=$op_secret"
echo "export VAULTDRIVE_TEST_KEYCLOAK_ISSUER=$kc/realms/acme"
