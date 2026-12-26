# Web apps' security headers

What the browser is told about the web apps (Drive, Account, Calendar, Docs, which is Drive's
`/docs` page, and the public link pages), and why. Gap G9 in [README.md](README.md). The
headers are set by the `(app_headers)` snippet, which is the same in
[`web/Caddyfile`](../../web/Caddyfile), [`deploy/Caddyfile`](../../deploy/Caddyfile) and
[`deploy/proxy/Caddyfile`](../../deploy/proxy/Caddyfile) (`deploy/caddyfile_test.go` checks).
A deployment with another proxy must send the same headers ([self-hosting.md](../self-hosting.md#security-headers)).

## Why the script policy matters here

In an end-to-end encrypted web app the JavaScript in the page holds the account's private keys
and every file key it unlocks. Script injected into the page (a cross-site scripting bug in
Proton's apps or in our patches, a hostile file name or document rendered as HTML, a compromised
third-party script) runs with those keys and can send them anywhere. The
Content-Security-Policy is the browser's second line: even with an injection bug, script that is
not one of the app's own files does not run, and nothing can be sent to a host that is not the
deployment's own.

It does not protect against the server itself serving different JavaScript (threat model 3.1,
gap G3): the policy comes from the same server.

## The policy

For a host with app siblings (`drive.<domain>`, `account.<domain>`, `calendar.<domain>`,
`<app>-api.<domain>`, an organization's `drive.acme.<domain>` or `drive.acme.com`), with
`<d>` the domain:

| Directive | Value | Why |
|---|---|---|
| `default-src` | `'self'` | Anything not named below: the deployment's own host only. |
| `script-src` | `'self' 'wasm-unsafe-eval' 'sha256-3yxP…'` | The apps' own script files; WebAssembly (OpenPGP's crypto, the sandboxed preview libraries); one inline script by hash, the API's challenge frame (`internal/server/challenge.go`), whose text comes from the server's source. The apps' pages have no inline script: Drive's "something went wrong" script (`index.html`, `urls.html`) is moved into a file at build time (see "How it is kept true"). No `'unsafe-inline'`, no `'unsafe-eval'`. |
| `style-src` | `'self' 'unsafe-inline'` | Proton's apps set inline styles everywhere (style attributes, `<style>` from the design system). Styles cannot run script. |
| `img-src`, `media-src` | `'self' blob: data:` | Thumbnails and previews are decrypted in the page into `blob:` URLs. No image from other hosts (no tracking pixels in calendar invitations or contacts). |
| `font-src` | `'self' data: drive.<d> account.<d> calendar.<d>` | The challenge frame on `<app>-api.<d>` gets the app's styles, which name the app's fonts. A font from another origin loads only with CORS, so font files (`.woff2`, `.woff`, `.ttf`, `.otf`, and nothing else) answer `Access-Control-Allow-Origin` with the request's `Origin` when it is `drive.`, `account.`, `calendar.` or their `-api.` host under the same domain and port as the font's host (`@fontsibling`, with `Vary: Origin`); any other origin gets no header. Fonts are public files, so this exposes nothing. |
| `connect-src` | `'self' blob: data:` | The API and block storage are on the app's own host (`/api`, `/storage`); websockets to it are `'self'` too. Nothing can be sent to another host. |
| `worker-src` | `'self' blob:` | Drive's download service worker, crypto workers. |
| `frame-src`, `child-src` | `'self' blob: data: drive.<d> account.<d> calendar.<d> office.<d> drive-api.<d> account-api.<d> calendar-api.<d>` | Previews in `blob:` frames, the office editor on `office.<d>`, the challenge frame on `<app>-api.<d>`, Account's storage frame. Drive adds a second policy, `frame-src 'self' blob: data: *.<d>` (`drive_frames`), which predates this one. |
| `object-src` | `blob:` | Drive previews a PDF in an `<object>` of the decrypted file's `blob:` URL; nothing else may be embedded. A `blob:` document runs under the page's own policy, so a file posing as a PDF cannot bring script with it. |
| `base-uri` | `'self'` | An injected `<base>` cannot point the app's relative script URLs elsewhere. |
| `form-action` | `'self'` | A form can post only to the app itself. |
| `frame-ancestors` | `'self' drive.<d> account.<d> calendar.<d>` | Only the apps may frame a page (no click-jacking). |

A host whose first label is not one of the apps' (`vault.example.com`, `localhost`) has no app
siblings: `frame-src`/`child-src 'self' blob: data:`, `font-src 'self' data:` and
`frame-ancestors 'self'`, the rest the same.

The policy is sent on every answer of those hosts, API answers included; the pages that need a
stricter one replace it: the office editor (`office_headers`, its own host), the help pages
(`help_headers`), the verify page (`verify_headers`) and the landing page. The operator console
is served by the server on its own port with `default-src 'none'; script-src 'self'; ...`
(`internal/server/operator_panel.go`).

## The other headers

| Header | Value | Why |
|---|---|---|
| `Strict-Transport-Security` | `max-age=31536000` | HTTPS only for a year. Subdomains are left alone (an organization's other sites are not ours to force), and no preload. |
| `Cross-Origin-Opener-Policy` | `same-origin` | The app gets a browsing context group of its own: a page that opened it, or that it opens on another site, cannot reach into its window (XS-Leaks, `window.opener` tricks). Company sign-in's provider tab is cut off from its opener by this; Proton's client already finishes the sign-in over a `BroadcastChannel` in that case (`ssoExternalLogin.ts`). |
| `Cross-Origin-Resource-Policy` | `same-site` | Other sites cannot embed the apps' files or API answers as images or scripts (Spectre-style reads). `same-site`, not `same-origin`: the apps under one domain load from each other. |
| `X-Content-Type-Options` | `nosniff` | A file is never run as a script unless it is served as one. Together with `script-src 'self'` this matters: block downloads (`/storage/blocks/...`, whose bytes a user chooses) are `application/octet-stream` and need a header a `<script>` cannot send. |
| `Referrer-Policy` | `strict-origin-when-cross-origin` | No path or query (public link tokens) to other sites. |
| `Permissions-Policy` | `camera=(), microphone=(), geolocation=(), payment=(), usb=(), serial=(), hid=(), display-capture=()` | None of the apps uses them, so no injected script may. Security keys (WebAuthn) stay allowed for two-factor sign-in. |

## How it is kept true

- **No inline scripts in the apps' pages.** A policy can allow an inline script only by the
  hash of its exact text, and the text of Proton's inline scripts is not the same in every
  build: a production build minifies it (html-webpack-plugin's `minifyJS`, terser), a
  development build keeps it as written, and another tool version on the build machine can
  change it again. (Drive's "something went wrong" script hashes to `sha256-4dPh…` in a
  development build and `sha256-/ELZ…` in a production one; only the first was listed, so a
  production build served it blocked.) So `web/scripts/csp-fixes.mjs`, which every build runs
  (`web/build.sh`, `e2e/scripts/build-client.sh`), moves each inline script of the apps' page
  templates (`applications/<app>/src/*.ejs`) into `/assets/csp/inline-<hash>.js` (from the
  app's `public/` folder, copied into the build unminified) and loads it with `<script src>`,
  which `'self'` allows. It stays at the same place in the page, after the deferred bundle tags
  it looks for. Removing inline scripts is what the CSP specification and OWASP recommend over
  hashes; nonces would need a server-rendered page, which these static builds are not.
- **The build check.** `web/scripts/csp-inline.mjs` checks every page of a build: each inline
  script that runs must be listed by hash in `app_headers` (now only the challenge frame's
  qualifies, hashed as the browser reads it, with CR LF as LF), and no page may have an inline
  event handler or a `javascript:` URL. The web image build (`web/Dockerfile`, stage `csp`),
  `deploy/proxy/package.sh` and the browser test server (`e2e/scripts/serve-client.mjs`) run
  it on the builds they ship or serve, so a WebClients bump that adds an inline script csp-fixes
  cannot move fails the build instead of shipping a page whose script is refused. The challenge
  frame's hash is checked by `TestChallengeScriptHashInAppPolicy`.
- **Browser tests.** `e2e/scripts/serve-client.mjs` sends the headers of `app_headers` (read
  from `web/Caddyfile`) on every app page and API answer, with a `report-uri` to itself. Every
  spec, in Chromium, Firefox, WebKit and Edge, runs under the enforced policy, and
  `e2e/scripts/csp-check.ts` fails the run on any violation the browser reports. A spec that
  makes the browser block something on purpose (the office editor's isolation test) says so
  first (`POST /__csp-expect`). `e2e/tests/security-headers.spec.ts` checks the headers on each
  app, and that an injected inline script, an inline handler, `eval`, `new Function`, a script
  from another host and a request to another host are all refused.
- **Config tests.** `deploy/caddyfile_test.go` (`TestAppHeadersEverywhere`, `TestAppPolicy`,
  `TestOwnPoliciesReplaceTheApps`) checks the snippet is the same in the three Caddyfiles, and
  that the policy has no `'unsafe-eval'`, no `'unsafe-inline'` scripts, no wildcard or scheme
  source, and nothing but hashes added to `script-src`.
- **No needless reports.** zod (in Account's settings and the recovery kit) tries `new Function`
  once to see whether it may compile its schemas; the policy refuses, zod carries on without, and
  the browser reports the refusal. `web/scripts/csp-fixes.mjs` sets zod's `jitless` option in
  Proton's `pre.ts`, which every Account and Calendar page runs before the app.

## Where this differs from Proton, and from "strict CSP"

- Proton's own servers send a policy with an allowlist of their hosts; it is not in the
  open-source WebClients (whose dev server strips the API's policy), so this one is built from
  what the apps load, as measured by the browser tests.
- web.dev's "strict CSP" uses nonces or hashes with `'strict-dynamic'` and no host allowlist.
  Proton's builds load their chunks by inserting `<script src>` elements from webpack, and
  their pages are static files served by Caddy, so a per-response nonce would need the pages
  rewritten on every request, and `'strict-dynamic'` would need integrity hashes for every
  `<script src>` in the HTML. `'self'` is safe here because nothing on the apps' hosts serves
  content a user controls as JavaScript (`nosniff`, block downloads as
  `application/octet-stream` behind a storage token header) and `object-src blob:` and
  `base-uri 'self'` close the usual bypasses (OWASP CSP cheat sheet).
- No Trusted Types: Proton's apps assign HTML strings in places, and `require-trusted-types-for`
  would break them. A later step, report-only first.
- No `report-uri` in production: the server has no report endpoint. One could be added (it is
  untrusted input, so it needs its own limits) to see violations in the field.
