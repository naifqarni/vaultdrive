#!/usr/bin/env bash
# Print the CHANGELOG.md section of a release, for its GitHub release notes.
# Fails when the section is missing or empty, so a release cannot be cut
# without its changelog entry.
#
#   tools/release/notes.sh v0.2.0-beta.1
set -euo pipefail

version="${1:?usage: tools/release/notes.sh <version>}"
version="${version#v}"
changelog="${CHANGELOG:-$(cd "$(dirname "$0")/../.." && pwd)/CHANGELOG.md}"

body="$(awk -v v="$version" '
	/^## \[/ {
		if (found) exit
		if (index($0, "## [" v "]") == 1) { found = 1; next }
	}
	found && !/^\[[^]]+\]: https?:/ { print }
' "$changelog")"

if [ -z "$(printf '%s' "$body" | tr -d '[:space:]')" ]; then
	echo "tools/release/notes.sh: CHANGELOG.md has no section \"## [$version]\" (move the Unreleased entries under it)" >&2
	exit 1
fi
printf '%s\n' "$body" | sed -e '/./,$!d'
