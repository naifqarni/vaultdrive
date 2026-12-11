# Installing vaultdrive on your own servers

This guide is for an organization that runs vaultdrive itself: on one Linux machine with
Docker (the **bundle**), on a machine without internet access (the **offline bundle**), or on
Kubernetes (the **Helm chart**). It covers what to prepare, the install, certificates, the
first accounts, and day-to-day operations: health, logs, backups, upgrades and
troubleshooting.

Related pages: [configuration.md](configuration.md) (every setting),
[sizing.md](sizing.md) (how big a machine), [admin.md](admin.md) (the admin panel),
[monitoring.md](monitoring.md), [storage.md](storage.md) (PostgreSQL and S3), and
[self-hosting.md](self-hosting.md) (the same stack built from source, and the background on
Proton's apps).

## What gets installed

| Part | Image | What it does |
|---|---|---|
| server | `ghcr.io/naifqarni/vaultdrive` | The API. A static Go binary in a distroless image, non-root, read-only root file system. Keeps metadata in SQLite (or PostgreSQL) and the encrypted file blocks on disk (or S3). |
| web | `ghcr.io/naifqarni/vaultdrive-web` | Caddy with Proton's Drive, Account (sign-in, sign-up, settings), Calendar and Docs web apps. Ends TLS and forwards the API to the server. |
| postgres (optional) | `postgres:17-alpine` | Metadata database for larger installs (`--postgres`). |

Everything people store is encrypted in their browser or app before it is sent. The server
holds encrypted blocks, locked private keys and SRP verifiers, never a password or a key it
can use.

The apps find each other by host name, as on proton.me, so they need a **domain of their
own** (below, `example.com`) with these hosts:

| Host | Serves |
|---|---|
| `drive.example.com` | Drive, and the API for every client (web, SDK, CLI, native apps) |
| `account.example.com` | sign-in, sign-up, account and organization settings |
| `calendar.example.com` | Calendar |
| `docs.example.com`, `docs-editor.example.com` | Docs and its editor |
| `docs-rts.example.com` | Docs' real-time relay (websocket) |
| `office.example.com` | the office editor for .docx, .xlsx, .pptx, on a host of its own |
| `drive-api.`, `account-api.`, `calendar-api.`, `docs-api.example.com` | API hosts the apps load the anti-abuse frame from |

New accounts get addresses `name@example.com`.

## Requirements

- **A Linux machine**, x86-64, sized with [sizing.md](sizing.md): at least 2 vCPU, 4 GB of
  memory and 10 GB of disk plus the data people will store. Any distribution with Docker:
  Ubuntu 22.04/24.04, Debian 12, RHEL/Rocky/Alma 9 are fine.
- **Docker Engine** and the **Compose plugin 2.24 or newer** (`docker compose version`).
  Ubuntu: `apt install docker.io docker-compose-v2`; others: Docker's own packages.
- **DNS**: a wildcard record `*.example.com` pointing at the machine (or one record per host
  in the table above). For an internal install the records live in your internal DNS.
- **Ports 80 and 443** open towards the users. With public certificates (ACME) they must be
  reachable from the internet for the certificate challenge.
- **A certificate plan** (next section).
- Optional: an **SMTP relay** for share notifications and email invitations
  ([configuration.md, "Email"](configuration.md#email)).

## Certificates

`install.sh --tls MODE` chooses how Caddy gets certificates for the app hosts:

| Mode | When | Options |
|---|---|---|
| `acme` (default) | The machine is reachable from the internet. Let's Encrypt (or ZeroSSL) certificates, renewed by themselves. | `--acme-email ops@example.com` |
| `custom` | You have a certificate from your own or a commercial CA. It must name every host: a wildcard `*.example.com` is simplest. Replace it before it expires by running `install.sh` again with the new files. | `--cert fullchain.pem --key privkey.pem`, and `--ca-root root.pem` when your CA is private (used by the health checks) |
| `acme-ca` | Your organization runs an ACME server (step-ca, Smallstep, Active Directory Certificate Services with ACME, HashiCorp Vault PKI). Caddy gets and renews certificates from it. | `--acme-ca https://ca.corp.internal/acme/acme/directory --ca-root root.pem` |
| `internal` | Tests and labs. Caddy runs its own CA; install `certs/internal-root-ca.crt` on every client, or browsers will warn. | |

The browsers, phones and desktop apps that use the install must trust the CA, so for
`custom`, `acme-ca` and `internal` make sure the root is deployed to them (group policy, MDM).

## Install with Docker (online)

Download the bundle for a release from the GitHub release page
(`vaultdrive-onprem-vX.Y.Z.tar.gz` and its `.sha256`), or make one from a checkout with
`deploy/onprem/bundle.sh --version vX.Y.Z`. Then, on the machine:

```sh
sha256sum -c vaultdrive-onprem-vX.Y.Z.tar.gz.sha256
tar xzf vaultdrive-onprem-vX.Y.Z.tar.gz -C /opt
cd /opt/vaultdrive-vX.Y.Z
sudo ./install.sh --domain example.com --acme-email ops@example.com \
  --first-user admin --first-email admin@example.com
```

The folder you unpacked is the install: keep it, and run `install.sh` and `vaultdrivectl`
from it. `install.sh`:

1. **checks the machine**: Docker and Compose versions, architecture, memory, disk, that
   ports 80 and 443 are free, and that DNS has every host. It stops on a problem;
   `--skip-checks` goes on anyway.
2. **writes the configuration**: `vaultdrive.env` (server settings, mode 600) with the domain,
   the public URL and generated secrets (the admin panel token, the Alertmanager token, the
   PostgreSQL password in `secrets/`), `.env` (image names and ports for Compose) and
   `tls.d/tls.caddy` (the certificate policy).
3. **gets the images**: pulls them, or loads them from `--images DIR`.
4. **starts** the stack, waits for the server to report healthy, and asks every host over
   HTTPS through this machine's Caddy (`vaultdrivectl health`).
5. With `--first-user`, **creates that account** with a random password it prints once.

Run `./install.sh --help` for every option. Running it again is safe: it keeps the secrets
and any setting you added to `vaultdrive.env`, and changes only what you pass.

**Sign-up.** By default only admins create accounts (`--first-user`,
`vaultdrivectl user-add`, the [admin panel](admin.md), or an organization admin in Settings
→ Users). `--signup open` lets anyone who can reach the server sign up at
`https://account.example.com/drive/signup`; the admin panel can also switch to invite-only.

**Organizations.** The first account opens Settings → Users and addresses → Enable
multi-user support in the Account app to become an organization admin, then adds or invites
the other users ([self-hosting.md, "Multi-user organizations"](self-hosting.md#multi-user-organizations)).

## Air-gapped install

The offline bundle (`vaultdrive-onprem-vX.Y.Z-offline.tar.gz`, about 500 MB) holds the same
files plus `images/`: the server, web and PostgreSQL images saved with `docker save`, and
their `SHA256SUMS`. Nothing is downloaded during the install, and the running system makes no
outside connections except the ones listed under "Outside connections" below.

1. On a connected machine, download the offline bundle and its `.sha256`, verify it, and
   carry both across (removable media, a data diode, your transfer process).
2. On the target machine, install Docker and the Compose plugin from your internal package
   mirror.
3. Verify and unpack, then install with `--images`:

   ```sh
   sha256sum -c vaultdrive-onprem-vX.Y.Z-offline.tar.gz.sha256
   tar xzf vaultdrive-onprem-vX.Y.Z-offline.tar.gz -C /opt
   cd /opt/vaultdrive-vX.Y.Z
   sudo ./install.sh --domain corp.internal --images ./images \
     --tls custom --cert /etc/pki/drive/fullchain.pem --key /etc/pki/drive/privkey.pem \
     --ca-root /etc/pki/corp-root.pem --first-user admin --first-email admin@corp.internal
   ```

   `install.sh` checks the image files against `SHA256SUMS` before loading them. ACME with a
   public CA is not possible without internet access: use `custom`, `acme-ca` or `internal`.

### Mirroring the images

To serve many machines or a Kubernetes cluster from an internal registry (Harbor, Nexus,
Artifactory, a plain `registry:2`), copy the images into it once:

```sh
# On the connected side, or from the offline bundle's images/ folder:
for f in images/*.tar.gz; do docker load -i "$f"; done
for img in vaultdrive vaultdrive-web; do
  docker tag ghcr.io/naifqarni/$img:vX.Y.Z registry.corp.internal/vaultdrive/$img:vX.Y.Z
  docker push registry.corp.internal/vaultdrive/$img:vX.Y.Z
done
docker tag postgres:17-alpine registry.corp.internal/vaultdrive/postgres:17-alpine
docker push registry.corp.internal/vaultdrive/postgres:17-alpine
```

Or, without a Docker daemon, with skopeo:
`skopeo copy docker-archive:images/vaultdrive.tar.gz docker://registry.corp.internal/vaultdrive/vaultdrive:vX.Y.Z`.

Then point installs at the mirror:

```sh
./install.sh --domain corp.internal --registry registry.corp.internal/vaultdrive ...
# and, if PostgreSQL is mirrored too, before the first install:
echo VAULTDRIVE_POSTGRES_IMAGE=registry.corp.internal/vaultdrive/postgres:17-alpine >> .env
```

For Helm, set `image.registry=registry.corp.internal/vaultdrive` (and `imagePullSecrets` if
the registry needs a sign-in).

Verify what you mirror: compare `docker image inspect --format '{{.Id}}'` of the loaded
images with the ones on the connected side, or keep the bundle's `SHA256SUMS` with the
transfer records.

### Outside connections

Inside the tested flows the apps and the server talk only to your own hosts, with two
exceptions to know about in a closed network: Drive asks `proton.me` for the latest desktop
app versions (to offer the download; nothing breaks when it is unreachable), and ACME mode
talks to the certificate authority. Mail goes only to your SMTP relay.

## Kubernetes (Helm)

The chart in `deploy/helm/vaultdrive` (also attached to each release as a `.tgz`) runs the
same two images:

- the **server** as one replica (`Recreate`), with a PersistentVolumeClaim for `/data`. One
  replica is a design limit today: sign-in challenges, rate limits and Docs rooms are kept
  in memory ([architecture.md](architecture.md)). Give it a bigger node rather than more
  replicas;
- the **web** pods (Caddy with the apps, two replicas by default) on plain http, behind
  your ingress controller, which ends TLS for every app host;
- an Ingress for the app hosts, a Secret with generated tokens (kept across upgrades), an
  optional ServiceMonitor, and a `helm test` that pings the API through the web pods.

```sh
helm install drive deploy/helm/vaultdrive -n vaultdrive --create-namespace \
  --set domain=example.com \
  --set ingress.className=nginx \
  --set ingress.tls.secretName=wildcard-example-com \
  --set persistence.size=500Gi
helm test drive -n vaultdrive
kubectl -n vaultdrive exec -it deploy/drive-vaultdrive-server -- \
  vaultdrive user add -name admin -email admin@example.com
```

Notes:

- **TLS**: put a certificate for `*.example.com` in the Secret named by
  `ingress.tls.secretName`, or let cert-manager issue it (add its annotation under
  `ingress.annotations`; a wildcard needs a DNS-01 issuer).
- **Ingress controller**: the default annotations are for ingress-nginx: no body size limit,
  no request buffering (uploads stream), one-hour timeouts for websockets. Other
  controllers need the same three things.
- **PostgreSQL and S3**: put `VAULTDRIVE_DB`, `VAULTDRIVE_BLOCKS` and the S3 keys in a Secret
  and name it in `server.existingSecret`; then the PVC only holds what is left on disk.
- **Settings**: `server.env` takes any setting from [configuration.md](configuration.md);
  `smtp.*` the mail relay.
- **Admin panel**: `kubectl -n vaultdrive port-forward svc/drive-vaultdrive-server 8081`,
  then `http://localhost:8081` with the token from the release's Secret (see the chart's
  notes after install).
- **Air-gapped clusters**: mirror the images (above) and set `image.registry`.

## Operations

`vaultdrivectl`, in the install folder, does the routine work:

| Command | What it does |
|---|---|
| `./vaultdrivectl status` | containers and their health, the server version, volume sizes |
| `./vaultdrivectl health` | asks every app host over HTTPS through this machine's Caddy; exits non-zero on a failure (use it in your monitoring) |
| `./vaultdrivectl logs [vaultdrive\|web\|postgres]` | follows the logs; the server logs JSON, one object per line |
| `./vaultdrivectl backup [NAME]` | consistent backup to `./backups/NAME` (below) |
| `./vaultdrivectl upgrade [--images DIR] [--version TAG]` | backs up, then re-runs `install.sh` with the new images |
| `./vaultdrivectl user-add NAME EMAIL [QUOTA_GB]` | creates an account; asks for the password |
| `./vaultdrivectl admin-token` | prints the admin panel's token |
| `./vaultdrivectl restart \| stop \| start` | the whole stack |

**Admin panel.** Published on the machine's loopback address only. From your workstation:
`ssh -L 8081:127.0.0.1:8081 admin@drive-server`, then open `http://localhost:8081` and sign
in with the token ([admin.md](admin.md)).

**Logs.** Docker keeps up to 5 files of 20 MB per container. To ship them to a SIEM, point
Docker's logging driver (journald, syslog, fluentd, gelf) at your collector in
`/etc/docker/daemon.json`; the server's lines are JSON. The admin panel's audit log is kept
for `VAULTDRIVE_AUDIT_RETENTION` (a year by default).

**Monitoring.** The server serves Prometheus metrics on port 9090 inside the compose network.
`deploy/monitoring` in the source repository adds Prometheus, Alertmanager and Grafana with
ready alerts ([monitoring.md](monitoring.md)); `VAULTDRIVE_ALERT_TOKEN` is already generated.
At the least, run `vaultdrivectl health` from your existing monitoring every few minutes.

### Backups

`vaultdrivectl backup` uses the server's own backup command (`vaultdrive backup`,
[self-hosting.md, "Backups"](self-hosting.md#backups)): a consistent snapshot of the SQLite
database while the server runs, then the encrypted blocks. With `--postgres` it writes a
`pg_dump` and copies the blocks instead. The result lands in `./backups/NAME`, readable by
root only: **copy it off the machine** with your backup tool (restic, borg, Veeam, a NAS
mount), for example nightly from cron:

```cron
15 2 * * * cd /opt/vaultdrive-vX.Y.Z && ./vaultdrivectl backup nightly && rsync -a --delete backups/nightly/ backup-host:/srv/vaultdrive/
```

Restoring and the backup schedule and retention for regulated environments are covered by
the backup and restore guide; the short version for this bundle is in
[self-hosting.md, "Restore"](self-hosting.md#restore) (the volume is `vaultdrive_vaultdrive-data`).
Keep `vaultdrive.env` and `secrets/` with the backups, in a separate, protected place.

### Upgrades

1. Read the release notes.
2. Online: `./vaultdrivectl upgrade --version vX.Y.Z`. Offline: unpack the new offline bundle
   somewhere, then `./vaultdrivectl upgrade --images /path/to/new/images --version vX.Y.Z`
   from the existing install folder.
3. `upgrade` takes a backup first, then loads or pulls the images, restarts and runs the
   health checks. The server migrates its database on start, and keeps a copy of a SQLite
   database it migrates in `/data/migration-backups`.

To roll back, run `./install.sh --version vOLD` (the old images are still on the machine);
if the new version had migrated the database, restore the pre-upgrade backup first.

### Changing settings

Edit `vaultdrive.env` and run `docker compose up -d` (or `./install.sh` again). Change the
domain, certificates, ports or sign-up with `install.sh` options. Renew a `custom`
certificate by running `./install.sh --tls custom --cert NEW --key NEW` before the old one
expires: Caddy reloads it without downtime.

### Troubleshooting

| Symptom | Look at |
|---|---|
| `install.sh` stops on preflight | the warning says which check; fix it or pass `--skip-checks` |
| `health` fails with a certificate error | `--ca-root` for a private CA; for ACME, DNS and port 80 from the internet; `./vaultdrivectl logs web` |
| `health` fails for one app host | its DNS record; `docker compose ps` |
| Sign-in or sign-up page loads, then fails | the browser's network tab; `./vaultdrivectl logs vaultdrive`; that the client trusts the CA |
| Uploads stall behind another proxy | that proxy must not buffer request bodies or limit their size ([deploy-behind-proxy.md](deploy-behind-proxy.md)) |
| No emails | `docker compose exec vaultdrive vaultdrive mail-test -to you@example.com` |
| Disk full | `./vaultdrivectl status` (volume sizes), old backups in `./backups`, `docker image prune` |

## Testing an install

`e2e/tests/onprem-install.spec.ts` drives Proton's real web apps against an install from the
outside: it signs up on the Account app, lands in Drive, uploads a file, reloads, downloads it
and compares the bytes, then signs in as the installer's first user. Point it at any install,
without DNS records, from a machine with the e2e rig (`e2e/README.md`):

```sh
cd e2e
E2E_ONPREM_DOMAIN=example.com E2E_ONPREM_ADDRESS=10.0.0.5 \
E2E_ONPREM_USER=admin E2E_ONPREM_PASSWORD='printed by install.sh' \
E2E_BASE_URL=https://drive.example.com E2E_ALLOW_REMOTE=1 \
npx playwright test tests/onprem-install.spec.ts --reporter=list
```

The install needs `--signup open` for the sign-up flow. CI runs `deploy/onprem/ci-smoke.sh`
on every pull request: the installer with an internal CA, the health checks, a backup, a
re-run that must keep the secrets, and a certificate change, with a stand-in for the web
image.
