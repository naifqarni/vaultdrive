#!/usr/bin/env bash
# Runs one shard of `make test-backends` (Postgres, plus the block store in
# VAULTDRIVE_TEST_S3): backend-shard.sh <shard> <shards>, shards counted from 1.
#
# The server package is the long part (about 25 minutes on Postgres in one
# job), so its top-level tests are dealt out round-robin by sorted name; each
# shard runs its share with -run. Shard 1 also runs the other packages, which
# are short, unless SERVER_ONLY=1 (the pull request check, whose "make test"
# job runs them). Every test runs in exactly one shard.
set -euo pipefail

shard=${1:?shard}
shards=${2:?shards}
if ! [ "$shard" -ge 1 ] 2>/dev/null || ! [ "$shard" -le "$shards" ]; then
	echo "shard must be 1..$shards, got $shard" >&2
	exit 2
fi

tests=$(go test -list '^Test' ./internal/server/ | grep '^Test' | sort)
pick=$(awk -v s="$shard" -v n="$shards" '(NR - 1) % n == s - 1' <<<"$tests" | paste -sd'|' -)
if [ -z "$pick" ]; then
	echo "shard $shard of $shards has no server tests" >&2
	exit 1
fi
echo "shard $shard of $shards: $(wc -w <<<"${pick//|/ }") of $(wc -l <<<"$tests") server tests"

if [ "$shard" = 1 ] && [ "${SERVER_ONLY:-}" != 1 ]; then
	go test -count=1 -timeout 30m ./internal/store/ ./internal/blobstore/... ./internal/backup/ ./cmd/vaultdrive/
fi
go test -count=1 -timeout "${SHARD_TIMEOUT:-30m}" -run "^(${pick})\$" ./internal/server/
