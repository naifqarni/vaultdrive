#!/usr/bin/env bash
# Makes the on-premises release bundle: a tarball with compose.yaml, install.sh, vaultdrivectl
# and the guides, and with --offline the container images as well, for machines without
# internet access (docs/install.md, "Air-gapped install").
#
#   deploy/onprem/bundle.sh --version v0.9.0                       # online bundle
#   deploy/onprem/bundle.sh --version v0.9.0 --offline --pull      # with the images
#
# The images must exist locally under REGISTRY/vaultdrive:VERSION and
# REGISTRY/vaultdrive-web:VERSION (built, or fetched with --pull).
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
version="" registry=ghcr.io/naifqarni offline=0 pull=0 out="$root/dist"
postgres_image=postgres:17-alpine
while [ $# -gt 0 ]; do
	case "$1" in
	--version) version=${2:?}; shift ;;
	--registry) registry=${2%/}; shift ;;
	--offline) offline=1 ;;
	--pull) pull=1 ;;
	--out) out=${2:?}; shift ;;
	--postgres-image) postgres_image=${2:?}; shift ;;
	-h | --help) sed -n '2,11p' "$0"; exit 0 ;;
	*) echo "unknown option $1" >&2; exit 2 ;;
	esac
	shift
done
[ -n "$version" ] || { echo "--version is required" >&2; exit 2; }

name="vaultdrive-onprem-$version"
[ "$offline" = 1 ] && name="$name-offline"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
dir="$work/vaultdrive-$version"
mkdir -p "$dir/docs" "$out"

cp "$root"/deploy/onprem/{compose.yaml,install.sh,vaultdrivectl,vaultdrive.env.example,README.md} "$dir/"
chmod 755 "$dir/install.sh" "$dir/vaultdrivectl"
for doc in install configuration sizing admin monitoring storage self-hosting two-factor-and-recovery security-review; do
	[ -f "$root/docs/$doc.md" ] && cp "$root/docs/$doc.md" "$dir/docs/"
done
cp "$root/NOTICE" "$dir/" 2>/dev/null || true
cat >"$dir/release.env" <<EOF
# The images this bundle was made for. install.sh reads it.
VAULTDRIVE_VERSION=$version
VAULTDRIVE_REGISTRY=$registry
VAULTDRIVE_POSTGRES_IMAGE=$postgres_image
EOF

if [ "$offline" = 1 ]; then
	mkdir -p "$dir/images"
	for img in "$registry/vaultdrive:$version" "$registry/vaultdrive-web:$version" "$postgres_image"; do
		[ "$pull" = 1 ] && docker pull --platform linux/amd64 "$img"
		docker image inspect "$img" >/dev/null || { echo "image $img is not here; build it or pass --pull" >&2; exit 1; }
		file=$(basename "${img%%:*}").tar.gz
		echo "saving $img -> images/$file"
		docker save "$img" | gzip -1 >"$dir/images/$file"
	done
	(cd "$dir/images" && sha256sum ./*.tar.gz >SHA256SUMS)
fi

tar -C "$work" -czf "$out/$name.tar.gz" "vaultdrive-$version"
(cd "$out" && sha256sum "$name.tar.gz" >"$name.tar.gz.sha256")
echo "$out/$name.tar.gz"
