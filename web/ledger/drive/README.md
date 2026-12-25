# Ledger in Drive's own pages

`web/scripts/ledger-drive.mjs` runs after `web/scripts/ledger.mjs` (themes, fonts, lockup, host chip;
`web/ledger/README.md`) and carries the Ledger design (FINAL.md) into the parts of Drive that
Proton still drew its own way. Presentation only: no data, encryption or API logic changes, and
every test id stays.

| What | How | FINAL.md |
|---|---|---|
| File-type icons | Each `@proton/file-icons` `Mime*` component is written anew: a sheet with the family's fold and a band carrying the type (PDF, DOCX, XLSX, PPTX, ZIP, IMG...). Families: doc, sheet, slide, pdf, image, other (`--fam-*` tokens). At 16px the band has no letters. Folders and albums keep theirs. | 17 |
| Empty views | `DriveEmptyView` replaced (`DriveEmptyView.tsx`, same props): an ink-line sheet with the blue fold, or a quiet line icon for trash, links, photos and search. The empty folder says "This folder is empty" and that uploads are encrypted on this device first. | 2, 7 |
| Page titles | Trash, Shared, Shared with me, Shared drives and Activity get the 24px page title of My files; "My Links" is called Shared, as in the sidebar; no icon before a title. | 4 |
| Details dialog | A verified signature is one quiet seal-green line with a dot; a failed check keeps its red banner. | 8 |
| Shared link's page | "End-to-end encrypted" under the name becomes "Decrypted in your browser. The key is the part of the link after #, which never reaches <host>.", with the page's own host in mono, so people can check the address bar (`LedgerLinkTrust.tsx`). | 7 |
| Upload panel | Paper with one shadow and an ink progress bar (only a failure is coloured); an upload in progress says "Encrypting on this device, then uploading". | 6, 7 |
| Sharing dialog | One sheet instead of two floating cards; "Share" with the file name under it; the encryption line inside the dialog: "Encrypted on your device. Unless you add a password, the link carries its key, so share it like a password." | 7, 12 |

The server's default clock is 24-hour (`TimeFormat: 1` in `internal/server/account_settings.go`,
decision 20); people can still choose 12-hour in their settings.

Styles: `ledger-drive.scss`, appended to Ledger's stylesheet, tokens only. Strings: context
`vd:LedgerDrive` in `web/locales/ar_SA.json`.

Not done yet (needs more than a restyle): the share ladder with the organization default, the
details side panel instead of a dialog, the upload row in the list, the list footer.
