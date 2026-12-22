#!/usr/bin/env bash
# Audit the npm dependencies of what web/Dockerfile ships, without building it.
#
#   web/audit/run.sh drive   # Drive, Account and Calendar (e2e/webclients.lock)
#   web/audit/run.sh docs    # Docs and the Docs editor (e2e/docs-webclients.lock)
#
# Checks out WebClients at the pinned commit (blobless, so it is quick), makes
# the same dependency edits as web/build.sh (the only ones that change the
# lockfile), runs `pnpm audit --prod` on the lockfile, and passes the report
# to web/audit/audit.mjs, which fails on high or critical advisories that reach
# the shipped apps and are not accepted in web/audit/allowlist.json.
# Needs git, Node.js and network access to github.com and registry.npmjs.org.
set -euo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
part="${1:?usage: web/audit/run.sh drive|docs}"
cache="${WEB_BUILD_CACHE:-$repo/web/.cache}/audit-$part"

case "$part" in
    drive)
        lock=e2e/webclients.lock
        importers=(proton-drive proton-account proton-calendar)
        ;;
    docs)
        lock=e2e/docs-webclients.lock
        importers=(proton-docs proton-docs-editor @proton/activation)
        ;;
    *)
        echo "web/audit/run.sh: unknown part '$part' (want drive or docs)" >&2
        exit 2
        ;;
esac
# shellcheck disable=SC1090
source "$repo/$lock"

if [ ! -d "$cache/.git" ]; then
    git init -q "$cache"
    git -C "$cache" remote add origin https://github.com/ProtonMail/WebClients.git
fi
git -C "$cache" fetch -q --depth 1 --filter=blob:none origin "$WEBCLIENTS_COMMIT"
git -C "$cache" checkout -q -f "$WEBCLIENTS_COMMIT"
git -C "$cache" clean -q -fdx

node "$repo/e2e/scripts/prune-internal-deps.mjs" "$cache" >/dev/null
node "$repo/e2e/scripts/patched-deps.mjs" "$cache" >/dev/null
if [ "$part" = drive ]; then
    node "$repo/e2e/scripts/replace-unpublished-deps.mjs" "$cache" >/dev/null
else
    node "$repo/e2e/scripts/stub-docs-deps.mjs" "$cache" >/dev/null
fi
sed -i 's#^@protontech:registry=.*#@protontech:registry=https://registry.npmjs.org/#' "$cache/.npmrc"

report="$cache/../audit-$part.json"
# pnpm audit exits non-zero whenever it finds anything, in any workspace;
# audit.mjs makes the decision.
(cd "$cache" && npx -y "pnpm@$PNPM_VERSION" audit --prod --json >"$report") || true
node "$repo/web/audit/audit.mjs" "$cache" "$report" "${importers[@]}"
