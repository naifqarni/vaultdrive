#!/usr/bin/env bash
# Fail when a GitHub Action or a Dockerfile base image is referenced by a tag
# alone. Tags can be moved to other code (as happened to tj-actions and
# trivy-action); a commit SHA or an image digest cannot. Dependabot keeps the
# pins current (.github/dependabot.yml). Run by .github/workflows/security.yml.
#
#   uses: owner/repo@<40-hex sha> # vX.Y.Z      (local ./ actions are exempt)
#   FROM image:tag@sha256:<64 hex>             (build stages and scratch are exempt)
#   # syntax=docker/dockerfile:X@sha256:<64 hex>
set -euo pipefail
cd "$(dirname "$0")/../.."
bad=0

while IFS= read -r line; do
	file=${line%%:*}
	rest=${line#*:}
	n=${rest%%:*}
	ref=$(sed -E 's/.*uses:[[:space:]]*["'\'']?([^"'\''[:space:]#]+).*/\1/' <<<"$rest")
	case "$ref" in
	./* | docker://*@sha256:*) continue ;;
	esac
	if ! [[ "$ref" =~ @[0-9a-f]{40}$ ]]; then
		echo "$file:$n: action not pinned to a commit SHA: $ref"
		bad=1
	fi
done < <(grep -nE '^[[:space:]-]*uses:' .github/workflows/*.yml .github/workflows/*.yaml .github/actions/*/action.yml 2>/dev/null || true)

while IFS= read -r df; do
	stages=$(grep -iE '^FROM .* AS ' "$df" | awk '{print tolower($NF)}')
	while IFS= read -r line; do
		n=${line%%:*}
		img=$(awk '{for (i = 2; i <= NF; i++) if ($i !~ /^--/) { print $i; exit }}' <<<"${line#*:}")
		lower=$(tr '[:upper:]' '[:lower:]' <<<"$img")
		if [ "$lower" = scratch ] || grep -qxF "$lower" <<<"$stages"; then
			continue
		fi
		if ! [[ "$img" =~ @sha256:[0-9a-f]{64}$ ]]; then
			echo "$df:$n: base image not pinned to a digest: $img"
			bad=1
		fi
	done < <(grep -niE '^FROM ' "$df")
	if syntax=$(grep -m1 -iE '^# *syntax=' "$df"); then
		if ! [[ "$syntax" =~ @sha256:[0-9a-f]{64}$ ]]; then
			echo "$df:1: Dockerfile frontend not pinned to a digest: $syntax"
			bad=1
		fi
	fi
done < <(git ls-files '*Dockerfile*')

if [ "$bad" = 0 ]; then
	echo "every action and base image is pinned"
fi
exit "$bad"
