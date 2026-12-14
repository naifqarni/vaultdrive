#!/usr/bin/env bash
# Which parts of the tree a pull request touches, so CI runs only the jobs that
# can be affected (docs/quality.md, "Which checks run when"). Writes one
# name=true|false line per area to $GITHUB_OUTPUT (or stdout).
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

areas=(go store keycloak onprem monitoring node e2e webdeps repodeps)
out=${GITHUB_OUTPUT:-/dev/stdout}

emit_all() {
	for a in "${areas[@]}"; do echo "$a=$1" >>"$out"; done
	exit 0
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
	case "$f" in
	.github/workflows/* | .github/ci/*) emit_all true ;;
	esac
	matched=false
	# Go code, its tests, migrations, test data and the tools built with it.
	case "$f" in
	*.go | go.mod | go.sum | Makefile | .golangci.yml | cmd/* | internal/* | tools/* | testdata/*)
		on[go]=true on[e2e]=true matched=true ;;
	esac
	# The storage layer and its upgrade path: the S3 backends and upgrade tests.
	case "$f" in
	internal/store/* | internal/blobstore/* | internal/backup/* | tools/upgradetest/*) on[store]=true ;;
	esac
	case "$f" in
	internal/keycloak/* | internal/server/*keycloak* | internal/server/*realm* | e2e/scripts/keycloak-setup.sh) on[keycloak]=true ;;
	esac
	case "$f" in
	deploy/onprem/* | deploy/helm/* | web/Caddyfile | Dockerfile | .dockerignore) on[onprem]=true matched=true ;;
	esac
	case "$f" in
	deploy/monitoring/*) on[monitoring]=true matched=true ;;
	esac
	case "$f" in
	web/* | sdk/* | e2e/packages/*) on[node]=true on[e2e]=true matched=true ;;
	esac
	case "$f" in
	web/* | e2e/webclients.lock | e2e/docs-webclients.lock | e2e/scripts/*deps*.mjs) on[webdeps]=true ;;
	esac
	case "$f" in
	e2e/package.json | e2e/package-lock.json | tools/cryptovectors/package*.json) on[repodeps]=true ;;
	esac
	case "$f" in
	e2e/*) on[e2e]=true matched=true ;;
	esac
	# Covered by the jobs that always run (make test, make coverage, docker),
	# or prose.
	case "$f" in
	*.md | docs/* | LICENSE* | .gitignore | .github/* | deploy/* | Dockerfile* | .dockerignore) matched=true ;;
	esac
	if [ "$matched" = false ]; then on[go]=true on[e2e]=true; fi
done <<<"$files"

for a in "${areas[@]}"; do echo "$a=${on[$a]}" >>"$out"; done
