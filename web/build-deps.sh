#!/usr/bin/env bash
# The part of web/build.sh's drive build that our own patches never change: Proton's WebClients
# at the commit in e2e/webclients.lock, with its packages installed.
#
#   web/build-deps.sh          (WEB_BUILD_CACHE as in web/build.sh)
#
# web/build.sh sources this file and runs drive_deps first. web/Dockerfile runs it on its own, as
# a layer keyed on only the files below, so a change to our patches, styles or web/build.sh
# reuses the checkout and its several GB of packages. Run again on the same WEB_BUILD_CACHE it is
# quick: the checkout is reset but node_modules stays, pnpm finds it up to date and
# web/openpgp/build.sh skips an OpenPGP.js it has already built.
#
# Reads only: this file, e2e/webclients.lock, e2e/scripts/{prune-internal-deps,patched-deps,
# replace-unpublished-deps}.mjs, e2e/packages, web/scripts/crypto-profile.mjs (its --deps half),
# web/scripts/patch-check.mjs and web/openpgp. Keep the drive-deps stage of web/Dockerfile in step
# with this list. web/expected-skips.txt is not on it on purpose: patch_step finds no list there, so
# the --deps half may not skip anything, and editing the list never rebuilds this layer.
set -euo pipefail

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

# Runs one web/scripts patch and stops the build when it skips something web/expected-skips.txt
# does not list for this build (web/scripts/patch-check.mjs). The patch's stderr is kept aside,
# then shown. The scope is patch_scope (drive_patches and docs_source set it, deps otherwise), plus
# "+brand" when BRAND_DOMAIN rebrands the build.
patch_step() { # <command...>
    local err status=0 scope="${patch_scope:-deps}${BRAND_DOMAIN:++brand}"
    err="$(mktemp)"
    "$@" 2>"$err" || status=$?
    cat "$err" >&2
    if [ "$status" -eq 0 ]; then
        node "$repo/web/scripts/patch-check.mjs" "$repo/web/expected-skips.txt" "$scope" "$err" || status=$?
    fi
    rm -f "$err"
    return "$status"
}

check_node() { # <version>
    local want="${1%%.*}" have
    have="$(node -p 'process.versions.node.split(".")[0]')"
    if [ "$have" != "$want" ]; then
        echo "web/build.sh: Node $1 is required for this part (found $(node -v))." >&2
        exit 1
    fi
}

npmjs_protontech() { # <checkout>
    sed -i 's#^@protontech:registry=.*#@protontech:registry=https://registry.npmjs.org/#' "$1/.npmrc"
}

# The drive part's pinned checkout with its packages installed (see the top of this file).
drive_deps() {
    # shellcheck disable=SC1091
    source "$repo/e2e/webclients.lock"
    check_node "$NODE_VERSION"
    pnpm=(npx -y "pnpm@$PNPM_VERSION")
    src="$cache/WebClients"
    mkdir -p "$cache"
    checkout "$src" "$WEBCLIENTS_COMMIT"
    node "$repo/e2e/scripts/prune-internal-deps.mjs" "$src"
    node "$repo/e2e/scripts/patched-deps.mjs" "$src"
    npmjs_protontech "$src"
    node "$repo/e2e/scripts/replace-unpublished-deps.mjs" "$src"

    # web/build.sh's patches change only sources and the "exports" of workspace packages, never a
    # dependency, so installing before them installs the same thing.
    local filters=(--filter 'proton-drive...' --filter 'proton-account...' --filter 'proton-calendar...' --filter 'proton-verify...')
    (cd "$src" && CI=1 "${pnpm[@]}" install --frozen-lockfile --ignore-scripts "${filters[@]}")
    (cd "$src" && "${pnpm[@]}" rebuild "${filters[@]}")
    patch_step node "$repo/web/scripts/crypto-profile.mjs" "$src" --deps
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then
    repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
    cache="${WEB_BUILD_CACHE:-$repo/web/.cache}"
    export NODE_OPTIONS="${NODE_OPTIONS:---max-old-space-size=8192}"
    export SENTRYCLI_SKIP_DOWNLOAD=1
    drive_deps
fi
