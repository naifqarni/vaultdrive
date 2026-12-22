#!/usr/bin/env bash
# Production build of Proton's open-source web apps for a vaultdrive server.
#
#   web/build.sh <out-dir> [drive|docs|all]
#
# WEB_APPS=calendar (a space-separated subset of drive, account, calendar and verify) builds only those
# apps of the drive part, for a quicker rebuild.
#
# Builds, from ProtonMail/WebClients at the commits pinned in e2e/webclients.lock (Drive,
# Account, Calendar) and e2e/docs-webclients.lock (Docs, Docs editor):
#
#   <out-dir>/drive        drive.<domain>        Proton Drive
#   <out-dir>/account      account.<domain>      sign-in, sign-up and account settings
#   <out-dir>/calendar     calendar.<domain>     Proton Calendar
#   <out-dir>/verify       verify.<domain>       the email check the native apps open at sign-up
#   <out-dir>/docs         docs.<domain>         Proton Docs
#   <out-dir>/docs-editor  docs-editor.<domain>  the Docs editor (loaded by Docs in a frame)
#
# These are Proton's own production builds (NODE_ENV=production and the flags of each app's
# "build:web" script, which sign in through the Account app), with the API at the same-origin path /api. The apps find each
# other by host name, the way they do on proton.me, so they must be served on sibling hosts;
# deploy/Caddyfile.web does that. See docs/self-hosting.md.
#
# Changes to the upstream checkout, all made by this script and all needed only to install
# without Proton's private registry or to keep data at home:
#   - Proton-internal test packages are dropped (e2e/scripts/prune-internal-deps.mjs).
#   - @protontech packages come from registry.npmjs.org (byte-identical tarballs, so the
#     lockfile's integrity hashes still hold), and Drive's search engine, published only on
#     Proton's registry, is replaced by the drop-in in e2e/packages/proton-foundation-search.
#   - Docs: the three @proton-docs packages are replaced by stubs; the pinned commit uses them
#     only behind feature flags the server keeps off (e2e/scripts/stub-docs-deps.mjs).
#   - Error reports: the Sentry DSN compiled into each app is emptied, so nothing is reported.
#   - Arabic: Account's ar_SA is completed and Drive and Docs get one, from Proton's Arabic plus
#     our own translation of the rest in web/locales/ar_SA.json (web/scripts/add-arabic.mjs).
#   - Teams: one checkbox in the contact group editor makes a group a team
#     (web/scripts/teams.mjs, internal/server/contact_groups.go).
#   - Post-quantum keys by default: Drive and the Account app give an account without them
#     post-quantum keys in the background after sign-in (web/scripts/pqc-default.mjs).
#   - Post-quantum profiles: every key (user, address, share, folder, file) is a post-quantum key of
#     the server's profile, Proton's standard one or CNSA 2.0 (ML-KEM-1024 / ML-DSA-87 with P-521).
#     OpenPGP.js is rebuilt from source with those algorithms (web/scripts/crypto-profile.mjs,
#     web/openpgp, docs/crypto-cnsa.md).
#   - Layout: a few fixes for phone-sized screens and right-to-left text
#     (web/scripts/layout-fixes.mjs).
#   - Activity: one page Proton's Drive does not have, who did what and when, with its own
#     sidebar entry and route (web/scripts/activity.mjs, web/activity).
#   - Chat: an app bar entry and a /chat page that shows vaultdrive Chat (deploy/chat) in a
#     frame from chat.<domain> (web/scripts/chat.mjs, web/chat).
#   - Separate apps: Drive, Docs, Chat, Calendar and Contacts are apps of their own on the same
#     account, reached from one app switcher in every app's top bar; Contacts is a page of its own
#     at drive.<domain>/people, and /cal goes on to calendar.<domain> (web/scripts/app-switcher.mjs,
#     web/apps).
#   - Email codes on public links: a switch in the sharing dialog restricts a link to some email
#     addresses, and the public page asks for the emailed code first
#     (web/scripts/link-email-codes.mjs, web/link-email-codes, internal/server/public_email.go).
#   - Watermarks: previews, downloads and prints carry the viewer's name, set per shared item and
#     per organization (web/scripts/watermark.mjs, web/watermark, sdk/watermark, docs/watermark.md).
#   - Shared drives: one more page of our own, the drives that belong to the organization
#     (web/scripts/shared-drives.mjs, web/shared-drives).
#   - Office: .xlsx, .docx and .pptx open in an editor that runs in the browser (ONLYOFFICE as
#     built by CryptPad, AGPL-3.0), with "New spreadsheet", "New document" and "New presentation"
#     (web/scripts/office.mjs, web/office). The editor's files are downloaded at pinned versions
#     and checksums by web/office/install.sh into drive/assets/office.
#   - Diagrams: .drawio files open in draw.io running in the browser (Apache-2.0), with "New
#     diagram" and co-editing through the office relay, end-to-end encrypted (web/scripts/diagrams.mjs,
#     web/diagrams). draw.io's release build is downloaded at a pinned version and checksum by
#     web/diagrams/install.sh into drive/assets/office/drawio.
#   - the Account app's Single sign-on page shows the organization's OpenID Connect
#     sign-in (web/scripts/org-sso.mjs, web/org-sso). On an organization's own address the sign-in
#     page goes straight to its company sign-in (web/scripts/org-signin.mjs). An organization's
#     administrator must set up the organization's key before using the apps (web/scripts/org-setup.mjs).
#   - Files look: Drive's file pages in the FSS look: one top bar, New and the places in the
#     sidebar, Name, Sharing, Modified and Size in the list, Recent and Starred; Drive opens on
#     My files (web/scripts/files-look.mjs, web/files-look).
#   - Phone layout: below 680px Drive has a one-line top bar with the search under it, bottom
#     tabs (Files, Recent, Shared, Photos) and a + button for New, like the mobile apps
#     (web/scripts/phone-layout.mjs, web/files-look/files-look-phone.scss).
#   - Moving from Nextcloud: a question at first sign-in and a page that copies a user's Nextcloud
#     files into Drive, encrypted in the browser, when the server names a Nextcloud server
#     (web/scripts/nextcloud-migration.mjs, web/nextcloud, docs/nextcloud-migration.md).
#   - Outside sharing: an Account app page for organization admins, with the sharing policy,
#     linked organizations and guests (web/scripts/outside-sharing.mjs, web/outside-sharing).
#   - Organization overview: the first Account app page for organization admins, with seats,
#     storage, two-factor and recovery coverage and the setup steps left
#     (web/scripts/org-overview.mjs, web/org-overview, internal/server/org_overview.go).
#   - Optional branding: with BRAND_DOMAIN (and BRAND_NAME) set, e2e/scripts/brand.mjs replaces
#     Proton's names, logos and links.
#   - Key transparency: the apps verify keys against this server's key transparency log
#     instead of Proton's, with the KT domain and VRF key the server gives them
#     (/api/kt/config.js) or KT_BUILD_DOMAIN and KT_BUILD_VRF_KEY, and a current CT log list
#     (web/scripts/key-transparency.mjs, docs/key-transparency.md).
#   - Calendar: built from the same checkout as Drive, signs in through the Account app like Drive,
#     and is listed in the app switcher next to Drive and Docs. minimal.mjs (section 6) takes out
#     its offers, Zoom and Proton Meet, booking pages, and turns on what only Proton's plans gate
#     (more calendars, event colours, sharing). The API is internal/server's /calendar routes.
#   - No request to proton.me from Drive's welcome dialog for desktop app versions
#     (web/scripts/no-desktop-check.mjs).
#   - A dialog opened again while it is still closing stays open, so a second "Duplicate found"
#     question during an upload is not lost (web/scripts/modal-reopen.mjs).
#   - Docs makes one document per "New document", so the editor and the address bar never point
#     at two different documents (web/scripts/docs-create-once.mjs).
#   - Minimal UI: web/scripts/minimal.mjs takes out Proton's other products (app switcher, footer
#     logos, drawer), plans and upgrades, support and feedback links, and mobile app promotions;
#     every sign-up is Drive's, QR sign-in, the version number and the Terms and Privacy links go,
#     and Docs leaves the app switcher (documents are made in the office suite).
#     WEB_FULL_UI=1 skips it.
# The http-only patches the e2e rig applies (SDK and websocket protocol) are not applied: a
# production deployment is https.
#
# Needs: git, and Node.js at the versions in the lock files (the part's major version is
# checked). pnpm is run through npx at the pinned version. Network: github.com and
# registry.npmjs.org. web/Dockerfile runs this in containers with the right Node versions.
set -euo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
out="${1:?usage: web/build.sh <out-dir> [drive|docs|all]}"
part="${2:-all}"
mkdir -p "$out"
out="$(cd "$out" && pwd)"
cache="${WEB_BUILD_CACHE:-$repo/web/.cache}"
export NODE_OPTIONS="${NODE_OPTIONS:---max-old-space-size=8192}"
# The build never uploads source maps to Sentry, so @sentry/cli need not fetch its binary.
export SENTRYCLI_SKIP_DOWNLOAD=1

checkout() { # <dir> <commit>
    local src="$1" commit="$2"
    if [ ! -d "$src/.git" ]; then
        git init -q "$src"
        git -C "$src" remote add origin https://github.com/ProtonMail/WebClients.git
    fi
    if [ "$(git -C "$src" rev-parse -q --verify HEAD 2>/dev/null || true)" != "$commit" ]; then
        git -C "$src" fetch -q --depth 1 origin "$commit"
    fi
    # Start from the pristine commit every time, so the patches below apply exactly once.
    git -C "$src" checkout -q -f "$commit"
    git -C "$src" clean -q -fdx -e node_modules -e '**/node_modules'
}

check_node() { # <version>
    local want="${1%%.*}" have
    have="$(node -p 'process.versions.node.split(".")[0]')"
    if [ "$have" != "$want" ]; then
        echo "web/build.sh: Node $1 is required for this part (found $(node -v))." >&2
        exit 1
    fi
}

no_sentry() { # <app dir>: empty the DSNs in appConfig.ts
    sed -i -E "s#(sentry(Desktop)?: )'[^']*'#\1''#" "$1/appConfig.ts"
    if grep -qE "sentry(Desktop)?: '[^']+'" "$1/appConfig.ts"; then
        echo "web/build.sh: could not remove the Sentry DSN from $1/appConfig.ts" >&2
        exit 1
    fi
}

brand() { # <checkout>: optional rebranding, see e2e/scripts/brand.mjs
    if [ -n "${BRAND_DOMAIN:-}" ]; then
        node "$repo/e2e/scripts/brand.mjs" "$1"
    fi
}

minimal() { # <checkout> <app...>: take out Proton's other products, plans and support (web/scripts/minimal.mjs)
    if [ "${WEB_FULL_UI:-}" != 1 ]; then
        node "$repo/web/scripts/minimal.mjs" "$@"
    fi
}

npmjs_protontech() { # <checkout>
    sed -i 's#^@protontech:registry=.*#@protontech:registry=https://registry.npmjs.org/#' "$1/.npmrc"
}

build_app() { # <checkout> <app> <extra proton-pack flags...>
    local src="$1" app="$2"
    shift 2
    (
        cd "$src/applications/$app"
        NODE_ENV=production TS_NODE_PROJECT="../../tsconfig.webpack.json" \
            "${pnpm[@]}" exec proton-pack build --api /api "$@"
        test -f dist/index.html
        rm -rf "${out:?}/$app"
        cp -a dist "$out/$app"
    )
    echo "web/build.sh: built $app -> $out/$app"
}

build_drive() {
    # shellcheck disable=SC1091
    source "$repo/e2e/webclients.lock"
    check_node "$NODE_VERSION"
    pnpm=(npx -y "pnpm@$PNPM_VERSION")
    local src="$cache/WebClients"
    mkdir -p "$cache"
    checkout "$src" "$WEBCLIENTS_COMMIT"
    node "$repo/e2e/scripts/prune-internal-deps.mjs" "$src"
    npmjs_protontech "$src"
    node "$repo/e2e/scripts/replace-unpublished-deps.mjs" "$src"
    no_sentry "$src/applications/drive"
    no_sentry "$src/applications/account"
    no_sentry "$src/applications/calendar"
    no_sentry "$src/applications/verify"
    brand "$src"
    minimal "$src" drive account calendar
    node "$repo/web/scripts/teams.mjs" "$src"
    node "$repo/web/scripts/pqc-default.mjs" "$src"
    node "$repo/web/scripts/crypto-profile.mjs" "$src"
    node "$repo/web/scripts/layout-fixes.mjs" "$src"
    node "$repo/web/scripts/modal-reopen.mjs" "$src"
    node "$repo/web/scripts/account-settings.mjs" "$src"
    node "$repo/web/scripts/activity.mjs" "$src"
    node "$repo/web/scripts/chat.mjs" "$src"
    node "$repo/web/scripts/watermark.mjs" "$src"
    node "$repo/web/scripts/link-email-codes.mjs" "$src"
    node "$repo/web/scripts/shared-drives.mjs" "$src"
    node "$repo/web/scripts/office.mjs" "$src"
    node "$repo/web/scripts/diagrams.mjs" "$src"
    node "$repo/web/scripts/org-sso.mjs" "$src"
    node "$repo/web/scripts/org-signin.mjs" "$src"
    node "$repo/web/scripts/org-setup.mjs" "$src"
    node "$repo/web/scripts/files-look.mjs" "$src"
    node "$repo/web/scripts/app-switcher.mjs" "$src"
    node "$repo/web/scripts/nextcloud-migration.mjs" "$src"
    node "$repo/web/scripts/outside-sharing.mjs" "$src"
    node "$repo/web/scripts/no-desktop-check.mjs" "$src"
    node "$repo/web/scripts/org-overview.mjs" "$src"
    node "$repo/web/scripts/phone-layout.mjs" "$src"
    env -u KT_E2E_TEST node "$repo/web/scripts/key-transparency.mjs" "$src"
    node "$repo/web/scripts/add-arabic.mjs" "$src" account drive calendar

    local filters=(--filter 'proton-drive...' --filter 'proton-account...' --filter 'proton-calendar...' --filter 'proton-verify...')
    (cd "$src" && CI=1 "${pnpm[@]}" install --frozen-lockfile --ignore-scripts "${filters[@]}")
    (cd "$src" && "${pnpm[@]}" rebuild "${filters[@]}")
    node "$repo/web/scripts/crypto-profile.mjs" "$src" --deps

    # The flags of each app's own "build:web" script, but Drive's --convert-logical-css: it turns
    # the stylesheet's logical properties into left-to-right ones, and Drive has Arabic. Without
    # it Drive ships logical CSS like Account, with an .ltr.css copy for browsers lacking them.
    local apps=" ${WEB_APPS:-drive account calendar verify} "
    if [[ $apps == *" drive "* ]]; then
        build_app "$src" drive --app-mode=sso --handle-support-and-errors
        "$repo/web/office/install.sh" "$out/drive"
        "$repo/web/diagrams/install.sh" "$out/drive"
    fi
    if [[ $apps == *" account "* ]]; then
        build_app "$src" account --app-mode=sso --version-scheme=semver
    fi
    if [[ $apps == *" calendar "* ]]; then
        build_app "$src" calendar --app-mode=sso
    fi
    if [[ $apps == *" verify "* ]]; then
        build_app "$src" verify --app-mode=standalone --convert-logical-css
        # The page title and icon name come from the app's description, which brand.mjs leaves alone.
        if [ -n "${BRAND_DOMAIN:-}" ]; then
            sed -i "s/Proton Human Verification/Verification/g" "$out/verify/index.html"
        fi
    fi
}

build_docs() {
    # shellcheck disable=SC1091
    source "$repo/e2e/docs-webclients.lock"
    check_node "$NODE_VERSION"
    pnpm=(npx -y "pnpm@$PNPM_VERSION")
    local src="$cache/docs-WebClients"
    mkdir -p "$cache"
    checkout "$src" "$WEBCLIENTS_COMMIT"
    node "$repo/e2e/scripts/prune-internal-deps.mjs" "$src"
    node "$repo/e2e/scripts/stub-docs-deps.mjs" "$src"
    npmjs_protontech "$src"
    no_sentry "$src/applications/docs"
    no_sentry "$src/applications/docs-editor"
    brand "$src"
    minimal "$src" docs docs-editor
    node "$repo/web/scripts/crypto-profile.mjs" "$src"
    node "$repo/web/scripts/layout-fixes.mjs" "$src"
    node "$repo/web/scripts/modal-reopen.mjs" "$src"
    node "$repo/web/scripts/docs-create-once.mjs" "$src"
    node "$repo/web/scripts/app-switcher.mjs" "$src" --packages-only
    node "$repo/web/scripts/add-arabic.mjs" "$src" docs docs-editor
    node "$repo/web/scripts/watermark-docs.mjs" "$src"

    # @proton/activation is imported by @proton/components without being declared, so a
    # filtered install would skip it. Name it too.
    local filters=(--filter 'proton-docs...' --filter 'proton-docs-editor...' --filter '@proton/activation...')
    (cd "$src" && CI=1 "${pnpm[@]}" install --frozen-lockfile --ignore-scripts "${filters[@]}")
    (cd "$src" && "${pnpm[@]}" rebuild "${filters[@]}")
    node "$repo/web/scripts/crypto-profile.mjs" "$src" --deps

    # The flags of each app's own "build:web" script (this older proton-pack spells them in
    # camelCase).
    build_app "$src" docs --appMode=sso --handleSupportAndErrors --optimizeAssets --babelLoader --noLogicalScss
    build_app "$src" docs-editor --appMode=sso --babelLoader --noLogicalScss
}

case "$part" in
    drive) build_drive ;;
    # Proton Docs is no longer shipped (web/office/README.md); build_docs stays for the e2e rig
    # until its Docs flows go.
    docs) build_docs ;;
    all) build_drive ;;
    *)
        echo "web/build.sh: unknown part '$part' (want drive, docs or all)" >&2
        exit 2
        ;;
esac
