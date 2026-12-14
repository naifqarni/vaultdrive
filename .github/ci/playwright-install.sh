#!/usr/bin/env bash
# Install the e2e rig's npm packages, Chromium and the system packages it
# needs, for .github/workflows/e2e.yml. Run from e2e/.
#
# The system packages come from the runner's Ubuntu mirror, which is sometimes
# very slow (36 MB took 16 minutes on 2026-12-14). So the .deb files are kept in
# ~/.cache/playwright-debs, which the workflow caches: apt copies them into its
# own archive directory and uses one only when its size and SHA-256 match the
# signed package index, so a stale or altered file is fetched again, never
# installed. The download is a network step, so it gets two more tries.
set -euo pipefail

debs="$HOME/.cache/playwright-debs"
mkdir -p "$debs"
echo 'APT::Keep-Downloaded-Packages "true";' | sudo tee /etc/apt/apt.conf.d/99-keep-debs >/dev/null
sudo rm -f /etc/apt/apt.conf.d/docker-clean
if compgen -G "$debs/*.deb" >/dev/null; then
	sudo cp "$debs"/*.deb /var/cache/apt/archives/
	echo "restored $(ls "$debs" | wc -l) cached .deb files"
fi

npm ci
for try in 1 2 3; do
	if npx playwright install --with-deps chromium; then break; fi
	[ "$try" -lt 3 ] || exit 1
	echo "::warning::playwright install failed (try $try); retrying"
	sleep $((try * 15))
done

# Only what apt itself put in its archive: names it chose, regular files.
find /var/cache/apt/archives -maxdepth 1 -type f -name '*.deb' -exec cp -t "$debs" {} +
