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
  /assets/office/editor.html       editor.js (same origin, in a frame)
     3. x2t (WebAssembly) converts .xlsx to the editor's own format, ONLYOFFICE edits it,
        x2t converts it back
     5. the Drive app encrypts and uploads it as a new revision of the same file
```

There is no document server. The editor normally needs one (for conversion, saving and
co-editing); like CryptPad, this page answers the editor's server messages itself, for a single
user, and does the conversions in the browser with x2t compiled to WebAssembly. The vaultdrive
server only ever receives encrypted blocks, through the same upload path as any other file.

- Saving: about four seconds after the last change, on the editor's Save button or Ctrl+S, on
  the page's Save button, and before the page is closed. Each save is a new revision, so Drive's
  version history works as usual.
- Read only: shared files the user may only view, and older formats (.xls, .ods, .doc, .odt,
  .rtf, .ppt, .odp), which open for viewing because saving would change their format.
- New files: "New spreadsheet", "New document" and "New presentation" in the sidebar's "New"
  menu and a folder's right-click menu upload an empty file from `templates/` (made with
  ONLYOFFICE itself) and open it.
- Proton Sheets stays switched off (`DocsSheetsDisabled`, see docs/inventory/docs.md): its
  editor is not open source. Proton Docs is unchanged.

## Files

| File | |
|---|---|
| `editor.html`, `editor.js` | the page in the frame: loads the editor and x2t, the mock server, conversions |
| `drive/OfficeContainer.tsx` | the Drive page: download, decrypt, upload |
| `drive/officeFiles.ts` | which files open here, and creating new ones |
| `drive/OfficeNewButtons.tsx` | the "New" entries |
| `templates/` | the empty files new ones start from |
| `install.sh` | downloads the editor and x2t at pinned versions and checksums into a built app |

`web/build.sh` and `e2e/scripts/build-client.sh` run `office.mjs` and `install.sh`. The editor
adds about 850 MB to the vaultdrive-web image (550 MB with the dictionaries, plus Brotli copies, which Caddy serves to
browsers that accept them).

## Licensing

The editor and x2t are AGPL-3.0 (see LICENSE.md, installed next to them). They are separate
programs loaded in a frame, not linked into Proton's Drive app (GPL-3.0), and `editor.js` is
AGPL-3.0 too. Anyone who runs vaultdrive-web for others must offer them the source of these
parts, which the links in LICENSE.md do as long as the versions are unchanged.

## Known limits

- One editor at a time per file: there is no co-editing yet. Two people saving the same file
  make two revisions, and the later one wins.
- x2t imports spreadsheet cells stored as inline strings (as openpyxl, pandas and many exporters
  write them) wrongly: every such cell shows the sheet's first string. editor.js rewrites such
  cells as shared strings before the import (`fixInlineStrings`), so they open correctly.

## Spell check

The editor checks spelling in the browser (Hunspell in WebAssembly) with the dictionaries
installed under `oo/dictionaries`. Nothing is sent anywhere. All of CryptPad's languages are
installed by default (about 260 MB with their Brotli copies); set `OFFICE_DICTIONARIES` for
`install.sh` (or as a build argument) to a space-separated list such as `"en_US ar fr_FR"` to keep
only those, or to `none`.
