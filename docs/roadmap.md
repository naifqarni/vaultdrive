# Roadmap

> The phases below are the original route-by-route plan and are done except where noted.
> The current plan, organization and business first, is in
> [system-map.md](system-map.md#plan).

Progress is measured by [the coverage table](inventory/coverage.md). A route moves through three stages: implemented, contract-tested, verified with a real client.

## Phase 1: core (done at API level)

Login, keys, first volume, folders, rename, move, trash, block upload and download, small-file upload, revisions, thumbnails, quota, per-volume events.

## Phase 2: run real clients

- Run the official CLI and SDK against the server (`PROTON_DRIVE_BASE_URL` points the CLI at any host).
- Build the web Drive app with its API URL set to this server and run it in a browser test rig.
- The web app needs more account routes than the SDK: cookie sessions, user settings, feature flags, and the account app's sign-in and sign-up flows. These get added to the inventory as they are observed.
- Client-side sign-up, password change and session forks (the CLI's browser login).

## Phase 3: sharing

- Standard shares on a folder or file, invitations, members, permissions, "shared with me" and "shared by me".
- Public links (`/drive/urls`, `/drive/unauth`), with their own SRP password login and anonymous upload.
- Bookmarks.

## Phase 4: the rest

- Photos volume, albums, tags.
- Computers (sync devices) for the desktop apps.
- Copy, folder size, search index routes, recently accessed items.
- Volume restore and locked-volume recovery after a password reset.

## Not planned unless asked

Payments, abuse reports. (Organizations were built and are now the main direction: see [system-map.md](system-map.md).)

## Proton Docs and Sheets

The Docs API and the real-time relay are implemented (see [inventory/docs.md](inventory/docs.md)). Still open: the image proxy (`/core/v4/images`), comment notification e-mails, and running the real Docs client against the server.

## Work that can be done in parallel

Each of these touches its own handler file and its own tables, so separate branches should not conflict. New routes are registered in the file that owns them.

| Area | Files | Depends on |
|---|---|---|
| Account: sign-up, password change, session forks, cookie sessions, settings | `internal/server/core.go` and new `account_*.go` | nothing |
| Sharing with people | new `internal/server/sharing.go`, new tables | access checks in `drive.go` (`checkVolume`) need a shared helper first |
| Public links | new `internal/server/public.go`, new tables | the sharing access helper |
| Photos and albums | new `internal/server/photos.go` | nothing |
| Computers (devices) | new `internal/server/devices.go` | nothing |
| Copy, search, recently accessed, user settings (`/drive/me`) | new `internal/server/misc.go` | nothing |

Rules that keep parallel work mergeable: add tables with `CREATE TABLE IF NOT EXISTS` at the end of the schema, do not reformat existing files, and do not edit `README.md` or `docs/inventory/coverage.md` by hand (run `make coverage`). New SQL must also run on Postgres; see [storage](storage.md#writing-sql-that-runs-on-both).
