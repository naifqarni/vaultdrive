# syntax=docker/dockerfile:1
# vaultdrive-web: Caddy with production builds of Proton's Drive, Account and
# Docs web apps, in front of the vaultdrive server. See docs/self-hosting.md.
#
#   docker build -f web/Dockerfile -t vaultdrive-web .     # from the repository root
#
# The build takes 20-40 minutes and about 8 GB of memory. The two parts build
# from different WebClients commits and Node versions (e2e/webclients.lock and
# e2e/docs-webclients.lock); keep the Node images below in step with them.
# --build-arg BRAND_DOMAIN=example.com [--build-arg BRAND_NAME=...] rebrands the
# apps (e2e/scripts/brand.mjs).

FROM node:26.13.1-bookworm AS drive
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY e2e/webclients.lock e2e/docs-webclients.lock e2e/
COPY e2e/scripts e2e/scripts
COPY e2e/packages e2e/packages
COPY web/build.sh web/
COPY web/scripts web/scripts
ARG BRAND_DOMAIN=
ARG BRAND_NAME=
RUN BRAND_DOMAIN="$BRAND_DOMAIN" BRAND_NAME="$BRAND_NAME" web/build.sh /out drive

FROM node:24.22.2-bookworm AS docs
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY e2e/webclients.lock e2e/docs-webclients.lock e2e/
COPY e2e/scripts e2e/scripts
COPY e2e/packages e2e/packages
COPY web/build.sh web/
COPY web/scripts web/scripts
ARG BRAND_DOMAIN=
ARG BRAND_NAME=
RUN BRAND_DOMAIN="$BRAND_DOMAIN" BRAND_NAME="$BRAND_NAME" web/build.sh /out docs

FROM caddy:2
COPY --from=drive /out/drive /srv/apps/drive
COPY --from=drive /out/account /srv/apps/account
COPY --from=docs /out/docs /srv/apps/docs
COPY --from=docs /out/docs-editor /srv/apps/docs-editor
COPY web/Caddyfile /etc/caddy/Caddyfile
