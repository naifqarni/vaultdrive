# syntax=docker/dockerfile:1
# The vaultdrive server as a small, static, non-root image.
#
#   docker build -t vaultdrive .
#   docker run -v vaultdrive-data:/data -p 8080:8080 vaultdrive
#
# deploy/compose.yaml runs it behind Caddy with automatic TLS.

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
# go.mod replaces github.com/ProtonMail/go-crypto with this vendored copy.
COPY third_party/go-crypto third_party/go-crypto
RUN go mod download
COPY . .
# modernc.org/sqlite is pure Go, so the binary needs no C library.
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X github.com/naifqarni/vaultdrive/internal/server.Version=${VERSION}" -o /out/vaultdrive ./cmd/vaultdrive \
 && mkdir -p /out/data /out/backups

FROM gcr.io/distroless/static-debian12:nonroot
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
