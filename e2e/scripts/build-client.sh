#!/usr/bin/env bash
# Fetches Proton's open-source WebClients at the pinned commit and builds the Drive app in
# standalone mode, with every API call going to the same-origin path /api.
#
# Output: e2e/.cache/WebClients/applications/drive/dist
#
# E2E_APP_MODE=sso builds Drive the way Proton deploys it instead: no sign-in page of its own;
# Drive sends the browser to account.<its parent domain> (the Account app, E2E_BUILD_ACCOUNT=1),
# which signs in or signs up and hands a forked session back. That build goes to dist-sso, next
# to the standalone one, so both can be served (see serve-client.mjs).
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

# Optional: BRAND_DOMAIN=example.com (and BRAND_NAME, default vaultdrive) rebrands the apps for a
# real deployment: names, logos, favicons, and links to Proton sites pointed at that domain.
# brand.mjs explains. Sources are reset first so an unbranded build stays unbranded.
git -C "$src" checkout -q -- applications packages

# Patch 1 of 2: drop Proton-internal test packages that only exist on Proton's private GitLab.
# prune-internal-deps.mjs explains why. Nothing in the Drive app uses them.
git -C "$src" checkout -q -- pnpm-lock.yaml pnpm-workspace.yaml .npmrc applications/drive/package.json
node "$here/scripts/prune-internal-deps.mjs" "$src"
# Transitive dependencies moved to releases that fix an advisory (patched-deps.mjs).
node "$here/scripts/patched-deps.mjs" "$src"
if [ -n "${BRAND_DOMAIN:-}" ]; then
    node "$here/scripts/brand.mjs" "$src"
    # A branded build is a deployment: take out Proton's other products, plans and support links.
    node "$here/../web/scripts/minimal.mjs" "$src" drive account calendar
    # The recovery kit PDF: our page instead of Proton's (web/scripts/recovery-kit.mjs).
    node "$here/../web/scripts/recovery-kit.mjs" "$src"
fi
# The Activity page (web/scripts/activity.mjs).
node "$here/../web/scripts/activity.mjs" "$src"
# Watermarks: previews, downloads, sharing and organization settings (web/scripts/watermark.mjs).
node "$here/../web/scripts/watermark.mjs" "$src"
# The Shared drives page (web/scripts/shared-drives.mjs).
node "$here/../web/scripts/shared-drives.mjs" "$src"
# Moving from Nextcloud (web/scripts/nextcloud-migration.mjs).
node "$here/../web/scripts/nextcloud-migration.mjs" "$src"
# The Outside sharing page for organization admins (web/scripts/outside-sharing.mjs).
node "$here/../web/scripts/outside-sharing.mjs" "$src"
# The organization Overview page for organization admins (web/scripts/org-overview.mjs).
node "$here/../web/scripts/org-overview.mjs" "$src"
# The office editor's page and entries (web/scripts/office.mjs; its files: web/office/install.sh).
node "$here/../web/scripts/office.mjs" "$src"
# The organization's Single sign-on page in the Account app (web/scripts/org-sso.mjs).
node "$here/../web/scripts/org-sso.mjs" "$src"
# The sign-in page goes to the company sign-in on organization addresses (web/scripts/org-signin.mjs).
node "$here/../web/scripts/org-signin.mjs" "$src"
# The administrator's required organization setup step (web/scripts/org-setup.mjs).
node "$here/../web/scripts/org-setup.mjs" "$src"
# The guided first use in place of Proton's welcome dialog (web/scripts/first-use.mjs).
node "$here/../web/scripts/first-use.mjs" "$src"
# Teams: the contact group editor's "Share with members as a team" checkbox.
node "$here/../web/scripts/teams.mjs" "$src"
# Post-quantum keys by default (web/scripts/pqc-default.mjs).
node "$here/../web/scripts/pqc-default.mjs" "$src"
# Post-quantum profiles, standard or CNSA, for every key (web/scripts/crypto-profile.mjs).
node "$here/../web/scripts/crypto-profile.mjs" "$src"
# Email codes on public links (web/scripts/link-email-codes.mjs).
node "$here/../web/scripts/link-email-codes.mjs" "$src"
# Encryption and keys stays reachable in the Account app (web/scripts/account-settings.mjs).
node "$here/../web/scripts/account-settings.mjs" "$src"
# "Disable user" on the Users page for every member who joined (web/scripts/member-disable.mjs).
node "$here/../web/scripts/member-disable.mjs" "$src"
# The production patches web/build.sh also applies: layout fixes, the Files page look, Arabic.
node "$here/../web/scripts/layout-fixes.mjs" "$src"
# No zod `new Function` probe under the apps' Content-Security-Policy (web/scripts/csp-fixes.mjs).
node "$here/../web/scripts/csp-fixes.mjs" "$src"
# A dialog opened again while it is still closing stays open (web/scripts/modal-reopen.mjs).
node "$here/../web/scripts/modal-reopen.mjs" "$src"
# Accessibility fixes: a live upload status, no popup on focus (web/scripts/a11y.mjs).
node "$here/../web/scripts/a11y.mjs" "$src"
# Search that keeps up with uploads and renames, and says when it is still indexing (web/scripts/search-fresh.mjs).
node "$here/../web/scripts/search-fresh.mjs" "$src"
node "$here/../web/scripts/files-look.mjs" "$src"
# One app switcher for every app, and Contacts as an app of its own (web/scripts/app-switcher.mjs).
node "$here/../web/scripts/app-switcher.mjs" "$src"
# The phone layout: top bar, bottom tabs and the + button (web/scripts/phone-layout.mjs).
node "$here/../web/scripts/phone-layout.mjs" "$src"
# No request to proton.me from the welcome dialog (web/scripts/no-desktop-check.mjs).
node "$here/../web/scripts/no-desktop-check.mjs" "$src"
# Ledger, the FSS design, as web/build.sh applies it: after the Files look and the phone layout,
# whose components it builds on (web/ledger/README.md); the guided first use imports its parts.
node "$here/../web/scripts/ledger.mjs" "$src"
node "$here/../web/scripts/ledger-drive.mjs" "$src"
# The admin pages in Ledger and the FSS parts, as web/build.sh applies them: what customers run.
node "$here/../web/scripts/admin-look.mjs" "$src"
node "$here/../web/scripts/ledger-auth.mjs" "$src"
node "$here/../web/scripts/fss-parts.mjs" "$src"
node "$here/../web/scripts/add-arabic.mjs" "$src" drive account calendar
# Key transparency against this server's log (web/scripts/key-transparency.mjs). With E2E_KT_TEST=1
# (CI's e2e build, and ci-run.sh key-transparency) the clients also trust a test authority's roots,
# skip the SCT check on loopback hosts and log errors to the console. Such a build is for the tests
# only: deploy/proxy/package.sh refuses it.
if [ "${E2E_KT_TEST:-}" = 1 ]; then
    KT_E2E_TEST=1 node "$here/../web/scripts/key-transparency.mjs" "$src"
else
    env -u KT_E2E_TEST node "$here/../web/scripts/key-transparency.mjs" "$src"
fi

# Optional: E2E_NO_PROTON_REGISTRY=1 builds without pkg.protontech.ch, which is not reachable from
# every network.
#  - Every @protontech package Drive needs is also on registry.npmjs.org with byte-identical
#    tarballs, so that scope is installed from npmjs and the lockfile's hashes still check out.
#  - @proton/proton-foundation-search (Drive's in-browser search engine) exists only on Proton's
#    registry. It is replaced by the drop-in in packages/proton-foundation-search, which
#    implements the same API in JavaScript, so search still works and still runs in the browser.
if [ "${E2E_NO_PROTON_REGISTRY:-}" = 1 ]; then
    sed -i 's#^@protontech:registry=.*#@protontech:registry=https://registry.npmjs.org/#' "$src/.npmrc"
    node "$here/scripts/replace-unpublished-deps.mjs" "$src"
fi

cd "$src"
# --ignore-scripts: the root preinstall hook runs utilities/repo-rules/..., a directory that is
# not part of the public mirror. All it does is reject package managers other than pnpm.
CI=1 pnpm install --frozen-lockfile --ignore-scripts --filter 'proton-drive...'
# Run the dependency build scripts the workspace allow-lists (swc, esbuild, ...). The rig never
# uploads to Sentry, so @sentry/cli need not download its binary (from a CDN some networks block).
SENTRYCLI_SKIP_DOWNLOAD="${SENTRYCLI_SKIP_DOWNLOAD:-1}" pnpm rebuild --filter 'proton-drive...'
# OpenPGP.js with the CNSA algorithms, and the installed packages that make keys
# (web/scripts/crypto-profile.mjs).
node "$here/../web/scripts/crypto-profile.mjs" "$src" --deps

# Patch 2 of 2: the Drive SDK turns the API host into "https://<host>/api", whatever the page's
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
TS_NODE_PROJECT="../../tsconfig.webpack.json" pnpm exec proton-pack build \
    --app-mode="$app_mode" \
    --api /api \
    --handle-support-and-errors \
    --no-sri

# The office editor's own files, under dist/assets/office.
"$here/../web/office/install.sh" dist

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
    cd "$src"
    CI=1 pnpm install --frozen-lockfile --ignore-scripts --filter 'proton-account...'
    SENTRYCLI_SKIP_DOWNLOAD="${SENTRYCLI_SKIP_DOWNLOAD:-1}" pnpm rebuild --filter 'proton-account...'
    node "$here/../web/scripts/crypto-profile.mjs" "$src" --deps
    cd applications/account
    rm -rf dist
    TS_NODE_PROJECT="../../tsconfig.webpack.json" pnpm exec proton-pack build \
        --app-mode=sso \
        --api /api \
        --no-sri
    test -f dist/index.html
    echo "build-client: built $(pwd)/dist"
fi

# Optional: E2E_BUILD_CALENDAR=1 also builds Proton's Calendar app, the way Proton deploys it
# (--app-mode=sso: it signs in through the Account app, E2E_BUILD_ACCOUNT=1, like Drive in SSO
# mode), in development mode with the API at /api. serve-client.mjs serves it for calendar.*
# hosts. Without BRAND_DOMAIN it is Proton's unchanged Calendar; minimal.mjs section 6 (applied
# to branded builds) takes out its offers, Zoom, Proton Meet and booking pages.
if [ "${E2E_BUILD_CALENDAR:-}" = 1 ]; then
    cd "$src"
    CI=1 pnpm install --frozen-lockfile --ignore-scripts --filter 'proton-calendar...'
    SENTRYCLI_SKIP_DOWNLOAD="${SENTRYCLI_SKIP_DOWNLOAD:-1}" pnpm rebuild --filter 'proton-calendar...'
    cd applications/calendar
    rm -rf dist
    TS_NODE_PROJECT="../../tsconfig.webpack.json" pnpm exec proton-pack build \
        --app-mode=sso \
        --api /api \
        --no-sri
    test -f dist/index.html
    echo "build-client: built $(pwd)/dist"
fi
