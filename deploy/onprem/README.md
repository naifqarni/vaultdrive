# vaultdrive on your own servers

This folder is the on-premises bundle: everything needed to run vaultdrive (the server and
Proton's Drive, Account, Calendar and Docs web apps) on one Linux machine with Docker.

| File | What it is |
|---|---|
| `install.sh` | Installs or reconfigures: checks the machine, writes the settings and secrets, sets up certificates, loads or pulls the images, starts the stack and checks every host. `./install.sh --help` |
| `vaultdrivectl` | Day-to-day operations: status, health, logs, backup, upgrade, user-add, admin-token. |
| `compose.yaml` | The stack. Not edited by hand. |
| `vaultdrive.env.example` | The server settings file `install.sh` starts from ([docs/configuration.md](docs/configuration.md)). |
| `release.env` | The image version this bundle was made for (in a release bundle). |
| `images/` | The container images (in an offline bundle only). |

Quick start, on a machine with Docker and DNS records for `*.example.com`:

```sh
./install.sh --domain example.com --first-user admin --first-email admin@example.com
```

Without internet access, from the offline bundle:

```sh
./install.sh --domain corp.internal --images ./images --tls custom \
  --cert /etc/pki/drive/fullchain.pem --key /etc/pki/drive/privkey.pem
```

Read [docs/install.md](docs/install.md) (installation and operations),
[docs/sizing.md](docs/sizing.md) and [docs/configuration.md](docs/configuration.md).
Kubernetes: the Helm chart in `deploy/helm/vaultdrive` of the source repository.
