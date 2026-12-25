#!/usr/bin/env bash
# Install the e2e rig's npm packages, Chromium and the system packages it
# needs, for .github/workflows/e2e.yml. Run from e2e/.
#
# E2E_BROWSER (playwright.config.ts) picks another browser instead: firefox,
# webkit, or msedge. The runner image ships Microsoft Edge in
# /opt/microsoft/msedge, where Playwright's msedge channel looks; it is
# installed (from Microsoft's package repository) only when missing.
#
# The system packages come from the runner's Ubuntu mirror, which is sometimes
# very slow (36 MB took 16 minutes on 2026-12-14). So the .deb files are kept in
# ~/.cache/playwright-debs, which the workflow caches. apt itself only checks a
# cached file's size, so each one is checked here against the SHA-256 in the
# signed package index (after apt-get update) and dropped unless it matches:
# an altered or stale file is fetched again, never installed. The download is
# a network step, so it gets two more tries.
set -euo pipefail

debs="$HOME/.cache/playwright-debs"
mkdir -p "$debs"
echo 'APT::Keep-Downloaded-Packages "true";' | sudo tee /etc/apt/apt.conf.d/99-keep-debs >/dev/null
sudo rm -f /etc/apt/apt.conf.d/docker-clean
if compgen -G "$debs/*.deb" >/dev/null; then
	sudo apt-get update -qq
	ok=0 bad=0
	for f in "$debs"/*.deb; do
		[ -f "$f" ] && [ ! -L "$f" ] || { rm -f "$f"; continue; }
		# pkg_version_arch.deb, the version's epoch colon written as %3a.
		IFS=_ read -r pkg ver _ <<<"$(basename "$f" .deb)"
		ver=${ver//%3a/:}
		# Every architecture's record of that version (amd64, all, amd64v3...).
		want=$(apt-cache show "$pkg=$ver" 2>/dev/null | awk '/^SHA256:/ {print $2}' || true)
		have=$(sha256sum "$f" | cut -d' ' -f1)
		if [ -n "$want" ] && grep -qxF "$have" <<<"$want"; then
			sudo cp "$f" /var/cache/apt/archives/
			ok=$((ok + 1))
		else
			rm -f "$f"
			bad=$((bad + 1))
		fi
	done
	echo "cached .deb files: $ok match the signed index, $bad dropped"
fi

npm ci
browser=${E2E_BROWSER:-chromium}
case "$browser" in
chromium | firefox | webkit) ;;
msedge)
	if [ -x /opt/microsoft/msedge/msedge ]; then
		echo "::notice::Edge shard: the runner has $(/opt/microsoft/msedge/msedge --version)"
		browser=""
	else
		echo "::warning::this runner has no Microsoft Edge in /opt/microsoft/msedge; installing it"
	fi ;;
*) echo "::error::E2E_BROWSER=$browser: use chromium, firefox, webkit or msedge"; exit 1 ;;
esac
for try in 1 2 3; do
	if [ -z "$browser" ] || npx playwright install --with-deps "$browser"; then break; fi
	[ "$try" -lt 3 ] || exit 1
	echo "::warning::playwright install failed (try $try); retrying"
	sleep $((try * 15))
done

# Only what apt itself put in its archive: names it chose, regular files.
find /var/cache/apt/archives -maxdepth 1 -type f -name '*.deb' -exec cp -t "$debs" {} +
