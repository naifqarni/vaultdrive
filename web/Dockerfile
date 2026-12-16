# syntax=docker/dockerfile:1.22@sha256:4a43a54dd1fedceb30ba47e76cfcf2b47304f4161c0caeac2db1c61804ea3c91
# vaultdrive-web: Caddy with production builds of Proton's Drive, Account,
# Calendar and Docs web apps, in front of the vaultdrive server. See docs/self-hosting.md.
#
#   docker build -f web/Dockerfile -t vaultdrive-web .     # from the repository root
#
# The build takes 20-40 minutes and about 8 GB of memory. The two parts build
# from different WebClients commits and Node versions (e2e/webclients.lock and
# e2e/docs-webclients.lock); keep the Node images below in step with them.
# --build-arg BRAND_DOMAIN=example.com [--build-arg BRAND_NAME=...] rebrands the
# apps (e2e/scripts/brand.mjs). BRAND_TERMS_URL and BRAND_PRIVACY_URL give the
# sign-in and sign-up pages links to your terms and privacy policy; without
# them the pages show none (web/scripts/minimal.mjs).

FROM node:26.13.1-bookworm@sha256:893ea48106e988a5f91e69629d6472600daa9d0494adf7db87eb0b886ce82255 AS drive
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates curl unzip && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY e2e/webclients.lock e2e/docs-webclients.lock e2e/
COPY e2e/scripts e2e/scripts
COPY e2e/packages e2e/packages
COPY web/build.sh web/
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
COPY web/pqc web/pqc
COPY web/openpgp/build.sh web/openpgp/cnsa.patch web/openpgp/
COPY web/chat web/chat
COPY web/org-overview web/org-overview
COPY web/org-setup web/org-setup
COPY web/calendar web/calendar
COPY web/dashboard web/dashboard
# Spell-check languages for the office editor: all by default, or e.g. "en_US ar" (web/office/README.md).
ARG OFFICE_DICTIONARIES=all
ARG BRAND_DOMAIN=
ARG BRAND_NAME=
ARG BRAND_TERMS_URL=
ARG BRAND_PRIVACY_URL=
# The checkout and its node_modules (several GB) are removed in the same step, so
# they never become a layer.
RUN BRAND_DOMAIN="$BRAND_DOMAIN" BRAND_NAME="$BRAND_NAME" \
    BRAND_TERMS_URL="$BRAND_TERMS_URL" BRAND_PRIVACY_URL="$BRAND_PRIVACY_URL" WEB_BUILD_CACHE=/tmp/webclients \
    OFFICE_DICTIONARIES="$OFFICE_DICTIONARIES" web/build.sh /out drive \
 && rm -rf /tmp/webclients /root/.local/share/pnpm /root/.cache /root/.npm

FROM node:24.24.0-bookworm@sha256:2eff7bfe375e165896a9398f15ec98647a1882909c9fb31fca16dd3e1dfe3624 AS docs
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY e2e/webclients.lock e2e/docs-webclients.lock e2e/
COPY e2e/scripts e2e/scripts
COPY e2e/packages e2e/packages
COPY web/build.sh web/
COPY web/scripts web/scripts
COPY web/locales web/locales
COPY web/pqc web/pqc
COPY web/openpgp/build.sh web/openpgp/cnsa.patch web/openpgp/
COPY web/watermark web/watermark
COPY web/apps web/apps
COPY web/chat/chatOrigin.ts web/chat/chatLink.ts web/chat/
COPY sdk/watermark/src sdk/watermark/src
ARG BRAND_DOMAIN=
ARG BRAND_NAME=
ARG BRAND_TERMS_URL=
ARG BRAND_PRIVACY_URL=
# The checkout and its node_modules (several GB) are removed in the same step, so
# they never become a layer.
RUN BRAND_DOMAIN="$BRAND_DOMAIN" BRAND_NAME="$BRAND_NAME" \
    BRAND_TERMS_URL="$BRAND_TERMS_URL" BRAND_PRIVACY_URL="$BRAND_PRIVACY_URL" WEB_BUILD_CACHE=/tmp/webclients \
    web/build.sh /out docs \
 && rm -rf /tmp/webclients /root/.local/share/pnpm /root/.cache /root/.npm

FROM caddy:2.11@sha256:ba5419d52b77fc3e52d78418342ed27f009d9d36dbae790d12a5dfbbde1b4ab7
COPY --from=drive /out/drive /srv/apps/drive
COPY --from=drive /out/account /srv/apps/account
COPY --from=drive /out/calendar /srv/apps/calendar
COPY --from=drive /out/verify /srv/apps/verify
COPY --from=docs /out/docs /srv/apps/docs
COPY --from=docs /out/docs-editor /srv/apps/docs-editor
COPY web/landing /srv/apps/landing
COPY web/Caddyfile /etc/caddy/Caddyfile
