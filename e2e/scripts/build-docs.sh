#!/usr/bin/env bash
# Builds Proton Docs (applications/docs) and its editor (applications/docs-editor) from
# Proton's open-source WebClients, in standalone mode with the API at the same-origin path /api,
# the same way build-client.sh builds Drive. serve-client.mjs serves them next to Drive.
#
# The checkout, its patches and its install are web/build.sh's docs part (docs_source in
# web/build-steps.sh). Only the build differs: development mode and standalone (the sign-in page
# the specs use), --no-sri, and the plain-http fixes below for the SDK and the websocket.
#
# Output: <cache>/docs-WebClients/applications/{docs,docs-editor}/dist
#
# Why a different WebClients commit than Drive (docs-webclients.lock explains the pin): newer
# commits take the whole editor from @proton-docs/docs-editor, a package published only on
# Proton's private registry. The pinned commit is the last one with the editor in
# applications/docs-editor/src. stub-docs-deps.mjs replaces the three @proton-docs packages,
# which that commit only uses behind feature flags that stay off.
#
# Needs: git, Node.js at the version in docs-webclients.lock (pnpm is run through npx), and
# github.com and registry.npmjs.org. pkg.protontech.ch is not needed.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
repo="$(cd "$here/.." && pwd)"
# shellcheck disable=SC1091
source "$here/docs-webclients.lock"
cache="${E2E_CACHE_DIR:-$here/.cache}"
src="$cache/docs-WebClients"
export NODE_OPTIONS="${NODE_OPTIONS:---max-old-space-size=8192}"
export SENTRYCLI_SKIP_DOWNLOAD="${SENTRYCLI_SKIP_DOWNLOAD:-1}"

# checkout, check_node and npmjs_protontech (web/build-deps.sh); docs_source, the patches and
# install of web/build.sh's docs part (web/build-steps.sh).
# shellcheck source=web/build-deps.sh
source "$repo/web/build-deps.sh"
# shellcheck source=web/build-steps.sh
source "$repo/web/build-steps.sh"

check_node "$NODE_VERSION"
pnpm=(npx -y "pnpm@$PNPM_VERSION")
mkdir -p "$cache"
checkout "$src" "$WEBCLIENTS_COMMIT"
docs_source "$src"

cd "$src"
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

# e2e only: the Docs client always opens its realtime websocket with wss://.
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
