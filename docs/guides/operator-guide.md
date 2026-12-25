# Operator guide: running vaultdrive for hosted customers

This guide is for us, the people who run the hosted service. Each customer is an
**organization** on one shared server. It gets:

- its own sign-in realm in our Keycloak;
- its own web address, `drive.<name>.<our domain>`;
- its own watermark, audit log, Conversations space and calendars.

The customer's own administrators have their guide in
[customer-admin-guide.md](customer-admin-guide.md). The full reference for the operator
panel is [docs/admin.md](../admin.md). This guide is the walk-through, and it links there
for details.

Everything here was checked against `main`. Where something lives only in an open pull
request, the section says **In review (#N)**.

## Contents

1. [Before the first customer](#1-before-the-first-customer)
2. [Signing in to the operator panel](#2-signing-in-to-the-operator-panel)
3. [Onboarding a customer](#3-onboarding-a-customer)
4. [Day-to-day support](#4-day-to-day-support)
5. [Suspending a customer](#5-suspending-a-customer)
6. [Offboarding a customer](#6-offboarding-a-customer)
7. [Deploys and rollback](#7-deploys-and-rollback)
8. [Backups and restore](#8-backups-and-restore)
9. [Monitoring](#9-monitoring)
10. [Known gaps](#10-known-gaps)

---

## 1. Before the first customer

The server needs these settings in `vaultdrive.env`, once.

| Setting | Why |
| --- | --- |
| `VAULTDRIVE_PUBLIC_URL`, `VAULTDRIVE_DOMAIN` | Our own address. The DNS check for customer addresses compares against it. |
| `VAULTDRIVE_SMTP_*` | Invitations, the realm's "choose your password" emails, and alerts. Without SMTP, adding a person on a customer's sign-in domain is refused. |
| `VAULTDRIVE_KEYCLOAK_URL`, `VAULTDRIVE_KEYCLOAK_CLIENT_ID`, `VAULTDRIVE_KEYCLOAK_CLIENT_SECRET` | A client in Keycloak's master realm, with client credentials and the `admin` role. Without all three, the panel offers no realms. Optional: `VAULTDRIVE_KEYCLOAK_PUBLIC_URL` and `VAULTDRIVE_KEYCLOAK_LOGIN_THEME`. |
| `VAULTDRIVE_ADMIN_ADDR` | Turns the operator panel on, on its own listener. Keep it on loopback. |
| `VAULTDRIVE_METRICS_ADDR`, `VAULTDRIVE_ALERT_TOKEN`, `VAULTDRIVE_ALERT_EMAIL` | Monitoring and alert emails ([section 9](#9-monitoring)). |

Two more things go in front of the server:

- **DNS:** a wildcard record for our domain, such as `*.ranlab.dev`. Without it, every
  customer needs its own DNS records first.
- **Keycloak through the proxy:** our sign-in host, `sso.<our domain>`, must pass
  `/realms/`, `/resources/` and `/admin/` to Keycloak. Customer administrators use
  `/admin/<realm>/console/`. The master realm should answer 404 from outside.

## 2. Signing in to the operator panel

The panel listens on loopback only (`compose.admin.yaml` publishes it on
`127.0.0.1:8081`, and inside Docker on a network no other container joins). To reach it, open
an SSH tunnel and browse to `http://localhost:8081`:

```sh
ssh -N -L 8081:127.0.0.1:8081 <you>@<server>
```

**On `main` today**, the panel signs in with the shared `VAULTDRIVE_ADMIN_TOKEN`. Its audit
log records every action as "operator", without a name.

**In review (#244, named operator accounts).** After it merges, each of us gets our own
account:

- **Sign-in** takes a name, a password and an authenticator code.
- **The shared token** works only once more: to set up the first operator on a server
  that has none. The setup page reads "Set up the first operator with the shared admin
  token". You can also run `vaultdrive operator add -name <you>` on the server. Either way
  you get a setup code, valid for 24 hours. Use it under "Set up an account with a setup
  code".
- **More people:** under **Operators, Add operator**, the panel shows a setup code for
  the new person once. Pass it on privately.
- **Scripts** use personal API tokens (`Authorization: Bearer vdop_...`) made under
  **Operators, Your API tokens**. A token lasts 1 to 365 days, 90 by default.
- **The Operator log** tab records who did what, numbered and hash-chained.
  `vaultdrive operator verify-log` checks the chain. Write down the latest number and hash
  somewhere outside the server from time to time.
- **Locked out:** on the server, `vaultdrive operator reset -name <you>` gives a new setup
  code.
- **After the deploy:** remove `VAULTDRIVE_ADMIN_TOKEN` from `vaultdrive.env` once the
  first operator is active. The server warns at start while it is still set.

## 3. Onboarding a customer

You need four things from the customer:

- the company name;
- the email address of their first administrator;
- the email domain their people sign in with, such as `acme.com`;
- how many people and how much storage they need.

### 3.1 Create the organization (one click)

In **Organizations, Create organization**, fill in:

| Field | Example | Notes |
| --- | --- | --- |
| Name | Acme Holding | Shown to the customer, and used for the realm name (`acme-holding`). |
| Users, storage | 25, 500 GB | Empty means the server default. You can change these later under **Set limits**. |
| First administrator's email | `dana@acme.com` | This person becomes the organization's owner. |
| Email domain for our sign-in | `acme.com` | Creates the Keycloak realm. Leave it empty only if the customer brings their own identity provider. |
| Web address | `acme` | Filled in from the name. It becomes `drive.acme.<our domain>`. Names we use ourselves (`drive`, `sso`, `www`, ...) are refused. |

![Create organization with a web address and a sign-in realm](img/operator-create-org.png)

One click does all of this:

1. **The organization**, with its limits.
2. **The first administrator's account.**
   - With SMTP, they get an email invitation with a link valid for 7 days, and choose
     their own password.
   - Without SMTP, or if you untick the invitation, the panel shows a **one-time
     password** once. Pass it on privately.
3. **The web address.** It is set and checked against DNS straight away. With our
   wildcard record the check passes at once. Otherwise the server checks again every five
   minutes for a week.
4. **The realm**, if you gave an email domain:
   - sign-in by email address, no self-registration, brute-force protection, a
     12-character password policy, English and Arabic, and two-factor for everyone;
   - the `vaultdrive` client, with the redirect addresses for both our host and the
     customer's;
   - a **realm administrator** (the owner, by default), with a **temporary password** that
     the panel shows once. This account can manage users only, not the realm's settings or
     clients;
   - the organization's single sign-on, set to the realm, with **Require single sign-on**
     on.

If any step of the realm fails, the realm is deleted again, so trying again starts clean.
An organization made earlier gets the same realm from its row, under **Our sign-in**.

### 3.2 Issue the certificate

The customer's hosts need a TLS certificate. A wildcard for our domain does **not** cover
`drive.acme.<our domain>`.

- **All-in-one image (`web/Caddyfile`):** nothing to do. Caddy gets a certificate on the
  first visit, after asking the server whether the host belongs to a verified domain.
- **Behind our nginx gateway (ranlab.dev):** run the helper script on the server:

  ```sh
  /opt/vaultdrive/add-customer-host.sh acme.ranlab.dev
  ```

  It issues one Let's Encrypt certificate (lineage `customer-acme-ranlab-dev`). The
  certificate covers `drive`, `account`, `docs`, `docs-rts`, `docs-editor`, `calendar`,
  `office` and the `-api` hosts under `acme.ranlab.dev`. The script then writes the
  gateway vhost, checks it with `nginx -t` and reloads nginx.
  `add-customer-host.sh --remove acme.ranlab.dev` undoes all of it. The certbot container
  renews the certificate.

  The script lives on the server only. It is not in this repository.
- **Any other proxy:** issue a certificate for those hosts, or a wildcard
  `*.acme.<our domain>`. Route them to the web container with the `Host` header unchanged:
  the server tells organizations apart by it.

Check the result:

```sh
curl -sI https://drive.acme.<our domain>
```

It should answer 200. The organization's row then shows **Custom domain: Verified**.

### 3.3 The watermark is the customer's

The watermark is set by the organization's own administrators, in the web app
(**Settings → Organization → Watermark**), not from this panel: on or off, its text, where it
applies, and **Locked** so that shares cannot turn it off. What a watermark can and cannot do
is in [watermark.md](../watermark.md): it deters and traces, but it does not enforce.

![An organization's row: our sign-in, single sign-on and custom domain](img/operator-org-row.png)

### 3.4 Hand over

Send the customer's first administrator, through a channel other than email if possible:

- their Drive address: `https://drive.acme.<our domain>`;
- the realm console address and the **temporary password**:
  `https://sso.<our domain>/admin/<realm>/console/`;
- the one-time Drive password, if you used one;
- a link to the [customer admin guide](customer-admin-guide.md).

The customer must do one step that we cannot do for them. In the web app, under
**Settings, Multi-user support**, they enable multi-user support. This creates the
organization's key in their browser. **Until it exists, people on their domain cannot
join.** The panel says so under Single sign-on.

### 3.5 Check the onboarding

- The organization's row shows **Our sign-in: Realm `<name>`**, with *last sync* filled in
  after a minute.
- **Audit log** lists `operator.org_create`, `operator.org_realm_created` and
  `operator.org_domain`.
- After the customer's first administrator signs in, a test person added from their Users
  page receives the "choose your password" email.

### 3.6 A customer who already has a realm

Our infrastructure team may already run a realm for a customer in our Keycloak, one realm per
customer, which the customer's other apps (chat, meetings, ...) sign in with too. The team
creates the realm and adds the customer's people; the customer's administrators get at most a
small tool over Keycloak for minor tasks. Drive plugs into that realm instead of making one, and
never changes its settings or users: those stay with the team that runs Keycloak.

**What we do:**

1. **Create the organization** as in [3.1](#31-create-the-organization-one-click), with its
   first administrator and its web address, but leave **Email domain for our sign-in**
   empty. (That field makes a *new* realm.)
2. **Issue the certificate** as in [3.2](#32-issue-the-certificate).
3. In the organization's row, under **Our sign-in**, fill in *Attach the customer's existing
   realm*:
   - **Realm:** its name, as in its console's address (`/admin/<realm>/console/`).
   - **Email domains it signs in**, such as `gmail.com outlook.com`, when its people use shared
     mail domains. People then sign in at the organization's own address
     (`https://drive.<name>.<our domain>`) only. Several customers may list the same shared
     domain.
   - *Or* **one domain they own**, such as `acme.com`, when all their people are on it. They
     can then also sign in on our main host, and no other customer may use that domain.
   - **Admin group** (optional), such as `drive-admins`: members of that top-level realm group
     become the organization's administrators within a minute.

   Click **Attach realm**. The server adds only a `vaultdrive` client to the realm, with the
   redirect and back-channel logout addresses. If the realm already has a client with that
   name, it refuses: the team that runs the realm removes or renames that client first.

**What the Keycloak team does (not from Drive):** adds and removes the customer's people in the
realm, and, if an admin group is set, puts the people who should administer Drive in that
group.

**What the customer's administrator does:**

1. Signs in to Drive at `https://drive.<name>.<our domain>` as the organization's first
   administrator, and under **Settings, Multi-user support** turns on multi-user support.
   Nobody else can join until this is done.
2. Tells their people to sign in at `https://drive.<name>.<our domain>`. Each person gets their
   own Drive at their first sign-in. Nobody is created by hand.
3. Grants the organization's key to any new administrator, in the web app's Users page. The
   key is end-to-end encrypted, so the server cannot give it to them.

**What is different from a realm we made:**

| | A realm we made | An attached realm |
| --- | --- | --- |
| Two-factor | Set from the panel | Set by the team that runs the realm |
| Adding, disabling or deleting people in Drive's Users page | Also done in the realm | Not done in the realm: the team that runs it manages people there |
| Detach, or delete the organization | Deletes the realm and its users | Removes Drive's client only; the realm stays |
| Sync (disabled in the realm means suspended here) | Yes | Yes |
| Password members moved to single sign-on when it is required | Yes | Only with one domain they own; never for shared domains |
| Reset or add a realm administrator | Yes | No: the realm is the customer's. A lost realm administrator is reset by whoever runs our Keycloak, in its master console, not from Drive's panel |

**Shared domains.** The realm vouches for the addresses, and whoever manages the realm could give
someone a `gmail.com` address that belongs to a person outside the company. So an account made
this way on a shared domain counts as that address only inside its own organization: when
someone elsewhere on the server shares with or invites that address, it goes to the address's
real owner as an outside invitation, not to this account. Its owner can still not sign up here
with that address while the account exists.

**Admin group means Drive admin rights.** Everyone put in the admin group can
manage the organization's members, policies, links, single sign-on and audit log in Drive at
once. Only the organization's key (and so other members' non-private files) waits until an
administrator who has it grants it.

### 3.7 A customer who brings their own identity provider

When the customer signs in with their own provider (Entra ID, Okta, Google, ...), set up as
single sign-on on their organization, nothing tells Drive when they disable someone, except
SCIM or OpenID Connect back-channel logout. Our Keycloak realms are synced every minute; their
provider is not. Before handing over, go through this with their administrator:

- [ ] **Offboarding: SCIM.** They turn on SCIM (Settings, Organization, Single sign-on; the
  owner only) and connect it in their provider. Deactivating someone there then suspends them
  here and ends their sessions at once. Entra ID and Okta both provision over SCIM.
- [ ] **Or back-channel logout**, if their provider sends it (Keycloak does; Entra ID does
  not): its address is `https://<their Drive host>/api/auth/sso/backchannel-logout`. It ends
  sessions when someone is signed out at the provider, not when they are disabled, so it is
  second best.
- [ ] **Neither:** tell them, in writing, that a disabled person keeps a session already open
  until it ends: 24 hours after sign-in, or 1 hour without use, by default
  ([org-sessions.md](../org-sessions.md)). Leavers must be disabled in Drive's Users page too
  ([customer admin guide](customer-admin-guide.md#when-your-people-sign-in-with-your-own-identity-provider)).
- [ ] **Session rules.** If they want longer sessions (they set them themselves), make sure
  SCIM is on first.
- [ ] **Check it.** With their administrator, disable a test person in their provider and see
  them signed out (SCIM: at once; otherwise at the end of the session).

## 4. Day-to-day support

| Request | Where |
| --- | --- |
| More users or storage | Organization row, **Set limits**. A limit cannot go below what is already used. |
| A realm administrator lost their password or authenticator | **Our sign-in, Reset or add a realm administrator**, with their address. This gives a new temporary password. |
| A second realm administrator | The same field, with a new address on their domain. |
| Someone was disabled in Keycloak but can still sign in | **Sync now**. The server syncs every realm once a minute anyway. |
| Turn two-factor on or off for new people | **Require / Stop requiring two-factor**. |
| One user's quota, or suspending one user | **Users** tab. Click the user. |
| A customer's own domain (`drive.acme.com`) | Organization row, **Custom domain**. They add CNAME records, then you click **Check DNS** and issue a certificate as in [3.2](#32-issue-the-certificate). The realm's redirect addresses follow automatically. |
| "What did you change on our account?" | **Audit log**: search for the organization's ID. They see the same events in their own Activity monitor. |

What we **cannot** do for a customer:

- read file names or contents;
- reset a member's password to recover their files. Their keys are unlocked only with their
  password, their recovery phrase, or by an administrator of an organization that holds a
  copy of the key;
- sign in as one of their users.

## 5. Suspending a customer

Use this for unpaid invoices or a security incident.

On the organization's row, click **Suspend**. At once:

- every account in the organization is signed out;
- sign-in is refused, with "This account has been suspended by the server administrator";
- public links stop working;
- nothing is deleted.

**Unsuspend** restores everything. It also lifts the suspension of any single account in
that organization that you had suspended separately, so suspend that account again
afterwards if needed.

The realm itself stays as it is. People can still sign in to Keycloak, but Drive refuses
them.

**Conversations:** suspended people get no new chat session, because chat sign-in goes
through Drive. But a browser that is already signed in to Conversations stays signed in.
To cut it off at once, deactivate the person on the chat server. See
[Known gaps](#10-known-gaps).

## 6. Offboarding a customer

1. **Agree a last day with the customer, and give them time to export.** Files are
   end-to-end encrypted, so only the customer can download them, from the web app or the
   desktop client. We cannot export their data for them.
2. **Suspend** the organization on the last day ([section 5](#5-suspending-a-customer)).
   Keep it suspended for the agreed grace period.
3. **Delete** the organization from its row, after typing its name. This removes, in one
   transaction:
   - every account in it and everything those accounts own;
   - pending invitations, single sign-on, SCIM tokens and custom domains;
   - **its Keycloak realm**, deleted right after. An attached realm (the customer's own,
     [3.6](#36-a-customer-who-already-has-a-realm)) is not deleted: only Drive's client is
     removed from it.

   If deleting the realm fails, the server logs
   `our single sign-on: deleting a deleted organization's realm`. Delete the realm by hand
   in Keycloak.

   **This cannot be undone**, except by restoring a backup of the whole server.
4. **Remove their hosts:** run `add-customer-host.sh --remove acme.<our domain>` on ranlab.dev,
   or the matching step on your proxy.
5. **Conversations:** the organization's space and `#general` stay on the chat server.
   Delete them with Synapse's admin API, and deactivate the members' chat accounts.
6. **Backups** still hold the customer's encrypted data until those backups age out.
   Tell the customer how long that is.

The audit log keeps `operator.org_delete`.

## 7. Deploys and rollback

The release is two files made by `deploy/proxy/package.sh <version>`:

- the server image (`vaultdrive-<version>-image.tar.gz`);
- the deploy bundle (`vaultdrive-<version>-deploy.tar.gz`): compose files, Caddyfile and
  examples.

The branded web builds come from `web/build.sh` with `BRAND_DOMAIN` set
([deploy-behind-proxy.md](../deploy-behind-proxy.md#build-the-web-apps)).

### Deploying on ranlab.dev

ranlab.dev is a dev server. We skip slow full backups there and keep only the previous
build for rollback.

```sh
# on the build machine
deploy/proxy/package.sh <version>
scp dist/vaultdrive-<version>-*.tar.gz <server>:/tmp/

# on the server
cd /opt/vaultdrive
docker load < /tmp/vaultdrive-<version>-image.tar.gz
tar -xzf /tmp/vaultdrive-<version>-deploy.tar.gz --strip-components=1   # keeps vaultdrive.env
mv web web-prev/web-$(date +%Y%m%d%H%M)-<old version>                    # keep the old web build
# unpack the new web builds into web/
sed -i 's/^VAULTDRIVE_IMAGE=.*/VAULTDRIVE_IMAGE=vaultdrive:<version>/' .env
docker compose up -d && docker compose restart web
docker compose ps                                                        # wait for (healthy)
```

`/opt/vaultdrive/.env` holds `COMPOSE_FILE` (`compose.yaml:compose.admin.yaml:compose.keycloak.yaml`
on ranlab.dev), `FRONT_NETWORK` and `VAULTDRIVE_IMAGE`. Keep the previous image tag loaded
until the next deploy.

**After a deploy, check:**

- `docker compose logs --tail 50 vaultdrive` has no errors;
- sign-in works at `https://drive.<our domain>`;
- one customer's `drive.<name>.<our domain>` loads;
- the operator panel opens.

### Rolling back

```sh
cd /opt/vaultdrive
sed -i 's/^VAULTDRIVE_IMAGE=.*/VAULTDRIVE_IMAGE=vaultdrive:<previous>/' .env
rm -rf web && mv web-prev/web-<stamp>-<previous> web
docker compose up -d && docker compose restart web
```

**Database migrations.** A new version may migrate the database schema. Before it does,
it writes a copy of the old database to `/data/migration-backups/` and logs the path. An
older version refuses to open a database that a newer one has migrated. So if the deploy
migrated, rolling back also means restoring that copy, or a backup
([storage.md](../storage.md#schema-migrations)). `vaultdrive migrate` shows the schema
version.

### Deploying for paying customers

Follow [runbook.md, section 4](../runbook.md#4-update--roll-back): a verified, pinned image,
a backup right before the deploy, and the rollback that restores it into an empty database:

```sh
docker compose exec vaultdrive vaultdrive backup -out /backups/before-<version>
```

## 8. Backups and restore

Follow [runbook.md](../runbook.md), sections 2 and 3: the server takes a daily snapshot into
`/backups/set` by itself, we copy it off the machine with restic every day, and the audit
signing key is kept apart (it is never in a backup). Keycloak holds the realms: back it up with
`deploy/keycloak/backup.sh` (runbook 2.5), or a restored server has organizations whose realms
are gone.

Never restore by emptying the data volume and copying a backup over it: that deletes the audit
signing key and the server's audit witness, and a server with signed logs then refuses to
start. Use `vaultdrive restore` as in the runbook.

Each restore drill is recorded in [backup-drill.md](../backup-drill.md).

## 9. Monitoring

The server exposes metrics on a private **operations listener** (`VAULTDRIVE_METRICS_ADDR`).
Never publish it: it has no sign-in. `deploy/monitoring` runs:

- Prometheus;
- Alertmanager;
- Grafana, with a dashboard;
- node exporter;
- a blackbox prober.

Alerts are emailed through the server's own SMTP to `VAULTDRIVE_ALERT_EMAIL`.

| Alert | What to do |
| --- | --- |
| VaultdriveDown, VaultdriveDatabaseFailing | `docker compose ps`, `docker compose logs vaultdrive`. Check the disk is not full. |
| VaultdriveHighErrorRate, VaultdriveInternalErrors, VaultdrivePanics | `GET /errors` on the operations listener lists the last 100, with request IDs. Match them in the access log. |
| VaultdriveDataDiskLow / Critical, HostDiskLow | Free space: old backup directories, `web-prev/`, unused images (`docker image prune`). Then raise customers' limits only as far as the disk allows. |
| VaultdriveSignOutSpike | Many failed session refreshes: usually a deploy that changed something about sessions, or a clock problem. |
| VaultdrivePasswordGuessing | Someone is guessing passwords. Find the address in the audit log (`auth.login_failed`). Keycloak realms have their own brute-force lockout. |
| ProbeFailing, ProbeCertificateExpiring | A host or certificate is broken or expiring. Check that the certbot container renews, and the gateway vhost. |

Add each customer's `https://drive.<name>.<our domain>` to
`deploy/monitoring/prometheus/probes/customers.yml`, so a broken certificate or vhost raises
an alert before the customer notices. Prometheus rereads the folder every minute.

Full list and dashboard: [monitoring.md](../monitoring.md).

## 10. Known gaps

These are true on `main` at the time of writing. Customers may ask about them.

- **The Activity monitor is hidden in the branded web build.** `web/scripts/minimal.mjs`
  lists `/activity-monitor` among the Proton paid features it hides. Branded builds (with
  `BRAND_DOMAIN`, as on ranlab.dev) apply it, so customer administrators cannot open their
  audit log in the web app. The routes under `/account/organization/events/` still work,
  and our panel's **Audit log** shows the same events. Until this is fixed, export a
  customer's events for them on request.
- **Conversations keeps running for people who were removed.** Suspending or deleting a
  person, or an organization, does not deactivate their chat account or end their open
  chat sessions.
  - The next organization sync removes them from the organization's space and `#general`.
    That sync runs when another member signs in to chat.
  - Direct conversations and other rooms stay open in any browser where they are still
    signed in to Conversations.
  - To cut someone off at once, deactivate them on the chat server:
    `POST /_synapse/admin/v1/deactivate/@<localpart>:<chat server name>`, using the bot
    token.
- **Chat accounts are named after the Drive user name.** If a person is deleted and a new
  account is later made with the same user name, the new account takes over the old chat
  identity, including its room memberships. If you deactivated the old chat account, the
  new person cannot use Conversations under that name. Avoid reusing user names.
- **The `add-customer-host.sh` script is not in the repository.** It exists only on the
  ranlab.dev server.
