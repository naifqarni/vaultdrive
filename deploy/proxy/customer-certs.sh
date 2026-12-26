#!/usr/bin/env bash
# Gives every customer web address a certificate, behind an nginx that
# terminates TLS (deploy/proxy). A customer's hosts are two labels under
# ours (drive.acme.example.com), which a *.example.com certificate does not
# cover, so each customer gets one certificate for its hosts.
#
# It reads the list of domains with "vaultdrive domains list -json" on the
# server itself, and for each verified one without a server block yet: issues a Let's Encrypt
# certificate for its hosts (HTTP-01, webroot), writes a server block from
# customer-host.conf.template, tests nginx and reloads it. The block and
# certificate of a domain no organization has any more are removed. Run it every
# minute (systemd/vaultdrive-customer-certs.timer); a domain set in the
# panel is then served over HTTPS within a minute or two of its DNS check.
#
#   customer-certs.sh            issue what is missing
#   customer-certs.sh --remove acme.example.com
#
# Reading the list needs no operator account or token: the command reads the
# database, which whoever runs this can read anyway, and prints names only.
# A token would be one more secret on disk that stops working when it
# expires or when its operator is disabled.
#
# Settings (environment):
#   VAULTDRIVE_DOMAINS_CMD       prints the list, default "vaultdrive domains list -json";
#                                with Docker: "docker exec vaultdrive vaultdrive domains list -json";
#                                installed natively: "runuser -u vaultdrive -- vaultdrive domains
#                                list -json -config /etc/vaultdrive.env". Keep secrets
#                                (a database password) in that config, not in this command.
#   VAULTDRIVE_ADMIN_URL         instead, read GET /api/domains here (https, or loopback), with
#   VAULTDRIVE_ADMIN_TOKEN_FILE  a file holding an operator API token (Operators, API tokens),
#                                or VAULTDRIVE_ADMIN_TOKEN. The shared admin token does not work
#                                once an operator account exists.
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

fail() { echo "customer-certs: $*" >&2; exit 1; }

# The list as JSON: from the server's own command, or from the operator API
# when a token is given.
token="${VAULTDRIVE_ADMIN_TOKEN:-}"
if [ -z "$token" ] && [ -n "${VAULTDRIVE_ADMIN_TOKEN_FILE:-}" ]; then
    [ -r "$VAULTDRIVE_ADMIN_TOKEN_FILE" ] || fail "cannot read VAULTDRIVE_ADMIN_TOKEN_FILE ($VAULTDRIVE_ADMIN_TOKEN_FILE)"
    token="$(tr -d '[:space:]' < "$VAULTDRIVE_ADMIN_TOKEN_FILE")"
fi
err="$(mktemp)"
trap 'rm -f "$err"' EXIT
if [ -n "$token" ]; then
    # Never send the token in the clear over a network.
    case "$api" in
        https://*|http://127.0.0.1[:/]*|http://127.0.0.1|http://localhost[:/]*|http://localhost|http://\[::1\]*) ;;
        *) fail "VAULTDRIVE_ADMIN_URL must be https:// (or a loopback address) to carry the token: $api" ;;
    esac
    # The token goes to curl on stdin, not on its command line (ps).
    json="$(printf 'header = "Authorization: Bearer %s"\n' "$token" | curl -sS --config - -w '\n%{http_code}' "$api/api/domains" 2>"$err")" ||
        fail "cannot reach the operator API at $api: $(cat "$err")"
    code="${json##*$'\n'}"
    json="${json%$'\n'*}"
    if [ "$code" != 200 ]; then
        fail "the operator API refused the list of web addresses (HTTP $code): $(head -c 300 <<< "$json"). Use an operator API token (Operators, API tokens): the shared admin token stops working once an operator account exists. Or leave the token out to use VAULTDRIVE_DOMAINS_CMD."
    fi
else
    domains_cmd="${VAULTDRIVE_DOMAINS_CMD:-vaultdrive domains list -json}"
    # Only the command's first word is logged: the rest may hold settings.
    json="$($domains_cmd 2>"$err")" || fail "${domains_cmd%% *} (VAULTDRIVE_DOMAINS_CMD) failed: $(tail -n 5 "$err")"
fi

# First line: every domain an organization has. Then one line per verified
# domain: the domain, then its hosts.
list="$(python3 -c '
import json, re, sys
try:
    ds = json.loads(sys.stdin.read())["Domains"]
    ok = re.compile(r"[a-z0-9.-]+")
    ds = [d for d in ds if all(ok.fullmatch(n) for n in [d["Domain"]] + d["Hosts"])]
except Exception as e:
    sys.exit("not a list of web addresses: %s" % e)
print(" ".join(d["Domain"] for d in ds))
for d in ds:
    if d["Verified"]:
        print(" ".join([d["Domain"]] + d["Hosts"]))
' <<< "$json" 2>"$err")" || fail "could not read the list of web addresses: $(cat "$err")"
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
