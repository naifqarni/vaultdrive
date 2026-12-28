# syntax=docker/dockerfile:1.22@sha256:4a43a54dd1fedceb30ba47e76cfcf2b47304f4161c0caeac2db1c61804ea3c91
# vaultdrive-web: Caddy with production builds of Proton's Drive, Account and
# Calendar web apps, in front of the vaultdrive server. Documents, spreadsheets
# and presentations are the office suite's, in the Drive app (web/office); Proton
# Docs is no longer shipped. See docs/self-hosting.md.
#
#   docker build -f web/Dockerfile -t vaultdrive-web .     # from the repository root
#
# A first build takes 10-40 minutes, depending on the machine, and about 8 GB of memory. Proton's
# code and packages are a layer of their own (drive-deps below), so a rebuild after a change to
# our patches starts from there. The apps build from the
# WebClients commit and Node version in e2e/webclients.lock; keep the Node image
# below in step with it.
# --build-arg BRAND_DOMAIN=example.com [--build-arg BRAND_NAME=...] rebrands the
# apps (e2e/scripts/brand.mjs). BRAND_TERMS_URL and BRAND_PRIVACY_URL give the
# sign-in and sign-up pages links to your terms and privacy policy; without
# them the pages show none (web/scripts/minimal.mjs).

FROM node:26.13.1-bookworm@sha256:893ea48106e988a5f91e69629d6472600daa9d0494adf7db87eb0b886ce82255 AS drive-deps
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates curl unzip && rm -rf /var/lib/apt/lists/*
WORKDIR /src
# Proton's code at the pinned commit with its packages installed (web/build-deps.sh): the
# slow, several-GB part that our own patches never change. Only the files it reads are copied in
# first, so Docker's layer cache (and the GitHub Actions cache in web.yml) reuses this layer until
# one of them changes. Keep this list in step with the one at the top of web/build-deps.sh.
COPY e2e/webclients.lock e2e/
COPY e2e/scripts/prune-internal-deps.mjs e2e/scripts/patched-deps.mjs e2e/scripts/replace-unpublished-deps.mjs e2e/scripts/
COPY e2e/packages e2e/packages
COPY web/scripts/crypto-profile.mjs web/scripts/patch-check.mjs web/scripts/
COPY web/openpgp/build.sh web/openpgp/cnsa.patch web/openpgp/
COPY web/build-deps.sh web/
ENV WEB_BUILD_CACHE=/webclients
RUN web/build-deps.sh && rm -rf web/openpgp/.cache

# Our patches and the apps' production builds, on top of the layer above.
FROM drive-deps AS drive
COPY e2e/scripts e2e/scripts
COPY web/build.sh web/build-steps.sh web/
COPY web/expected-skips.txt web/
COPY web/scripts web/scripts
COPY web/locales web/locales
COPY web/activity web/activity
COPY web/watermark web/watermark
COPY sdk/watermark/src sdk/watermark/src
COPY web/shared-drives web/shared-drives
COPY web/org-sso web/org-sso
COPY web/files-look web/files-look
COPY web/apps web/apps
COPY web/nextcloud web/nextcloud
COPY web/office web/office
COPY web/link-email-codes web/link-email-codes
COPY web/outside-sharing web/outside-sharing
COPY web/org-policies web/org-policies
COPY web/org-sessions web/org-sessions
COPY web/session-limit web/session-limit
COPY web/pqc web/pqc
COPY web/openpgp/build.sh web/openpgp/cnsa.patch web/openpgp/
COPY web/org-overview web/org-overview
COPY web/org-setup web/org-setup
COPY web/ledger web/ledger
COPY web/admin-look web/admin-look
COPY web/ledger-auth web/ledger-auth
COPY web/first-use web/first-use
COPY web/fss-parts web/fss-parts
COPY web/recovery-kit/template.pdf web/recovery-kit/thumbnail.svg web/recovery-kit/
COPY web/recovery-kit/fonts web/recovery-kit/fonts
# Spell-check languages for the office editor: all by default, or e.g. "en_US ar" (web/office/README.md).
ARG OFFICE_DICTIONARIES=all
ARG BRAND_DOMAIN=
ARG BRAND_NAME=
ARG BRAND_TERMS_URL=
ARG BRAND_PRIVACY_URL=
# Only /out goes on to the image below. The checkout is removed in the same step, so this layer
# holds only the apps and stays small in the build cache.
RUN BRAND_DOMAIN="$BRAND_DOMAIN" BRAND_NAME="$BRAND_NAME" \
    BRAND_TERMS_URL="$BRAND_TERMS_URL" BRAND_PRIVACY_URL="$BRAND_PRIVACY_URL" \
    OFFICE_DICTIONARIES="$OFFICE_DICTIONARIES" web/build.sh /out drive \
 && rm -rf /webclients /root/.cache

# The help pages (web/help/README.md): checked and framed by build.mjs, which needs only Node.
# --strict: a broken link, a page in one language only or anything a page may not contain fails
# the image build.
FROM node:26.13.1-bookworm@sha256:893ea48106e988a5f91e69629d6472600daa9d0494adf7db87eb0b886ce82255 AS help
WORKDIR /src
COPY web/help web/help
RUN node web/help/build.mjs --strict

# Every inline script of the apps is one their Content-Security-Policy allows by its hash
# (app_headers in web/Caddyfile, web/scripts/csp-inline.mjs): otherwise the image fails to build
# rather than serve a page whose script the browser refuses. The image keeps the stamp only.
FROM node:26.13.1-bookworm@sha256:893ea48106e988a5f91e69629d6472600daa9d0494adf7db87eb0b886ce82255 AS csp
WORKDIR /src
COPY web/scripts/csp-inline.mjs web/scripts/
COPY web/Caddyfile web/
COPY --from=drive /out/drive /out/drive
COPY --from=drive /out/account /out/account
COPY --from=drive /out/calendar /out/calendar
RUN node web/scripts/csp-inline.mjs web/Caddyfile /out/drive /out/account /out/calendar > /csp-checked

FROM caddy:2.11@sha256:ba5419d52b77fc3e52d78418342ed27f009d9d36dbae790d12a5dfbbde1b4ab7
COPY --from=drive /out/drive /srv/apps/drive
COPY --from=drive /out/account /srv/apps/account
COPY --from=drive /out/calendar /srv/apps/calendar
COPY --from=drive /out/verify /srv/apps/verify
COPY web/landing /srv/apps/landing
COPY --from=help /src/web/help/dist /srv/apps/help
COPY web/Caddyfile /etc/caddy/Caddyfile
COPY --from=csp /csp-checked /etc/caddy/csp-checked
