#!/usr/bin/env bash
# Installs or reconfigures vaultdrive on this machine with Docker Compose. Run it from the
# unpacked bundle (the folder that holds compose.yaml); the bundle folder is the install.
#
#   ./install.sh --domain example.com                         # public ACME certificates
#   ./install.sh --domain corp.internal --tls custom \
#       --cert /path/fullchain.pem --key /path/privkey.pem    # your own certificate
#   ./install.sh --domain corp.internal --tls internal        # Caddy's own CA (tests, labs)
#   ./install.sh --domain corp.internal --tls acme-ca \
#       --acme-ca https://ca.corp.internal/acme/acme/directory --ca-root /path/root.pem
#
# Running it again keeps the secrets and any setting you added to vaultdrive.env, and
# changes only what you pass. Every option is described by --help and in docs/install.md.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
cd "$here"

usage() {
	cat <<'EOF'
Usage: ./install.sh --domain DOMAIN [options]

The apps are served on drive.DOMAIN, account.DOMAIN, calendar.DOMAIN, docs.DOMAIN and a few
more hosts under DOMAIN (docs/install.md, "DNS"); accounts get addresses @DOMAIN.

Certificates:
  --tls MODE             acme (default): public Let's Encrypt/ZeroSSL certificates, needs ports
                         80 and 443 reachable from the internet;
                         custom: your own certificate (--cert, --key), a wildcard or one that
                         names every host;
                         internal: Caddy's own certificate authority; install its root
                         (certs/internal-root-ca.crt after the install) on the clients;
                         acme-ca: your organization's ACME server (--acme-ca, --ca-root)
  --acme-email EMAIL     contact address for the ACME account (acme, acme-ca)
  --cert FILE --key FILE PEM certificate chain and key (custom)
  --acme-ca URL          ACME directory URL (acme-ca)
  --ca-root FILE         PEM root of your CA, when it is not publicly trusted (custom,
                         acme-ca): Caddy trusts it for ACME, and the health checks use it

Accounts:
  --signup open|closed   whether people can create accounts themselves (default: closed;
                         admins create them, see --first-user and docs/admin.md)
  --first-user NAME      create this account after the install, with a generated password
                         that is printed once (needs --first-email)
  --first-email EMAIL

Storage:
  --postgres             keep metadata in a PostgreSQL container instead of SQLite
                         (more than about 500 users, see docs/sizing.md)

Images:
  --images DIR           load the images from DIR (an offline bundle's images/ folder)
                         instead of pulling them
  --registry PREFIX      pull from this registry, e.g. registry.corp.internal/vaultdrive
                         (docs/install.md, "Mirroring the images")
  --version TAG          image tag (default: the bundle's, in release.env)

Other:
  --http-port N, --https-port N   published ports (default 80 and 443)
  --skip-checks          do not stop on failed preflight checks (memory, disk, ports, DNS)
  --no-start             write the configuration only
  -y, --yes              do not ask anything
  -h, --help
EOF
}

say() { printf '\033[1m==> %s\033[0m\n' "$*"; }
warn() { printf '\033[33mwarning:\033[0m %s\n' "$*" >&2; }
die() { printf '\033[31merror:\033[0m %s\n' "$*" >&2; exit 1; }

domain="" tls="" acme_email="" cert="" key="" acme_ca="" ca_root=""
signup="" first_user="" first_email="" postgres="" images="" registry="" version=""
http_port="" https_port="" skip_checks=0 start=1 yes=0
while [ $# -gt 0 ]; do
	case "$1" in
	--domain) domain=${2:?}; shift ;;
	--tls) tls=${2:?}; shift ;;
	--acme-email) acme_email=${2:?}; shift ;;
	--cert) cert=${2:?}; shift ;;
	--key) key=${2:?}; shift ;;
	--acme-ca) acme_ca=${2:?}; shift ;;
	--ca-root | --acme-ca-root) ca_root=${2:?}; shift ;;
	--signup) signup=${2:?}; shift ;;
	--first-user) first_user=${2:?}; shift ;;
	--first-email) first_email=${2:?}; shift ;;
	--postgres) postgres=1 ;;
	--images) images=${2:?}; shift ;;
	--registry) registry=${2:?}; shift ;;
	--version) version=${2:?}; shift ;;
	--http-port) http_port=${2:?}; shift ;;
	--https-port) https_port=${2:?}; shift ;;
	--skip-checks) skip_checks=1 ;;
	--no-start) start=0 ;;
	-y | --yes) yes=1 ;;
	-h | --help) usage; exit 0 ;;
	*) usage >&2; die "unknown option $1" ;;
	esac
	shift
done

# --- Existing settings ------------------------------------------------------------------
# vaultdrive.env holds the server's settings and secrets; .env the compose variables. Both
# are KEY=VALUE files. Keys this script manages are replaced, everything else is kept.

# get FILE KEY: the value of KEY in FILE, or nothing.
get() {
	[ -f "$1" ] || return 0
	sed -n "s/^$2=//p" "$1" | tail -n 1 | sed -e 's/^"\(.*\)"$/\1/' -e "s/^'\(.*\)'$/\1/"
}

# put FILE KEY VALUE: set KEY in FILE, in place when it is there, else at the end.
put() {
	local f=$1 k=$2 v=$3 tmp
	touch "$f"
	tmp=$(mktemp "$f.XXXXXX")
	awk -v k="$k" -v v="$v" '
		BEGIN { done = 0 }
		$0 ~ "^#? *" k "=" { if (!done) { print k "=" v; done = 1 } ; next }
		{ print }
		END { if (!done) print k "=" v }' "$f" >"$tmp"
	chmod 600 "$tmp"
	mv "$tmp" "$f"
}

secret() { od -An -N32 -tx1 /dev/urandom | tr -d ' \n'; }

env=vaultdrive.env
[ -f "$env" ] || { cp vaultdrive.env.example "$env"; chmod 600 "$env"; }

domain=${domain:-$(get .env VAULTDRIVE_APPS_DOMAIN)}
if [ -z "$domain" ] && [ "$yes" = 0 ] && [ -t 0 ]; then
	read -r -p "Domain (the apps go on drive.DOMAIN, account.DOMAIN, ...): " domain
fi
[ -n "$domain" ] || { usage >&2; die "--domain is required"; }
domain=$(printf '%s' "$domain" | tr 'A-Z' 'a-z')
[[ "$domain" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$ ]] || die "--domain $domain is not a domain name"

tls=${tls:-$(get .env VAULTDRIVE_TLS)}
tls=${tls:-acme}
signup=${signup:-$( [ "$(get "$env" VAULTDRIVE_ALLOW_SIGNUP)" = true ] && echo open || echo closed )}
http_port=${http_port:-$(get .env VAULTDRIVE_HTTP_PORT)}
http_port=${http_port:-80}
https_port=${https_port:-$(get .env VAULTDRIVE_HTTPS_PORT)}
https_port=${https_port:-443}
[ -n "$postgres" ] || { case "$(get .env COMPOSE_PROFILES)" in *postgres*) postgres=1 ;; esac; }

# release.env names the images and the tag the bundle was made for.
release_version=$(get release.env VAULTDRIVE_VERSION)
release_registry=$(get release.env VAULTDRIVE_REGISTRY)
version=${version:-$(get .env VAULTDRIVE_VERSION)}
version=${version:-${release_version:-latest}}
registry=${registry:-$(get .env VAULTDRIVE_REGISTRY)}
registry=${registry:-${release_registry:-ghcr.io/naifqarni}}
registry=${registry%/}
# Kept once set, so a mirrored PostgreSQL image name survives re-runs.
postgres_image=$(get .env VAULTDRIVE_POSTGRES_IMAGE)
postgres_image=${postgres_image:-$(get release.env VAULTDRIVE_POSTGRES_IMAGE)}
postgres_image=${postgres_image:-postgres:17-alpine}

case "$signup" in open | closed) ;; *) die "--signup is open or closed" ;; esac
[ -z "$first_user" ] || [ -n "$first_email" ] || die "--first-user needs --first-email"

# --- Preflight ----------------------------------------------------------------------------
problems=0
problem() { warn "$*"; problems=$((problems + 1)); }

say "Checking this machine"
command -v docker >/dev/null || die "Docker is not installed (docs/install.md, \"Requirements\")"
docker info >/dev/null 2>&1 || die "cannot talk to Docker: run as root or as a member of the docker group"
compose_version=$(docker compose version --short 2>/dev/null) || die "the Docker Compose plugin is missing (docker compose version)"
compose_version=${compose_version#v}
IFS=. read -r cmaj cmin _ <<<"$compose_version"
if [ "${cmaj:-0}" -lt 2 ] || { [ "$cmaj" -eq 2 ] && [ "${cmin:-0}" -lt 24 ]; }; then
	die "Docker Compose $compose_version is too old; 2.24 or newer is needed"
fi
case "$(uname -m)" in x86_64 | amd64) ;; *) problem "the images are built for x86-64; this machine is $(uname -m)" ;; esac
if [ -r /proc/meminfo ]; then
	mem_mb=$(awk '/^MemTotal:/ { print int($2 / 1024) }' /proc/meminfo)
	[ "$mem_mb" -ge 1800 ] || problem "${mem_mb} MB of memory; at least 2 GB is needed (docs/sizing.md)"
fi
disk_gb=$(df -Pk "$(docker info --format '{{.DockerRootDir}}' 2>/dev/null || echo /)" 2>/dev/null | awk 'NR==2 { print int($4 / 1048576) }' || echo 0)
[ "${disk_gb:-0}" -ge 10 ] || problem "${disk_gb:-?} GB free for Docker; at least 10 GB is needed, plus the files people will store"
running=$(docker compose ps -q web 2>/dev/null || true)
if [ -z "$running" ]; then
	for p in "$http_port" "$https_port"; do
		if (exec 3<>"/dev/tcp/127.0.0.1/$p") 2>/dev/null; then
			problem "port $p is already in use on this machine"
		fi
	done
fi

hosts="drive account calendar verify docs docs-editor docs-rts office drive-api account-api calendar-api docs-api"
if command -v getent >/dev/null; then
	missing=""
	for h in $hosts; do
		getent hosts "$h.$domain" >/dev/null || missing="$missing $h.$domain"
	done
	if [ -n "$missing" ]; then
		msg="no DNS record for:$missing (docs/install.md, \"DNS\")"
		if [ "$tls" = acme ]; then problem "$msg"; else warn "$msg"; fi
	fi
fi

case "$tls" in
acme) ;;
custom)
	[ -n "$cert" ] && [ -n "$key" ] || [ -f certs/fullchain.pem ] || die "--tls custom needs --cert and --key"
	;;
internal) ;;
acme-ca) acme_ca=${acme_ca:-$(get .env VAULTDRIVE_ACME_CA)}; [ -n "$acme_ca" ] || die "--tls acme-ca needs --acme-ca URL" ;;
*) die "--tls is acme, custom, internal or acme-ca" ;;
esac

if [ "$problems" -gt 0 ]; then
	if [ "$skip_checks" = 1 ]; then
		warn "$problems preflight problem(s); going on because of --skip-checks"
	else
		die "$problems preflight problem(s); fix them or pass --skip-checks"
	fi
fi

# --- Configuration ------------------------------------------------------------------------
say "Writing the configuration"
umask 077
mkdir -p tls.d certs secrets
url_port=""
[ "$https_port" = 443 ] || url_port=":$https_port"

put "$env" VAULTDRIVE_APPS_DOMAIN "$domain"
put "$env" VAULTDRIVE_HOST "drive.$domain"
put "$env" VAULTDRIVE_PUBLIC_URL "https://drive.$domain$url_port"
put "$env" VAULTDRIVE_DOCS_RTS_HOST "docs-rts.$domain"
[ -n "$(get "$env" VAULTDRIVE_DOMAIN)" ] || put "$env" VAULTDRIVE_DOMAIN "$domain"
put "$env" VAULTDRIVE_ALLOW_SIGNUP "$( [ "$signup" = open ] && echo true || echo false )"
[ -n "$(get "$env" VAULTDRIVE_ADMIN_TOKEN)" ] || put "$env" VAULTDRIVE_ADMIN_TOKEN "$(secret)"
[ -n "$(get "$env" VAULTDRIVE_ALERT_TOKEN)" ] || put "$env" VAULTDRIVE_ALERT_TOKEN "$(secret)"
[ -n "$(get "$env" VAULTDRIVE_LOG_FORMAT)" ] || put "$env" VAULTDRIVE_LOG_FORMAT json

[ -s secrets/postgres_password ] || secret >secrets/postgres_password
if [ -n "$postgres" ] && [ -z "$(get "$env" VAULTDRIVE_DB)" ] && [ -n "$(docker compose ps -aq vaultdrive 2>/dev/null)" ]; then
	# There is no tool yet to move SQLite metadata to PostgreSQL (docs/storage.md): switching
	# would start with an empty database next to the old one.
	die "this install keeps its metadata in SQLite; --postgres only works on a new install"
fi
if [ -n "$postgres" ]; then
	put "$env" VAULTDRIVE_DB "postgres://vaultdrive:$(cat secrets/postgres_password)@postgres:5432/vaultdrive?sslmode=disable"
	profiles=postgres
else
	db=$(get "$env" VAULTDRIVE_DB)
	case "$db" in *@postgres:5432/*) die "this install keeps its metadata in the bundled PostgreSQL; pass --postgres" ;; esac
	profiles=""
fi

# The certificate policy: a tls directive imported by every site (web/Caddyfile, site_tls).
rm -f tls.d/*.caddy
if [ -n "$ca_root" ]; then
	[ -r "$ca_root" ] || die "cannot read $ca_root"
	cp "$ca_root" certs/ca-root.pem
	chmod 644 certs/ca-root.pem
fi
case "$tls" in
acme)
	if [ -n "$acme_email" ]; then printf 'tls %s\n' "$acme_email" >tls.d/tls.caddy; fi
	;;
custom)
	if [ -n "$cert" ]; then
		[ -r "$cert" ] && [ -r "$key" ] || die "cannot read $cert or $key"
		openssl_ok=1
		if command -v openssl >/dev/null; then
			for h in $hosts; do
				openssl x509 -noout -checkhost "$h.$domain" -in "$cert" 2>/dev/null | grep -q 'does match' || {
					warn "the certificate does not name $h.$domain"
					openssl_ok=0
				}
			done
			[ "$openssl_ok" = 1 ] || [ "$skip_checks" = 1 ] || die "the certificate must name every host (a wildcard *.$domain does); --skip-checks to use it anyway"
		fi
		cp "$cert" certs/fullchain.pem
		cp "$key" certs/privkey.pem
	fi
	chmod 644 certs/fullchain.pem certs/privkey.pem # read by Caddy in its container
	printf 'tls /certs/fullchain.pem /certs/privkey.pem\n' >tls.d/tls.caddy
	;;
internal)
	printf 'tls internal\n' >tls.d/tls.caddy
	;;
acme-ca)
	{
		printf 'tls %s {\n\tca %s\n' "${acme_email:-}" "$acme_ca"
		[ -f certs/ca-root.pem ] && printf '\tca_root /certs/ca-root.pem\n'
		printf '}\n'
	} | sed 's/^tls  {/tls {/' >tls.d/tls.caddy
	;;
esac
chmod 755 tls.d certs
chmod 644 tls.d/*.caddy 2>/dev/null || true

put .env VAULTDRIVE_APPS_DOMAIN "$domain"
put .env VAULTDRIVE_TLS "$tls"
put .env VAULTDRIVE_ACME_CA "$acme_ca"
put .env VAULTDRIVE_VERSION "$version"
put .env VAULTDRIVE_REGISTRY "$registry"
put .env VAULTDRIVE_IMAGE "$registry/vaultdrive:$version"
put .env VAULTDRIVE_WEB_IMAGE "$registry/vaultdrive-web:$version"
put .env VAULTDRIVE_POSTGRES_IMAGE "$postgres_image"
put .env VAULTDRIVE_HTTP_PORT "$http_port"
put .env VAULTDRIVE_HTTPS_PORT "$https_port"
put .env COMPOSE_PROFILES "$profiles"

docker compose config --quiet || die "docker compose rejected the configuration"
[ "$start" = 1 ] || { say "Configuration written; not starting (--no-start)"; exit 0; }

# --- Images -------------------------------------------------------------------------------
if [ -n "$images" ]; then
	say "Loading images from $images"
	if [ -f "$images/SHA256SUMS" ] && command -v sha256sum >/dev/null; then
		(cd "$images" && sha256sum -c --quiet SHA256SUMS) || die "an image file in $images is damaged (SHA256SUMS)"
	fi
	for f in "$images"/*.tar "$images"/*.tar.gz "$images"/*.tar.zst; do
		[ -e "$f" ] || continue
		case "$f" in
		*.zst) zstd -dc "$f" | docker load ;;
		*) docker load -i "$f" ;;
		esac
	done
	# The bundle's images are named after the registry they were made from; give them the
	# names this install uses.
	for img in vaultdrive vaultdrive-web; do
		want="$registry/$img:$version"
		docker image inspect "$want" >/dev/null 2>&1 && continue
		have="${release_registry:-ghcr.io/naifqarni}/$img:${release_version:-$version}"
		docker image inspect "$have" >/dev/null 2>&1 && docker tag "$have" "$want"
	done
else
	# Pull only what is not here yet, so re-running on a machine without internet access works.
	need=""
	for img in "$registry/vaultdrive:$version" "$registry/vaultdrive-web:$version"; do
		docker image inspect "$img" >/dev/null 2>&1 || need="$need $img"
	done
	if [ -n "$postgres" ] && ! docker image inspect "$postgres_image" >/dev/null 2>&1; then need="$need $postgres_image"; fi
	for img in $need; do
		say "Pulling $img"
		docker pull --quiet "$img" || die "could not pull $img; for a machine without internet access use an offline bundle (--images) or a mirror (--registry)"
	done
fi
for img in "$registry/vaultdrive:$version" "$registry/vaultdrive-web:$version"; do
	docker image inspect "$img" >/dev/null 2>&1 || die "image $img is missing"
done

# --- Start --------------------------------------------------------------------------------
say "Starting vaultdrive"
docker compose up -d --remove-orphans
# tls.d/ and certs/ are mounted, so a changed certificate policy does not recreate Caddy's
# container: reload its configuration (no downtime).
docker compose exec -T web caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile >/dev/null 2>&1 || docker compose restart web

say "Waiting for the server"
for i in $(seq 1 60); do
	state=$(docker inspect -f '{{.State.Health.Status}}' "$(docker compose ps -q vaultdrive)" 2>/dev/null || echo starting)
	[ "$state" = healthy ] && break
	[ "$i" = 60 ] && { docker compose logs --tail 50 vaultdrive >&2; die "the server did not become healthy"; }
	sleep 2
done

# Caddy's internal CA: hand its root out, so clients can be told to trust it.
if [ "$tls" = internal ]; then
	for i in $(seq 1 30); do
		docker compose exec -T web cat /data/caddy/pki/authorities/local/root.crt >certs/internal-root-ca.crt 2>/dev/null && [ -s certs/internal-root-ca.crt ] && break
		sleep 2
	done
	chmod 644 certs/internal-root-ca.crt 2>/dev/null || true
fi

say "Checking every host over HTTPS"
./vaultdrivectl health || {
	warn "some hosts did not answer yet; certificates can take a minute (./vaultdrivectl health, ./vaultdrivectl logs web)"
}

if [ -n "$first_user" ]; then
	say "Creating the account $first_user"
	pw=$(od -An -N18 -tx1 /dev/urandom | tr -d ' \n')
	if docker compose exec -T -e VAULTDRIVE_PASSWORD="$pw" vaultdrive vaultdrive user add -name "$first_user" -email "$first_email"; then
		printf '\n  Account %s, password: %s\n  Shown once: write it down, then change it in Settings.\n\n' "$first_user" "$pw"
	else
		warn "could not create $first_user (does it exist already?)"
	fi
fi

cat <<EOF

vaultdrive is running.

  Drive:        https://drive.$domain$url_port
  Sign-in:      https://account.$domain$url_port/drive
EOF
[ "$signup" = open ] && echo "  Sign-up:      https://account.$domain$url_port/drive/signup"
cat <<EOF
  Admin panel:  ssh -L 8081:127.0.0.1:${VAULTDRIVE_ADMIN_PORT:-8081} this-machine, then http://localhost:8081
                token: VAULTDRIVE_ADMIN_TOKEN in $here/vaultdrive.env
EOF
[ "$tls" = internal ] && echo "  Internal CA:  $here/certs/internal-root-ca.crt (install it on the clients)"
cat <<EOF

  ./vaultdrivectl status | logs | backup | upgrade | user-add   (docs/install.md, "Operations")
EOF
