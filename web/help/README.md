# Help pages (web/help)

The guides customers read, served by the web image at `https://drive.<domain>/help/` (English)
and `/help/ar/` (Arabic, right to left). Static HTML, no scripts from anywhere else, no outside
fonts or images, so they work on a customer's own server with no internet access.

## Layout

```
web/help/
  build.mjs            pages/ -> dist/ (one HTML file per page, with the frame and navigation)
  help.css             the Ledger look (tokens from the shared theme)
  fonts/               IBM Plex Sans, Sans Arabic, Mono (woff2, OFL)
  pages/en/<section>/<slug>.html
  pages/ar/<section>/<slug>.html   same sections and slugs as en/
```

Sections: `staff` (everyone), `admin` (organization owners and admins), `security` (the
customer's IT and security team). `pages/<lang>/index.html` is the help home.

## Page format

Each page is an HTML fragment. Its first line is a comment with its metadata:

```html
<!-- title: Share a file | summary: Share with people inside or outside your organization. | order: 30 -->
<p>Lead paragraph...</p>
<h2 id="with-people">Share with people</h2>
...
```

Allowed in a page: `h2` (with an `id`), `h3`, `p`, `ul`, `ol`, `li`, `table` (`thead`, `tbody`,
`tr`, `th`, `td`), `strong`, `em`, `code`, `kbd`, `a`, `br`, and these blocks:

- `<aside class="note">` a tip; `<aside class="warn">` something that cannot be undone;
  `<aside class="secure">` a fact about what is protected and how (keep it a plain fact).
- `<ol class="steps">` numbered steps.
- `<figure data-shot="staff-share-dialog"><figcaption>...</figcaption></figure>` a screenshot,
  taken later by `e2e`; until then it renders as nothing.
- UI words the user clicks are in `<strong>` and match the app's own text exactly (English from
  the app, Arabic from `web/locales/ar_SA.json`).

Links between pages are relative to the help root without the language: `href="staff/share"`,
`href="admin/members#invite"`. The build rewrites them for each language and fails on a link
to a page or `id` that does not exist. No `style` attributes, no scripts, no inline handlers.
`href="admin"` is a section's page, `href="index"` the help home, `href="#id"` a place on the
same page. No link may leave the help pages (no `https:`, `mailto:` or `/...`): they must work on
a server with no internet access. The ids `main`, `nav`, `toc-title` and `sections` belong to the
frame, and on the home page so do `all-guides` and `guides-<section>`.

The frame adds the title and summary from the metadata, the contents (from the `h2`s, when
there are two or more), the navigation, previous and next (by `order` within a section, then
staff, admin, security), and on the home page, after its own text, "All guides": every section
with its guides and their summaries.

## Accuracy

Every statement must be true of `main`. When a change alters something a guide describes,
update the page in both languages in the same pull request. English is the reference.
Never state or imply a certification, audit or customer the product does not have.

## Building and checking

```
node web/help/build.mjs --strict         # pages/ -> dist/; fails on any error (as web/Dockerfile does)
node web/help/build.mjs --serve          # the same, then http://127.0.0.1:4180/help/ with Caddy's headers
node --test web/help/test/*.test.mjs     # the build's own tests
```

Without `--strict`, a page missing in one language is a warning. `dist/pages.json` lists every
page. Screenshots go in `shots/<name>-<lang>.png` (or `dist-shots/`, not committed); a
`<figure data-shot>` without one renders as nothing. `tokens.css` is a copy of the Ledger tokens
(`ui-redesign/final/tokens.css`) until there is a shared theme; `help.css` is the help's own look.

Served by `web/Caddyfile` (`help_pages`, `help_headers`: a policy that allows only the help's
own styles, fonts and images, no scripts), and the same in `deploy/Caddyfile` and
`deploy/proxy/Caddyfile`; `deploy/caddyfile_test.go` checks them, and `e2e/tests/help.spec.ts`
opens every page.
