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
deploy/direct/deploy.sh rollback   # undo the last direct deploy
deploy/direct/deploy.sh rollback --restore-db   # the same, when it changed the schema (see below)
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
5. Goes live with `remote-golive.sh`, the way CI-built releases are put live on ranlab.dev, and all
   or nothing: checks free disk and builds the image first, backs up `.env`, `vaultdrive.env`,
   `compose.yaml` and `Caddyfile` (mode 700), stops the server, copies the database (see "The
   database" below), switches the image and waits up
   to 120 s for it to be healthy, then swaps the web apps (the old ones move to `web-prev/`). If
   any step fails, it puts the previous image, web apps and (when the schema may have changed and
   the new server ran) the database copy back, keeping the database the failed version left.
6. Checks the URLs in `HEALTH_URLS` from outside.
7. Keeps only what a rollback needs plus one older copy: older `web-prev/` copies, `/root/vd-dev-*`,
   backups of direct deploys and their database copies, and older `vaultdrive` images are removed.

`deploy.sh rollback` runs `remote-rollback.sh` for the last release that went live, and only that
one. It checks first that everything it needs is still there (previous image, web apps, database
copy) and changes nothing if not. When the release may have changed the schema (anything under
`internal/store` differs from the live version, untracked files included, or the live version
can't be compared), the previous server may not read the database, so the copy from before
go-live has to come back and everything written since is lost. It does that only with
`--restore-db`, and keeps the database it replaces beside the copies. If the restore fails, the
rollback stops with the server stopped rather than start the previous version on a database it
may not read; the same goes for a failed go-live whose undo cannot put the database back.

### The database

`remote-db.sh` (sent as `db.sh`) does the database steps for both kinds, chosen by
`VAULTDRIVE_DB` in `vaultdrive.env`:

- **SQLite** (`VAULTDRIVE_DB` empty): `drive.db` with its -wal and -shm is copied as files to
  the data volume's `migration-backups/drive-pre-<time>-<id>.db`, and put back as files.
- **Postgres** (`VAULTDRIVE_DB=postgres://<user>@postgres:5432/<database>`): the copy is a
  `pg_dump -Fc` to `/root/vaultdrive-db-copies/migration-backups/drive-pre-<time>-<id>.pgdump`
  (folders mode 700, file mode 600, `VD_PG_COPIES` to move it), read back in full with
  `pg_restore -f /dev/null` before it counts. The copies are outside every volume the server
  mounts, so the server can neither read one nor change one before it is restored. Putting a copy
  back checks it again, keeps the current database as a dump, turns the copy into SQL (in the
  Postgres container's `/tmp`) and runs it in one transaction after dropping and recreating the
  `public` schema, as the user in `VAULTDRIVE_DB`, never the superuser. So a damaged copy or a
  failed restore leaves the database as it was, and a copy can do no more than that user can.
  The free-disk checks are sized from `pg_database_size` and count the undo's copies and SQL.
  Everything runs inside the stack's Postgres service (`VD_PG_SERVICE`, default `postgres`) over
  the container's own socket: the dump as its superuser, the restore as the owner, so no
  password is needed, passed on a command line or written to a log. `VAULTDRIVE_DB` must point at
  that service on port 5432 (anything else is refused, since the copy would be of another
  database); it is read only for its user and database names and never printed. Go-live stops
  before changing anything if that service is not running or cannot be reached.

A rollback refuses a copy of the other kind (a server moved between SQLite and Postgres since).

Only the `vaultdrive` and `web` services are restarted (`--no-deps --pull never`). Chat, Keycloak
and the other services are never touched, nor is `vaultdrive.env` beyond its backup copy.
`deploy/direct/test-remote.sh` (run by `go test ./deploy/` on Linux) exercises the go-live and
rollback scripts against a stub docker, on SQLite and, when Postgres's programs are found (`PG_BIN`
or PATH), on a throwaway Postgres: deploy, failed deploys, rollback with and without a schema
change, Postgres down, a damaged copy, and that the database password is written nowhere new.
