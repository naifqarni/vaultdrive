# Ledger: the FSS theme for every web app

`web/scripts/ledger.mjs` puts the Ledger design (spec: the design review's FINAL.md) into the
Drive, Account (settings, sign-in, sign-up), Calendar and Verify apps. It runs late in
`web/build.sh` (after files-look and app-switcher). Nothing loads from a third-party host: the
fonts are bundled by webpack from `packages/styles/assets/fonts`.

What it does:

1. **Themes.** Proton's theme stylesheets (`packages/colors/themes/dist/*.theme.css`) are
   regenerated from `ledger-themes.css` (the generated Ledger palettes). Each file sets the Ledger
   tokens below *and* Proton's own variables, for `:root`, `.ui-standard` and `.ui-prominent`
   alike, so the sidebar and header are paper too (no navy frame anywhere).
2. **Theme picker.** Four themes, follow-system kept (Proton's "Synchronize with system"):

   | Picker label | Proton ThemeTypes | Palette |
   |---|---|---|
   | Light (default) | Duotone (also Snow, Classic, Legacy, Storefront) | light |
   | Dark | Carbon (also Monokai) | dark |
   | High contrast | ContrastLight | hc |
   | High contrast dark | ContrastDark | hc-dark |

   Old saved choices (Snow, Classic, ...) still resolve to a Ledger palette.
3. **Fonts.** IBM Plex Sans 400/500/600, IBM Plex Sans Arabic (400, and 500 -> 600 file,
   600 -> 700 file, `size-adjust: 104%`, Arabic unicode-range only), IBM Plex Mono 400/500.
   OFL licence in `fonts/`. Proton's `--optional-font-family` and the monospace stack point at them.
4. **Global stylesheet** `ledger.scss` (copied to `packages/styles/scss/_ledger.scss` and
   `@use`d by each app's `app.scss`): the non-colour tokens, Arabic metrics, page-title rule,
   lockup and host chip.
5. **Accent colour.** Graphite is the brand (`VD_BRAND_ACCENT` in `accent/vdAccent.ts`) and the
   default; a signed-in person can pick Teal (the base palette), Plum, Clay or Rose in Settings > Appearance (`accent/VdAccentSection.tsx`, under the themes). The accents are
   defined once, in `ledger-accents.css` (accent tokens only, light and dark; generated with its
   contrast report by `node web/ledger/accent-gen.cjs`, which fails below the minimums). ledger.mjs
   writes, into the light and dark theme files, one `:root[data-fss-accent='<id>']` block per
   accent with every Ledger and Proton variable that changes. The choice is the `fss-accent`
   cookie on the parent domain (path /, a year, SameSite=Lax, Secure on https), so it follows the
   person across the apps in that browser; it is not saved on the server. `StandardPrivateApp`
   sets `data-fss-accent` on `<html>` as each signed-in app loads; the signed-out pages (the
   Account app's public entry, Drive's public links) always set the brand, whatever the cookie
   says, and the high contrast themes keep teal.

## Tokens you can use (final names)

All are CSS custom properties on `:root` (colour ones also on `.ui-standard` / `.ui-prominent`).
They follow the active theme automatically. Use them in vd components and SCSS; do not hard-code
hex values.

### Colour (per theme; values in `ledger-themes.css`)

| Token | Light | Use |
|---|---|---|
| `--bg` | #FFFFFF | the sheet (main content) |
| `--panel` | #F8F5F1 | paper shell: top bar, sidebar |
| `--raised` | #FFFFFF | cards on paper |
| `--pop` | #FFFFFF | menus, dialogs |
| `--sunken` | #F0EDE9 | wells, neutral fills |
| `--line` | #E9E6E2 | hairlines |
| `--line-strong` | #D8D5D2 | control borders (buttons, chips) |
| `--line-control` | #8E8C88 | input borders (>= 3:1) |
| `--rule` | #1B1916 | THE ink rule (under page title, table header) |
| `--text` | #1B1916 | text |
| `--text-weak` | #62605D | secondary text (also Proton's own name) |
| `--text-hint` | #7B7875 | placeholders, hints (also Proton's own name) |
| `--ink` / `--ink-hover` / `--ink-press` | #1B1916 / #44423F / #0F0D0A | primary buttons |
| `--text-on-ink` | #FFFFFF | text on ink |
| `--signal` | #2F64D6 | links, focus, selection, current place ONLY |
| `--signal-text` | #2858BF | blue text (links) |
| `--signal-soft` / `--signal-line` | #EBF1FE / #C0D3F8 | selection fill / its border |
| `--focus` | #2F64D6 | focus outline |
| `--seal` / `--seal-soft` | #1C7653 / #E5F6EC | ONLY beside a verified fact |
| `--warning` / `--warning-soft` / `--warning-line` | #884D01 / #FFF1DF / #EBCBA7 | |
| `--danger` / `--danger-soft` | #B32926 / #FFECEA | |
| `--folder` / `--folder-tab` | #918B83 / #7A736A | folder icon |
| `--fam-{doc,sheet,slide,pdf,image,other}` (+ `-soft`, `-ink`, `-stroke`) | | file-type icons |
| `--cal-{slate,teal,olive,sand,clay,rose}` (+ `-fill`, `-line`, `-ink`) | | calendar colours |
| `--av-{1..4}` / `--av-{1..4}-t` | | avatar fill / text |
| `--hair-w` / `--focus-w` / `--ctl-w` | 1 / 2 / 1px (HC: 1 / 3 / 2px) | structural widths |
| `--shadow-pop` | one shadow (dark: ring; HC: 2px outline) | anything that floats |
| `--scrim` | | modal backdrop |
| `--ledger-dark` | 0 or 1 | 1 in the dark and hc-dark themes (for `calc()` / container queries) |

### Not colour (same in every theme; `ledger.scss`)

- Fonts: `--font-sans`, `--font-mono` (mono ONLY for real values: host, hash, key, IP, ID).
- Type (`font: 600 var(--t-page) var(--font-sans)`): `--t-display` 32/40, `--t-page` 24/32,
  `--t-title` 18/26, `--t-section` 15/22, `--t-body` 14/20, `--t-meta` 13/18, `--t-label` 12/16
  (weight 500), `--t-value` 12.5/18 (mono), `--track-label` .02em.
  Arabic (`:root:lang(ar)`): 30/46, 24/36, 18/30, 16/26, 15/24, 13.5/22, 13/20, no tracking.
- Space: `--s-1` 4, `--s-2` 8, `--s-3` 12, `--s-4` 16, `--s-5` 20, `--s-6` 24, `--s-8` 32,
  `--s-10` 40, `--s-12` 48.
- Size: `--topbar-h` 56, `--band-h` 32, `--sidebar-w` 248, `--detail-w` 340, `--gutter` 32,
  `--control-h` 36, `--control-h-sm` 30.
- Radius: `--r-control` 4, `--r-surface` 6, `--r-dialog` 8, `--r-round` 999.
- Motion: `--ease` cubic-bezier(.2,0,0,1), `--d-quick` 120ms, `--d-base` 180ms,
  `--d-signature` 280ms (all 0 with reduced motion).
- Density: `--row-h` 44 / `--nav-h` 36; `:root[data-density="compact"]` 34/32,
  `[data-density="touch"]` and coarse pointers 56/44.

### How Ledger maps onto Proton's variables

| Proton | Ledger |
|---|---|
| `--interaction-norm*` (primary buttons) | `--ink`, `-contrast` = `--text-on-ink` |
| `--primary*` (checkboxes, toggles, selection, current item marker, today) | `--signal` |
| `--link-norm` (via `--optional-link-norm`) | `--signal-text` |
| `--focus-outline` / `--focus-ring` | `--focus` |
| `--interaction-weak*` (secondary buttons) | `--sunken` -> `--line` -> `--line-strong` |
| `--background-norm` / `-weak` / `-strong` | `--bg` / `--panel` / `--sunken` |
| `--border-norm` / `--border-weak` | `--line-strong` / `--line` |
| `--field-norm` | `--line-control` |
| `--text-norm` / `-weak` / `-hint` | `--text` / `--text-weak` / `--text-hint` |
| `--signal-success*` | `--seal` |
| `--signal-warning*`, `--signal-danger*` | `--warning`, `--danger` |
| `--signal-info*` | `--signal` |
| `--optional-sidebar-background-color`, `--optional-header-background-color` | `--panel` |
| `--optional-border-radius` | 4 (so Proton's sm/md/lg/xl = 2/4/6/8) |
| `--optional-font-family` | `--font-sans` |

### Classes and components

- `.ledger-page-title`: 24/32 (Arabic 24/36) weight 600. `.ledger-rule`: the one ink rule
  (`--rule`), put it under a page's title block. Proton's settings pages get both automatically
  (SettingsPageTitle and PrivateMainSettingsArea are patched).
- `.ledger-v`: a real value in mono, an LTR isolate.
- The lockup: `LedgerLockup` / `LedgerMark` from `@proton/components/components/ledger/LedgerLockup`
  (`<LedgerLockup app={APPS.PROTONDRIVE} />`, no `app` for the bare "FSS"). Proton's `Logo`
  renders it everywhere; Drive's `VdLogo` wraps it in a link.
- The host chip: `LedgerHostChip` from `@proton/components/components/ledger/LedgerHostChip`
  (`status` optional), `.vd-host-chip`. Proton's `PrivateHeader` shows it in every signed-in app;
  Drive passes `VdHostChip` (web/files-look/components) with the upload state.
- `.ledger-loader`: the mark on Proton's loading page.
- Theme-specific structure (HC: 2px controls, 3px focus) is written into the hc theme files, so
  it applies only there; `[data-theme-mode='dark']` (set by Proton) selects both dark themes.
- Translations: context `vd:Ledger` (web/locales/ar_SA.json), shown in every app.

### Docs, Contacts, the editor and Calendar

- `VdAppFrame` / `VdPageHead` / `VdSideItem` (`web/apps/VdAppFrame.tsx`, copied to
  `@proton/components/containers/app/vaultdrive/VdAppFrame` by `web/scripts/app-switcher.mjs`): the
  Ledger template for app pages outside Drive's window (Docs at `/docs`, Contacts at `/people`).
  `VdEditorBar` is the office editor's top bar.
- `ledger-calendar.scss`: Calendar's part, used by the Calendar app only. `ledger.mjs` section 7
  makes Calendar's short times follow the 24-hour setting (the server's default, with Sunday as the
  first day of the week).
