#!/bin/sh
# Builds the vaultdrive-skinned Element Web into element/webroot (served by the
# "element" container): downloads the pinned release, checks its hash, adds the
# vaultdrive config, theme, logo and icons. Run again after changing any of them.
#   ./scripts/install-element.sh [env file]
set -eu
here=$(cd "$(dirname "$0")/.." && pwd)
env_file=${1:-$here/.env}
set -a; . "$env_file"; set +a
: "${CHAT_HOST:?}"
CHAT_URL=${CHAT_URL:-https://$CHAT_HOST}
DRIVE_URL=${DRIVE_URL:?set DRIVE_URL, e.g. https://drive.ranlab.dev}

version=v1.12.36
sha256=505a513b5d7957ddec9d6a443b683ec0bf2cf550b9297f4efffb32bde770be48
cache=$here/element/element-$version.tar.gz
webroot=$here/element/webroot

if [ ! -f "$cache" ] || ! echo "$sha256  $cache" | sha256sum -c - >/dev/null 2>&1; then
    curl -fsSL -o "$cache.tmp" "https://github.com/element-hq/element-web/releases/download/$version/element-$version.tar.gz"
    echo "$sha256  $cache.tmp" | sha256sum -c - >/dev/null
    mv "$cache.tmp" "$cache"
fi

rm -rf "$webroot.new"
mkdir -p "$webroot.new"
tar -xzf "$cache" -C "$webroot.new" --strip-components=1
cp -R "$here/element/vaultdrive" "$webroot.new/vaultdrive"

# Company SSO is offered on the sign-in page only when it is on (OIDC_ISSUER in .env).
if [ -n "${OIDC_ISSUER:-}" ]; then sso=on; else sso=off; fi
esc() { printf '%s' "$1" | sed -e 's/[\\&|]/\\&/g'; }
render() {
    sed -e "s|@CHAT_HOST@|$(esc "$CHAT_HOST")|g" \
        -e "s|@CHAT_URL@|$(esc "$CHAT_URL")|g" \
        -e "s|@CHAT_SSO@|$sso|g" \
        -e "s|@DRIVE_URL@|$(esc "$DRIVE_URL")|g" "$1"
}
render "$here/element/config.json.in" > "$webroot.new/config.json"
render "$here/element/nginx.conf" > "$here/element/nginx.rendered.conf"
render "$here/element/vaultdrive/vaultdrive-keys.js" > "$webroot.new/vaultdrive/vaultdrive-keys.js"
render "$here/element/vaultdrive/vaultdrive-signin.js" > "$webroot.new/vaultdrive/vaultdrive-signin.js"
render "$here/element/vaultdrive/vaultdrive-theme.js" > "$webroot.new/vaultdrive/vaultdrive-theme.js"
render "$here/element/vaultdrive/vaultdrive-notify.js" > "$webroot.new/vaultdrive/vaultdrive-notify.js"
render "$here/element/vaultdrive/vaultdrive-share.js" > "$webroot.new/vaultdrive/vaultdrive-share.js"

# Brand the page: title, icons, theme colour, and the vaultdrive stylesheet.
idx=$webroot.new/index.html
sed -i \
    -e 's|<title>Element</title>|<title>Conversations</title>|' \
    -e 's|href="vector-icons/\([0-9]*\)\.[0-9a-f]*\.png"|href="vaultdrive/icons/\1.png"|g' \
    -e 's|<meta name="theme-color" content="#ffffff">|<meta name="theme-color" content="#2563eb">|' \
    -e 's|</head>|<link rel="stylesheet" href="vaultdrive/vaultdrive.css"><script src="vaultdrive/vaultdrive-theme.js"></script><script src="vaultdrive/vaultdrive-notify.js"></script><script src="vaultdrive/vaultdrive-share.js"></script><script src="vaultdrive/vaultdrive-signin.js"></script><script src="vaultdrive/vaultdrive-keys.js"></script></head>|' \
    "$idx"
for s in 24 120 144 152 180 512 1024; do
    for f in "$webroot.new"/vector-icons/$s.*png; do cp "$here/element/vaultdrive/icons/$s.png" "$f"; done
done
sed -i -e 's|"name": "Element"|"name": "Conversations"|' -e 's|"short_name": "Element"|"short_name": "Conversations"|' \
    -e 's|"theme_color": "#76CFA6"|"theme_color": "#2563eb"|' "$webroot.new/manifest.json"
# Chat works in phone browsers: no "download the app" page.
rm -rf "$webroot.new/mobile_guide"
grep -q 'vaultdrive/vaultdrive.css' "$idx" || { echo "index.html: stylesheet not added, the page changed" >&2; exit 1; }

# Fill the existing folder in place: the element container bind-mounts it, and a
# folder swapped in under the same name would not be seen until a restart.
rm -rf "$webroot.old"
mkdir -p "$webroot"
cp -a "$webroot" "$webroot.old"
find "$webroot" -mindepth 1 -delete
cp -a "$webroot.new"/. "$webroot"/
rm -rf "$webroot.new"
echo "Element $version installed in $webroot"
