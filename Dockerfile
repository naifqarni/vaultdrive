# syntax=docker/dockerfile:1.22@sha256:4a43a54dd1fedceb30ba47e76cfcf2b47304f4161c0caeac2db1c61804ea3c91
# The vaultdrive server as a small, static, non-root image.
#
#   docker build -t vaultdrive .
#   docker run -v vaultdrive-data:/data -p 8080:8080 vaultdrive
#
# deploy/compose.yaml runs it behind Caddy with automatic TLS.
#
# Reproducible: the base images are pinned by digest (Dependabot moves them),
# the Go toolchain is the one go.mod names, and the binary is built with
# -trimpath and no build ID, so the same commit gives the same bytes. Release
# images are built with SOURCE_DATE_EPOCH set to the commit time and BuildKit's
# rewrite-timestamp, which makes the image digest repeatable too
# (docs/releasing.md, "Reproducible builds"; checked by .github/workflows/release.yml).

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS build
WORKDIR /src
COPY go.mod go.sum ./
# go.mod replaces github.com/ProtonMail/go-crypto with this vendored copy.
COPY third_party/go-crypto third_party/go-crypto
RUN go mod download
COPY . .
# modernc.org/sqlite is pure Go, so the binary needs no C library, and the
# build stage runs on the builder's own platform and cross-compiles for the
# target (a multi-platform build needs no emulation).
ARG VERSION=dev
# The git commit, for the source link (GET /source); optional.
ARG COMMIT=
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -buildvcs=false -ldflags="-s -w -buildid= -X github.com/naifqarni/vaultdrive/internal/server.Version=${VERSION} -X github.com/naifqarni/vaultdrive/internal/server.Commit=${COMMIT}" -o /out/vaultdrive ./cmd/vaultdrive \
 && mkdir -p /out/data /out/backups

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/vaultdrive /usr/local/bin/vaultdrive
# An empty /data owned by the nonroot user, so a fresh named volume is writable.
COPY --from=build --chown=65532:65532 /out/data /data
COPY --from=build --chown=65532:65532 /out/backups /backups
ENV VAULTDRIVE_DATA=/data \
    VAULTDRIVE_LISTEN=0.0.0.0:8080
VOLUME /data
EXPOSE 8080
USER 65532:65532
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["/usr/local/bin/vaultdrive", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/vaultdrive"]
CMD ["serve"]
