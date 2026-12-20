# Diagram editor

Diagrams (`.drawio`) open in Drive in [draw.io](https://github.com/jgraph/drawio) running entirely
in the browser, so they stay end-to-end encrypted like every other file, and several people can
edit one at once.

A `.drawio` file is an ordinary Drive file: Drive encrypts it in the browser before upload, as it
does any file, so storing it needs nothing new. What this part adds is about the editor, which
holds the decrypted diagram while someone works on it: the risk is the editor leaking it, not the
server reading it. The design follows CryptPad's draw.io integration (its "Diagram" app): draw.io
in a sandboxed frame on an origin of its own, given plain diagrams over postMessage, while the
outer page does all the encryption.

## How it works

```
Drive app (Proton's, patched by web/scripts/diagrams.mjs)
  /diagram/<volumeId>/<linkId>      DiagramContainer.tsx
     | 1. downloads and decrypts the file with the Drive SDK
     | 2. postMessage: the diagram's XML                    ^ 3. postMessage: each change (a patch)
     v                                                      |    and, when asked, the whole XML
  office.<domain>/assets/office/drawio/editor.html   draw.io in embed mode (its own origin,
                                                     in a sandboxed frame)
     4. Drive encrypts and uploads the XML as a new revision of the same file
     5. Drive sends each change to the others through the server's relay, encrypted
```

- **New diagrams**: "New diagram" in the sidebar's "New" menu and a folder's right-click menu
  upload an empty `.drawio` file (`application/vnd.jgraph.mxfile`) and open it.
- **Opening**: `.drawio` and `.dio` files open here from a folder, Shared with me, Shared by me
  and search, instead of the previewer.
- **Saving**: about two seconds after the last change (at the latest ten seconds after the
  first), on Save (draw.io's or the page's) and Ctrl+S, and before the page is closed. Each save
  is a new revision, so Drive's version history works as usual. The file is draw.io's own
  uncompressed XML, so it opens in draw.io anywhere else.
- **Someone else saved meanwhile**: before each save Drive checks the file's latest revision. If
  another app (or an editor that could not reach the relay) stored one this editor does not know,
  its diagram is merged into this one with draw.io's own merge instead of being overwritten.
- **Read only**: people the file is shared with as viewers see it in draw.io's read-only mode,
  with the others' changes live.
- **Exporting**: File > Export as (PNG, SVG, HTML, XML ...) is made in the browser, by draw.io,
  and downloaded by the Drive page; PDF goes through the browser's print dialog. Nothing is sent
  to an export server. When the file's watermark policy covers downloads, exports are refused
  (the editor's output cannot be stamped); when it covers prints, printing is switched off
  (docs/watermark.md).

## Co-editing

Everyone who has a diagram open edits it together. The changes go through the relay the office
editor uses ([docs/office-relay.md](../../docs/office-relay.md)): a room per file, which numbers
the messages, keeps those since the last saved revision and forwards them; it cannot read them.
The server needed no new route.

- **What is sent**: draw.io's "diff sync" patches (cells inserted, removed or changed, and pages),
  each with a random id, encrypted with AES-256-GCM under a key derived (HKDF-SHA256) from the
  file's content session key, with a salt and additional data of the diagram protocol's own. Only
  people the file is shared with can decrypt that key.
- **Where**: the connection, the key and the encryption live in the Drive page, not in draw.io's
  frame. draw.io only ever gets plain patches to apply (`{action: 'patch'}`) and reports its own
  (`autosave` events), so the third-party code never holds a key or reaches the relay.
- **Order**: the relay's order is the order of the diagram. Each editor applies the others'
  patches as they come; when one arrives while some of its own patches are not in the order yet
  (not echoed back by the relay), it applies the arriving patch and then its own again on top, as
  every other editor does since they see them in that order. draw.io's patches set values
  (they say what a cell is now, not how to change it), so applying them again is harmless and
  every editor ends with the same diagram: when two people change the same shape at the same
  time, the change the relay ordered last wins, for both.
- **Saving**: one editor saves for everyone, the writer with the lowest connection number. It
  saves only when none of its own patches is still on its way, records the sequence number of the
  last patch applied, and tells the relay (a checkpoint) that the saved revision holds every
  patch up to it; the relay then forgets them. If that editor leaves, the next one saves.
- **Joining**: an editor that opens the file starts from the checkpoint's revision (only a
  revision of this very file is taken, whatever the relay says) or the latest one, and applies the
  patches after it.
- **Reconnecting**: a dropped connection is opened again by itself (1 s, 2 s, 4 s ... up to 30 s
  apart). In the same room, the editor applies the patches it missed and sends again its own that
  did not get into the order. Alone in a new room (a server restart), it saves its diagram, which
  holds every change. Otherwise it opens the file again from what the others saved, and says so.
  A relay that closes the connection because the person's rights changed reopens the file with
  the new rights.
- **Without the relay** (a server without it, or no token), the editor works alone, as above.

## Security

The editor holds every diagram it opens decrypted. What protects that plaintext:

- **Self-hosted, pinned.** draw.io's release build (`draw.war`) at a pinned version and SHA-512
  (`install.sh`); nothing loads from diagrams.net or any other host. Its Java servlets, service
  worker, own pages (`index.html` and others), cloud-storage connectors, integrations and source
  maps are left out of the install.
- **Every outside feature off.** draw.io runs with `stealth=1`, `lockdown=1`, `local=1` and
  `plugins=0`: no cloud storage, plugins, telemetry, logging, export server, icon search, real-time
  service or local storage. `PreConfig.js` and `PostConfig.js` (ours, replacing draw.io's) clear
  every server address and switch the service worker off.
- **Only our parameters.** `guard.js`, the first script on the page, rewrites the page's address
  to a fixed set of parameters before draw.io reads it: no `dev`, plugin (`p=`), configuration or
  file parameters can come from the address.
- **Its own origin, or nothing.** draw.io runs on the office editor's host, `office.<domain>`,
  which serves only the editors' files and the relay: it shares no storage, cookies or keys with
  Drive and cannot read Drive's page, the session, the user's keys or other files. Where there is
  no such host (the single-host setup, Drive on an IP address) the editor would run with Drive's
  own origin, where a bug in draw.io would hold the whole session; there diagrams are not offered
  (no "New diagram", and `.drawio` files open as plain files). It shares its origin with the
  office editor, as CryptPad's editors share its sandbox origin: both hold only files the person
  opened, and both wipe the origin's storage.
- **Only in Drive's frame.** Opened as a page of its own (a link, or another site's
  `window.open`, which would make that site the opener whose messages draw.io prefers), `guard.js`
  stops it before draw.io loads. `office_headers` also sends `Cross-Origin-Opener-Policy`.
- **No way out.** `/assets/office/*` is served with the office editor's Content-Security-Policy
  (`office_headers` in `web/Caddyfile`; `editor.html` repeats it in a `<meta>`, checked by
  `deploy/caddyfile_test.go`): scripts, styles, fonts, images, frames, workers and connections
  only from that host, `blob:` and `data:`. `guard.js` adds a second policy that narrows
  connections to draw.io's own files, so not even the relay on the same host (a room of an
  attacker's own file) can be reached from the frame. Neither draw.io nor a diagram (an image or
  font by address, a link) can fetch or send anything elsewhere. Drive frames only its own hosts.
- **A sandboxed frame.** `sandbox="allow-scripts allow-same-origin allow-modals"`: no popups,
  downloads, top-level navigation or form submissions. Links in a diagram open through Drive,
  which shows the address and asks first. Exports are handed to Drive, which downloads only known
  formats, under the file's own name, and SVG and HTML as plain bytes.
- **Watermarks.** When the file's policy covers downloads, Drive refuses exports and draw.io's
  export, copy-as-image, edit-diagram, embed and publish actions are switched off, and the frame
  gets no clipboard access; when it covers prints, printing is off.
- **Checked messages.** `guard.js` drops every message from the parent window whose origin is not
  the Drive page named in the address (`vdparent`), and only `drive.<same domain>` (or the page's
  own origin) may be named, and every message from any other window but its own origin's;
  draw.io alone takes messages from its parent whatever its origin. Drive takes messages only
  from the editor's origin and frame.
- **What the relay may do.** It cannot read or forge a change. Each change carries, inside the
  encryption, the room it was sent in; changes from another session of the room are dropped. A
  change numbered out of sequence (one missing) reopens the file rather than let editors drift
  apart; a checkpoint can only cover changes this editor has applied, so it cannot make the page
  claim "Saved" for changes it has not seen. If the relay stops echoing this editor's own changes
  (30 seconds, or 500 of them), the editor stops co-editing and saves alone, so its work is not
  held back.
- **Sizes.** A diagram over 32 MiB is not opened (checked on its stored size before download);
  at most 25000 changes are queued while it opens.
- **Nothing left behind.** draw.io keeps no settings, drafts or recent files (`local=1`); on its
  own origin `guard.js` also wipes the origin's storage (localStorage, sessionStorage, IndexedDB,
  Cache Storage, service workers) when it starts and when it closes; on Drive's origin it removes
  only keys it added.
- **The server sees ciphertext only**: encrypted revisions, and encrypted relay messages.

`e2e/tests/diagrams.spec.ts` checks this in the real web client: a new diagram edited through
draw.io's own menus, saved, reopened and downloaded; the editor's policy, that it reaches no other
host and not the relay, that it does not load outside Drive's frame, and that it leaves nothing in
storage; that it is not offered on a host where it would share Drive's origin; two browsers editing one diagram at once, the same shape included, and
ending with the same diagram; and that the shapes' text is in no relay frame and nowhere in what
the server stored.

Known limits:

- **draw.io is not ours.** It runs with the plaintext. The CSP, the origin and the sandbox limit
  what a bug or a malicious build could do: it could show or save wrong content, or send the
  diagram to the other editors of the same file as a patch, but it cannot reach other files, the
  session or another host. `script-src` allows `'unsafe-inline'` and `'unsafe-eval'` (the office
  editor's policy, which draw.io's math and some shapes also use).
- **draw.io answers with `targetOrigin` `*`.** Its messages to its parent window are not addressed
  to an origin. Its parent is always the Drive page (a framed page cannot be given another
  parent), so this does not leak, but it is not belt and braces.
- **Co-editing integrity**: the relay orders the changes and could delay them, or replay changes
  of the same session, or name an older revision of the file as the checkpoint. The messages are
  not signed: anyone with the file's key (viewers included) can write one, and the relay alone
  refuses changes from viewers' connections. Everyone's changes are saved under the saving
  editor's signature, as in the office editor. Signing changes with the sender's address key would
  close this; it is not done yet.
- **Who is there**: everyone connected to a file's room sees the others' display names.
- **A race on saves outside the relay**: the check for a revision stored by someone else and the
  upload are not atomic; a revision stored in between is kept in the version history, not merged.
- **No remote cursors**: the others' selections and pointers are not shown, only who is there.

## Files

| File | |
|---|---|
| `editor.html` | the page in the frame |
| `guard.js` | runs first: parent check, fixed parameters, storage wipe |
| `PreConfig.js`, `PostConfig.js` | our settings for draw.io (installed as `js/PreConfig.js`, `js/PostConfig.js`) |
| `drive/DiagramContainer.tsx` | the Drive page: download, decrypt, save, merge, co-editing |
| `drive/diagramRelay.ts` | the relay connection and the messages' encryption |
| `drive/diagramFiles.ts` | which files open here, and new ones |
| `drive/DiagramNewButtons.tsx` | the "New diagram" entries |
| `install.sh` | downloads draw.io at a pinned version and checksum into a built app |

`web/build.sh` and `e2e/scripts/build-client.sh` run `diagrams.mjs` (after `office.mjs`) and
`install.sh` (after the office editor's). draw.io adds about 120 MB to the vaultdrive-web image.

## Updating draw.io

1. Take the new release's `draw.war` from https://github.com/jgraph/drawio/releases and check
   that its tag points at a commit in jgraph/drawio's history. Pin its version and SHA-512 in
   `install.sh`.
2. Compare the new build with the old for new network code and new URL parameters: search
   `js/app.min.js` for new hosts, `serviceWorker`, `WebSocket`, `sendBeacon`, and read the
   changes to `js/bootstrap.js`, `js/diagramly/Init.js` and `EditorUi.installMessageHandler`
   (the embed protocol this page relies on: `load`, `autosave` with `diffSync`, `patch`, `merge`,
   `export`).
3. Run `e2e/tests/diagrams.spec.ts`. The CSP still blocks anything new at run time.

## Licensing

draw.io is Apache-2.0 (see LICENSE.md, installed next to it; its name and logo are JGraph's
trademarks, so the app calls these "diagrams"). Our files here are Apache-2.0 as well.
