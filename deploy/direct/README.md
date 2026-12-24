# Direct deploys to a dev server

`deploy/direct/deploy.sh` builds the server and the web apps on your own machine and puts them on
a dev server in a couple of minutes, instead of waiting for CI's images. It is for a dev server
only: it skips the tests (CI still runs them on every pull request) and deploys the working tree
as it is, uncommitted changes included. Releases and production go through CI.

```sh
cp deploy/direct/deploy.env.example deploy/direct/deploy.env   # then edit it
deploy/direct/deploy.sh            # server and web apps
deploy/direct/deploy.sh server     # only the server
WEB_APPS=drive deploy/direct/deploy.sh web   # only the Drive app
deploy/direct/deploy.sh status     # what is live
deploy/direct/deploy.sh rollback   # back to the version before the last deploy
DRY_RUN=1 deploy/direct/deploy.sh  # build and upload, but switch nothing
```

Needs Go and Node (versions in go.mod and e2e/webclients.lock), rsync, and ssh to the server with
a key of its own and a pinned host key. Works on Linux and macOS; on macOS the script maps the two
GNU-only commands web/build.sh uses onto the system's own.

## What it does

1. Reads the live image from the server's `.env` and refuses to go on if it changes under it.
2. Builds the server for linux/amd64 (pure Go, no C compiler) and, on the server, an image from
   the same distroless base as the repository's Dockerfile, tagged `vaultdrive:dev-<commit>[-dirty]-<time>`.
3. Builds the web apps with web/build.sh and the branding in deploy.env, plus the landing page.
4. Sends only what changed: the server's files go to `/root/vd-<id>/`; the web apps go to
   `web-next/`, which starts as hard links to the live files, so unchanged files cost neither
   upload nor disk.
5. Goes live the way CI-built releases are put live on ranlab.dev: backs up `.env`,
   `vaultdrive.env`, `compose.yaml` and `Caddyfile` (mode 700), stops the server, copies the
   SQLite database with its -wal and -shm into the data volume's `migration-backups/`, switches
   the image, and waits up to 120 s for the container to be healthy, going back to the old image
   if it is not. Only then the web apps are swapped (the old ones move to `web-prev/`) and the
   web container restarts.
6. Checks the URLs in `HEALTH_URLS` from outside.
7. Keeps only the previous version: older `web-prev/` copies and older `vaultdrive` images are removed.

`rollback.sh` in `/root/vd-<id>/` (run by `deploy.sh rollback`) puts back the previous image and
web apps. It restores the database copy too when `internal/store/migrations` changed since the
live version (or that can't be told), since the old server may not read a newer schema.

It never touches `vaultdrive.env` beyond the backup copy, the data, Chat, Keycloak, or the other
services in the compose project: only the `vaultdrive` and `web` services are restarted.
