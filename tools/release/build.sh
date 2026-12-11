#!/usr/bin/env bash
# Build the release archives of the vaultdrive binary, reproducibly.
#
#   tools/release/build.sh v0.2.0 dist/
#
# Writes dist/vaultdrive_<version>_<os>_<arch>.tar.gz (.zip for Windows) and
# dist/SHA256SUMS. The same commit and Go toolchain (go.mod's toolchain line)
# give the same bytes: -trimpath, no build ID, no VCS stamp, and archives with
# fixed order, owner and times (SOURCE_DATE_EPOCH, by default the commit time).
# .github/workflows/release.yml builds twice and compares. See docs/releasing.md.
set -euo pipefail

version="${1:?usage: tools/release/build.sh <version> <out-dir>}"
out="${2:?usage: tools/release/build.sh <version> <out-dir>}"
root="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$root"
export SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct)}"
platforms="${PLATFORMS:-linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64}"

mkdir -p "$out"
out="$(cd "$out" && pwd)"
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT

for p in $platforms; do
	os="${p%/*}" arch="${p#*/}"
	name="vaultdrive_${version#v}_${os}_${arch}"
	dir="$stage/$name"
	mkdir -p "$dir"
	exe=vaultdrive
	[ "$os" = windows ] && exe=vaultdrive.exe
	CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -buildvcs=false \
		-ldflags "-s -w -buildid= -X github.com/naifqarni/vaultdrive/internal/server.Version=$version" \
		-o "$dir/$exe" ./cmd/vaultdrive
	for f in LICENSE NOTICE README.md CHANGELOG.md; do
		[ -f "$f" ] && cp "$f" "$dir/"
	done
	find "$dir" -exec touch -h -d "@$SOURCE_DATE_EPOCH" {} +
	if [ "$os" = windows ]; then
		rm -f "$out/$name.zip"
		(cd "$stage" && find "$name" -print | LC_ALL=C sort | TZ=UTC zip -q -X -D "$out/$name.zip" -@)
	else
		(cd "$stage" && find "$name" -print0 | LC_ALL=C sort -z |
			tar --null --no-recursion -T - --owner=0 --group=0 --numeric-owner \
				--mtime="@$SOURCE_DATE_EPOCH" --format=gnu -cf - | gzip -n -9 >"$out/$name.tar.gz")
	fi
	echo "built $name"
done

(cd "$out" && sha256sum vaultdrive_* | LC_ALL=C sort -k2 >SHA256SUMS)
cat "$out/SHA256SUMS"
