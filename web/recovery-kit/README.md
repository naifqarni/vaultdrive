# Recovery kit

The PDF a user saves with their recovery phrase (at sign-up, in the first-use guide and under
Settings → Recovery). Proton's page carried Proton's logo, its support address and advice about
Proton Pass; this one has the FSS mark in the Ledger look, English and Arabic side by side, and
advice for an organization's server.

- `template.html`: the page. `make-template.cjs` prints it to `template.pdf` with Chromium
  (`node web/recovery-kit/make-template.cjs [BRAND_NAME]`; set `CHROMIUM` to a Chromium binary
  if Playwright's own isn't installed). Commit both.
- `fonts/`: IBM Plex Sans Regular and SemiBold and Plex Mono Medium, for the fields the app fills
  in. They are IBM's complete fonts from npm (`@ibm/plex-sans` 2.0.0, `@ibm/plex-mono` 2.5.0),
  unmodified but for the container: pdfme reads TrueType, so the WOFF2 files were unpacked to
  TTF with fontTools. `fonts-web/`: the WOFF2 files the page is printed with, as published
  (Plex Sans and `@ibm/plex-sans-arabic` 1.1.0). All are under the SIL Open Font License,
  `fonts/LICENSE.txt` (IBM's own), which the build copies next to the fonts it serves.
- `thumbnail.svg`: the page in small, shown beside "Download PDF" in the app.
- `web/scripts/recovery-kit.mjs` puts the page and fonts into Proton's `packages/recovery-kit`
  and sets where the fields go. Its coordinates and the `field:` comments in `template.html`
  must agree.

The app writes only the account's address, an ISO date (`2026-01-31`) and the phrase's words
onto the page. pdfme draws text without Arabic shaping, so all Arabic text is part of the page.

The page's claims, checked against the server:

- Branded builds only; if the brand isn't FSS, regenerate the page with its name.
- The phrase lets a user set a new password and keep their files: `POST /auth/v4/mnemonic` and
  `/core/v4/settings/mnemonic/reset` (docs/two-factor-and-recovery.md).
- The server only stores files encrypted, and keeps users' keys only locked (docs/crypto.md).
- The phrase is a second way to open the keys, not the only one: a recovery file or recovery from
  a signed-in device can too, and so can an organization for a member who made their account
  managed. The page says so carefully ("a second way", "set up no other way to recover").
- A reset with none of those leaves earlier data locked: the server has no other key.
