#!/bin/sh
# Renders synapse/homeserver.yaml.in into data/homeserver.yaml from .env.
# Run from deploy/chat (or /opt/vaultdrive-chat): ./scripts/render.sh [env file] [output]
set -eu
here=$(cd "$(dirname "$0")/.." && pwd)
env_file=${1:-$here/.env}
out=${2:-$here/data/homeserver.yaml}
set -a; . "$env_file"; set +a
: "${CHAT_HOST:?}" "${DB_PASSWORD:?}" "${REGISTRATION_SECRET:?}" "${MACAROON_SECRET:?}" "${FORM_SECRET:?}" "${CHAT_JWT_SECRET:?}"
# Company SSO is optional and off without OIDC_ISSUER (see homeserver.yaml.in).
if [ -n "${OIDC_ISSUER:-}" ]; then
    : "${OIDC_CLIENT_SECRET:?OIDC_ISSUER is set: OIDC_CLIENT_SECRET is needed too}"
    oidc='/@OIDC_BEGIN@/d;/@OIDC_END@/d'
else
    oidc='/@OIDC_BEGIN@/,/@OIDC_END@/d'
fi
CHAT_URL=${CHAT_URL:-https://$CHAT_HOST}
# Where Synapse asks Drive who may reach whom (synapse/modules/vaultdrive_reach.py):
# Drive's address as the synapse container sees it, its public one by default.
DRIVE_INTERNAL_URL=${DRIVE_INTERNAL_URL:-${DRIVE_URL:?set DRIVE_URL, e.g. https://drive.example.com}}
# The token Synapse shows Drive for that: derived from the chat secret, as
# ChatReachToken does in internal/server/chat_reach.go.
CHAT_REACH_TOKEN=$(printf '%s' vaultdrive-chat-reach | openssl dgst -sha256 -hmac "$CHAT_JWT_SECRET" -r | cut -d' ' -f1)
[ ${#CHAT_REACH_TOKEN} -eq 64 ] || { echo "render.sh: openssl could not derive the reach token" >&2; exit 1; }
mkdir -p "$(dirname "$out")"
# Values go through a file-safe escape: & | and \ are literal in sed replacements.
esc() { printf '%s' "$1" | sed -e 's/[\\&|]/\\&/g'; }
sed -e "s|@CHAT_HOST@|$(esc "$CHAT_HOST")|g" \
    -e "s|@CHAT_URL@|$(esc "$CHAT_URL")|g" \
    -e "s|@DB_HOST@|$(esc "${DB_HOST:-db}")|g" \
    -e "s|@DB_PORT@|$(esc "${DB_PORT:-5432}")|g" \
    -e "s|@DB_PASSWORD@|$(esc "$DB_PASSWORD")|g" \
    -e "s|@LOG_CONFIG@|$(esc "${LOG_CONFIG:-/config/log.yaml}")|g" \
    -e "s|@REGISTRATION_SECRET@|$(esc "$REGISTRATION_SECRET")|g" \
    -e "s|@MACAROON_SECRET@|$(esc "$MACAROON_SECRET")|g" \
    -e "s|@FORM_SECRET@|$(esc "$FORM_SECRET")|g" \
    -e "s|@CHAT_JWT_SECRET@|$(esc "$CHAT_JWT_SECRET")|g" \
    -e "s|@DRIVE_INTERNAL_URL@|$(esc "$DRIVE_INTERNAL_URL")|g" \
    -e "s|@CHAT_REACH_TOKEN@|$CHAT_REACH_TOKEN|g" \
    -e "$oidc" \
    -e "s|@OIDC_ISSUER@|$(esc "${OIDC_ISSUER:-}")|g" \
    -e "s|@OIDC_CLIENT_ID@|$(esc "${OIDC_CLIENT_ID:-vaultdrive-chat}")|g" \
    -e "s|@OIDC_CLIENT_SECRET@|$(esc "${OIDC_CLIENT_SECRET:-}")|g" \
    -e "s|@OIDC_SKIP_VERIFICATION@|$(esc "${OIDC_SKIP_VERIFICATION:-false}")|g" \
    "$here/synapse/homeserver.yaml.in" > "$out.tmp"
chmod 600 "$out.tmp"
# The Synapse image runs as uid 991.
if [ "$(id -u)" = 0 ]; then chown 991:991 "$out.tmp" "$(dirname "$out")"; fi
mv "$out.tmp" "$out"
echo "wrote $out"
