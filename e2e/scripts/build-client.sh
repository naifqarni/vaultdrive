#!/usr/bin/env bash
# Fetches Proton's open-source WebClients at the pinned commit and builds the Drive app in
# standalone mode, with every API call going to the same-origin path /api.
#
# Output: e2e/.cache/WebClients/applications/drive/dist
#
# Needs: git, Node.js and pnpm at the versions in webclients.lock, and network access to
# registry.npmjs.org and pkg.protontech.ch (Proton's public package registry).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck disable=SC1091
source "$here/webclients.lock"

cache="${E2E_CACHE_DIR:-$here/.cache}"
src="$cache/WebClients"

node_major="$(node -p 'process.versions.node.split(".")[0]')"
if [ "$node_major" != "${NODE_VERSION%%.*}" ]; then
    echo "build-client: Node $NODE_VERSION is required (found $(node -v))." >&2
    exit 1
fi

mkdir -p "$cache"
if [ ! -d "$src/.git" ]; then
    git init -q "$src"
    git -C "$src" remote add origin https://github.com/ProtonMail/WebClients.git
fi
if [ "$(git -C "$src" rev-parse -q --verify HEAD 2>/dev/null || true)" != "$WEBCLIENTS_COMMIT" ]; then
    git -C "$src" fetch -q --depth 1 origin "$WEBCLIENTS_COMMIT"
    git -C "$src" checkout -q -f FETCH_HEAD
fi

# Patch 1 of 1: drop Proton-internal test packages that only exist on Proton's private GitLab.
# prune-internal-deps.mjs explains why. Nothing in the Drive app uses them.
git -C "$src" checkout -q -- pnpm-lock.yaml pnpm-workspace.yaml .npmrc applications/drive/package.json
node "$here/scripts/prune-internal-deps.mjs" "$src"

# Optional: E2E_NO_PROTON_REGISTRY=1 builds without pkg.protontech.ch, which is not reachable from
# every network.
#  - Every @protontech package Drive needs is also on registry.npmjs.org with byte-identical
#    tarballs, so that scope is installed from npmjs and the lockfile's hashes still check out.
#  - @proton/proton-foundation-search (Drive's in-browser search engine) exists only on Proton's
#    registry. It is replaced by a stub; search is then unavailable, nothing else changes.
if [ "${E2E_NO_PROTON_REGISTRY:-}" = 1 ]; then
    sed -i 's#^@protontech:registry=.*#@protontech:registry=https://registry.npmjs.org/#' "$src/.npmrc"
    node "$here/scripts/stub-unpublished-deps.mjs" "$src"
fi

cd "$src"
# --ignore-scripts: the root preinstall hook runs utilities/repo-rules/..., a directory that is
# not part of the public mirror. All it does is reject package managers other than pnpm.
CI=1 pnpm install --frozen-lockfile --ignore-scripts --filter 'proton-drive...'
# Run the dependency build scripts the workspace allow-lists (swc, esbuild, ...).
pnpm rebuild --filter 'proton-drive...'

cd applications/drive
rm -rf dist
# Development mode on purpose: the standalone sign-in page (/login) is only added to
# non-production builds. --api /api keeps API_URL relative, so the same build can be pointed
# at any server by the proxy in serve-client.mjs.
TS_NODE_PROJECT="../../tsconfig.webpack.json" pnpm exec proton-pack build \
    --app-mode=standalone \
    --api /api \
    --handle-support-and-errors \
    --convert-logical-css \
    --no-sri

test -f dist/index.html && test -f dist/login.html && test -f dist/urls.html
echo "build-client: built $(pwd)/dist"
