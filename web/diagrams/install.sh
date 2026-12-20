#!/usr/bin/env bash
# Installs the diagram editor into a built Drive app:
#
#   web/diagrams/install.sh <drive-dist-dir>
#
# writes <drive-dist-dir>/assets/office/drawio/:
#   editor.html, guard.js        our page around draw.io (web/diagrams), Apache-2.0
#   js/PreConfig.js, PostConfig.js  our settings for draw.io, replacing its own
#   js/, styles/, resources/...  draw.io's web app, from its release build (draw.war), Apache-2.0
#
# It goes under assets/office because the office editor's host (office.<domain>) is the sandbox
# for the editors that hold decrypted files: the same origin, the same Content-Security-Policy and
# the same routing (web/Caddyfile, office_headers). Run it after web/office/install.sh, which
# empties assets/office.
#
# Downloads are cached in $DIAGRAMS_CACHE (default web/.cache/diagrams). Needs curl, unzip,
# sha512sum.
#
# Supply chain: the editor sees every decrypted diagram it opens, so this download is as trusted
# as our own code. It is pinned by SHA-512 and refused if it differs; bumping it is a security
# review (web/diagrams/README.md, "Updating draw.io").
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dist="${1:?usage: web/diagrams/install.sh <drive-dist-dir>}"
cache="${DIAGRAMS_CACHE:-$here/../.cache/diagrams}"

DRAWIO_VERSION="v33.0.2"
DRAWIO_SHA512="43975188cc1b19804d8d019b24c96d4f0989f23d6ea1e05b7faf145a15250ef1532358c08fd9748333f50a4dd39322462e52e747d3a02aa00be0c2a96c2f897b"

mkdir -p "$cache"
war="$cache/draw-$DRAWIO_VERSION.war"
if ! { [ -f "$war" ] && echo "$DRAWIO_SHA512  $war" | sha512sum -c --status; }; then
    url="https://github.com/jgraph/drawio/releases/download/$DRAWIO_VERSION/draw.war"
    echo "diagrams: downloading $url"
    curl -fsSL --retry 4 -o "$war.part" "$url"
    if ! echo "$DRAWIO_SHA512  $war.part" | sha512sum -c --status; then
        echo "diagrams: $url does not match its pinned SHA-512" >&2
        rm -f "$war.part"
        exit 1
    fi
    mv "$war.part" "$war"
fi

if [ ! -d "$dist/assets/office" ]; then
    echo "diagrams: $dist/assets/office is missing; run web/office/install.sh first" >&2
    exit 1
fi
out="$dist/assets/office/drawio"
rm -rf "$out"
mkdir -p "$out"
unzip -q "$war" -d "$out"

# Parts that are not used here, or that would be a way around the setup (web/diagrams/README.md,
# "Security"), are left out: the Java servlets and their settings, the service worker and its
# cache, draw.io's own pages (only editor.html is a page here), the cloud-storage connectors and
# integrations, the plugins, the development sources (dev mode loads js/diagramly) and source maps.
rm -rf "$out/WEB-INF" "$out/META-INF" "$out/connect" "$out/js/onedrive" "$out/js/integrate.min.js" \
    "$out/plugins" "$out/js/diagramly" "$out/js/embed.dev.js" "$out"/js/export*.js
rm -f "$out"/service-worker.js* "$out"/workbox-*.js* "$out"/*.html "$out/embed2.js" "$out"/*.json
find "$out" -name '*.map' -delete

# Cache busting: draw.io's files are not content-hashed; our page names its own scripts with
# ?v=<hash of our files and draw.io's version>. editor.html itself is served with no-cache.
version="$(cat "$here/editor.html" "$here/guard.js" "$here/PreConfig.js" "$here/PostConfig.js" | sha256sum | cut -c1-12)-$DRAWIO_VERSION"
sed "s/@VERSION@/$version/g" "$here/editor.html" > "$out/editor.html"
cp "$here/guard.js" "$out/guard.js"
cp "$here/PreConfig.js" "$out/js/PreConfig.js"
cp "$here/PostConfig.js" "$out/js/PostConfig.js"
cp "$here/LICENSE.md" "$out/LICENSE.md"
echo "diagrams: draw.io $DRAWIO_VERSION installed in $out ($(du -sh "$out" | cut -f1))"
