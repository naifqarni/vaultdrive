#!/usr/bin/env bash
# Upgrade test: run the previous release, fill it with data, stop it, start
# this checkout on the same data directory (and database), and check that
# every account, folder and file survived and that new writes work. See
# docs/releasing.md ("Upgrade test").
#
#   DB=postgres://... tools/upgradetest/run.sh     # from the highest release tag not on HEAD
#   FROM=v0.1.0-alpha.2 tools/upgradetest/run.sh   # from a given release
#   RELEASE_LINE=0.2 tools/upgradetest/run.sh      # previous release of the 0.2 line or older
#
# OLD_BIN / NEW_BIN skip building a release (for example to test a
# downloaded, signature-checked release binary).
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
cd "$root"
work=$(mktemp -d "${TMPDIR:-/tmp}/vaultdrive-upgrade.XXXXXX")
port=${PORT:-18080}
url="http://127.0.0.1:$port"
db=${DB:?set DB to an empty Postgres database, postgres://...}
users=(alice bob)
export VAULTDRIVE_PASSWORD='upgrade test password'
pid=

cleanup() {
	[ -n "$pid" ] && kill "$pid" 2>/dev/null && wait "$pid" 2>/dev/null || true
	git worktree remove --force "$work/old-src" 2>/dev/null || true
	[ -n "${KEEP:-}" ] || rm -rf "$work"
}
trap cleanup EXIT

from=${FROM:-}
if [ -z "$from" ] && [ -z "${OLD_BIN:-}" ]; then
	# The highest release version other than the ones on HEAD itself, so a
	# release tag's commit is tested against the release before it. By
	# version rather than by ancestry: main's history was rewritten after the
	# first alphas, so their tags are not ancestors of it.
	at_head=$(git tag --points-at HEAD)
	# On a release branch (RELEASE_LINE=0.2) only that line and older count,
	# so a newer minor release is never taken for the previous one.
	from=$(git -c versionsort.suffix=- tag --list 'v[0-9]*' --sort=-v:refname | grep -vxF -e "${at_head:-^}" |
		awk -v line="${RELEASE_LINE:-}" -F'[v.-]' 'line == "" { print; next }
			{ split(line, l, "."); if ($2 < l[1] || ($2 == l[1] && $3 <= l[2])) print }' | head -1 || true)
	if [ -z "$from" ]; then
		echo "upgradetest: no earlier release tag; fetch tags (git fetch --tags) or set FROM" >&2
		exit 1
	fi
fi

old=${OLD_BIN:-}
if [ -z "$old" ]; then
	echo "== building $from"
	git worktree add --quiet --detach "$work/old-src" "$from"
	(cd "$work/old-src" && CGO_ENABLED=0 go build -trimpath -ldflags "-X github.com/naifqarni/vaultdrive/internal/server.Version=$from" -o "$work/vaultdrive-old" ./cmd/vaultdrive)
	old=$work/vaultdrive-old
fi
new=${NEW_BIN:-}
if [ -z "$new" ]; then
	echo "== building HEAD ($(git rev-parse --short HEAD))"
	CGO_ENABLED=0 go build -trimpath -o "$work/vaultdrive-new" ./cmd/vaultdrive
	new=$work/vaultdrive-new
fi
go build -o "$work/upgradetest" ./tools/upgradetest

data=$work/data
mkdir -p "$data"
# The secrets key a real install makes on first start (DATA/secrets.key):
# `user add` runs before the first start and seals values with it.
head -c 32 /dev/urandom | base64 >"$data/secrets.key"
chmod 600 "$data/secrets.key"
common=(-data "$data" -db "$db")

serve() { # binary log
	# Something else answering on the port (another test server) would be
	# seeded and checked in place of this one.
	if curl -fs "$url/core/v4/tests/ping" >/dev/null 2>&1; then
		echo "upgradetest: something already answers on $url; stop it or set PORT" >&2
		return 1
	fi
	# Rate limits are set in the environment, which releases that predate a
	# setting ignore (an unknown flag would stop them).
	VAULTDRIVE_RATE_LIMIT=-1 VAULTDRIVE_SESSION_RATE_LIMIT=-1 VAULTDRIVE_TENANT_RATE_LIMIT=-1 \
		"$1" serve "${common[@]}" -listen "127.0.0.1:$port" -public-url "$url" >"$2" 2>&1 &
	pid=$!
	for _ in $(seq 60); do
		kill -0 "$pid" 2>/dev/null || break
		curl -fs "$url/core/v4/tests/ping" >/dev/null 2>&1 && return 0
		sleep 0.5
	done
	echo "upgradetest: the server did not start; its log:" >&2
	tail -50 "$2" >&2
	return 1
}
stop() {
	kill "$pid"
	wait "$pid" 2>/dev/null || true
	pid=
}

echo "== seeding ${from:-$old}"
for u in "${users[@]}"; do
	"$old" user add "${common[@]}" -name "$u" -email "$u@upgrade.test" >/dev/null
done
serve "$old" "$work/old.log"
"$work/upgradetest" seed -url "$url" -users "$(IFS=,; echo "${users[*]}")" -password "$VAULTDRIVE_PASSWORD" -state "$work/state.json"
stop

echo "== pending migrations"
"$new" migrate "${common[@]}"
echo "== upgrading"
serve "$new" "$work/new.log"
"$new" migrate "${common[@]}" | tee "$work/migrate-after.txt"
if grep -q '^pending:' "$work/migrate-after.txt"; then
	echo "upgradetest: migrations still pending after the new release started" >&2
	exit 1
fi
"$work/upgradetest" check -url "$url" -state "$work/state.json"
# The old accounts can still be managed with the new CLI.
"$new" user add "${common[@]}" -name carol -email carol@upgrade.test >/dev/null
stop
echo "== upgrade from ${from:-$old} to HEAD: ok"
