#!/usr/bin/env bash
# Fetches Proton's open-source WebClients at the pinned commit, applies exactly the patches the
# shipped image applies, and builds the Drive app in standalone mode, with every API call going
# to the same-origin path /api.
#
# Output: e2e/.cache/WebClients/applications/drive/dist
#
# E2E_APP_MODE=sso builds Drive the way Proton deploys it instead: no sign-in page of its own;
# Drive sends the browser to account.<its parent domain> (the Account app, E2E_BUILD_ACCOUNT=1),
# which signs in or signs up and hands a forked session back. That build goes to dist-sso, next
# to the standalone one, so both can be served (see serve-client.mjs).
#
# What the tests run is what customers get. The checkout, its packages and every source patch
# come from the same functions web/build.sh (web/Dockerfile) runs: drive_deps
# (web/build-deps.sh) and drive_patches (web/build-steps.sh), so Proton's add-ons are taken out
# (minimal.mjs), the Ledger look, the FSS parts, Arabic and the rest are in, exactly as in the
# image. web/scripts/build-steps.test.mjs fails if a patch is added here or there alone.
#
# The only differences from the image, all for the tests and none in what the patches change:
#   - Development builds (no NODE_ENV=production): proton-pack adds the standalone sign-in page
#     (/login), which the specs sign in on, only to those; and --no-sri.
#   - E2E_KT_TEST=1 (CI): drive_patches --kt-test, key transparency trusts a test authority
#     (web/scripts/key-transparency.mjs); deploy/proxy/package.sh refuses such a build.
#   - The Drive SDK follows the page's protocol for the API host (below), since the rig serves
#     plain http; over https nothing changes.
#   - Account and Calendar only with E2E_BUILD_ACCOUNT=1 and E2E_BUILD_CALENDAR=1; Verify never.
#
# BRAND_DOMAIN and WEB_FULL_UI do what they do for web/build.sh. E2E_NO_PROTON_REGISTRY is no
# longer needed: as in the image, @protontech packages always come from registry.npmjs.org.
#
# Needs: git, Node.js at the version in webclients.lock (pnpm is run through npx at the pinned
# version), and network access to github.com and registry.npmjs.org.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
repo="$(cd "$here/.." && pwd)"
cache="${E2E_CACHE_DIR:-$here/.cache}"
export NODE_OPTIONS="${NODE_OPTIONS:---max-old-space-size=8192}"
# The rig never uploads to Sentry, so @sentry/cli need not download its binary.
export SENTRYCLI_SKIP_DOWNLOAD="${SENTRYCLI_SKIP_DOWNLOAD:-1}"

# checkout, check_node, npmjs_protontech, drive_deps: the image's checkout and packages.
# shellcheck source=web/build-deps.sh
source "$repo/web/build-deps.sh"
# no_sentry, brand, minimal, drive_patches: the image's patches.
# shellcheck source=web/build-steps.sh
source "$repo/web/build-steps.sh"

# drive_deps starts from the pristine commit (git clean), which would take earlier builds with
# it; keep them, so a standalone and an sso build can be made one after the other.
keep="$cache/e2e-builds-kept"
rm -rf "$keep"
for d in drive/dist drive/dist-sso account/dist calendar/dist; do
    if [ -d "$cache/WebClients/applications/$d" ]; then
        mkdir -p "$keep/$(dirname "$d")"
        mv "$cache/WebClients/applications/$d" "$keep/$d"
    fi
done

drive_deps # sets src="$cache/WebClients" and pnpm

for d in drive/dist drive/dist-sso account/dist calendar/dist; do
    if [ -d "$keep/$d" ]; then
        mv "$keep/$d" "$src/applications/$d"
    fi
done
rm -rf "$keep"

if [ "${E2E_KT_TEST:-}" = 1 ]; then
    # Key transparency against a test authority, logging errors to the console (above).
    drive_patches "$src" --kt-test
else
    drive_patches "$src"
fi

cd "$src"
# e2e only: the Drive SDK turns the API host into "https://<host>/api", whatever the page's
# own protocol. The rig serves the client over plain http, so let the SDK follow the page's
# protocol instead. Over https (any real deployment) nothing changes. sed -i writes a new file,
# so pnpm's shared store is left alone.
sdk_config="$(ls -d node_modules/.pnpm/@protontech+drive-sdk@*/node_modules/@protontech/drive-sdk/dist/config.js | head -1)"
if ! grep -qF 'location?.protocol' "$sdk_config"; then
    grep -q '`https://${config.baseUrl}`' "$sdk_config" || {
        echo "build-client: $sdk_config no longer has the https base URL; check the SDK patch." >&2
        exit 1
    }
    sed -i 's#`https://${config.baseUrl}`#`${globalThis.location?.protocol === "http:" ? "http" : "https"}://${config.baseUrl}`#' "$sdk_config"
fi

cd applications/drive
app_mode="${E2E_APP_MODE:-standalone}"
case "$app_mode" in
standalone | sso) ;;
*) echo "build-client: E2E_APP_MODE must be standalone or sso" >&2; exit 1 ;;
esac
if [ "$app_mode" = sso ]; then
    # proton-pack always writes dist; keep the standalone build out of its way.
    rm -rf dist-sso dist.standalone
    if [ -d dist ]; then mv dist dist.standalone; fi
    trap '[ -d dist.standalone ] && { rm -rf dist; mv dist.standalone dist; }' EXIT
fi
rm -rf dist
# Development mode on purpose: the standalone sign-in page (/login) is only added to
# non-production builds. --api /api keeps API_URL relative, so the same build can be pointed
# at any server by the proxy in serve-client.mjs.
# No --convert-logical-css, as in web/build.sh: Drive keeps logical CSS for Arabic.
TS_NODE_PROJECT="../../tsconfig.webpack.json" "${pnpm[@]}" exec proton-pack build \
    --app-mode="$app_mode" \
    --api /api \
    --handle-support-and-errors \
    --no-sri

# The office editor's own files, under dist/assets/office.
"$repo/web/office/install.sh" dist

if [ "$app_mode" = sso ]; then
    test -f dist/index.html
    mv dist dist-sso
    echo "build-client: built $(pwd)/dist-sso"
else
    test -f dist/index.html && test -f dist/login.html && test -f dist/urls.html
    echo "build-client: built $(pwd)/dist"
fi

# Optional: E2E_BUILD_ACCOUNT=1 also builds Proton's Account app, which hosts sign-up. It is built
# the way Proton deploys it (--app-mode=sso: public sign-in and sign-up pages, which hand the new
# session to the Drive app on the sibling host drive.<domain>), again in development mode and
# with the API at /api. Unlike Drive, its webpack config needs the browser-support entries, so
# no --handle-support-and-errors. serve-client.mjs serves it for hosts named account.*.
# No --convert-logical-css either, as in web/build.sh: the Account app has Arabic, and converted
# CSS keeps every inset on the left while Proton's [dir=rtl] rules still apply (a switch's knob
# then slides out of its track over the label).
if [ "${E2E_BUILD_ACCOUNT:-}" = 1 ]; then
    cd "$src/applications/account"
    rm -rf dist
    TS_NODE_PROJECT="../../tsconfig.webpack.json" "${pnpm[@]}" exec proton-pack build \
        --app-mode=sso \
        --version-scheme=semver \
        --api /api \
        --no-sri
    test -f dist/index.html
    echo "build-client: built $(pwd)/dist"
fi

# Optional: E2E_BUILD_CALENDAR=1 also builds Proton's Calendar app, the way Proton deploys it
# (--app-mode=sso: it signs in through the Account app, E2E_BUILD_ACCOUNT=1, like Drive in SSO
# mode), in development mode with the API at /api. serve-client.mjs serves it for calendar.*
# hosts, with the image's patches (minimal.mjs section 6 takes out its offers, Zoom, Proton Meet
# and booking pages).
if [ "${E2E_BUILD_CALENDAR:-}" = 1 ]; then
    cd "$src/applications/calendar"
    rm -rf dist
    TS_NODE_PROJECT="../../tsconfig.webpack.json" "${pnpm[@]}" exec proton-pack build \
        --app-mode=sso \
        --api /api \
        --no-sri
    test -f dist/index.html
    echo "build-client: built $(pwd)/dist"
fi
