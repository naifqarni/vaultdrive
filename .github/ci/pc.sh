#!/usr/bin/env bash
# Where this run's jobs go: the maintainer's PC while its runner is on
# (docs/ci-runner.md), GitHub's machines otherwise. Writes to $GITHUB_OUTPUT
# (or stdout), for runs-on:
#
#   runner=vaultdrive-pc   big=vaultdrive-pc-big     # big: the web app builds
#   runner=ubuntu-latest   big=ubuntu-latest
#
# The PC renews the repository variable CI_PC, "on <unix time>", every minute
# and sets it to "off" when it stops. Anything but a fresh, well-formed value
# means GitHub's machines. So does a pull request from a fork, or a run by
# anyone but the repository's owner. This only routes: what keeps foreign code
# off the PC is on the PC.
set -euo pipefail

out=${GITHUB_OUTPUT:-/dev/stdout}
hosted() {
	echo "GitHub's machines: $1"
	printf 'runner=ubuntu-latest\nbig=ubuntu-latest\n' >>"$out"
	exit 0
}

case "${GITHUB_EVENT_NAME:-}" in
pull_request)
	[ "${PR_REPO:-}" = "$GITHUB_REPOSITORY" ] || hosted "a pull request from a fork"
	[ "${PR_AUTHOR:-}" = "$GITHUB_REPOSITORY_OWNER" ] || hosted "not the owner's pull request"
	;;
push | workflow_dispatch) ;;
*) hosted "event ${GITHUB_EVENT_NAME:-unknown}" ;;
esac
for who in "${GITHUB_ACTOR:-}" "${GITHUB_TRIGGERING_ACTOR:-}"; do
	[ "$who" = "$GITHUB_REPOSITORY_OWNER" ] || hosted "started by ${who:-nobody}"
done
[[ "${CI_PC:-off}" =~ ^on\ ([0-9]{10})$ ]] || hosted "the PC is off"
age=$(($(date +%s) - BASH_REMATCH[1]))
[ "$age" -ge -60 ] && [ "$age" -le 180 ] || hosted "the PC was last seen $age s ago"

echo "the PC"
printf 'runner=vaultdrive-pc\nbig=vaultdrive-pc-big\n' >>"$out"
