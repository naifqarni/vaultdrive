#!/usr/bin/env bash
# Which parts of the tree a pull request touches, so CI runs only the jobs that
# can be affected (docs/quality.md, "Which checks run when"). Writes one
# name=true|false line per area to $GITHUB_OUTPUT (or stdout), and
# e2e_shards: the browser test shards (.github/ci/e2e-shards.json) to run,
# "all", or nothing.
#
#   .github/ci/changes.sh                 # in CI: the PR's merge commit against its base
#   .github/ci/changes.sh FILE...         # any list of paths, to try the rules locally
#
# Every area is true when the event is not a pull request (main, release
# branches, the nightly schedule, a manual run), when the list of changed files
# can't be read, or when the CI configuration itself changes. A path that no
# rule names turns on the Go jobs, so a new top-level directory is tested until
# it gets a rule of its own.
set -euo pipefail
root=$(cd "$(dirname "$0")/../.." && pwd)

areas=(go store keycloak onprem monitoring node e2e webdeps repodeps)
out=${GITHUB_OUTPUT:-/dev/stdout}

emit_all() {
	for a in "${areas[@]}"; do echo "$a=$1" >>"$out"; done
	echo "e2e_shards=all" >>"$out"
	exit 0
}

# The browser test shards a change to the server's Go code can break. Any
# server change also runs "drive" (sign in, upload, folders, search), the smoke
# test; main and the nightly run every shard. A guess by file name, so it
# errs toward more shards.
declare -A shards
add_shards() { local s; for s in "$@"; do shards[$s]=1; done; }
go_shards() {
	local f=$1 b
	b=$(basename -- "$f" .go)
	case "$f" in
	*_test.go) return ;; # a test of its own package; make test runs it
	internal/store/* | internal/blobstore/*) add_shards all ;;
	internal/officerelay/* | internal/rts/*) add_shards photos-office ;;
	internal/kt/* | internal/srpmod/* | internal/account/* | internal/cryptocompat/*) add_shards account ;;
	internal/mail/*) add_shards watermark-mail organizations ;;
	internal/calrecur/*) add_shards apps account ;;
	internal/keycloak/*) add_shards operator organizations ;;
	internal/server/*)
		case "$b" in
		account_* | keys_* | kt_* | signed_key_lists | crypto_profile | auth_devices | devices | email_verify | challenge) add_shards account ;;
		calendar_collab) add_shards account apps ;;
		calendar* | notify) add_shards apps ;;
		docs* | documents) add_shards apps photos-office ;;
		photos | office | office_files) add_shards photos-office ;;
		sharing* | share_* | contact_groups | public | web_shared) add_shards sharing ;;
		watermark | mail_* | activity_mail | public_email | org_links_mail) add_shards watermark-mail ;;
		files | drive | linkbatch | gc | retention | bookmarks | diskspace_* | storage_tiers | scope | limits | fieldlimits | mirror_sync) add_shards files ;;
		admin* | operator* | sso* | oidc | org_sso | org_realm*) add_shards operator ;;
		idp_*) add_shards operator organizations ;; # single sign-on, realms, SCIM
		org_* | organizations | member* | invitation* | guests | scim | domain_claims | external | plan) add_shards organizations offboarding ;;
		nextcloud) add_shards nextcloud ;;
		realtime_access | core_events | throttle | limiter | ratelimit) add_shards concurrency ;;
		esac ;;
	esac
}

if [ $# -gt 0 ]; then
	files=$(printf '%s\n' "$@")
else
	if [ "${GITHUB_EVENT_NAME:-}" != pull_request ]; then emit_all true; fi
	# actions/checkout of a pull_request event is GitHub's test merge commit;
	# its first parent is the base branch, so this is exactly the PR's diff.
	# --no-renames lists both sides of a rename, so moving a file out of an
	# area still runs that area's jobs; quotePath=false keeps non-ASCII names
	# as they are, so they match the rules below.
	if ! files=$(git -c core.quotePath=false diff --no-renames --name-only HEAD^1 HEAD 2>/dev/null); then
		echo "::warning::could not list the changed files; running every job"
		emit_all true
	fi
fi

declare -A on
for a in "${areas[@]}"; do on[$a]=false; done

while IFS= read -r f; do
	[ -n "$f" ] || continue
	# Prose anywhere (e2e/README.md, web/*/README.md) changes no test.
	case "$f" in
	*.md) continue ;;
	esac
	case "$f" in
	.github/workflows/* | .github/ci/*) emit_all true ;;
	esac
	matched=false
	# Go code, its tests, migrations, test data and the tools built with it.
	case "$f" in
	*.go | go.mod | go.sum | Makefile | .golangci.yml | cmd/* | internal/* | tools/* | testdata/*)
		on[go]=true matched=true ;;
	esac
	case "$f" in
	*_test.go | internal/*/testdata/* | tools/*) ;;
	*.go | internal/* | cmd/*) on[e2e]=true; add_shards drive; go_shards "$f" ;;
	go.mod | go.sum) on[e2e]=true; add_shards all ;;
	esac
	# The storage layer and its upgrade path: the S3 backends and upgrade tests.
	case "$f" in
	internal/store/* | internal/blobstore/* | internal/backup/* | tools/upgradetest/*) on[store]=true ;;
	esac
	case "$f" in
	internal/keycloak/* | internal/server/*keycloak* | internal/server/*realm* | e2e/scripts/keycloak-setup.sh) on[keycloak]=true ;;
	esac
	case "$f" in
	web/Caddyfile | Dockerfile | .dockerignore) on[onprem]=true matched=true ;;
	esac
	case "$f" in
	deploy/monitoring/*) on[monitoring]=true matched=true ;;
	esac
	case "$f" in
	web/* | sdk/* | e2e/packages/*) on[node]=true on[e2e]=true matched=true ;;
	esac
	# The e2e builds' scripts, which web/scripts/build-steps.test.mjs keeps in step with the image's.
	case "$f" in
	e2e/scripts/build-client.sh | e2e/scripts/build-docs.sh) on[node]=true ;;
	esac
	# Web pages we add to Proton's apps: the shards that use each one. Shared
	# parts (build scripts, locales, crypto) and anything unlisted run them all.
	case "$f" in
	web/office/*) add_shards photos-office ;;
	web/apps/*) add_shards apps account ;;
	web/activity/*) add_shards drive ;;
	web/account-settings/* | web/pqc/*) add_shards account ;;
	web/org-overview/* | web/org-setup/* | web/outside-sharing/* | web/org-sessions/* | web/session-limit/*) add_shards organizations ;;
	web/org-sso/*) add_shards operator organizations ;;
	web/shared-drives/*) add_shards sharing offboarding ;;
	web/nextcloud/*) add_shards nextcloud ;;
	web/watermark/* | web/link-email-codes/* | sdk/watermark/*) add_shards watermark-mail ;;
	web/audit/*) ;; # the npm audit gate, run by the Node tests and security.yml
	web/* | sdk/* | e2e/packages/*) add_shards all ;;
	esac
	# Any change to what the apps run gets the key journeys in Firefox, WebKit
	# (Safari) and Edge as well as Chromium.
	case "$f" in
	web/audit/*) ;;
	web/* | sdk/* | e2e/packages/*) add_shards firefox webkit edge ;;
	esac
	case "$f" in
	web/* | e2e/webclients.lock | e2e/docs-webclients.lock | e2e/scripts/*deps*.mjs) on[webdeps]=true ;;
	esac
	case "$f" in
	e2e/package.json | e2e/package-lock.json | tools/cryptovectors/package*.json) on[repodeps]=true ;;
	esac
	# A spec runs its own shard; the rest of the rig runs them all.
	case "$f" in
	e2e/tests/*.spec.ts)
		on[e2e]=true matched=true
		spec=$(basename -- "$f" .spec.ts)
		shard=$(jq -r --arg s "$spec" '.[] | select(.specs | split(" ") | map(split("+")) | flatten | index($s)) | .shard' "$root/.github/ci/e2e-shards.json")
		if [ -n "$shard" ]; then add_shards $shard; fi ;;
	e2e/*) on[e2e]=true matched=true; add_shards all ;;
	esac
	# Covered by the jobs that always run (make test, make coverage, docker),
	# or prose.
	case "$f" in
	*.md | docs/* | LICENSE* | .gitignore | .github/* | deploy/* | Dockerfile* | .dockerignore) matched=true ;;
	esac
	if [ "$matched" = false ]; then on[go]=true on[e2e]=true; add_shards drive; fi
done <<<"$files"

for a in "${areas[@]}"; do echo "$a=${on[$a]}" >>"$out"; done
if [ -n "${shards[all]:-}" ]; then
	echo "e2e_shards=all" >>"$out"
else
	echo "e2e_shards=${!shards[*]}" >>"$out"
fi
