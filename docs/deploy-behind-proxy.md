# Deploying behind an existing reverse proxy

[self-hosting.md](self-hosting.md) runs vaultdrive with its own Caddy on ports 80 and 443.
On a machine where another reverse proxy already owns those ports (nginx, Traefik, a load
balancer), use [`deploy/proxy`](../deploy/proxy) instead. It publishes no ports: the front
proxy terminates TLS and forwards to a plain-HTTP Caddy on a shared Docker network, which
serves every web app and the API.

## Host names

Proton's apps find each other by host name, by replacing the first label of their own host.
With apps under `example.com` you need these names, all pointing at the front proxy:

| Host | Serves |
|---|---|
| `drive.example.com` | Drive web app, and the API at `/api` and at the root (SDK, CLI, native apps) |
| `account.example.com` | Account app: sign-in and sign-up (`/drive/signup`) |
| `calendar.example.com` | Calendar, and its booking pages (`/bookings/...`) |
| `verify.example.com` | the email check the native apps open at sign-up (Proton's `verify` app; only its two API routes, never framed) |
| `docs.example.com` | Docs |
| `docs-editor.example.com` | the Docs editor, framed by Docs |
| `docs-rts.example.com` | Docs' real-time relay (websockets) |
| `office.example.com` | the office editor, framed by Drive from its own host ([web/office/README.md](../web/office/README.md#security)) |
| `account-api.example.com`, `drive-api.example.com`, `calendar-api.example.com`, `docs-api.example.com` | the API; the Account app loads its sign-up anti-abuse frame from `account-api` |

A wildcard DNS record (`*.example.com`) covers them all. One certificate with all twelve names
is enough. Without `office`, the office editor does not open (Drive on `drive.` frames it from
`office.`). Calendar's API (`/calendar/...`) is part of the server, like Drive's and Docs'.

## Build the web apps

The server machine does not need Node: build on another machine and copy the result. The
`e2e/` scripts build Proton's open-source clients; for a deployment, rebrand them with
`BRAND_DOMAIN` (and optionally `BRAND_NAME`, default `vaultdrive`):

```sh
cd e2e
npm install
BRAND_DOMAIN=example.com E2E_BUILD_ACCOUNT=1 E2E_BUILD_CALENDAR=1 E2E_NO_PROTON_REGISTRY=1 npm run build:client
BRAND_DOMAIN=example.com npm run build:docs
```

Branding ([`e2e/scripts/brand.mjs`](../e2e/scripts/brand.mjs)) replaces the product names
("Proton Drive" becomes the brand), every logo and favicon, and points every link to Proton's
sites (`proton.me`, `account.proton.me`, `protonmail.com`, ...) at `BRAND_DOMAIN`, keeping the
subdomain. Those pages need not exist. It also swaps Proton's violet for the brand's jade in the
Proton, Carbon, Snow and Ivory themes. The logo is a jade tile with a keyhole and the name set in
Manrope, outlined into paths (`e2e/scripts/brand-wordmark.json`). To use your own logo, edit the
glyphs and `jade` in `brand.mjs`; with another `BRAND_NAME`, rerun `brand-wordmark.mjs` (or the
name is drawn as plain text).

Without `BRAND_DOMAIN` the builds stay unbranded, as the e2e tests expect.

## Package and copy

```sh
deploy/proxy/package.sh v0.1.0
scp dist/vaultdrive-v0.1.0-*.tar.gz server:/tmp/
```

On the server:

```sh
mkdir -p /opt/vaultdrive && cd /opt/vaultdrive
tar -xzf /tmp/vaultdrive-v0.1.0-deploy.tar.gz --strip-components=1
docker load < /tmp/vaultdrive-v0.1.0-image.tar.gz
cp vaultdrive.env.example vaultdrive.env && chmod 600 vaultdrive.env
$EDITOR vaultdrive.env
cat > .env <<EOF
FRONT_NETWORK=the_front_proxys_network
VAULTDRIVE_IMAGE=vaultdrive:v0.1.0
EOF
docker compose up -d
```

In `vaultdrive.env` set at least:

```sh
VAULTDRIVE_PUBLIC_URL=https://drive.example.com
VAULTDRIVE_DOMAIN=example.com
VAULTDRIVE_ALLOW_SIGNUP=true          # or create accounts with `vaultdrive user add`
VAULTDRIVE_BRAND_NAME=vaultdrive
# Optional mail, for invitation emails:
VAULTDRIVE_SMTP_HOST=smtp.example.com
VAULTDRIVE_SMTP_USERNAME=...
VAULTDRIVE_SMTP_PASSWORD=...
VAULTDRIVE_SMTP_FROM=vaultdrive <noreply@example.com>
```

`VAULTDRIVE_HOST` and `VAULTDRIVE_DOCS_RTS_HOST` are only read by the standalone Caddyfile and
can stay unset here. Check mail with
`docker compose exec vaultdrive vaultdrive mail-test -to you@example.com`.

## The landing page

The landing page for organizations (`web/landing`) comes with the package. To
serve it on the bare domain, put its host names in `.env` next to
`compose.yaml`, **separated by spaces**, and forward them from the front proxy
like the app hosts (`nginx.conf.example` lists `example.com` and
`www.example.com`):

```sh
VAULTDRIVE_LANDING_HOSTS=example.com www.example.com
VAULTDRIVE_APPS_DOMAIN=example.com        # where "Sign in" goes: account.example.com
VAULTDRIVE_CONTACT_EMAIL=sales@example.com  # empty: the demo form says no address is set
```

Then `docker compose up -d` again. Unset, only `landing.localhost` gets the page.

## The front proxy

[`deploy/proxy/nginx.conf.example`](../deploy/proxy/nginx.conf.example) is a complete nginx
server block. What any front proxy must do:

- forward all ten host names to `vaultdrive-web:80`, keeping the `Host` header;
- set `X-Forwarded-Proto: https` (vaultdrive builds its block and share URLs from it);
- pass websocket upgrades (Docs);
- neither buffer nor cap request bodies (file blocks stream through);
- over HTTP/2, let an upload have megabytes in flight. nginx's default HTTP/2 window is 64 KB
  per request, which holds a 4 MiB block to 64 KB per round trip; the example sets
  `client_body_buffer_size 2m` and `http2_body_preread_size 1m` (performance.md, "Uploads").

The stack's Caddy trusts forwarded headers from private networks only, and vaultdrive's
default `VAULTDRIVE_TRUSTED_PROXIES` does the same.

## Upgrade and roll back

Load the new image, unpack the new web builds over `web/`, change `VAULTDRIVE_IMAGE` and run
`docker compose up -d`. Take a backup first (`vaultdrive backup`, see self-hosting.md); to roll
back, put the old image tag back and restore the backup if the database was migrated.
