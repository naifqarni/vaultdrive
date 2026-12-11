#!/usr/bin/env bash
# Gives every customer web address a certificate, behind an nginx that
# terminates TLS (deploy/proxy). A customer's hosts are two labels under
# ours (drive.acme.example.com), which a *.example.com certificate does not
# cover, so each customer gets one certificate for its hosts.
#
# It asks the operator API (GET /api/domains) for the verified domains, and
# for each one without a server block yet: issues a Let's Encrypt
# certificate for its hosts (HTTP-01, webroot), writes a server block from
# customer-host.conf.template, tests nginx and reloads it. The block and
# certificate of a domain no organization has any more are removed. Run it every
# minute (systemd/vaultdrive-customer-certs.timer); a domain set in the
# panel is then served over HTTPS within a minute or two of its DNS check.
#
#   customer-certs.sh            issue what is missing
#   customer-certs.sh --remove acme.example.com
#
# Settings (environment):
#   VAULTDRIVE_ADMIN_URL         operator API, default http://127.0.0.1:8081
#   VAULTDRIVE_ADMIN_TOKEN_FILE  file holding the operator token (or VAULTDRIVE_ADMIN_TOKEN)
#   CERTBOT                      default certbot
#   ACME_WEBROOT                 webroot nginx serves /.well-known/acme-challenge from, default /var/www/acme
#   NGINX_CONF_DIR               where server blocks go, default /etc/nginx/conf.d
#   NGINX_CONF_SUFFIX            default .conf (.conf.template for nginx's envsubst templates)
#   NGINX_TEST, NGINX_RELOAD     default "nginx -t" and "nginx -s reload" (e.g. "docker exec gateway nginx -t")
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
api="${VAULTDRIVE_ADMIN_URL:-http://127.0.0.1:8081}"
certbot="${CERTBOT:-certbot}"
webroot="${ACME_WEBROOT:-/var/www/acme}"
confdir="${NGINX_CONF_DIR:-/etc/nginx/conf.d}"
suffix="${NGINX_CONF_SUFFIX:-.conf}"
nginx_test="${NGINX_TEST:-nginx -t}"
nginx_reload="${NGINX_RELOAD:-nginx -s reload}"
template="${CUSTOMER_TEMPLATE:-$here/customer-host.conf.template}"

# customer-<domain> with "-" doubled and "." as "-", so that no two domains
# share a name (a-b.com and a.b-com).
name_of() { local d="${1//-/--}"; echo "customer-${d//./-}"; }

if [ "${1:-}" = "--remove" ]; then
    domain="${2:?usage: customer-certs.sh --remove DOMAIN}"
    rm -f "$confdir/$(name_of "$domain")$suffix"
    $nginx_test && $nginx_reload
    $certbot delete --non-interactive --cert-name "$(name_of "$domain")" || true
    exit 0
fi

token="${VAULTDRIVE_ADMIN_TOKEN:-}"
if [ -z "$token" ] && [ -n "${VAULTDRIVE_ADMIN_TOKEN_FILE:-}" ]; then
    token="$(tr -d '[:space:]' < "$VAULTDRIVE_ADMIN_TOKEN_FILE")"
fi
[ -n "$token" ] || { echo "customer-certs: set VAULTDRIVE_ADMIN_TOKEN_FILE" >&2; exit 1; }

# First line: every domain an organization has. Then one line per verified
# domain: the domain, then its hosts.
# The token goes to curl on stdin, not on its command line (ps).
list="$(printf 'header = "Authorization: Bearer %s"\n' "$token" | curl -fsS --config - "$api/api/domains" | python3 -c '
import json, re, sys
ok = re.compile(r"[a-z0-9.-]+")
ds = [d for d in json.load(sys.stdin)["Domains"] if all(ok.fullmatch(n) for n in [d["Domain"]] + d["Hosts"])]
print(" ".join(d["Domain"] for d in ds))
for d in ds:
    if d["Verified"]:
        print(" ".join([d["Domain"]] + d["Hosts"]))
')"
all="$(head -n1 <<< "$list")"
domains="$(tail -n +2 <<< "$list")"

changed=0
# Domains that are gone: their block and certificate go too. Only blocks this
# script wrote, and never all of them at once: an empty list is more likely a
# server that lost its data than every organization gone.
if [ -z "$all" ]; then
    echo "customer-certs: the server lists no web addresses; removing nothing" >&2
fi
for conf in "$confdir"/customer-*"$suffix"; do
    [ -n "$all" ] || break
    [ -e "$conf" ] || continue
    grep -q "written by customer-certs.sh" "$conf" || continue
    name="$(basename "$conf" "$suffix")"
    keep=0
    for d in $all; do [ "$(name_of "$d")" = "$name" ] && keep=1; done
    [ "$keep" = 1 ] && continue
    rm -f "$conf"
    $certbot delete --non-interactive --cert-name "$name" || true
    echo "customer-certs: removed $name"
    changed=1
done

while read -r domain hosts; do
    [ -n "$domain" ] || continue
    name="$(name_of "$domain")"
    conf="$confdir/$name$suffix"
    [ -e "$conf" ] && continue
    args=()
    for h in $hosts; do args+=(-d "$h"); done
    if ! $certbot certonly --non-interactive --agree-tos --register-unsafely-without-email --keep-until-expiring \
        --webroot -w "$webroot" --cert-name "$name" "${args[@]}"; then
        echo "customer-certs: no certificate for $domain yet; trying again next run" >&2
        continue
    fi
    sed -e "s/__DOMAIN__/$domain/g" -e "s/__HOSTS__/$hosts/g" -e "s/__CERT__/$name/g" "$template" > "$conf"
    if ! $nginx_test; then
        echo "customer-certs: nginx refused the block for $domain; removed it" >&2
        rm -f "$conf"
        continue
    fi
    echo "customer-certs: $domain is served over HTTPS"
    changed=1
done <<< "$domains"

if [ "$changed" = 1 ]; then
    $nginx_reload
fi
