# Real client test rig

This rig builds Proton's open-source Drive web client
([ProtonMail/WebClients](https://github.com/ProtonMail/WebClients)), points it at our server, and
drives real user flows through it with Playwright. Each flow reports pass or fail, together with
the API calls the client made during it. An endpoint whose calls come from a passing flow can be
marked "verified with a real client".

> **Status:** all flows pass (sign up needs the Account app, `E2E_BUILD_ACCOUNT=1`) against `cmd/vaultdrive` with the client at the
> pinned commit, built from the public npm registry with the shipped image's patches (see below).
> `results/flows.md` holds the latest run.

**Safety.** The flows create, share and delete files with the test account. The rig refuses
to run unless `API_TARGET` and `E2E_BASE_URL` are loopback addresses (`127.0.0.1`, `localhost`,
`::1`); set `E2E_ALLOW_REMOTE=1` to test a remote server on purpose. Use an account that holds
nothing else: at the end of each run the rig permanently deletes the `e2e-<run>` folder it made
(only that folder, by exact name, never "Empty trash").

## How it fits together

```
Playwright (Chromium)
      |
      v
scripts/serve-client.mjs   http://127.0.0.1:4173
      |-- static files:  the built Drive client
      |-- /api/*      -> the server under test (API_TARGET)
      `-- /storage/*  -> the same server (block uploads and downloads)
```

The client is built once with a relative API URL (`/api`). The small server in
`scripts/serve-client.mjs` serves it and forwards `/api` to whatever server you name, so the
browser sees a single origin: no CORS, and cookies work over plain http.

## Requirements

- Node.js 26.13.1 for the client build (the version WebClients requires, pinned in
  `webclients.lock`; pnpm runs through `npx` at the pinned version). The Playwright part runs on
  Node 22 or newer.
- Network access to `registry.npmjs.org` and `github.com`. As in the image, the `@protontech`
  packages come from npmjs (same tarballs, the lockfile hashes still hold), and
  `@proton/proton-foundation-search`, Drive's search engine, which is only on Proton's registry,
  is replaced by the drop-in in
  [`packages/proton-foundation-search`](packages/proton-foundation-search/README.md). Search
  keeps working, in the browser.
- **The build is the shipped image's.** `scripts/build-client.sh` and `scripts/build-docs.sh`
  call the same functions as `web/build.sh` (`web/Dockerfile`): `drive_deps` from
  `web/build-deps.sh` for the checkout and packages, `drive_patches` and `docs_source` from
  `web/build-steps.sh` for every patch (minimal UI, Ledger, FSS parts, Arabic, ...). Only the
  compile differs: development mode (the standalone `/login` page the specs use), `--no-sri`, the
  plain-http SDK and websocket fixes and, with `E2E_KT_TEST=1`, the key transparency test
  authority. `web/scripts/build-steps.test.mjs` fails if a patch is added to one build only.
- Network access to `www.gstatic.com` for a current CT log list (key transparency,
  `web/scripts/key-transparency.mjs`). Without it the build fails once the pinned list is over
  30 days old; `KT_ALLOW_OLD_CT_LIST=1` lets it through (the clients also take the server's
  newer list at run time, `GET /api/kt/ct-log-list`, docs/key-transparency.md). `E2E_KT_TEST=1` makes the test build
  for `ci-run.sh key-transparency` (as CI does), which also lets an old list through; never
  deploy that build.
- The server under test, running, with one existing account.

## Run it

```sh
cd e2e
npm install
npx playwright install chromium      # skip if Chromium is already installed

npm run build:client                 # about 10 minutes the first time

scripts/start-server.sh              # builds the server, adds the test user, starts it on :8080

API_TARGET=http://127.0.0.1:8080 \
E2E_USERNAME=alice E2E_PASSWORD='correct horse' \
npm test

npm run report                       # prints results/flows.md
```

`npm test` starts `serve-client.mjs` by itself. Settings, all environment variables:

| Variable | Default | Meaning |
| --- | --- | --- |
| `API_TARGET` | `http://127.0.0.1:8080` | Base URL of the server under test. |
| `API_STRIP_PREFIX` | unset | Set to `1` if the server serves `/core/v4/...` instead of `/api/core/v4/...`. |
| `E2E_USERNAME`, `E2E_PASSWORD` | none | Account to sign in with. Without them every flow is skipped or not run. |
| `PORT` | `4173` | Port the client is served on. |
| `CLIENT_DIST` | `.cache/WebClients/applications/drive/dist` | A client build to serve instead. |
| `E2E_CHROMIUM_PATH` | unset | Use this Chromium binary instead of Playwright's own download. |
| `E2E_BROWSER` | `chromium` | `firefox`, `webkit` (Safari's engine) or `msedge` (an installed Microsoft Edge) runs the specs in that browser instead (`npx playwright install firefox webkit` first). |
| `E2E_BASE_URL` | unset | Test a client that is already served somewhere; nothing is started. |
| `E2E_ALLOW_REMOTE` | unset | `1` allows a non-loopback `API_TARGET` or `E2E_BASE_URL`. |
| `E2E_KEEP` | unset | `1` keeps the run's `e2e-<run>` folder instead of deleting it at the end. |
| `E2E_CLEAN_EXTRA` | unset | Comma-separated names of more root folders to delete at the end (e.g. leftovers of an aborted run). |
| `E2E_UPLOAD_BENCH` | unset | `1` runs `tests/upload-speed.spec.ts`, which uploads large files and reports MiB/s (docs/performance.md, "Uploads"). |
| `E2E_UPLOAD_MB`, `E2E_UPLOAD_FILES` | `256`, `10` | Size of the upload test's large file, and how many 8 MiB files it uploads together after it. |
| `E2E_IGNORE_HTTPS_ERRORS` | unset | `1` accepts a self-signed certificate, for a local TLS proxy in front of the client. |
| `E2E_BUILD_ACCOUNT` | unset | Build step: `1` also builds Proton's Account app (sign-up), served for `account.*` hosts. |
| `E2E_APP_MODE` | `standalone` | Build step: `sso` builds Drive as Proton deploys it, without its own sign-in page, into `dist-sso`. serve-client.mjs serves it for `drive.*` hosts. |
| `DRIVE_SSO_DIST` | `dist-sso` next to `CLIENT_DIST` | serve-client: Drive built with `E2E_APP_MODE=sso`. |
| `ACCOUNT_DIST` | `.cache/WebClients/applications/account/dist` | serve-client: the built Account app. |
| `E2E_BUILD_CALENDAR` | unset | Build step: `1` also builds Proton's Calendar app in SSO mode (sign-in through the Account app), served for `calendar.*` hosts. |
| `CALENDAR_DIST` | `.cache/WebClients/applications/calendar/dist` | serve-client: the built Calendar app. |
| `BRAND_DOMAIN`, `WEB_FULL_UI` | unset | Build step: as for `web/build.sh` (rebranding; `WEB_FULL_UI=1` keeps Proton's full UI, which the image never ships). |

### On production builds, with the shipped headers

The rig above serves development builds through `serve-client.mjs`. A production build (minified,
as `web/build.sh` makes it for the image and `deploy/proxy/package.sh`) can differ from one, as
the inline script that #434's policy refused only in production did. `scripts/prod-run.sh [<apps dir>]`
runs `tests-prod/journeys.spec.ts` on production builds behind Caddy with
`deploy/proxy/Caddyfile`, behind a TLS front on port 443 (`https://drive.vaultdrive.localhost`):
sign-in through the Account app, image, PDF and video previews, a public link, the office editor,
`/docs`, Calendar, the sign-up page's challenge frame, and the error page shown when Drive's
bundle fails to load. It fails on any CSP violation or blocked load in any page or frame. Without
a directory it builds the apps first; it needs docker, Go and port 443. `CADDYFILE=` compares
another Caddyfile (such as the live release's).

## CI

`.github/workflows/e2e.yml` runs the specs on every pull request, on every push to main and
nightly. A job builds Drive (standalone and SSO), Account and Calendar, another builds Docs, and
both cache the result keyed by the files that go into it (the lock files, the build scripts,
`web/` and `sdk/`), so a pull request that changes none of them reuses the last build. The specs
then run in parallel shards, through `scripts/ci-run.sh`:

```sh
scripts/ci-run.sh drive-flows activity 'multi-user+org-admin'
```

Each name is `tests/<name>.spec.ts`. Each one gets a fresh server with its own data directory,
the accounts it needs (alice, bob, carol, dave and mallory, password `correct horse battery`,
organizations as `scripts/sharing-users.sh` makes them) and its settings (mail sink, admin
port, sign-up, Nextcloud), so specs cannot leave state for each other. `a+b` runs `b` on the
server `a` left behind. Everything listens on 127.0.0.1. The same command runs locally once
the clients are built.

Results go to `ci-out/<name>/`: the server log, `results/` (flows.md and the specs' reports and
screenshots), `test-results/` (failure screenshots and Playwright traces, open them with
`npx playwright show-trace`), `junit.xml` and an HTML report (`report/index.html`). CI keeps
them as the artifact `e2e-<shard>` and puts each shard's flow table on the run's summary page.

Customers use Chrome, Edge, Firefox and Safari. The `firefox` and `webkit` shards run the key
journeys (drive-flows, files-deep, trash-links, sharing, calendar, docs-flows, arabic) in Firefox and in WebKit,
Safari's engine, and `edge` runs drive-flows, files-deep and calendar in the runner's Microsoft
Edge; the shard's `browser` in `.github/ci/e2e-shards.json` becomes `E2E_BROWSER`. They run
for every change to `web/`, `sdk/`, the rig or its specs, and on main and nightly. A test that
cannot work in one browser for a reason of the rig, not the product, is skipped for that
browser only, with the reason in `test.skip`.

`help-shots.spec.ts` is not a test: it takes the help pages' screenshots, only with
`HELP_SHOTS=1`, from `.github/workflows/help-shots.yml`, run by hand (web/help/README.md,
"Screenshots").

`upload-speed.spec.ts` runs on main and nightly only. The Nextcloud spec starts a
`nextcloud:stable` container on the runner.

## Flows

| Flow | What it does |
| --- | --- |
| sign up | Opens `http://account.vaultdrive.localhost:4173/drive/signup` (Proton's Account app) and creates a new account. It saves the recovery phrase and keeps the display name. With Drive built in SSO mode it then expects the Account app to hand the session over to `drive.vaultdrive.localhost:4173`, so the file list shows with no second sign-in. With the standalone build it signs in there. Skipped when the Account app is not served. The server needs sign-up enabled (`VAULTDRIVE_ALLOW_SIGNUP=1`). |
| sign in through the Account app | Opens Drive (SSO build) on `drive.vaultdrive.localhost:4173` and is sent to `account.vaultdrive.localhost:4173`. It signs in there and lands back in Drive with the file list. Skipped without the SSO build. |
| log in | Signs in on the client's `/login` page and waits for the file list. |
| create folder | Creates a folder and opens it. |
| upload | Uploads a small text file into it. |
| download | Downloads the file and compares its bytes. |
| rename | Renames the file, reloads, and checks that the new name comes back. |
| move | Creates a second folder and moves the file into it. |
| trash | Moves the file to the trash and finds it there. |
| restore | Restores it and finds it back in its folder. |
| share | Turns on the public link and reads it from the share dialog. |
| open public link | Opens the link in a fresh browser with no session and downloads the file. |

`tests/calendar.spec.ts` runs on its own: it opens `http://calendar.vaultdrive.localhost:4173`
(Proton Calendar, `E2E_BUILD_ACCOUNT=1 E2E_BUILD_CALENDAR=1 E2E_APP_MODE=sso npm run build:client`),
signs in through the Account app, waits for the app to set up the default calendar, creates an
event, finds it again after a reload, checks that the app switcher links Drive and Calendar, and
deletes the event. Any 5xx from the server fails it. It is skipped when Calendar is not served.

`tests/calendar-collab.spec.ts` is Calendar between colleagues, each in their own browser:
the calendar settings load with no error (members, invitations, public links, the holidays
directory); A shares their calendar with B ("Share with Proton users"), B accepts it under
"Shared with me" and sees A's event; A invites B to an event, the invitation shows in B's own
calendar with no email, B answers "Yes" and A sees "1 yes"; A invites C, who has never opened
Calendar: A sees "1 pending", the invitation is in C's calendar the first time C opens Calendar,
C answers "Yes" and A sees it (with `E2E_SHARE_OTHER`); A deletes the events and they leave B's and
C's calendars. Any API answer that is not 2xx fails it. It needs a fresh data directory and the users'
addresses on the server's domain (Calendar lets no external address answer an invitation):

```sh
VAULTDRIVE_DOMAIN=example.test E2E_DATA=/tmp/caldata scripts/start-server.sh
E2E_DATA=/tmp/caldata scripts/sharing-users.sh       # bob and carol, in alice's organization
API_TARGET=http://127.0.0.1:8080 E2E_USERNAME=alice E2E_PASSWORD='correct horse battery' \
E2E_SHARE_MEMBER=bob E2E_SHARE_OTHER=carol npx playwright test tests/calendar-collab.spec.ts --reporter=list
```

`tests/operator-console.spec.ts` is the operator console on the admin port: the first operator
sets up their account with a setup code from `vaultdrive operator add`, a password and an authenticator code; an
operator sets a user's quota, suspends them (Drive refuses their sign-in) and lifts it; creates
an organization with a web address and, when the server has our single sign-on, its realm in
Keycloak (checked in Keycloak, synced, deleted); sets the organization's watermark; deletes it;
and finds it all in the operator log. CI runs it with a Keycloak container
(`scripts/keycloak-setup.sh` prepares one; the same script serves the Go tests that need a real
Keycloak, `go test -run Keycloak ./internal/keycloak/ ./internal/server/`):

```sh
docker run -d -p 127.0.0.1:8180:8080 -e KC_BOOTSTRAP_ADMIN_USERNAME=admin \
    -e KC_BOOTSTRAP_ADMIN_PASSWORD=admin quay.io/keycloak/keycloak:26.4 start-dev
eval "$(scripts/keycloak-setup.sh)"
scripts/ci-run.sh operator-console
```

`tests/company-signin.spec.ts` is single sign-on through a customer's own identity provider, in
the real Account, Drive and Calendar apps and a real Keycloak (realms made per run, deleted at the
end): the operator creates the organization and sets its email domain; its administrator, invited
by mail, sets up the organization's key, copies the redirect URI from the Single sign-on page into
Keycloak, enters the issuer, client and secret there and turns sign-in on. A staff member types
their company address on the normal sign-in page, signs in on Keycloak's page, chooses a backup
password, and uploads and downloads a file; on a fresh browser they sign in again with the backup
password and the file decrypts; Calendar and Docs open from that session through the app
switcher. A callback with a made-up state, an error from the provider, a code from another
organization's realm and a code from another sign-in are refused with "Sign-in failed" and no
session. Disabled and signed out in Keycloak, the staff member's open session ends (back-channel
logout) and Keycloak refuses their next sign-in. Keycloak has to reach the server for the
back-channel logout, so locally run it on the host network (or from its release tarball,
`bin/kc.sh start-dev --http-host 127.0.0.1 --http-port 8180`):

```sh
docker run -d --network host -e KC_HTTP_HOST=127.0.0.1 -e KC_HTTP_PORT=8180 \
    -e KC_BOOTSTRAP_ADMIN_USERNAME=admin -e KC_BOOTSTRAP_ADMIN_PASSWORD=admin quay.io/keycloak/keycloak:26.4 start-dev
eval "$(scripts/keycloak-setup.sh)"
scripts/ci-run.sh company-signin
```

`tests/calendar-feeds.spec.ts` is Calendar to and from outside the server, with one user: A
creates an event, makes a full-view and a limited-view public link in the calendar's settings
("Share with anyone"), reads each link's ICS feed (the event's title in the full one, "Busy" in
the limited one), subscribes to the full link with "Add calendar from URL" and sees the event in
the subscribed calendar too, deletes a link, whose feed then answers 404, and adds the United
States public holidays calendar ("Add public holidays"), sees Christmas Day in it, and deletes it
again. Use a fresh `E2E_DATA` for each run. Same build and server as
`calendar.spec.ts`:

```sh
VAULTDRIVE_DOMAIN=example.test E2E_DATA=/tmp/feeddata scripts/start-server.sh
API_TARGET=http://127.0.0.1:8080 E2E_USERNAME=alice E2E_PASSWORD='correct horse battery' \
npx playwright test tests/calendar-feeds.spec.ts --reporter=list
```

`tests/search.spec.ts` runs on its own: it signs in, uploads a file into a new folder, turns on
Drive's in-browser search, finds the file by part of its name and by a word with a typo, checks
that an unrelated word finds nothing and that no request carried the search terms, then deletes
its folder.

`tests/sharing.spec.ts` runs on its own: sharing with people and teams in one organization,
with the owner and two colleagues each in their own browser. The owner shares a folder (with
nested folders) as a viewer, then an editor; the colleague accepts it in Shared with me,
previews, downloads, goes deep, uploads, makes folders, renames, moves, trashes and copies to
their own drive, sees the owner's changes without reloading, and is refused by the server what
the role does not allow. It also covers sharing a single file, removing access, leaving and
declining a share, letting editors manage access, trashing and restoring a shared folder, a
team (contact group), and an address with no account yet that later signs up. Every 5xx fails
the test; 4xx answers and console errors are printed:

```sh
E2E_DATA=/tmp/e2edata scripts/start-server.sh
E2E_DATA=/tmp/e2edata scripts/sharing-users.sh       # bob and carol, in alice's organization
API_TARGET=http://127.0.0.1:8080 E2E_USERNAME=alice E2E_PASSWORD='correct horse battery' \
E2E_SHARE_MEMBER=bob E2E_VAULTDRIVE_BIN=/tmp/e2edata/vaultdrive E2E_DATA=/tmp/e2edata \
npx playwright test tests/sharing.spec.ts --reporter=list
```

`tests/trash-links.spec.ts` runs on its own: trash in depth (a folder with nested children leaves
the listings and the search index and comes back whole, several items at once, a child whose
parent is also in the trash, delete permanently and the sidebar's storage figure going down) and
public link options (a folder link browsed and downloaded logged out, file and whole folder; a
password, with a wrong one refused; an expiry date; a file link with its preview; upload through
an editor link; a deleted link stops working). "Empty trash" empties the whole trash of the
account, so it runs only with `E2E_EMPTY_TRASH=1`, on a throwaway server.

`tests/photos.spec.ts` runs on its own: it uploads the JPEGs in `tests/fixtures` (EXIF capture
dates in May 2023 and August 2021), checks the timeline groups them by month with thumbnails,
previews one, marks one as a favourite, then creates an album, adds photos, removes one, renames
the album, shares it with a second user (`E2E_SECOND_USER`, default `bob`, with
`E2E_SECOND_PASSWORD`, default the first user's password), who joins it and sees its photos, and
deletes it. This client offers no public link for albums.

`tests/activity.spec.ts` runs on its own too: it signs in, makes a folder, uploads a file and
renames it, then checks that the Activity page (vaultdrive's own addition, `web/activity`) lists
the three with their decrypted names, that clicking an item opens it, the filters, and the
settings dialog. It writes `results/activity.png` and `results/activity-settings.png`.

`tests/link-email-codes.spec.ts` runs on its own and needs mail: it runs a mail sink on
`E2E_SMTP_PORT`, so start the server with `VAULTDRIVE_SMTP_HOST=127.0.0.1`,
`VAULTDRIVE_SMTP_PORT=<that port>`, `VAULTDRIVE_SMTP_SECURITY=none` and `VAULTDRIVE_SMTP_FROM`. The
owner restricts a folder's public link to one email address in the sharing dialog; a visitor
opens the link, asks for a code, is refused a wrong one, opens the folder with the emailed one and
keeps access after a reload; a second visitor with the forwarded link gets no code. Screenshots go
to `results/link-email-codes-*.png` ([docs/public-link-email-codes.md](../docs/public-link-email-codes.md)).

`tests/office.spec.ts` runs on its own: it makes a spreadsheet with "New spreadsheet", and
uploads a .docx and a .pptx, opens each in the office editor (`web/office`), types into the
spreadsheet and the document and saves, then downloads both files and finds the text in them.
With `E2E_DATA` set to the server's data directory it also checks that the server stored none of
that text. It writes `results/office-*.png`.

`tests/office-coedit.spec.ts` runs on its own: two browsers signed in as the same user open one
new spreadsheet, each types into it and sees the other's text appear, then the saved file must
hold both. With `E2E_DATA` set it checks the server stored neither text. It writes
`results/office-coedit-*.png`.

`tests/files-deep.spec.ts` goes deeper into files, in a folder `e2e-deep-<run>` it deletes at
the end: a same-name upload as a new version, as "keep both" and skipped; version history
(list, download, preview and details of an old version, restore, delete; versions survive
trash and restore); the details dialog (signature, SHA1, sizes); a 22 MiB multi-block file and a
multi-block second version, compared by SHA-256; an empty file; Arabic, emoji and spaced names
(download and rename); image thumbnails (also after copy and after a new version) and the
image, text and PDF previews; a nested folder upload, the folder as a zip, several files as a
zip, and a folder uploaded again over itself (merge); copying a file and a
folder; and an upload cancelled midway and started again. Each flow fails on an API answer of
500 or more, and the last one on any API error but the expected name-conflict 422s.

The flows share one signed-in page and build on each other, so they run in order. When one
fails, the ones after it are reported as `not run`.

`tests/concurrency.spec.ts` covers large and interrupted uploads and concurrent edits, in a folder
`e2e-cc-<run>` it deletes at the end. Uploads: a large file (`E2E_CC_LARGE_MB`, default 300 MiB)
compared by SHA-256 after download; an upload with the browser offline for 8 s mid-way; block
uploads answered with an injected 500; an upload across a server restart (needs
`E2E_VAULTDRIVE_BIN` and `E2E_DATA`; the user presses Retry once, as the client gives up when the
server is unreachable); 50 files at once, none lost or listed twice; an upload into a folder that a
second tab moves meanwhile, and into one a second tab deletes for good (the used space comes back
to what it was). Concurrency, with two tabs of one user: both rename one file, both create a
folder of one name (one gets 422/2500 with `ConflictLinkID`), one trashes while the other
renames, both upload a new version of one file (both versions are kept), and changes show up in
the other tab without a reload. With `E2E_SHARE_MEMBER` (scripts/sharing-users.sh), the owner
shares a folder with an editor and moves it while the editor uploads into it, both rename one
file, and the editor trashes while the owner renames. Every 5xx fails the flow it happened in.

`tests/watermark.spec.ts` checks watermarking (docs/watermark.md): it uploads an image, a PDF and
a text file into a new folder, shares it, sets a custom watermark in the sharing settings, checks
that the owner sees none, then opens the public link in a fresh browser, where the image is
stamped, the text preview carries the overlay (which comes back when removed), and downloads are
stamped. With a built Account app it also turns on an organization watermark, locked and applied
to owners, and checks that views reach the Activity monitor. It writes `results/watermark-*.png`.

`tests/post-quantum.spec.ts` checks post-quantum keys by default (docs/crypto.md, section 10): a
new account's first Drive sign-in gives it post-quantum keys without a prompt, the address then
lists a v6 key first next to its v4 key, the Account app's Encryption and keys page says the
protection is on, and Drive makes a folder, uploads a file and downloads it intact. It needs an
account without post-quantum keys: `scripts/pq-user.sh` adds a fresh one and prints
`E2E_PQ_USERNAME` and `E2E_PQ_PASSWORD`; without them it is skipped. The Account app part needs
`E2E_BUILD_ACCOUNT=1`. It writes `results/post-quantum-*.png`. It also checks that the address key
and every share, folder and file key Drive makes is a v6 key of the server's crypto profile
(docs/crypto-cnsa.md): set `E2E_CRYPTO_PROFILE=cnsa` when the server runs with
`VAULTDRIVE_CRYPTO_PROFILE=cnsa` (default `standard`).

`tests/crypto-profile-fail-closed.spec.ts` checks that the client fails closed on the crypto
profile: with `GET /core/v4/crypto/profile` answering 503 a fresh account's sign-in sends no
private key at all (Drive stays on its loading screen), and after a reload with the route back the
account gets its keys and its volume. It needs a fresh user too (`scripts/pq-user.sh`, a new one
for each run).

`tests/crypto-profile-speed.spec.ts` (opt in with `E2E_PROFILE_BENCH=1`) uploads 50 small files
at once and times opening the folder fresh until every name shows, for comparing the two crypto
profiles: run it once against a server of each, with an account whose keys are of that profile.
It writes `results/crypto-profile-speed-<profile>.json`.

`tests/multi-user.spec.ts` drives multi-user support (organizations) through Proton's Account
app, served on `account.vaultdrive.localhost`: the admin turns on multi-user support (name,
storage, organization key), adds a user with a password, edits it (name, storage, admin and
back), the user signs in to Drive and makes a folder, and the admin removes the user, who then
cannot sign in. It needs a built Account app (`ACCOUNT_DIST`) and an admin on the server's own
domain, and writes `results/multi-user.md` and screenshots in `test-results/multi-user/`:

```sh
PORT=4173 E2E_BASE_URL=http://127.0.0.1:4173 E2E_USERNAME=admin E2E_PASSWORD='...' \
npx playwright test tests/multi-user.spec.ts --reporter=list
```

`tests/org-admin.spec.ts` goes further with the same admin: it changes a member's storage and
the member sees it in Drive, the member's upload over quota is refused ("Out of storage space")
with nothing kept, the member is made an admin and manages users themselves, the admin revokes
the member's sessions and sets their password. Then the member's own settings: password change
(the old one refused, the new one works), sessions (revoke one, then all others, then sign out),
two-factor authentication with an authenticator app (the test computes the codes), the security
log; and the admin's recovery phrase, checked by the app against the server. It writes
`results/org-admin.md` (failing calls and console errors per step).

`tests/offboarding.spec.ts` is an employee leaving, the way a Google Workspace or Microsoft 365
administrator offboards someone: the leaver (bob, made an administrator) holds a shared drive with
a colleague, has shared a folder of his own drive with her, has a public link and a calendar
invitation to her, and is signed in on two browsers (Drive, and Calendar through the Account app).
The admin disables him in the Account app ("Disable user"): both browsers are signed out at their
next request and his sign-in is refused. The colleague keeps working in the drive; the admin hands
it to her ("Needs a new manager"), and she adds people to it from its Share button. The admin
removes him: his seat is freed, the drive passes to the admin with every file, his shared folder is
handed to the colleague, his public link stops, and the calendar invitation stays. The Activity
monitor names each step and who took it, and his address added again is a new account that sees
none of it. Needs the Account and Calendar apps and the server on `-domain example.test`
(`scripts/ci-run.sh offboarding`).

`tests/org-onboarding.spec.ts` follows a new organization from the operator's panel to a user
working in a shared drive, with nothing set up beforehand: the operator creates the organization
(admin port), its first administrator opens the emailed link and chooses a password, enables
multi-user support and adds a user; then makes a shared drive on the Shared drives page, shares
it with the user, and the user accepts, opens it from their own Shared drives page and adds a
folder the administrator sees. It needs the admin port, a public URL and the mail sink (the
command is in the file's header): `E2E_ADMIN_URL`, `E2E_ADMIN_TOKEN`, `E2E_SMTP_PORT`.

`tests/account-settings.spec.ts` (needs the Account app) opens Encryption and keys and Identity and
addresses in the Account app. Proton files these account-wide pages under Mail, which the app
switcher does not list, so the app used to send them on to the dashboard;
`web/scripts/account-settings.mjs` keeps them. It also checks that other Mail pages still leave.

`tests/account-recovery.spec.ts` (needs the Account app and Drive in SSO mode; `ci-run.sh
account-recovery`) follows members of an organization getting back in on their own. One turns on
an authenticator app, saves a recovery phrase and uploads a file, then forgets the password and
loses the phone: "Forgot password?" with the phrase sets a new password, signs out the Drive he
left open, turns two-factor authentication off as the app says it will, and the file still
downloads byte for byte; the old password is refused. He downloads the recovery file the app
offers. Another member signs in with a single-use recovery code (refused the second time); with
no recovery phrase she cannot reset her password, and her administrator is offered no password
change for her account. In Arabic, an outdated phrase is refused (the server's message, in English), and
ten wrong ones lock phrase sign-in for a while but not the password.

`tests/arabic.spec.ts` switches the language to Arabic in the Account app, then checks that
Drive is right to left and in Arabic, and that create folder, upload, rename, download, share,
trash and restore work with Arabic names; then it switches back to English. Button names come
from the build's own `ar_SA.json`. `results/arabic.md` lists interface text still in English.
Chromium names a download "download" when the system has no UTF-8 locale, so the spec sets
`LC_ALL=C.UTF-8` for the browser if needed.

`tests/locales-themes.spec.ts` walks the apps in English and Arabic, light and dark, on a
1440x900 desktop and on phones (Playwright's 'iPhone 15' and 'Pixel 7' in Chromium), as the
admin of an organization. The language and the theme are chosen in the Account app; Drive (file
list, New and upload, a PDF and an image preview, the share dialog), the public link page signed
out, the Account app (Language and time, the organization's Users), Calendar (week view, a new
event) and Docs must follow them, also after a reload. Each page is checked for page errors,
console errors and 5xx, `<html lang>`/`dir` (right to left in Arabic, dialogs and previews too),
the theme mode, sideways scrolling on phones, and primary actions that something covers
(`elementFromPoint` at their centre). `results/locales-themes.md` lists the problems, the
interface text still in English in Arabic and the dates as shown; `results/locales-themes/` has a
screenshot of every page in every cell and `index.html`, a contact sheet of them.
`E2E_LT_CELLS=en-light,ar-dark` runs only those cells.

`tests/accessibility.spec.ts` checks WCAG 2.2 AA (the base of the Saudi DGA web accessibility
rules) in English and in Arabic. axe-core (`@axe-core/playwright`) scans sign-in and sign-up,
the file list, an upload in progress, the share dialog, a public link logged out (and its
password prompt), the Account settings pages (password and two-factor, recovery, organization
users), Calendar's week view and event editor, and the Docs home. A keyboard-only journey (no
mouse) signs in, uses the skip link and the sidebar, makes a folder, uploads, renames from the
row's menu, makes and copies a public link and closes the dialog with Escape, with focus visible,
never trapped and back where it was. It also checks what a screen reader gets: landmarks, named
buttons, rows announced with name and type, upload progress in a live region, named modal
dialogs, `lang` and `dir`. It fails on serious or critical WCAG violations that
`tests/fixtures/accessibility-baseline.json` does not list for the page; color contrast is only
reported (the design is changing). `results/accessibility.md` lists every violation,
`results/accessibility-keyboard.md` the journey, `results/accessibility-baseline.json` what the
baseline would be now.

## Report

`results/flows.json` and `results/flows.md` are written after every run:

```
| Flow          | Result  | Note |
| log in        | pass    |      |
| create folder | fail    | expect(locator).toBeVisible() ... |
| upload        | not run | an earlier flow failed |
```

Below the table, the report lists the API calls of each flow, with ids collapsed, for example
`POST /drive/shares/{id}/folders returned 200`. Screenshots of failures are in `test-results/`.

## How the client is made to talk to another host

No source change to the client is needed. Three things do it:

1. **Build flags.** `proton-pack build --app-mode=standalone --api /api`. `--api /api` compiles
   the API base URL in as the relative path `/api`. `--app-mode=standalone` makes Drive sign in
   by itself instead of through Proton's Account app on a sibling domain.
2. **A development build.** `NODE_ENV=production` is deliberately not set. The standalone
   sign-in page (`/login`) is only added to non-production builds
   (`packages/pack/webpack/entries.ts`, `addDevEntry`), and it has `/api` hard-coded.
3. **The proxy** in `serve-client.mjs`, which forwards `/api`, `/internal-api` and `/storage` to
   `API_TARGET`. It keeps the browser's `Host` header (and adds `X-Forwarded-Host`), so URLs the
   server builds for blocks and public links point back at the page's origin. Like Proton's own dev server, it removes `Secure`, `SameSite` and `Domain` from
   cookies and drops the `Content-Security-Policy` header, since the page is served over http
   from another host. It also reproduces the dev server's page rewrites: `/login` to
   `login.html`, `/urls/*` to `urls.html`, everything else to `index.html`.

Two changes are made to the WebClients checkout so that it installs outside Proton's network.
Both concern the install only, not the client's code:

- `scripts/prune-internal-deps.mjs` removes four test-only packages (`@tpe/*`) from
  `pnpm-lock.yaml` and `pnpm-workspace.yaml`. They live on Proton's private GitLab and are used
  only by workspaces that are not in the public mirror. pnpm checks every lockfile entry
  against the repository's supply-chain policy before installing, so with them present the
  install fails. After pruning, that check still runs on everything that gets installed.
- `pnpm install` runs with `--ignore-scripts`, because the root `preinstall` hook calls a file
  under `utilities/`, which the public mirror does not ship. The hook only rejects package
  managers other than pnpm. `pnpm rebuild` then runs the dependency build scripts the workspace
  allow-lists.

The build takes the `@protontech/*` packages from the public npm registry (where Proton also
publishes them; pnpm still checks them against the lockfile's integrity hashes) and makes two
more changes:

- `@proton/proton-foundation-search` is not published anywhere public.
  `scripts/stub-unpublished-deps.mjs` links a stub (`stubs/proton-foundation-search`) whose
  `init()` rejects, so the client runs without its encrypted search index.
- The Drive SDK builds its API URL as `https://${baseUrl}`. The build script patches that one
  line in the installed SDK to follow the page's protocol, so the rig works over plain http.

## Proton Docs

Drive opens documents in Proton's Docs app, which loads its editor in a frame and edits over a
websocket. The rig builds both and serves them from the same proxy:

```sh
nvm use 24.22.2                      # the Docs build's Node version (docs-webclients.lock)
npm run build:docs                   # .cache/docs-WebClients/applications/{docs,docs-editor}/dist
E2E_DOCS=1 E2E_USERNAME=... E2E_PASSWORD=... npx playwright test tests/docs-flows.spec.ts
```

**Another WebClients commit.** Since 2026-11-09 the editor itself is only in
`@proton-docs/docs-editor`, a package published on Proton's private registry alone. So Docs is
built from `cdbdcb49` (`docs-webclients.lock`), the last commit with the editor in
`applications/docs-editor/src`, while Drive keeps its newer pin. `scripts/stub-docs-deps.mjs`
replaces the three `@proton-docs/*` packages with stubs that throw if called; at that commit they
are only reached behind feature flags our server leaves off (`DocsEditorPackageEnabled`,
`DocsRealtimeSdkEnabled`) or for Sheets. Sheets will not open.

**Host names.** The apps find each other by host: Drive opens `docs.<domain>`, Docs loads its
editor from `docs-editor.<domain>`, connects to `docs-rts.<domain>/websockets/`, and sends some
calls to `docs-api.<domain>`. Every `*.localhost` name resolves to the loopback address in
Chromium-based browsers, so they all reach `serve-client.mjs`, which picks the app by the first
label of the Host header and forwards `docs-rts.*` and `*-api.*` (websockets included) to the
server. The domain needs two labels: from `docs.localhost` the editor would compute
`docs.docs.localhost` as its parent's origin. So a request for `docs.localhost` (what Drive at
`http://localhost:4173` opens) is redirected to `docs.vaultdrive.localhost` (`DOCS_DOMAIN`).

**Signing in.** Proton's apps share a session through the Account app, which the Docs setup does
not use yet. The Docs app keeps its own session: the first document asks you to sign in on the
Docs host, after which documents open directly.

**Build patches**, Docs only: the realtime URL is always `wss://` in the client, so
`build-docs.sh` makes it follow the page's protocol (`ws://` over http), and applies the same
Drive SDK patch as `build-client.sh`. `@proton/activation` is added to the install filter because
`@proton/components` imports it without declaring it.

**Older servers.** `DOCS_SERVER_COMPAT=1` makes the proxy rewrite the two calls servers built
before the Docs fixes did not answer (`/websockets/?token=` and `POST /core/v4/auth/cookies`), so
a running server can be used before it is rebuilt.

## Known gaps

- **Sign up hand-over.** Only Drive built with `E2E_APP_MODE=sso` takes over the session the
  Account app hands it, as Proton's own deployment does. See "Drive and Account on sibling hosts"
  in `docs/self-hosting.md`, which covers real hosts behind nginx. The standalone build shows
  its sign-in page instead. Chromium resolves every `*.localhost` name to loopback. The Account
  app needs that: it loads its anti-abuse frames (`/challenge/v4/html` and `/challenge/v5/html`,
  which the server serves) from `account-api.<domain>`.
- **Public link host.** The rig opens a public link by its path and key on its own origin, so it
  works whatever host the client writes into the link.
- **Search** is stubbed out (see above).
- **Selectors** are tied to the commit in `webclients.lock`. Bump it deliberately.
