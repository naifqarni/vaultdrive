#!/usr/bin/env bash
# The changes our build makes to Proton's WebClients before compiling it: the one list of
# web/scripts/*.mjs patches (and the Sentry, branding and minimal-UI steps) that both the shipped
# image and the browser tests apply.
#
#   source web/build-steps.sh      (needs $repo, the repository root)
#   drive_patches <checkout> [--kt-test]
#   docs_source <checkout>          Docs: install-only patches, the patches, the install
#
# Sourced by web/build.sh (web/Dockerfile, the image customers run) and by
# e2e/scripts/build-client.sh and e2e/scripts/build-docs.sh (the browser tests), so what the
# tests run is what customers get and the two cannot drift apart again:
# web/scripts/build-steps.test.mjs fails when an e2e or image build script applies a patch of its
# own outside these functions.
#
# Each patch runs through patch_step (web/build-deps.sh): a patch that warns it no longer matches
# Proton's code stops the build, unless web/expected-skips.txt lists that line for this build.
#
# What differs between the two builds is how the patched code is compiled, never which patches go
# in; e2e/scripts/build-client.sh lists those differences (development mode for the standalone
# sign-in page, plain-http SDK and websocket fixes, the key transparency test authority).
#
# Environment: BRAND_DOMAIN (and BRAND_NAME, BRAND_TERMS_URL, BRAND_PRIVACY_URL) rebrand
# (e2e/scripts/brand.mjs) and turn on the recovery kit page; WEB_FULL_UI=1 skips minimal.mjs.
# web/build.sh describes every step.

no_sentry() { # <app dir>: empty the DSNs in appConfig.ts
    sed -i -E "s#(sentry(Desktop)?: )'[^']*'#\1''#" "$1/appConfig.ts"
    if grep -qE "sentry(Desktop)?: '[^']+'" "$1/appConfig.ts"; then
        echo "web/build-steps.sh: could not remove the Sentry DSN from $1/appConfig.ts" >&2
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
        patch_step node "$repo/web/scripts/minimal.mjs" "$@"
    fi
}

# Drive, Account, Calendar and Verify, on a checkout whose packages drive_deps (web/build-deps.sh)
# installed. --kt-test (the browser tests only, E2E_KT_TEST=1) builds key transparency against
# the test authority; deploy/proxy/package.sh refuses such a build.
drive_patches() { # <checkout> [--kt-test]
    local src="$1" kt_test="${2:-}" patch_scope=drive
    no_sentry "$src/applications/drive"
    no_sentry "$src/applications/account"
    no_sentry "$src/applications/calendar"
    no_sentry "$src/applications/verify"
    brand "$src"
    minimal "$src" drive account calendar
    if [ -n "${BRAND_DOMAIN:-}" ]; then
        patch_step node "$repo/web/scripts/recovery-kit.mjs" "$src"
    fi
    patch_step node "$repo/web/scripts/teams.mjs" "$src"
    patch_step node "$repo/web/scripts/pqc-default.mjs" "$src"
    patch_step node "$repo/web/scripts/crypto-profile.mjs" "$src"
    patch_step node "$repo/web/scripts/layout-fixes.mjs" "$src"
    patch_step node "$repo/web/scripts/csp-fixes.mjs" "$src"
    patch_step node "$repo/web/scripts/modal-reopen.mjs" "$src"
    patch_step node "$repo/web/scripts/a11y.mjs" "$src"
    patch_step node "$repo/web/scripts/search-fresh.mjs" "$src"
    patch_step node "$repo/web/scripts/account-settings.mjs" "$src"
    patch_step node "$repo/web/scripts/member-disable.mjs" "$src"
    patch_step node "$repo/web/scripts/member-2fa-reset.mjs" "$src"
    patch_step node "$repo/web/scripts/twofactor-setup-redirect.mjs" "$src"
    patch_step node "$repo/web/scripts/activity.mjs" "$src"
    patch_step node "$repo/web/scripts/watermark.mjs" "$src"
    patch_step node "$repo/web/scripts/link-email-codes.mjs" "$src"
    patch_step node "$repo/web/scripts/shared-drives.mjs" "$src"
    patch_step node "$repo/web/scripts/office.mjs" "$src"
    patch_step node "$repo/web/scripts/org-sso.mjs" "$src"
    patch_step node "$repo/web/scripts/org-signin.mjs" "$src"
    patch_step node "$repo/web/scripts/org-setup.mjs" "$src"
    patch_step node "$repo/web/scripts/first-use.mjs" "$src"
    patch_step node "$repo/web/scripts/files-look.mjs" "$src"
    patch_step node "$repo/web/scripts/app-switcher.mjs" "$src"
    patch_step node "$repo/web/scripts/nextcloud-migration.mjs" "$src"
    patch_step node "$repo/web/scripts/outside-sharing.mjs" "$src"
    patch_step node "$repo/web/scripts/org-policies.mjs" "$src"
    patch_step node "$repo/web/scripts/org-sessions.mjs" "$src"
    patch_step node "$repo/web/scripts/session-limit.mjs" "$src"
    patch_step node "$repo/web/scripts/no-desktop-check.mjs" "$src"
    patch_step node "$repo/web/scripts/org-overview.mjs" "$src"
    patch_step node "$repo/web/scripts/phone-layout.mjs" "$src"
    # Ledger, the FSS design: themes, Plex fonts, lockup and host chip in every app. After the
    # Files look and the phone layout, whose components it builds on (web/ledger/README.md).
    patch_step node "$repo/web/scripts/ledger.mjs" "$src"
    # Ledger in Drive's own pages: file-type icons, empty views, page titles (web/ledger/drive).
    patch_step node "$repo/web/scripts/ledger-drive.mjs" "$src"
    # The organization admin pages in Ledger: the admin band, tables and figures (web/admin-look).
    patch_step node "$repo/web/scripts/admin-look.mjs" "$src"
    # Ledger on the signed-out pages and in personal Settings (web/scripts/ledger-auth.mjs).
    patch_step node "$repo/web/scripts/ledger-auth.mjs" "$src"
    # The FSS parts in the places minimal.mjs empties: org identity and Help in the account menu,
    # storage-full and seat cards, sign-in and sign-up wording, report and data-collection cards,
    # FSS product names (web/scripts/fss-parts.mjs, web/fss-parts). After Ledger, whose components
    # and tokens they use.
    patch_step node "$repo/web/scripts/fss-parts.mjs" "$src"
    case "$kt_test" in
    --kt-test) patch_step env KT_E2E_TEST=1 node "$repo/web/scripts/key-transparency.mjs" "$src" ;;
    '') patch_step env -u KT_E2E_TEST node "$repo/web/scripts/key-transparency.mjs" "$src" ;;
    *)
        echo "web/build-steps.sh: drive_patches: unknown option $kt_test" >&2
        exit 2
        ;;
    esac
    patch_step node "$repo/web/scripts/add-arabic.mjs" "$src" account drive calendar
}

# Proton Docs and its editor, from the checkout at e2e/docs-webclients.lock: install-only
# patches, the same patches as above where they apply, then the install. Needs $pnpm.
docs_source() { # <checkout>
    local src="$1" patch_scope=docs
    node "$repo/e2e/scripts/prune-internal-deps.mjs" "$src"
    node "$repo/e2e/scripts/patched-deps.mjs" "$src"
    node "$repo/e2e/scripts/stub-docs-deps.mjs" "$src"
    npmjs_protontech "$src"
    no_sentry "$src/applications/docs"
    no_sentry "$src/applications/docs-editor"
    brand "$src"
    minimal "$src" docs docs-editor
    patch_step node "$repo/web/scripts/crypto-profile.mjs" "$src"
    patch_step node "$repo/web/scripts/layout-fixes.mjs" "$src"
    patch_step node "$repo/web/scripts/modal-reopen.mjs" "$src"
    patch_step node "$repo/web/scripts/docs-create-once.mjs" "$src"
    patch_step node "$repo/web/scripts/app-switcher.mjs" "$src" --packages-only
    patch_step node "$repo/web/scripts/add-arabic.mjs" "$src" docs docs-editor
    patch_step node "$repo/web/scripts/watermark-docs.mjs" "$src"

    # @proton/activation is imported by @proton/components without being declared, so a
    # filtered install would skip it. Name it too.
    local filters=(--filter 'proton-docs...' --filter 'proton-docs-editor...' --filter '@proton/activation...')
    (cd "$src" && CI=1 "${pnpm[@]}" install --frozen-lockfile --ignore-scripts "${filters[@]}")
    (cd "$src" && "${pnpm[@]}" rebuild "${filters[@]}")
    patch_step node "$repo/web/scripts/crypto-profile.mjs" "$src" --deps
}
