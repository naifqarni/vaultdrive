# Watermarks: the standard

Version 1. This document is normative for every client that shows, downloads or prints files from
a vaultdrive server: the web apps, and the iOS, Android and desktop apps when they add support.
The words MUST, SHOULD and MAY are used as in RFC 2119.

A watermark is the name or email of the person looking at a file, the time and their network
address, repeated faintly across the file. It does not stop anyone from reading a file they are
allowed to read. It makes a leaked screenshot, photo or download point back at the person it was
shown to, and it reminds that person of that while they look.

## What it can and cannot do

Files on vaultdrive are end-to-end encrypted. The server stores ciphertext and never sees the
pixels, so **the server cannot draw a watermark**. The client draws it, after decrypting, and the
server only stores and serves the policy.

So, honestly:

- **It deters and traces; it does not enforce.** A client that ignores this standard, or an
  official client modified by its user, can show and save files without a watermark. Nothing the
  server does can prevent that, since anyone who can decrypt a file holds its plaintext.
- **The audit log is the dependable part.** A client reports each view, download and print, and
  the report lands in the audit log of the organization that owns the file. A modified client can
  skip reporting too, but it still has to fetch the file's blocks, and those requests reach the server like any other.
- **A camera beats any watermark that is not in the file.** Burnt-in watermarks (images, PDFs)
  survive "save as", screenshots and photos of the screen. The overlay used for other formats
  survives screenshots and photos, but not "save as" of the underlying file.

Organizations that need a file to be unreadable outside the app need a different tool (view-only
streaming of rendered pages, never the file). This standard does not try to be that.

## The policy

A policy is a JSON object. Field names follow the Proton API's PascalCase.

| Field | Type | Range | Default | Meaning |
|---|---|---|---|---|
| `Version` | int | | `1` | Version of this standard the policy was written for. |
| `Enabled` | bool | | `false` | Whether a watermark is drawn at all. |
| `Template` | string | ≤ 200 characters, ≤ 3 lines | `{email} · {date} {time} · {ip}` | The text, with placeholders. |
| `Opacity` | number | 0.02 to 1 | `0.18` | Opacity of the text. |
| `FontSize` | int | 8 to 96 | `16` | Text size in CSS pixels on an 800-pixel view (see Layout). |
| `Angle` | int | -90 to 90 | `-30` | Rotation in degrees; negative rises to the right. |
| `Color` | string | `#RRGGBB` | `#808080` | Text color. |
| `Spacing` | number | 0.5 to 4 | `1.5` | Gap between repetitions, see Layout. |
| `Apply.Preview` | bool | | `true` | Draw on previews (on screen). |
| `Apply.Download` | bool | | `true` | Stamp downloaded files. |
| `Apply.Print` | bool | | `true` | Draw on printed pages. |
| `IncludeOwner` | bool | | `false` | Also watermark files for the owner of their drive. |
| `Locked` | bool | | `false` | Organizations only: shares cannot replace or turn off the policy. |

The server rejects values out of range. A client MUST still clamp every number into its range and
fall back to the default for a missing or malformed field ("normalising"), and MUST ignore fields
it does not know. A client that receives a policy with a higher `Version` MUST draw it with the
fields it knows.

### Where policies come from

- **Organization.** An organization's administrators set one policy for every drive the
  organization holds: its members' drives and its shared drives.
- **Share.** Whoever manages a share (its owner, or a member with the admin permission) may give
  the shared folder or file a policy of its own (`custom`), turn the organization's off below it
  (`off`), or follow the organization (`inherit`, the default).

The policy for an item is resolved by the server:

1. If the organization's policy is enabled and `Locked`, it applies.
2. Otherwise the nearest share at or above the item with a policy of its own applies: its policy,
   or nothing when it is `off`.
3. Otherwise the organization's policy applies, if it has one.
4. Otherwise there is no watermark.

The owner of the drive sees no watermark unless the policy has `IncludeOwner`. A shared drive
belongs to its organization and has no owner, so everyone sees it there, including the
administrator who made the drive. Visitors of a public link always see it.

Stopping sharing deletes the share and its policy.

## Placeholders

`{key}` in the template is replaced by a value; `{{` and `}}` are literal braces; an unknown
placeholder is left as written.

| Placeholder | Value |
|---|---|
| `{email}` | The viewer's primary address. Empty for a public link visitor. |
| `{name}` | The viewer's display name, else their email; `Anonymous` for a public link visitor. |
| `{user}` | The email, else the name; `Anonymous` for a public link visitor. |
| `{ip}` | The viewer's address as the server saw it. |
| `{date}` | `YYYY-MM-DD`, UTC, from the server's clock. |
| `{time}` | `HH:MM UTC`, from the server's clock. |
| `{datetime}` | `{date} {time}`. |
| `{file}` | The file's decrypted name. Only the client knows it. |

Values come from the server (`Viewer` in the answer below), never from the device, so every client
prints the same text for the same view and a wrong device clock changes nothing. Then each line is
tidied: a separator (`·`, `•` or `|`) with no text on one side is dropped, runs of spaces are
collapsed, and empty lines are dropped. A template that renders to no text draws nothing.

## Layout

Clients MUST lay the text out like this, so a watermark looks the same everywhere and a leaked
image can be matched to the policy that drew it. `sdk/watermark/src/core.ts` (`layout`) is the
reference, and `sdk/watermark/test/core.test.ts` has test vectors.

Given a surface of `W × H` output pixels and a scale `s` from CSS pixels to output pixels:

- font size `f = FontSize × s`, weight 600, the system UI sans-serif font; line height `1.25 f`;
- the text block is `w` (widest line) by `1.25 f × lines`; lines are centered;
- gap `g = Spacing × 2 f`; steps `sx = w + g`, `sy = block height + g`;
- grid points `(c × sx + (|r| mod 2) × sx / 2, r × sy)` for integer `r`, `c`: every other row is
  shifted half a step;
- each point is rotated by `Angle` about the surface's center and the block is drawn there,
  rotated by `Angle`;
- points whose block cannot touch the surface are skipped.

Scale: previews use `s` = device pixels per CSS pixel (the overlay is drawn in CSS pixels).
Stamped files use `s = max(1, min(W, H) / 800)`, so the text takes the same share of a large
photo as of a preview. PDFs are measured in points with the same rule.

Right-to-left text (an Arabic name) keeps its direction within its line.

## Drawing

| Surface | What a client MUST do when it applies |
|---|---|
| Preview | Draw the watermark over the content, above everything but the app's own controls, and keep it there while the file is shown. Input passes through it. |
| Download | Stamp the file before it is saved, for formats it can stamp. Other formats are saved as they are, and the download is reported with `Watermarked: false`. |
| Print | The printed pages carry the watermark. |

Formats the reference web client stamps: JPEG, PNG, WebP and BMP images (redrawn with the text
burnt in; GIFs are not stamped, since only their first frame would survive) and PDFs (an
incremental update draws a transparent image over each page; the original bytes are kept, and
encrypted PDFs are not stamped). A client SHOULD stamp at least these.

Because the browser's own image and PDF viewers have their own save and print buttons, the web
client stamps images and PDFs before showing them whenever the policy applies to any surface.
Everything else gets an overlay; the overlay prints when `Apply.Print` is set, and is hidden on
screen when only `Apply.Print` is.

A client MAY refuse to download a file it cannot stamp when the policy asks for download
watermarks; the reference web client downloads it and reports it as not watermarked. Files inside
a ZIP are treated one by one, like single downloads: stamped when they can be, and each reported.

## Reporting

A client MUST report:

- `view` once per file each time a preview shows it;
- `download` each time a file is saved, with whether the saved file carries the watermark;
- `print` when the user prints while a file is shown.

Reports are best effort: a failed report never blocks the file. The server keeps one entry per
person, action, item and address per minute. Reports go to the audit log of the organization that
owns the file (`drive.file_view`, `drive.file_download`, `drive.file_print`), which its
administrators read in the Account app's Activity monitor, with the item, the person (or the public
link), the address and the time. Changes to policies are audited too
(`organization.watermark_change`, `drive.watermark_change`); a change made by someone outside
the organization who manages a share is also recorded in the log of the organization that owns
the item.

Clients report whether or not a watermark applies: the audit log of who opened what is useful
without one.

## API

All routes are vaultdrive extensions; Proton's servers do not have them. A client MUST treat a 404
(or a server without the route) as "no watermark".

### For clients that draw

`GET /drive/v2/volumes/{volumeID}/links/{linkID}/watermark` (signed in; the caller must be able to
read the item) and `GET /drive/urls/{token}/watermark?LinkID=` (public links; `LinkID` is an item
inside the link, or empty for the link's own item):

```json
{
  "Code": 1000,
  "Watermark": {
    "Policy": { "Version": 1, "Enabled": true, "Template": "{email} · {date} {time} · {ip}", "Opacity": 0.18,
                "FontSize": 16, "Angle": -30, "Color": "#808080", "Spacing": 1.5,
                "Apply": { "Preview": true, "Download": true, "Print": true }, "IncludeOwner": false, "Locked": false },
    "Source": "org",
    "ShareID": "",
    "Exempt": false
  },
  "Viewer": { "Email": "carol@example.com", "DisplayName": "Carol", "Anonymous": false, "IP": "203.0.113.7", "Time": 1765400000 }
}
```

`Source` is `org`, `share` or `none`. `Exempt` is true for the drive's owner when the policy leaves
owners out; `Policy.Enabled` is then false.

**Owner sample.** When the caller is exempt and the policy is on, the answer also carries
`Watermark.OwnerSample`: the policy others see. A client may draw it on screen, with the owner's
own details and a visible label saying it is a sample ("people you share with see this"), so the
owner can tell the watermark works. A client must never burn the sample into a file or a print,
and must report the view as not watermarked.

`POST /drive/v2/volumes/{volumeID}/links/{linkID}/watermark/events` and
`POST /drive/urls/{token}/watermark/events`:

```json
{ "Action": "view", "Watermarked": true, "LinkID": "only for public links" }
```

`Action` is `view`, `download` or `print`.

### Settings

| Route | Who | Body / answer |
|---|---|---|
| `GET /drive/v2/organization/watermark` | organization administrators | `{"Policy": …, "Default": …}` |
| `PUT /drive/v2/organization/watermark` | organization administrators | `{"Policy": …}` |
| `GET /drive/v2/shares/{shareID}/watermark` | who manages the share | `{"Mode", "Policy", "Organization", "Locked", "Effective": {"Policy", "Source"}}` |
| `PUT /drive/v2/shares/{shareID}/watermark` | who manages the share | `{"Mode": "inherit" \| "custom" \| "off", "Policy": …}` |
| `GET`/`PUT /drive/v2/volumes/{volumeID}/links/{linkID}/watermark/settings` | who manages the share | the same, for the share on that item (clients that know items rather than shares, such as Proton's Drive SDK) |

A share cannot change its mode away from `inherit` while the organization's policy is locked
(422, code 2011).

## The SDK

`sdk/watermark` is the reference implementation for web clients, in TypeScript with no
dependencies:

| Module | What it does | Port to mobile |
|---|---|---|
| `core.ts` | policy model, normalising, template, layout | Line by line. Run the vectors in `test/core.test.ts`. |
| `client.ts` | reads policies, reports actions, over the caller's HTTP transport | With the platform's HTTP client. |
| `draw.ts` | draws the layout on a 2D canvas | Core Graphics / `android.graphics.Canvas`. |
| `dom.ts` | the preview overlay (SVG, prints, put back if removed) | A view over the preview. |
| `image.ts` | stamps images | `UIGraphicsImageRenderer` / `Bitmap`. |
| `pdf.ts` | stamps PDFs by incremental update | PDFKit / `PdfRenderer` + an incremental writer, or this module as is in a JS runtime. |
| `stamp.ts` | one call: the file as this viewer may take it away | |

```ts
import { WatermarkClient, mountOverlay, stampFile } from '@vaultdrive/watermark';

const client = new WatermarkClient((req) => myApi(req)); // { method, path, body } -> JSON
const item = { volumeId, linkId };                          // or { token, linkId } on a public link
const wm = await client.get(item);

if (wm.applies('preview')) {
    mountOverlay(previewElement, wm.lines(fileName), wm.policy, { screen: true, print: wm.applies('print') });
}
client.report(item, 'view', wm.applies('preview'));

const out = await stampFile(wm, 'download', decryptedBytes, mimeType, fileName);
save(out.data);
client.report(item, 'download', out.watermarked);
```

## In Proton's web apps

`web/scripts/watermark.mjs` adds it to the Drive and Account apps at build time:

- Drive's file preview: images and PDFs stamped, everything else overlaid, views and prints
  reported (`web/watermark/drive/usePreviewWatermark.ts`).
- Drive's downloads, from the list and from the preview: images and PDFs stamped, every download
  reported (`web/watermark/drive/watermark.ts`, in the download manager).
- Public link pages: the same, as an anonymous viewer, for folder links and for links to a single
  file (its page shows the file in `PartialPreview`, patched the same way).
- Watermarked videos can't go fullscreen or picture-in-picture, where the video would show without
  the overlay; a streamed video's view is reported when the stream starts.
- Owners: an exempt owner sees the owner sample in previews, labelled as a sample.
- Sharing: once an item is shared, the Share dialog has a Watermark button (beside the gear) that
  opens the item's settings at the Watermark section: organization default, custom, or none, with
  a live sample and "Also show it to me, the owner".
- Organization: Account settings → Watermark (in the organization part of the sidebar, after
  Organization profile), with "Lock" and "Also show it to the owner". Organization admins only.
- The Activity monitor (Account → Activity monitor, Organization tab) lists views, downloads,
  prints and policy changes.
- ZIP and folder downloads: each image and PDF inside is stamped as a single download would be,
  and every file is reported (`stampArchiveStream`, in the archive generator).
- The Photos section opens photos in the same preview, so they get the same treatment.
- The office editor (.docx, .xlsx, .pptx): an overlay over the editor, the view reported, and the
  editor's own print turned off when prints must carry a watermark (its print output cannot be
  stamped). The editor never offers downloads; Drive's download of the file is stamped only if
  the format can carry a watermark, so office files download as they are.

- Proton Docs: an overlay over the document viewer (the editor runs in its own frame, on another
  origin), the owner sample, and the view reported (`web/scripts/watermark-docs.mjs`,
  `web/watermark/docs/useDocsWatermark.ts`). Docs' own print and export are not watermarked.

Not covered yet: Docs' print and export, and stamping office files themselves.

