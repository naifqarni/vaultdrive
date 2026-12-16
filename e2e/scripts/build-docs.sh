#!/usr/bin/env bash
# Builds Proton Docs (applications/docs) and its editor (applications/docs-editor) from
# Proton's open-source WebClients, in standalone mode with the API at the same-origin path /api,
# the same way build-client.sh builds Drive. serve-client.mjs serves them next to Drive.
#
# Output: <cache>/docs-WebClients/applications/{docs,docs-editor}/dist
#
# Why a different WebClients commit than Drive (docs-webclients.lock explains the pin): newer
# commits take the whole editor from @proton-docs/docs-editor, a package published only on
# Proton's private registry. The pinned commit is the last one with the editor in
# applications/docs-editor/src. stub-docs-deps.mjs replaces the three @proton-docs packages,
# which that commit only uses behind feature flags that stay off.
#
# Needs: git, Node.js and pnpm at the versions in docs-webclients.lock, and registry.npmjs.org.
# pkg.protontech.ch is not needed.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck disable=SC1091
source "$here/docs-webclients.lock"

cache="${E2E_CACHE_DIR:-$here/.cache}"
src="$cache/docs-WebClients"

node_major="$(node -p 'process.versions.node.split(".")[0]')"
if [ "$node_major" != "${NODE_VERSION%%.*}" ]; then
    echo "build-docs: Node $NODE_VERSION is required (found $(node -v))." >&2
    exit 1
fi
pnpm=(npx -y "pnpm@$PNPM_VERSION")

mkdir -p "$cache"
if [ ! -d "$src/.git" ]; then
    git init -q "$src"
    git -C "$src" remote add origin https://github.com/ProtonMail/WebClients.git
fi
if [ "$(git -C "$src" rev-parse -q --verify HEAD 2>/dev/null || true)" != "$WEBCLIENTS_COMMIT" ]; then
    git -C "$src" fetch -q --depth 1 origin "$WEBCLIENTS_COMMIT"
    git -C "$src" checkout -q -f FETCH_HEAD
fi

# Optional: BRAND_DOMAIN=example.com (and BRAND_NAME, default vaultdrive) rebrands the apps for a
# real deployment: names, logos, favicons, and links to Proton sites pointed at that domain.
# brand.mjs explains. Sources are reset first so an unbranded build stays unbranded.
git -C "$src" checkout -q -- applications packages
# Install-only patches, reset first so the script can run again.
git -C "$src" checkout -q -- pnpm-lock.yaml pnpm-workspace.yaml .npmrc \
    applications/docs/package.json applications/docs-editor/package.json \
    packages/docs-core/lib/Realtime/getWebSocketServerURL.ts
node "$here/scripts/prune-internal-deps.mjs" "$src"
node "$here/scripts/stub-docs-deps.mjs" "$src"
# Watermarks over the document viewer (docs/watermark.md, "Proton Docs").
node "$here/../web/scripts/watermark-docs.mjs" "$src"
# One new document per "New document" (web/scripts/docs-create-once.mjs explains).
node "$here/../web/scripts/docs-create-once.mjs" "$src"
# The app switcher every app shares (web/scripts/app-switcher.mjs).
node "$here/../web/scripts/app-switcher.mjs" "$src" --packages-only
if [ -n "${BRAND_DOMAIN:-}" ]; then
    node "$here/scripts/brand.mjs" "$src"
    # A branded build is a deployment: take out Proton's other products, plans and support links.
    node "$here/../web/scripts/minimal.mjs" "$src" docs docs-editor
fi
# Every @protontech package Docs needs is on registry.npmjs.org too, byte for byte the same,
# so the lockfile's hashes still check out.
sed -i 's#^@protontech:registry=.*#@protontech:registry=https://registry.npmjs.org/#' "$src/.npmrc"

cd "$src"
# @proton/activation is imported by @proton/components (the contacts drawer) without being one of
# its declared dependencies, so a filtered install would skip its node_modules. Name it too.
filters=(--filter 'proton-docs...' --filter 'proton-docs-editor...' --filter '@proton/activation...')
CI=1 "${pnpm[@]}" install --frozen-lockfile --ignore-scripts "${filters[@]}"
"${pnpm[@]}" rebuild "${filters[@]}"

# Same Drive SDK patch as build-client.sh: follow the page's protocol for the API host.
for sdk_config in node_modules/.pnpm/@protontech+drive-sdk@*/node_modules/@protontech/drive-sdk/dist/config.js; do
    if ! grep -qF 'location?.protocol' "$sdk_config"; then
        grep -q '`https://${config.baseUrl}`' "$sdk_config" || {
            echo "build-docs: $sdk_config no longer has the https base URL; check the SDK patch." >&2
            exit 1
        }
        sed -i 's#`https://${config.baseUrl}`#`${globalThis.location?.protocol === "http:" ? "http" : "https"}://${config.baseUrl}`#' "$sdk_config"
    fi
done

# The one source change: the Docs client always opens its realtime websocket with wss://.
# The rig serves over plain http, so use ws:// when the page itself is http. Over https nothing
# changes.
ws_url=packages/docs-core/lib/Realtime/getWebSocketServerURL.ts
grep -q '`wss://${newHostname}' "$ws_url" || {
    echo "build-docs: $ws_url no longer builds a wss:// URL; check the websocket patch." >&2
    exit 1
}
sed -i 's#`wss://${newHostname}#`${window.location.protocol === "http:" ? "ws" : "wss"}://${newHostname}#' "$ws_url"

# Development builds on purpose, as for Drive: the standalone sign-in page is only added to them.
for app in docs docs-editor; do
    (
        cd "applications/$app"
        rm -rf dist
        TS_NODE_PROJECT="../../tsconfig.webpack.json" "${pnpm[@]}" exec proton-pack build \
            --appMode=standalone \
            --api /api \
            --babelLoader \
            --noLogicalScss \
            --no-sri
        test -f dist/index.html
    )
done
test -f applications/docs/dist/login.html
echo "build-docs: built $src/applications/docs/dist and $src/applications/docs-editor/dist"
