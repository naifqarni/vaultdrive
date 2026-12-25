# Web client: what the route inventory missed, and why

## Summary

The web route lists (`web-drive-api.txt`, `web-account-api.txt`) were built from two
sources: the Drive app's own API helpers and the Drive SDK's API schema, plus a hand-picked
set of account helpers in `packages/shared/lib/api` (sign-in, keys, settings). Nobody
followed the imports of the Drive web bundle into Proton's shared packages, so calls made
from shared code (feature flags, key checks after login, payments status, password
reminders, session verification, the onboarding checklist, ...) were only listed if someone
happened to look at that helper file.

`tools/inventory/sweep_web_client.py` now does that walk mechanically. It starts at the
webpack entry points of the build the e2e rig uses (`e2e/webclients.lock`, WebClients
`90196cf3`) and follows imports, one exported name at a time, through the whole monorepo.

| | Routes |
|---|---:|
| Routes the Drive web bundle can build (`web-sweep.txt`) | 277 |
| Already listed in `web-drive-api.txt` or `web-account-api.txt` | 66 |
| Out of scope for a self-hosted Drive (`web-out-of-scope.md`) | 152 |
| **New, in scope, now listed in `web-shared-api.txt`** | **59** |
| of which the server already answered (listed for other clients) | 34 |
| of which the server did not answer | 25 |

## The anonymous session (`POST /auth/v4/sessions`)

This one was not actually an inventory gap. It is listed in `account-api.txt` (the SDK's
account routes) and has been implemented and contract-tested since PR #13. The failure seen
when running the real web client came from a server build older than that PR. The sweep
finds it as expected: `StandaloneApp.tsx` (the `/login` page) → `@proton/account/bootstrap#createUnauthenticatedApi`
→ `@proton/shared/lib/unauthApi/unAuthenticatedApi.ts` → `@proton/shared/lib/api/auth.ts#createSession`.

## How the sweep works

- **Entry points**: `applications/drive/src/app/index.tsx` (the app), `urls.tsx` (public
  links), `packages/components/containers/app/StandaloneApp.tsx` (the `/login` page that
  `proton-pack` adds to non-production builds) and `@proton/shared/lib/supported/supported`.
  Web workers started with `new URL('./x.worker', import.meta.url)` are followed too.
- **Per name, not per file**: importing `auth` from `@proton/shared/lib/api/auth` reaches
  only `auth` and what it uses. Barrel files (`export * from`) are followed only for the
  names asked for. Without this, almost every helper in the monorepo would be "reachable".
- **Routes**: any object literal with a `url:` key, which is how every shared API helper
  and every direct `api({...})` call is written. No `method:` means GET. Template
  expressions that name a string constant (for example `CALENDAR_V1`) are resolved through
  imports; anything else becomes `{param}`. The few calls whose method or URL only exists at
  run time are resolved by hand in `DYNAMIC_ROUTES` (today only the Unleash fetch wrapper,
  which calls `GET /feature/v2/frontend` and `POST /feature/v2/frontend/client/metrics`).
- **What it cannot see**: calls made inside npm packages, chiefly `@protontech/drive-sdk`.
  Those are already listed from the SDK's API schema (`drive-api.txt`, the "SDK and CLI"
  row). This is also why 29 routes in `web-drive-api.txt` (share invitations, public-link
  routes, `/drive/shares/{id}/map`, ...) do not show up in the sweep: at this WebClients
  commit the web app makes those calls through the SDK rather than its own helpers. They are
  kept in the list.

The walk is a static over-approximation: it lists a route if reachable code builds it, even
when that code only runs for some accounts, plans or feature flags. That is why the result
is split.

## Removed: `GET /drive/shares/{id}/map`

`web-drive-api.txt` listed this route from the helper `queryShareMap` in
`packages/shared/lib/api/drive/link.ts`. Nothing imports that helper at this WebClients
commit (the old search indexer that used it is gone), and the Drive SDK does not call it
either, so it has been dropped from the list.

## In scope versus out of scope

The Drive bundle carries a lot of code for other products: the post-subscription modals in
`@proton/payments-ui` pull in mail settings updaters, the shared redux store registers
organization, group and referral reducers, the drawer carries calendar, contacts, VPN and
the Security Center. A self-hosted Drive does not need to answer those routes for Drive to
work, so `split_web_sweep.py` moves them to `web-out-of-scope.md`, grouped by reason, and
they are not counted in `coverage.md`. The rules are a short list of path patterns at the
top of that script, so the split is easy to review and change.

Everything else is counted for the Web client in `coverage.md`.

## The 25 routes the server did not answer

| Route | Reached from | When the client calls it |
|---|---|---|
| `POST /feature/v2/frontend/client/metrics` | `@proton/unleash` | 10 seconds after load, then every 10 minutes (feature flag usage metrics) |
| `GET /payments/v5/status` | `@proton/payments` | Loading plans and upsell state |
| `GET /payments/v4/plans`, `GET /payments/v4/plans/default` | `@proton/payments` | Storage upsell, plan names in the sidebar and settings |
| `GET /payments/v6/subscription/latest` | `@proton/payments` | Subscription state for upsells |
| `GET /payments/v6/plans/entitlements`, `GET /core/v5/entitlements` | `@proton/payments`, `@proton/account` | Plan feature lists |
| `GET /payments/v5/init`, `GET /payments/v5/web-configuration` | `@proton/account/paymentsInit`, `@proton/payments` | Opening the plan or checkout screens |
| `POST /auth/v4/reminder`, `DELETE /auth/v4/reminder` | `@proton/account-recovery` password reminder banner | Dismissing the banner |
| `GET /account/v1/session-verifications`, `POST .../{id}/approve`, `POST .../{id}/deny` | `@proton/account-security` | Session verification banner |
| `GET /core/v4/members/me` | `@proton/account/member` | Members of an organization only |
| `GET /core/v4/users/apps` | Apps dropdown | Opening the app switcher |
| `PUT /core/v4/keys/address/active` | `@proton/account/addressKeys/activeKeysCheck` | After load, if the active key list does not match the keys |
| `PUT /core/v4/keys/address/{id}`, `PUT /core/v4/keys/{id}/activate` | `@proton/account/addressKeys` | Activating address keys created by an admin |
| `POST /core/v4/keys/migrate` | `@proton/shared/lib/keys/keyMigration` | Accounts with legacy (non-migrated) address keys |
| `PUT /core/v4/settings/password/upgrade` | `@proton/components/containers/login/loginActions` | Sign-in with an auth version older than 4 |
| `GET /kt/epochs`, `GET /kt/v1/epochs/{id}/proof` | `@proton/key-transparency` | Key transparency checks, when enabled |
| `GET /core/v4/system/config` | `@proton/mail/store/importerConfig` | On load (confirmed in the live run) |
| `GET /importer/v1/importers` | Easy Switch provider around the Drive app | On load (confirmed in the live run) |

The live run of the real client against the e2e rig confirmed that the startup path needs
`core/v5/entitlements`, `payments/v6/plans/entitlements`, `payments/v6/subscription/latest`,
`core/v4/users/apps`, `core/v4/system/config`, `importer/v1/importers` and the Unleash metrics
route; the login thread adds those. `split_web_sweep.py` keeps `importer/v1/importers` in scope
through its `STARTUP` list even though the other importer routes are out of scope.

The rest were added in #37 (reminders, session verification, payments, key transparency) and in
the key maintenance PR (`internal/server/account_keys.go`: active keys, reactivation, migration,
legacy activation refused, password upgrade).

## The Account and Calendar apps

The sweep first covered only the Drive bundle. `sweep_web_client.py --app calendar` and
`--app account` now walk the Calendar and Account apps from their own webpack entries
(`web-calendar-sweep.txt`, `web-account-sweep.txt`), and `split_web_sweep.py --app <app>`
splits each into `web-<app>-shared-api.txt` (counted for "Calendar web" and "Web") and
`web-<app>-out-of-scope.md`, with the reason for every group left out.

What the first run found (WebClients 90196cf3):

| Route | What it was | Now |
|---|---|---|
| `GET /keys/signedkeylist` | Key transparency's self-audit asks without the `core/v4` prefix | Served, same handler as `core/v4/keys/signedkeylist` |
| `POST /core/v4/verify/email` | The safety review's "Verify recovery email" card (a code by email) | Refused (2011); the card is hidden; Recovery > Email verifies by link |
| `account/v1/access/*` (13 routes) | Emergency access and data recovery contacts, shown to every account owner | Recovery contacts served (`recovery_contacts.go`); emergency access refused (2011: the emergency type on create, `{id}/trigger`, `{id}/auth`) and its pages hidden |
| `PUT /core/v4/settings/loginidentifierpolicy` | Account > Sign-in protection, shown with more than one address | Refused (2011); subsection hidden |
| `POST /calendar/v1/videoconferences` | Zoom links in the event form | Refused (2011) |

The other 64 unserved Account routes cannot be reached from this build (the server's answers or
the patches keep the page away): see `web-account-out-of-scope.md`. Password reset by email stays
out on purpose (docs/system-map.md, Gaps).

The browser run now also lists, per shard, every call the real clients made that the server
did not answer with success (`e2e/reporter/api-report.mjs`, written to `ci-out/api-report.md`
and shown as check annotations): routes the server lacks, server errors, and other refusals.

## Regenerating

```sh
git clone https://github.com/ProtonMail/WebClients /tmp/wc   # at WEBCLIENTS_COMMIT
python3 tools/inventory/sweep_web_client.py /tmp/wc > docs/inventory/web-sweep.txt
python3 tools/inventory/split_web_sweep.py docs/inventory/web-sweep.txt
for a in calendar account; do
  python3 tools/inventory/sweep_web_client.py /tmp/wc --app $a > docs/inventory/web-$a-sweep.txt
  python3 tools/inventory/split_web_sweep.py --app $a docs/inventory/web-$a-sweep.txt
done
make coverage
```

`sweep_web_client.py --trace` prints where each route is built, and
`SWEEP_WHY=<part of a route>` prints the import chain that reaches it.
