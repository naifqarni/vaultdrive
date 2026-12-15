# vaultdrive Chat

End-to-end encrypted team chat for vaultdrive, as an app of its own at `chat.<domain>`: a
[Matrix](https://matrix.org) homeserver (Synapse) and Element Web, skinned as vaultdrive, signed in
with the person's account (the account's connector, Drive's `/chat-connect`, hands chat a
one-minute JWT; see docs/chat.md). Company SSO (Keycloak) is an optional second way in, off by default: see "Company SSO" below. Design and reasons: the "vaultdrive Chat: design note".

| Piece | What | Where |
| --- | --- | --- |
| `synapse` | Synapse v1.167.0, client API only, no federation, no passwords | `synapse/homeserver.yaml.in` |
| `db` | Postgres 17, small buffers | `compose.yaml` |
| `element` | Element Web v1.12.36 with the vaultdrive theme, logo and config | `element/` |
| Gateway vhost | `/_matrix`, `/_synapse/client` to Synapse, the rest to Element; federation paths 404 | `gateway/chat.conf.template` |
| Keycloak client (optional) | `vaultdrive-chat` in the `vaultdrive` realm, only for company SSO | `keycloak/create-client.sh` |
| Workspace | `#vaultdrive` space and encrypted `#general`, owned by `@vaultdrive` | `scripts/bootstrap.py` |
| Reach module | Synapse asks Drive who may invite whom: no contact across organizations | `synapse/modules/vaultdrive_reach.py` |
| Smoke test | Two people sign in, talk in #general and a DM; the server holds only ciphertext | `e2e/chat-smoke.cjs` |

Each organization gets its own space and `#general`, made by the Drive server with every enabled member joined (`internal/server/chat_org.go`; Drive needs `VAULTDRIVE_CHAT_ADMIN_URL`, `VAULTDRIVE_CHAT_ADMIN_TOKEN` = the bot token in `data/bot-token`, and `VAULTDRIVE_CHAT_SERVER_NAME`). People find only those they share a room with (`search_all_users: false`).
Every room and DM is encrypted by default (`encryption_enabled_by_default_for_room_type: all`).

## Install (RanLab server)

Assumes the layout in `D:\hetzer\SERVER-CONTEXT.md`: the nginx gateway in
`nextcloud-gateway-1` on network `nextcloud_default`, certbot in `nextcloud-certbot-1`,
Keycloak in `nextcloud-keycloak-1`.

```sh
mkdir -p /opt/vaultdrive-chat && cd /opt/vaultdrive-chat
# copy this folder here (deploy/chat from the repo)
cp .env.example .env && chmod 600 .env
# fill CHAT_HOST=chat.ranlab.dev, DRIVE_URL=https://drive.ranlab.dev, the four secrets
# (openssl rand -hex 32). Leave OIDC_ISSUER empty unless you want company SSO (below).
./scripts/render.sh                  # data/homeserver.yaml
./scripts/install-element.sh         # element/webroot
docker compose run --rm --no-deps --user 991:991 --entrypoint python synapse \
  -m synapse.app.homeserver -c /data/homeserver.yaml --generate-keys
docker compose up -d
docker compose exec synapse python3 /scripts/bootstrap.py

# certificate and vhost
docker exec nextcloud-certbot-1 certbot certonly --webroot -w /var/www/acme -d chat.ranlab.dev \
  --cert-name vaultdrive-chat --key-type ecdsa --non-interactive --agree-tos
cp gateway/chat.conf.template /opt/nextcloud/zt/nginx/templates/vaultdrive-chat.conf.template
docker exec nextcloud-gateway-1 sh -c 'cp /etc/nginx/templates/vaultdrive-chat.conf.template /etc/nginx/conf.d/vaultdrive-chat.conf && nginx -t && nginx -s reload'
```

## Who reaches whom

Every organization shares this chat server, and a chat ID follows from an email address. So
Synapse asks Drive before anyone reaches anyone (`synapse/modules/vaultdrive_reach.py`, loaded
through `modules:` in `homeserver.yaml`; Drive answers on `POST /chat/v1/reach`):

- an invitation or a new direct message goes through only between people Drive lets share
  with each other: the same organization, a linked one, or two people in no organization;
- joining a room without an invitation needs the same between the room's creator and the
  person joining, so a public room is no door between organizations;
- the server's room directory lists nothing, and invitations by email address are off;
- the admin bot is not asked about: Drive still arranges each organization's rooms.

When Synapse gets no answer from Drive, invitations are refused. So Drive must be reachable
from the `synapse` container at `DRIVE_URL`, or at `DRIVE_INTERNAL_URL` when set, and must
run a version that has the route, with `VAULTDRIVE_CHAT_SECRET` and
`VAULTDRIVE_CHAT_SERVER_NAME` set: upgrade Drive first, then `./scripts/render.sh` and
`docker compose up -d synapse`. The token Synapse shows Drive is derived from
`CHAT_JWT_SECRET` by `render.sh` (it needs `openssl`). Rooms and conversations that already
exist stay as they are.

Test against a real Synapse (not part of `make test`):

```sh
python3 -m venv /tmp/syn && /tmp/syn/bin/pip install matrix-synapse==1.167.0
/tmp/syn/bin/python deploy/chat/e2e/reach-module-test.py
```

## Company SSO (optional, off by default)

People sign in to chat with their Drive account, and Drive decides who gets which chat
account: never the admin bot's, not a suspended or removed person's, not a name someone else
held before. Company SSO is a second door that skips all of that: Synapse signs a Keycloak
user in to the chat account named after their `preferred_username` (`allow_existing_users`),
whatever Drive thinks of them. A realm user called `vaultdrive` would be the admin bot; one
with a colleague's name would be that colleague.

So it is off unless `OIDC_ISSUER` is set in `.env`: `render.sh` then leaves `oidc_providers`
and `sso` out of `homeserver.yaml`, and the sign-in page does not offer it. Turn it on only
when every user of the realm is the same person as the Drive account of that name, nobody can
register in the realm or change their own username, and no realm user is named like the bot:

```sh
# .env: OIDC_ISSUER=https://sso.ranlab.dev/realms/vaultdrive
./keycloak/create-client.sh https://chat.ranlab.dev | tail -1     # -> OIDC_CLIENT_SECRET in .env
./scripts/render.sh && ./scripts/install-element.sh && docker compose restart synapse
```

While it is on, set `VAULTDRIVE_CHAT_COMPANY_SSO=1` on Drive: otherwise Drive locks every chat
account that belongs to no Drive account (docs/chat.md, "Leaving"), which is what you want
without SSO and not with it.

To turn it off on a server that has it: empty `OIDC_ISSUER`, then the same three commands.
People keep their accounts and sign in through Drive.

Synapse reaches Keycloak at its public address (`https://sso.ranlab.dev`). If the container
cannot reach the server's own public IP, add `extra_hosts: ["sso.ranlab.dev:host-gateway"]`
to the `synapse` service.

### Forgot password on the sign-in page

Keycloak's sign-in page for the chat has no "Forgot password?" link until the realm allows
it, so someone who forgets their password has nowhere to go. Keycloak sends the reset link
by email, so set up the realm's email first (Realm settings, Email: sender address and SMTP
server, then Test connection), then turn the link on:

```sh
# the admin login is KC_ADMIN_USER and KC_ADMIN_PASSWORD in /opt/nextcloud/.env
kc() { docker exec -i nextcloud-keycloak-1 /opt/keycloak/bin/kcadm.sh "$@"; }
kc config credentials --server http://localhost:8080 --realm master --user "$KC_ADMIN_USER" --password "$KC_ADMIN_PASSWORD"
kc update realms/vaultdrive -s resetPasswordAllowed=true
```

Or in the admin console: realm vaultdrive, Realm settings, Login, Forgot password on. Leave it
off while the realm cannot send email: the link would promise a mail that never arrives.
## Backup and restore

```sh
./scripts/backup.sh /root/backups/chat/$(date -u +%Y%m%dT%H%M%SZ)   # database, data/, .env
./scripts/restore.sh /root/backups/chat/<that dir> [-replace]
```

The runbook, a test restore beside the live stack and restore times are in
[docs/backup-drill.md](../../docs/backup-drill.md).

## Test

```sh
CHAT_URL=https://chat.ranlab.dev CHAT_USER_A=user1:pass CHAT_USER_B=user2:pass \
  node deploy/chat/e2e/chat-smoke.cjs /tmp/chat-shots
```

Add `CHAT_ADMIN_URL` (Synapse itself, e.g. through an SSH tunnel to the container) and
`CHAT_ADMIN_TOKEN` (`data/bot-token`) to also check that the server stores only ciphertext.

## Operate

```sh
cd /opt/vaultdrive-chat
docker compose ps | logs -f synapse | restart synapse
docker compose exec db pg_dump -U synapse synapse | gzip > /root/chat-$(date +%Y%m%d).sql.gz
```

Upgrade Element: change `version` and `sha256` in `scripts/install-element.sh`, run it; nginx
serves the new files at once. Upgrade Synapse: change its tag in `compose.yaml`,
`docker compose up -d synapse`. A changed `homeserver.yaml.in` needs `./scripts/render.sh`
and a restart.

## Roll back / remove

```sh
rm /opt/nextcloud/zt/nginx/templates/vaultdrive-chat.conf.template
docker exec nextcloud-gateway-1 sh -c 'rm /etc/nginx/conf.d/vaultdrive-chat.conf && nginx -s reload'
cd /opt/vaultdrive-chat && docker compose down          # add -v to delete the database
docker exec nextcloud-certbot-1 certbot delete --cert-name vaultdrive-chat
# Keycloak, if company SSO was on: delete client vaultdrive-chat in realm vaultdrive
```

## Its own app, and one set of keys

Conversations runs on its own; Drive only links to it ([docs/chat.md](../../docs/chat.md)).
Tell the Drive server where chat is with `VAULTDRIVE_CHAT_URL=https://chat.ranlab.dev`
(`-chat-url`): Drive's app bar links there, and Drive's connector page (`/chat-connect`, which
chat loads in a hidden frame, `element/vaultdrive/vaultdrive-bridge.js`) answers that origin
only. Chat's `DRIVE_URL` is the Drive address whose connector it loads; signing in to chat
goes through it, so put both on sibling hosts of one domain (`chat.ranlab.dev`,
`drive.ranlab.dev`): a frame from another site does not see the account's sign-in.
Nobody may frame chat (`frame-ancestors 'none'`).

`element/vaultdrive/vaultdrive-keys.js` (loaded by index.html) asks the connector for the
person's Matrix recovery key; the first time, it makes one and hands it over to keep, encrypted
to the account's user key (`/chat/v1/recovery`). Any later browser is then verified and reads
its message backup with no prompt. It makes a new key only when the connector answers that it
keeps none: an error, no answer, or a key for other secret storage leaves the account's keys
alone.

Sign-in: put the same random value in chat's `.env` as `CHAT_JWT_SECRET` and in Drive's
environment as `VAULTDRIVE_CHAT_SECRET` (`openssl rand -hex 32`), run `./scripts/render.sh`,
`./scripts/install-element.sh` and restart synapse.

## Not yet

- One space per vaultdrive organization; today everyone shares one workspace.
- New members can't read #general messages sent before they joined: Matrix shares message
  keys only with members present at the time.
