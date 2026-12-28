# Office editor

Spreadsheets, documents and presentations (.xlsx, .docx, .pptx) open in Drive in an editor that
runs entirely in the browser, so they stay end-to-end encrypted like every other file.

## How it works

```
Drive app (Proton's, patched by web/scripts/office.mjs)
  /office/<volumeId>/<linkId>      OfficeContainer.tsx
     | 1. downloads and decrypts the file with the Drive SDK
     | 2. postMessage: the plain bytes                      ^ 4. postMessage: the edited file
     v                                                      |
  office.<domain>/assets/office/editor.html   editor.js (its own origin, in a sandboxed frame)
     3. x2t (WebAssembly) converts .xlsx to the editor's own format, ONLYOFFICE edits it,
        x2t converts it back
     5. the Drive app encrypts and uploads it as a new revision of the same file
```

There is no document server. The editor normally needs one (for conversion, saving and
co-editing); like CryptPad, this page answers the editor's server messages itself and does the
conversions in the browser with x2t compiled to WebAssembly. The vaultdrive server only ever
receives encrypted blocks, through the same upload path as any other file, and the co-editing
relay's encrypted messages (below).

- Co-editing: everyone who opens the file with write access edits it together, and sees the
  others' edits, cursors and locked cells live. See "Co-editing" below.
- Saving: about four seconds after the last change, on the editor's Save button or Ctrl+S, on
  the page's Save button, and before the page is closed. Each save is a new revision, so Drive's
  version history works as usual.
  x2t runs in a Web Worker: converting a large file takes a few hundred milliseconds, and on the
  page's own thread every autosave froze typing for that long. Only the editor's own export
  (`asc_nativeGetFile`) still runs on the page's thread.
- Caching: `editor.html` is revalidated on every load (`no-cache`) and names `editor.js` and the
  worker with a version query, so a new build reaches the browser at once. The editor's and
  x2t's own files keep their names across versions and are cached for an hour.
  Drive opens `editor.html?v=<hash of our files>`, so a browser that still holds an
  `editor.html` from builds that served it immutable gets the new page too.
- Read only: shared files the user may only view, and older formats (.xls, .ods, .doc, .odt,
  .rtf, .ppt, .odp), which open for viewing because saving would change their format.
- New files: "New spreadsheet", "New document" and "New presentation" in the sidebar's "New"
  menu and a folder's right-click menu upload an empty file from `templates/` (made with
  ONLYOFFICE itself) and open it.
- Docs, the office suite's home (`/docs` in the Drive app, `drive/VdDocsApp.tsx`), is what
  "Docs" in the app switcher opens. It follows CryptPad's office home: one click starts a blank
  document, spreadsheet or presentation; "Upload a file" adds .docx, .xlsx, .pptx and the older
  formats; below, every office file the person has (their own, and shared ones they opened),
  newest first, with filters by kind, search by name, grid or list, and "Show in folder". The
  server lists ids only (`GET /drive/v2/office/files`, `internal/server/office_files.go`); names
  are decrypted in the browser. New and uploaded files go to the top of My files, as in CryptPad
  and Google Docs. The page follows CryptPad's design; no CryptPad code was needed for it (its
  drive is jQuery, ours React), so it adds nothing under CryptPad's license beyond the editor
  files listed in LICENSE.md.
- Proton Docs is out of the interface: not in the app switcher, no "New document" for it in
  Drive, and no "Open in Docs" for .docx and the like (which converted them into Proton
  documents); those open here. Proton Sheets stays switched off (`DocsSheetsDisabled`, see
  docs/inventory/docs.md): its editor is not open source.

## Files

| File | |
|---|---|
| `editor.html`, `editor.js` | the page in the frame: loads the editor, the mock server, conversions |
| `x2t-worker.js` | runs x2t in a Web Worker (installed as `x2t/x2t-worker.js`), so conversions never hold up typing |
| `drive/OfficeContainer.tsx` | the Drive page: download, decrypt, upload |
| `drive/officeFiles.ts` | which files open here, and creating new ones |
| `drive/OfficeNewButtons.tsx` | the "New" entries |
| `drive/VdDocsApp.tsx`, `.scss` | the Docs page, `/docs` |
| `templates/` | the empty files new ones start from |
| `install.sh` | downloads the editor and x2t at pinned versions and checksums into a built app |

`web/build.sh` and `e2e/scripts/build-client.sh` run `office.mjs` and `install.sh`. The editor
adds about 850 MB to the vaultdrive-web image (550 MB with the dictionaries, plus Brotli copies, which Caddy serves to
browsers that accept them).

## Security

The editor holds every file it opens decrypted, so it is the most sensitive part of the web
app. What protects that plaintext:

- **Its own origin.** Drive at `drive.<domain>` frames the editor from `office.<domain>`
  (`officeEditorOrigin` in `drive/officeFiles.ts`; Drive on `localhost` frames
  `office.localhost`). The editor shares no localStorage, IndexedDB, cookies or keys with Drive
  and cannot read Drive's page: the session, the user's keys and other files stay out of its
  reach. The office host serves only `/assets/office/*` and the co-editing relay's websocket;
  everything else there is a 404. Drive's own hosts never serve the editor: `/assets/office/*`
  on `drive.<domain>` is a 404 in every Caddyfile, so no page of the editor's build (which
  allows `'unsafe-inline'` and `'unsafe-eval'`) ever runs on Drive's origin, even when opened
  directly. A host that has no office host (Drive on an IP address, or on a name that does not
  start with `drive.`) gets no office editor, unless the operator sets
  `VAULTDRIVE_OFFICE_SAME_ORIGIN=on` (`office_same_origin` in `deploy/Caddyfile` and
  `deploy/proxy/Caddyfile`; `web/Caddyfile` serves only `drive.<domain>` and has no such mode).
  Then Drive frames the editor from its own origin: the network rules below still hold, the
  separation does not, so script in it (an exploit in the editor, or a malicious editor build)
  can reach Drive's page, its storage and its keys, and call the API as the user. That mode is
  for trying it out on one machine, never for real data. CryptPad, whose ONLYOFFICE build this
  is, runs it the same way: on a separate sandbox origin (`httpSafeOrigin`).
- **No way out.** Every response for `/assets/office/*` carries a Content-Security-Policy
  (`office_headers` in `web/Caddyfile`, the same in `deploy/Caddyfile` and
  `deploy/proxy/Caddyfile`, checked by `deploy/caddyfile_test.go`; `editor.html` repeats it in a
  `<meta>`): scripts, styles, fonts, images, media, frames, workers and connections only from the
  editor's own host, `blob:` and `data:`; no objects, forms or base URL; `frame-ancestors` names
  Drive's host. So neither the editor nor a document can fetch or send anything elsewhere: no
  third-party fonts, analytics or update checks, no tracking pixels. Drive's own pages carry
  `frame-src` for its own hosts only (`drive_frames`), so even a compromised editor cannot
  navigate its frame to another site with a document in the URL.
- **A sandboxed frame.** `sandbox="allow-scripts allow-same-origin allow-modals"`: no popups,
  downloads, top-level navigation or form submissions. `referrerpolicy="no-referrer"`;
  only `clipboard-write` is delegated.
- **Checked messages.** The editor answers only the Drive origin named in its URL
  (`#parent=<origin>`), and only if that is `drive.<same domain>` (or its own origin on a single
  host); it posts only to that origin. Drive accepts messages only from the editor's origin and
  frame.
- **Nothing extra switched on.** Plugins, macros (and the macro editor, which `install.sh` leaves
  out), help, feedback and "about" are off; "image from URL" is hidden and the mock server
  answers no address it does not hold. Links in a document open only when the person clicks one:
  the editor asks Drive, which shows the address and asks before opening it in a new tab
  (`noopener`, `noreferrer`).
- **Linked content dropped.** Pictures, templates, frames, objects and media that an .docx, .xlsx
  or .pptx links to by address (external relationships) are removed before the import
  (`dropExternalLinks`). The CSP would block them anyway, but x2t hangs for good on a linked
  picture, so such a file froze the tab. The relationship parts are parsed as XML, so every
  spelling of such a link is caught (single quotes, character references, an address with no
  `TargetMode`); the older formats (.doc, .xls, .ppt, .odt, .ods, .odp, .rtf) are not filtered.
- **Only the open file.** When the co-editing relay says the session started from another saved
  version, the editor asks Drive for it by its name. Drive downloads it only if it is a version
  of the file that is open: a checkpoint written by the server or another editor, or an exploit
  in the editor, cannot make Drive decrypt another file into the editor (which would then save
  it into this one). The server refuses such checkpoints too (docs/office-relay.md).
- **Nothing left behind.** ONLYOFFICE keeps settings and a few recent items in localStorage. On
  its own origin the editor clears all of that origin's storage (localStorage, sessionStorage,
  IndexedDB, Cache Storage, service workers) when it starts and when it closes; on Drive's origin
  it removes only the keys it added. Its service worker is never registered (the file is left
  out and answered with a 404). The file itself lives only in memory and `blob:` URLs, and x2t's
  in-memory working directory is emptied after each conversion.
- **The server sees ciphertext only.** Saves are encrypted by Drive before upload; co-editing
  messages are AES-GCM encrypted under a key derived from the file's content key (see
  "Co-editing" and docs/office-relay.md). The server's access log records route patterns, never
  query strings or bodies.

`e2e/tests/office-isolation.spec.ts` checks all of this in the real web client, on both setups:
it opens .docx, .xlsx and .pptx files that point at a canary web server in every way the formats
allow, then runs, inside the editor's frames, what an exploit would (fetch, XHR, beacons,
images, websockets, scripts, styles, fonts, frames, workers, popups, prefetch, navigating away),
and fails on any request outside Drive's and the editor's origins, any request from the editor
to another origin, any hit on the canary, a missing policy, an editor that can read Drive's
storage, or plaintext left in either origin's storage after closing. `office-coedit.spec.ts`
checks that no frame on the relay and no file the server writes (database, blocks, logs) holds
the typed text.

Known limits:

- **The editor is not ours.** It is CryptPad's build of ONLYOFFICE (about 300 MB of minified
  JavaScript and WebAssembly) and runs with the plaintext. The CSP, the separate origin and the
  sandbox limit what a bug or a malicious build could do with it: it could still show or save
  wrong content, or put the open document into the co-editing relay as plaintext (which other
  editors of the same file, and the server, would then see), but it cannot reach other files,
  the session or another host. `script-src` allows `'unsafe-inline'` and `'unsafe-eval'`, which
  ONLYOFFICE needs.
- **Co-editing integrity.** The relay cannot read or forge messages, but it orders them and says
  who sent each, so a malicious server could drop, delay or replay them (the key is the same for
  the file's whole life, so also messages from an earlier session), or attribute one editor's
  message to another. The messages are not bound to a sender or a sequence number. It could also
  name an older version of the file as the one to start from.
- **Who is there.** Everyone connected to a file's room, viewers included, sees the others'
  display names (or email addresses, for people with no display name).
- **Clipboard.** Copying from a document puts its text on the system clipboard, as in any editor.
- **The single-host setup** (one host for everything, `deploy/Caddyfile`, or Drive on an IP
  address) has no origin separation, as above: there an editor exploit is a Drive exploit. Give
  the editor its own `office.<domain>` host (`web/Caddyfile` or `deploy/proxy/Caddyfile`) wherever
  untrusted documents are opened.

## Updating the editor

`install.sh` downloads CryptPad's release builds of the editor and x2t and refuses them unless
their SHA-512 matches the pinned sums. We do not build them ourselves, so a new version is
trusted at the moment its sums are pinned. When bumping:

1. Take the versions and sums from CryptPad's own installer for the same release
   (`install-onlyoffice.sh` in https://github.com/cryptpad/cryptpad), and check that the release
   tags in cryptpad/onlyoffice-editor and cryptpad/onlyoffice-x2t-wasm point at commits in those
   repositories' history.
2. Compare the new build with the old for new network code: `grep -rhoE "https?://[a-z0-9.-]+"`
   over `oo/web-apps/apps` and `oo/sdkjs`, and look for new `serviceWorker`, `WebSocket`,
   `sendBeacon` and `fetch(` uses.
3. Run `e2e/tests/office-isolation.spec.ts`, `office.spec.ts` and `office-coedit.spec.ts`. The
   CSP still blocks anything new at run time, and the isolation tests fail if the editor tries.

## Licensing

The editor and x2t are AGPL-3.0 (see LICENSE.md, installed next to them). They are separate
programs loaded in a frame, not linked into Proton's Drive app (GPL-3.0), and `editor.js` is
AGPL-3.0 too. Anyone who runs vaultdrive-web for others must offer them the source of these
parts, which the links in LICENSE.md do as long as the versions are unchanged.

## Co-editing

The editors of one file exchange the editor's own change and lock messages through the server's
relay ([docs/office-relay.md](../../docs/office-relay.md)), encrypted with AES-GCM under a key
derived (HKDF-SHA256) from the file's content session key, which only people the file is
shared with can decrypt. The server orders the messages and cannot read them.

- Every editor, the sender included, applies the messages in the relay's order, so all of them
  decide lock conflicts the same way: the first lock on a cell, paragraph or slide object wins,
  and the editor that asked second is told it is taken.
- One editor saves for everyone: the writer with the lowest connection number. After it stores
  a revision it tells the relay which messages that revision holds (a checkpoint), and the relay
  forgets them.
- An editor that joins later downloads the checkpoint's revision (which may not be the latest
  one in Drive if a save is still running) and applies the messages after it.
- Viewers open the latest saved revision and do not connect.
- Alone, the editor uses the same code with an in-page loop instead of the relay.
- One editor sends its edits at a time (a save lock, as ONLYOFFICE's document server has), in
  the relay's order, so editors typing at the same time stay in step. Paragraph locks for
  documents and presentations are granted at once when nobody else holds the paragraph (the
  editor drops the keys typed while it waits for one), and the relay's order settles a race.
- A dropped connection (a server deploy, a network change) is reconnected by itself; see
  "Reconnecting" in docs/office-relay.md.

## Known limits

- Co-editing needs every editor of a file on the same server instance; the relay keeps its log
  in memory, so a server restart ends the session. The editor reconnects by itself: alone, it
  keeps every edit; with others, an editor that cannot rejoin opens the file again and loses
  the edits it had not sent yet.
- Viewers see the last saved revision, not live edits.
- x2t imports spreadsheet cells stored as inline strings (as openpyxl, pandas and many exporters
  write them) wrongly: every such cell shows the sheet's first string. editor.js rewrites such
  cells as shared strings before the import (`fixInlineStrings`), so they open correctly.

## Spell check

The editor checks spelling in the browser (Hunspell in WebAssembly) with the dictionaries
installed under `oo/dictionaries`. Nothing is sent anywhere. All of CryptPad's languages are
installed by default (about 260 MB with their Brotli copies); set `OFFICE_DICTIONARIES` for
`install.sh` (or as a build argument) to a space-separated list such as `"en_US ar fr_FR"` to keep
only those, or to `none`.
