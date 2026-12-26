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
BRAND_DOMAIN=example.com E2E_BUILD_ACCOUNT=1 E2E_BUILD_CALENDAR=1 npm run build:client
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
(umask 077; echo "PGPASSWORD=$(openssl rand -hex 32)" > postgres.env)   # the database password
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

The stack's Caddy trusts forwarded headers from private networks only, so only a front
proxy on a private network can name the client. Caddy reads the client's address from the
front proxy's `X-Forwarded-For`, right to left, taking the first address that is not a
private network (`trusted_proxies_strict`), and sends vaultdrive that one address alone
(`header_up X-Forwarded-For {client_ip}` on every upstream). vaultdrive believes
`X-Forwarded-For` from the stack's Caddy container alone (below). The front proxy should set
`X-Forwarded-For` to the address it was connected from (nginx: `$remote_addr`, as the
example does) or append to it; either way a client cannot choose its address.

## Client addresses

Rate limits, sign-in lockouts, organization network allow-lists
([org-networks.md](org-networks.md)), storage network checks and every audit record use the
client's address. Behind a proxy that is the last `X-Forwarded-For` entry added by a proxy
vaultdrive trusts, `VAULTDRIVE_TRUSTED_PROXIES` (`-trusted-proxies`): comma-separated
addresses, networks (`10.0.4.0/24`) or host names (`caddy`), and the keywords `loopback`,
`private` and `none`.

- The default is loopback only: a proxy on the same machine, such as nginx or Caddy in
  front of a systemd service, needs nothing.
- `deploy/compose.yaml` sets `caddy`, and `deploy/proxy/compose.yaml` sets `web`: the Caddy
  container, by its name, because Docker chooses its address. vaultdrive resolves the name
  again every 30 seconds and when a peer it does not know appears, so a recreated container
  is picked up. The admin listener does not use this list: it believes `X-Forwarded-For`
  only from `VAULTDRIVE_ADMIN_TRUSTED_PROXIES`, unset by default, so its operator log keeps
  the real peer (through the published port, Docker's gateway) whatever this lists.
- Anything else (a load balancer, an ingress controller, a proxy on another machine) must
  be listed, by its address or the smallest network that holds it. Listing a whole private
  network (`private`) lets every client on it, such as staff on the VPN, choose the address
  it is limited, allowed and audited by.

To change it in a compose stack, set `VAULTDRIVE_TRUSTED_PROXIES` in the shell or in `.env`
next to the compose file: the compose file's setting wins over `vaultdrive.env`.

**Upgrading from a version before this change.** The default used to be loopback *and* all
private networks. Deployments with the shipped compose files name their Caddy, but must also
take the new Caddyfile of the same release (`deploy/Caddyfile`, `deploy/proxy/Caddyfile`, or
the `vaultdrive-web` image), which sends vaultdrive the client's address alone. With an older
Caddyfile behind a front proxy, Caddy passes `client, front-proxy` and vaultdrive, trusting
only Caddy, takes the front proxy's address for every client. A Caddyfile of your own must add
`header_up X-Forwarded-For {client_ip}` to each `reverse_proxy` and `forward_auth` to
vaultdrive. Any other deployment whose proxy reaches vaultdrive from a private address (a proxy
container on your own network, a Kubernetes ingress, a load balancer) must now list it, for
example `VAULTDRIVE_TRUSTED_PROXIES=10.0.4.12` or `=private` for the old behaviour. Until then
every request seems to come from the proxy: all clients share one rate-limit allowance, and
organization network allow-lists see the proxy's address. The server logs the addresses it is
given at start.

## The database

The stack runs Postgres (`postgres`, container `vaultdrive-postgres`) on a network only the
server joins, as `deploy/compose.yaml` does ([storage.md](storage.md)). `vaultdrive.env.example`
already points the server at it; its password is `PGPASSWORD` in `postgres.env`, next to
`compose.yaml`. On its first start Postgres runs `postgres-init/`: the server gets an ordinary
database user, and the superuser signs in only on the machine
(`docker compose exec postgres psql -U postgres`).

### Moving from SQLite to Postgres

A server installed before Postgres was standard keeps its database in SQLite (`VAULTDRIVE_DB`
empty) and logs a warning on every start. Move it with the server stopped; the blocks stay where
they are. In `/opt/vaultdrive`, after unpacking a release that has `postgres-init/`:

```sh
(umask 077; echo "PGPASSWORD=$(openssl rand -hex 32)" > postgres.env)
docker compose up -d --wait postgres
docker compose stop vaultdrive
docker compose run --rm --no-deps vaultdrive backup -out /backups/move -database-only
docker compose run --rm --no-deps vaultdrive verify-backup -from /backups/move
# in vaultdrive.env: VAULTDRIVE_DB=postgres://vaultdrive@postgres:5432/vaultdrive?sslmode=disable
docker compose run --rm --no-deps vaultdrive restore -from /backups/move
docker compose up -d
docker compose exec vaultdrive vaultdrive audit verify
docker compose exec vaultdrive vaultdrive secrets status
```

Free space, going back, and the copies to delete afterwards are as in
[storage.md, "Moving from SQLite to Postgres"](storage.md#moving-from-sqlite-to-postgres). Run
each `docker compose run` only while the server is stopped: a compose file that gives the
service a fixed address (the operator panel's) would otherwise clash with the running server.

## Upgrade and roll back

Load the new image, unpack the new web builds over `web/`, change `VAULTDRIVE_IMAGE` and run
`docker compose up -d`. A release that brings Postgres to this layout (the first with
`postgres-init/`) also needs `postgres.env` before that `up`, even while the server stays on
SQLite: `(umask 077; echo "PGPASSWORD=$(openssl rand -hex 32)" > postgres.env)`. Take a backup first (`vaultdrive backup`, see self-hosting.md); to roll
back, put the old image tag back and restore the backup if the database was migrated.
