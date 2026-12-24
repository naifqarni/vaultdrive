#!/usr/bin/env bash
# The CNSA 2.0 profile's OpenPGP algorithms for the web apps (docs/crypto-cnsa.md).
#
#   web/openpgp/build.sh <WebClients checkout with node_modules installed>
#
# Proton's apps use @protontech/openpgp (OpenPGP.js 6.3.1), which implements Proton's standard
# post-quantum keys (ML-KEM-768 + X25519, ML-DSA-65 + Ed25519) but not the NIST-curve composites
# of draft-ietf-openpgp-nist-bp-comp. This builds the same release from its source
# (github.com/ProtonMail/openpgpjs, tag @proton/v6.3.1) with web/openpgp/cnsa.patch, which adds
#   38  ML-KEM-1024 + ECDH NIST P-521
#   42  ML-DSA-87 + ECDSA NIST P-521
# (key generation with `type: 'pqc-cnsa'`), and puts its dist/ in place of the published one in
# the checkout's node_modules. Without the patch the build is byte-identical to the published
# browser bundle, which is how the pinned source was checked.
#
# The files are replaced, not edited in place: pnpm hard-links node_modules to its shared store.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
wc="${1:?usage: web/openpgp/build.sh <WebClients checkout>}"
tag='@proton/v6.3.1'
commit=36198c3369ab8d4a02d70372d62f1aa8bc247dcb
cache="${OPENPGP_BUILD_CACHE:-$here/.cache}"
src="$cache/openpgpjs"
# The date in the banner of the published @protontech/openpgp 6.3.1 files (see below).
banner_date=2026-07-31

# The build is reproducible, so its output is pinned too: the sha256 over the sha256 of every
# file in dist/ but the published type declarations. Update it with cnsa.patch or the tag (the
# error below prints the new value; check the change before taking it).
dist_sha256=4b0bd86c83462b0af2f17fe567d02a604031b590696ec207e14763d5d28d47af
dist_digest() { # <dist dir>
    (cd "$1" && find . -type f ! -name .vaultdrive-cnsa ! -path './types/*' -print0 | LC_ALL=C sort -z | xargs -0 sha256sum | sha256sum | cut -d' ' -f1)
}

# A copy already built from this commit and patch, whose files still match the pinned digest, is
# left alone, so a second run on the same node_modules (web/build.sh keeps it between runs,
# web/Dockerfile in its drive-deps layer) is quick.
stamp="$commit $(sha256sum "$here/cnsa.patch" | cut -d' ' -f1)"
built=0 total=0
for pkg in "$wc"/node_modules/.pnpm/@protontech+openpgp@6.3.1*/node_modules/@protontech/openpgp; do
    [ -d "$pkg/dist" ] || continue
    total=$((total + 1))
    if [ "$(cat "$pkg/dist/.vaultdrive-cnsa" 2>/dev/null)" = "$stamp" ] && [ "$(dist_digest "$pkg/dist")" = "$dist_sha256" ]; then
        built=$((built + 1))
    fi
done
if [ "$total" -gt 0 ] && [ "$built" = "$total" ]; then
    echo "openpgp: CNSA algorithms (38, 42) already built into $total copies of @protontech/openpgp"
    exit 0
fi

mkdir -p "$cache"
if [ ! -d "$src/.git" ]; then
    git init -q "$src"
    git -C "$src" remote add origin https://github.com/ProtonMail/openpgpjs.git
fi
if [ "$(git -C "$src" rev-parse -q --verify HEAD 2>/dev/null || true)" != "$commit" ]; then
    git -C "$src" fetch -q --depth 1 origin "refs/tags/$tag"
    git -C "$src" checkout -q -f FETCH_HEAD
fi
[ "$(git -C "$src" rev-parse HEAD)" = "$commit" ] || { echo "openpgp: $tag is not $commit" >&2; exit 1; }
git -C "$src" checkout -q -- .
git -C "$src" apply "$here/cnsa.patch"
# rollup.config.js stamps the day of the build into every file's banner, which would make the
# digest above depend on the calendar. Stamp the release's own date instead (the one in the
# published 6.3.1 bundle), so every machine builds the same bytes on any day. Fails if upstream
# changes that line, rather than quietly building with today's date.
node -e '
const fs = require("fs"), f = process.argv[1], d = process.argv[2];
const from = "${new Date().toISOString().split(\x27T\x27)[0]}";
const s = fs.readFileSync(f, "utf8");
if (s.split(from).length !== 2) { console.error("openpgp: the banner date in " + f + " is not where it was"); process.exit(1); }
fs.writeFileSync(f, s.split(from).join(d));
' -- "$src/rollup.config.js" "$banner_date"
rm -rf "$src/dist"
(cd "$src" && npm ci --ignore-scripts --no-audit --no-fund >/dev/null && npx rollup --config >/dev/null 2>&1)
got="$(dist_digest "$src/dist")"
if [ "$got" != "$dist_sha256" ]; then
    echo "openpgp: the build's dist/ is $got, not the pinned $dist_sha256" >&2
    exit 1
fi

n=0
for pkg in "$wc"/node_modules/.pnpm/@protontech+openpgp@6.3.1*/node_modules/@protontech/openpgp; do
    [ -d "$pkg/dist" ] || continue
    rm -rf "$pkg/dist.cnsa" && cp -r "$src/dist" "$pkg/dist.cnsa"
    # The published type declarations (the rollup build makes none).
    [ -d "$pkg/dist/types" ] && cp -r "$pkg/dist/types" "$pkg/dist.cnsa/types"
    echo "$stamp" > "$pkg/dist.cnsa/.vaultdrive-cnsa"
    rm -rf "$pkg/dist" && mv "$pkg/dist.cnsa" "$pkg/dist"
    n=$((n + 1))
done
[ "$n" -gt 0 ] || { echo "openpgp: no @protontech/openpgp@6.3.1 in $wc/node_modules" >&2; exit 1; }
echo "openpgp: CNSA algorithms (38, 42) built into $n copies of @protontech/openpgp"
