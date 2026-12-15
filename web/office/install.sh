#!/usr/bin/env bash
# Installs the office editor into a built Drive app:
#
#   web/office/install.sh <drive-dist-dir>
#
# writes <drive-dist-dir>/assets/office/:
#   editor.html, editor.js   our page around the editor (web/office), AGPL-3.0
#   x2t/x2t-worker.js        runs x2t in a Web Worker, off the page's main thread, AGPL-3.0
#   oo/                      CryptPad's build of the ONLYOFFICE / Euro-Office editors, AGPL-3.0
#   x2t/                     ONLYOFFICE's x2t converter compiled to WebAssembly by CryptPad, AGPL-3.0
#   templates/               the empty files "New spreadsheet" and friends start from
#
# The editor and x2t are CryptPad's release builds, at the versions CryptPad's own
# install-office.sh pins, checked against the same SHA-512 sums. Their sources:
# https://github.com/cryptpad/onlyoffice-editor and https://github.com/cryptpad/onlyoffice-x2t-wasm.
# Help pages are left out; which spell-check dictionaries stay is up to OFFICE_DICTIONARIES.
#
# Downloads are cached in $OFFICE_CACHE (default web/.cache/office). Needs curl, unzip, sha512sum.
#
# Supply chain: the editor sees every decrypted file it opens, so these two downloads are as
# trusted as our own code. They are pinned by SHA-512 and refused if they differ; bumping them is
# a security review (web/office/README.md, "Updating the editor").
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dist="${1:?usage: web/office/install.sh <drive-dist-dir>}"
cache="${OFFICE_CACHE:-$here/../.cache/office}"

EDITOR_VERSION="v9.3.2+3"
EDITOR_SHA512="181978176e443b9ff9cce127e6aa9668a4ee8e81473cb0c0c4cf0d83dea9b6636c730d40e704ebe8fdf313498a3106bafe5c4021ae937b269d05a07b7be6bbb4"
X2T_VERSION="v9.3.2+3"
X2T_SHA512="ed0579097a0269877d6622b28b1e2718e1f9f4e8ac99301f5f13f5f052b3db24db789deab8c654044db588be103c139be74f83a0ca066dee1789522241c1af6e"

fetch() { # <url> <file> <sha512>
    local url="$1" file="$2" sum="$3"
    if [ -f "$file" ] && echo "$sum  $file" | sha512sum -c --status; then
        return
    fi
    echo "office: downloading $url"
    curl -fsSL --retry 4 -o "$file.part" "$url"
    if ! echo "$sum  $file.part" | sha512sum -c --status; then
        echo "office: $url does not match its pinned SHA-512" >&2
        rm -f "$file.part"
        exit 1
    fi
    mv "$file.part" "$file"
}

mkdir -p "$cache"
editor_zip="$cache/onlyoffice-editor-$EDITOR_VERSION.zip"
x2t_zip="$cache/x2t-$X2T_VERSION.zip"
fetch "https://github.com/cryptpad/onlyoffice-editor/releases/download/$EDITOR_VERSION/onlyoffice-editor.zip" "$editor_zip" "$EDITOR_SHA512"
fetch "https://github.com/cryptpad/onlyoffice-x2t-wasm/releases/download/$X2T_VERSION/x2t.zip" "$x2t_zip" "$X2T_SHA512"

out="$dist/assets/office"
rm -rf "$out"
mkdir -p "$out/oo" "$out/x2t" "$out/templates"
unzip -q "$editor_zip" -d "$out/oo"
unzip -q "$x2t_zip" -d "$out/x2t"
# Spell-check dictionaries (Hunspell, run by the editor in the browser): all of them by default,
# about 260 MB. OFFICE_DICTIONARIES="en_US ar de_DE" keeps only those; "none" drops them all.
# Thesauruses are not used by the editor and are always dropped.
find "$out/oo/dictionaries" -name '*_thes*' -delete
case "${OFFICE_DICTIONARIES:-all}" in
all) ;;
none) rm -rf "$out/oo/dictionaries" ;;
*)
    for d in "$out"/oo/dictionaries/*/; do
        lang="$(basename "$d")"
        case " $OFFICE_DICTIONARIES " in
        *" $lang "*) ;;
        *) rm -rf "$d" ;;
        esac
    done
    ;;
esac
find "$out/oo" -type d -name help -path '*/resources/help' -prune -exec rm -rf {} +
# Parts that are switched off (web/office/README.md, "Security"), left out so that nothing can
# turn them back on: the macro editor (Monaco) and the service worker that would cache the editor.
rm -rf "$out/oo/web-apps/vendor/monaco" "$out/oo/sdkjs/common/serviceworker"

# Cache busting: the assets are not content-hashed, so the page asks for them with ?v=<version
# and hash of our own files>. editor.html itself is served with no-cache.
version="$(cat "$here/editor.html" "$here/editor.js" "$here/x2t-worker.js" | sha256sum | cut -c1-12)-${EDITOR_VERSION//+/-}"
sed "s/@VERSION@/$version/g" "$here/editor.html" > "$out/editor.html"
cp "$here/editor.js" "$out/editor.js"
cp "$here/x2t-worker.js" "$out/x2t/x2t-worker.js"
cp "$here"/templates/blank.* "$out/templates/"
cp "$here/LICENSE.md" "$out/LICENSE.md"
echo "office: editor $EDITOR_VERSION and x2t $X2T_VERSION installed in $out ($(du -sh "$out" | cut -f1))"
