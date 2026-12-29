/**
 * Watermarks (docs/watermark.md, web/scripts/watermark.mjs), end to end:
 *  - the owner shares a folder with a public link and sets a custom watermark for it in the
 *    sharing settings;
 *  - the owner's own preview has none (owners are left out by default);
 *  - a visitor of the public link sees the image stamped and the text file overlaid, with
 *    "Anonymous" in the text, and downloads a stamped image and a stamped PDF;
 *  - every view and download is reported to the server;
 *  - the organization locks one in, owners included (Account app);
 *  - with a member (E2E_WM_MEMBER): an administrator turns the organization's watermark on, a
 *    member sees their own address and the date on previews and in downloaded images and PDFs,
 *    the owner does not, the audit log names the member; the member cannot change or read
 *    the policy or report items not shared with them (direct API calls); a share's "No
 *    watermark" removes it for that folder until the organization locks it; turning the
 *    organization's watermark off removes it from previews and downloads.
 *
 * Independent of the other specs: it signs in by itself and deletes its folder at the end.
 * Screenshots: results/watermark-*.png.
 */
import { type Browser, type BrowserContext, type Page, expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { deflateSync, inflateRawSync } from 'node:zlib';

import { ApiRecorder, deleteForever, handleOnboarding, openFolder, readDownload, row, selectItem, signedIn } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';

const run = Date.now().toString(36);
const folderName = `e2e-watermark-${run}`;
const imageName = `photo-${run}.png`;
const textName = `notes-${run}.txt`;
const pdfName = `report-${run}.pdf`;
const docName = `minutes-${run}.docx`;
const docBytes = readFileSync(join(dirname(fileURLToPath(import.meta.url)), '../../web/office/templates/blank.docx'));
const template = 'CONFIDENTIAL · {user}';

/** A solid-color PNG, so any stamped pixel is easy to find. */
function png(w: number, h: number, [r, g, b]: number[]): Buffer {
    const crcTable = Array.from({ length: 256 }, (_, n) => {
        let c = n;
        for (let k = 0; k < 8; k++) {
            c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
        }
        return c >>> 0;
    });
    const crc = (buf: Buffer) => {
        let c = 0xffffffff;
        for (const x of buf) {
            c = crcTable[(c ^ x) & 255] ^ (c >>> 8);
        }
        return (c ^ 0xffffffff) >>> 0;
    };
    const chunk = (type: string, data: Buffer) => {
        const len = Buffer.alloc(4);
        len.writeUInt32BE(data.length);
        const td = Buffer.concat([Buffer.from(type), data]);
        const sum = Buffer.alloc(4);
        sum.writeUInt32BE(crc(td));
        return Buffer.concat([len, td, sum]);
    };
    const ihdr = Buffer.alloc(13);
    ihdr.writeUInt32BE(w, 0);
    ihdr.writeUInt32BE(h, 4);
    ihdr[8] = 8;
    ihdr[9] = 2;
    const raw = Buffer.alloc((w * 3 + 1) * h);
    for (let y = 0; y < h; y++) {
        for (let x = 0; x < w; x++) {
            raw.set([r, g, b], y * (w * 3 + 1) + 1 + x * 3);
        }
    }
    return Buffer.concat([
        Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
        chunk('IHDR', ihdr),
        chunk('IDAT', deflateSync(raw)),
        chunk('IEND', Buffer.alloc(0)),
    ]);
}

function pdf(): Buffer {
    const content = 'BT /F1 28 Tf 72 700 Td (Quarterly report) Tj ET';
    const objs = [
        '<< /Type /Catalog /Pages 2 0 R >>',
        '<< /Type /Pages /Kids [3 0 R] /Count 1 >>',
        '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>',
        `<< /Length ${content.length} >>\nstream\n${content}\nendstream`,
        '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>',
    ];
    let s = '%PDF-1.4\n';
    const offs: number[] = [];
    objs.forEach((o, i) => {
        offs.push(s.length);
        s += `${i + 1} 0 obj\n${o}\nendobj\n`;
    });
    const xref = s.length;
    s += `xref\n0 ${objs.length + 1}\n0000000000 65535 f \n` + offs.map((o) => `${String(o).padStart(10, '0')} 00000 n \n`).join('');
    s += `trailer\n<< /Size ${objs.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`;
    return Buffer.from(s, 'latin1');
}

const imageBytes = png(480, 320, [51, 102, 204]);
const pdfBytes = pdf();

test.describe.configure({ mode: 'serial' });

let context: BrowserContext;
let page: Page;
let publicUrl = '';
let madeFolder = false;
const recorder = new ApiRecorder();

test.beforeAll(async ({ browser }) => {
    context = await browser.newContext({ deviceScaleFactor: 2, viewport: { width: 1280, height: 860 }, acceptDownloads: true });
    page = await context.newPage();
    recorder.watch(page);
    await handleOnboarding(page);
});

test.afterAll(async () => {
    try {
        if (madeFolder && page && !page.isClosed()) {
            await page.goto('/');
            await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
            const item = row(page, folderName);
            if (await item.isVisible({ timeout: 15_000 }).catch(() => false)) {
                // A plain click opens a row now (helpers.ts, selectOnly): tick it instead.
                await selectItem(page, folderName);
                await page.getByTestId('toolbar-trash').click();
                await expect(item).toBeHidden();
                await page.getByRole('link', { name: 'Trash', exact: true }).click();
                await selectItem(page, folderName);
                await page.getByTestId('toolbar-delete').click();
                await page.getByRole('dialog').getByRole('button', { name: 'Delete permanently' }).click();
                await expect(row(page, folderName)).toBeHidden();
            }
        }
    } catch (error) {
        console.warn(`watermark flow: could not delete ${folderName}: ${String(error)}`);
    }
    await context?.close();
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
    recorder.reset();
});

/** Counts pixels of the shown image that are not the PNG's solid blue. */
const stampedPixels = (p: Page) =>
    p.evaluate(async () => {
        const img = document.querySelector<HTMLImageElement>('[data-testid="file-preview"] img');
        if (!img) {
            return -1;
        }
        await img.decode().catch(() => {});
        const c = document.createElement('canvas');
        c.width = img.naturalWidth;
        c.height = img.naturalHeight;
        const ctx = c.getContext('2d')!;
        ctx.drawImage(img, 0, 0);
        const d = ctx.getImageData(0, 0, c.width, c.height).data;
        let n = 0;
        for (let i = 0; i < d.length; i += 4) {
            if (Math.abs(d[i] - 51) + Math.abs(d[i + 1] - 102) + Math.abs(d[i + 2] - 204) > 12) {
                n++;
            }
        }
        return n;
    });

/** A row of the public page's list; its cells sit under an activator button that takes the clicks. */
const publicItem = (p: Page, name: string) =>
    p.getByRole('row').filter({ hasText: name }).getByTestId('item-a11y-activator');

const watermarkCalls = (r: ApiRecorder, method: string, part: string) => r.find(method, part);

test('watermark: set up and share', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });

    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(folderName);
    await page.getByRole('button', { name: 'Create', exact: true }).click();
    madeFolder = true;
    await openFolder(page, folderName);
    const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.getByTestId('toolbar-upload-file').click()]);
    await chooser.setFiles([
        { name: imageName, mimeType: 'image/png', buffer: imageBytes },
        { name: textName, mimeType: 'text/plain', buffer: Buffer.from('Meeting notes\nNothing to see here.\n') },
        { name: pdfName, mimeType: 'application/pdf', buffer: pdfBytes },
        { name: docName, mimeType: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document', buffer: docBytes },
    ]);
    for (const n of [imageName, textName, pdfName, docName]) {
        await expect(row(page, n)).toBeVisible({ timeout: 60_000 });
    }
    await page.goBack();
    await selectItem(page, folderName);
    await page.getByTestId('toolbar-share-link').click();
    const section = page.getByTestId('share-modal-shareWithAnyoneSection');
    await expect(section).toBeVisible();
    await section.locator('label:has(input[type="checkbox"])').first().click();
    await expect(section.getByRole('checkbox').first()).toBeChecked({ timeout: 60_000 });
    const link = page.getByTestId('share-anyone-url');
    await expect(link).toHaveValue(/\/urls\/[^#]+#.+/);
    publicUrl = await link.inputValue();
});

test('watermark: set a custom watermark in the sharing settings', async () => {
    // The Share dialog shows a labelled Watermark button once the item is shared.
    const button = page.getByTestId('share-modal-watermark');
    await expect(button).toBeVisible({ timeout: 30_000 });
    await page.screenshot({ path: 'results/watermark-share-dialog.png' });
    await button.click();
    const watermark = page.getByTestId('share-modal-settings-watermarkSection');
    await expect(watermark).toBeVisible({ timeout: 30_000 });
    await expect(watermark.getByText('Organization default')).toBeVisible({ timeout: 30_000 });
    await watermark.locator('label[for="vd-wm-mode-custom"]').click();
    await watermark.getByTestId('watermark-text').fill(template);
    await watermark.getByRole('button', { name: 'Strong' }).click();
    await expect(watermark.getByTestId('watermark-sample').locator('.vd-watermark text').first()).toContainText('CONFIDENTIAL');
    await page.waitForTimeout(400);
    await page.screenshot({ path: 'results/watermark-share-settings.png' });
    await watermark.getByTestId('watermark-save').click();
    await expect(page.getByText('Watermark settings saved').first()).toBeVisible({ timeout: 30_000 });
    const put = watermarkCalls(recorder, 'PUT', '/watermark/settings');
    expect(put.length).toBe(1);
    expect(put[0].status).toBe(200);
    await page.keyboard.press('Escape');
    await page.keyboard.press('Escape');
});

test('watermark: the owner sees a labelled sample, not a watermark', async () => {
    await page.goto('/');
    await openFolder(page, folderName);
    await row(page, imageName).dblclick();
    await expect(page.getByTestId('file-preview')).toBeVisible({ timeout: 30_000 });
    await expect(page.locator('[data-testid="file-preview"] img').first()).toBeVisible({ timeout: 30_000 });
    expect(await stampedPixels(page)).toBe(0);
    // Not stamped into the file, but a sample of what others see, labelled as one.
    await expect(page.getByTestId('watermark-owner-sample')).toBeVisible({ timeout: 15_000 });
    await expect(page.locator('[data-testid="file-preview"] .vd-watermark text').first()).toContainText('CONFIDENTIAL');
    await expect(page.locator('[data-testid="file-preview"] .vd-watermark[data-print="1"]')).toHaveCount(0);
    await page.waitForTimeout(400);
    await page.screenshot({ path: 'results/watermark-owner-sample.png' });
    await expect.poll(() => watermarkCalls(recorder, 'POST', '/watermark/events').length, { timeout: 15_000 }).toBeGreaterThan(0);
    await page.keyboard.press('Escape');
});

test('watermark: a public link visitor sees and downloads it', async ({ browser }) => {
    const { pathname, hash } = new URL(publicUrl);
    const guestContext = await browser.newContext({ deviceScaleFactor: 2, viewport: { width: 1280, height: 860 }, acceptDownloads: true });
    const guest = await guestContext.newPage();
    const guestRecorder = new ApiRecorder();
    guestRecorder.watch(guest);
    try {
        await guest.goto(`${pathname}${hash}`);
        await expect(guest.getByText(imageName).first()).toBeVisible({ timeout: 60_000 });

        // The image is stamped before it is shown.
        await publicItem(guest, imageName).dblclick();
        await expect(guest.getByTestId('file-preview')).toBeVisible({ timeout: 30_000 });
        await expect.poll(() => stampedPixels(guest), { timeout: 30_000 }).toBeGreaterThan(1000);
        await guest.waitForTimeout(300);
        await guest.screenshot({ path: 'results/watermark-public-image.png' });
        await guest.keyboard.press('Escape');

        // The text file gets the overlay.
        await publicItem(guest, textName).dblclick();
        await expect(guest.getByText('Nothing to see here.')).toBeVisible({ timeout: 30_000 });
        const overlay = guest.locator('[data-testid="file-preview"] .vd-watermark');
        await expect(overlay).toHaveCount(1);
        await expect(overlay.locator('text').first()).toHaveText('CONFIDENTIAL · Anonymous');
        await guest.screenshot({ path: 'results/watermark-public-text.png' });
        // Removing it puts it back.
        await guest.evaluate(() => document.querySelector('.vd-watermark')?.remove());
        await expect(overlay).toHaveCount(1);
        await guest.keyboard.press('Escape');

        // Downloads are stamped.
        const download = async (name: string) => {
            await publicItem(guest, name).click({ button: 'right' });
            return readDownload(guest, async () => {
                await guest.getByRole('menuitem', { name: /^Download/ }).or(guest.getByRole('button', { name: /^Download/ })).last().click();
            });
        };
        const image = readFileSync((await download(imageName)).path);
        expect(image.subarray(0, 8)).toEqual(imageBytes.subarray(0, 8)); // still a PNG
        expect(image.equals(imageBytes)).toBe(false);
        const doc = readFileSync((await download(pdfName)).path);
        expect(doc.subarray(0, pdfBytes.length).equals(pdfBytes)).toBe(true); // an incremental update
        expect(doc.toString('latin1')).toContain('/VDWm Do');

        // Views and downloads were reported.
        // They are sent in the background, the last one maybe just after the download.
        await expect.poll(() => watermarkCalls(guestRecorder, 'POST', '/watermark/events').length, { timeout: 15_000 }).toBeGreaterThanOrEqual(4);
        const events = watermarkCalls(guestRecorder, 'POST', '/watermark/events');
        expect(events.every((e) => e.status === 200)).toBe(true);
    } finally {
        await guestRecorder.attach(test.info());
        await guestContext.close();
    }
});

test('watermark: a link to a single file shows it watermarked', async ({ browser }) => {
    // A link to one file opens it in the public page's own preview (PartialPreview), not the
    // dialog a folder link uses. A public link's visitor gets the link's own policy (the server
    // does not look above the link's root), so this link gets a custom watermark of its own.
    await page.goto('/');
    await openFolder(page, folderName);
    await selectItem(page, textName);
    await page.getByTestId('toolbar-share-link').click();
    const section = page.getByTestId('share-modal-shareWithAnyoneSection');
    await expect(section).toBeVisible();
    await section.locator('label:has(input[type="checkbox"])').first().click();
    await expect(section.getByRole('checkbox').first()).toBeChecked({ timeout: 60_000 });
    const link = page.getByTestId('share-anyone-url');
    await expect(link).toHaveValue(/\/urls\/[^#]+#.+/);
    const { pathname, hash } = new URL(await link.inputValue());
    await page.getByTestId('share-modal-watermark').click();
    const watermark = page.getByTestId('share-modal-settings-watermarkSection');
    await expect(watermark).toBeVisible({ timeout: 30_000 });
    await watermark.locator('label[for="vd-wm-mode-custom"]').click();
    await watermark.getByTestId('watermark-text').fill(template);
    await watermark.getByTestId('watermark-save').click();
    await expect(page.getByText('Watermark settings saved').first()).toBeVisible({ timeout: 30_000 });
    await page.keyboard.press('Escape');
    await page.keyboard.press('Escape');

    const guestContext = await browser.newContext({ viewport: { width: 1280, height: 860 } });
    const guest = await guestContext.newPage();
    try {
        await guest.goto(`${pathname}${hash}`);
        await expect(guest.getByText('Nothing to see here.')).toBeVisible({ timeout: 60_000 });
        const overlay = guest.locator('.vd-watermark');
        await expect(overlay).toHaveCount(1, { timeout: 30_000 });
        await expect(overlay.locator('text').first()).toHaveText('CONFIDENTIAL · Anonymous');
        await guest.screenshot({ path: 'results/watermark-public-file.png' });
    } finally {
        await guestContext.close();
    }
});

/** The entries of a ZIP file by name, inflated. */
const unzip = (buf: Buffer): Map<string, Buffer> => {
    const files = new Map<string, Buffer>();
    let eocd = buf.length - 22;
    while (eocd >= 0 && buf.readUInt32LE(eocd) !== 0x06054b50) {
        eocd--;
    }
    if (eocd < 0) {
        throw new Error('not a zip file');
    }
    const count = buf.readUInt16LE(eocd + 10);
    let p = buf.readUInt32LE(eocd + 16);
    for (let i = 0; i < count; i++) {
        const method = buf.readUInt16LE(p + 10);
        const size = buf.readUInt32LE(p + 20);
        const nameLen = buf.readUInt16LE(p + 28);
        const extraLen = buf.readUInt16LE(p + 30);
        const commentLen = buf.readUInt16LE(p + 32);
        const local = buf.readUInt32LE(p + 42);
        const name = buf.subarray(p + 46, p + 46 + nameLen).toString();
        const dataStart = local + 30 + buf.readUInt16LE(local + 26) + buf.readUInt16LE(local + 28);
        const data = buf.subarray(dataStart, dataStart + size);
        files.set(name, method === 8 ? inflateRawSync(data) : Buffer.from(data));
        p += 46 + nameLen + extraLen + commentLen;
    }
    return files;
};

test('watermark: folder downloads and the office editor, for an owner who asks for it', async () => {
    // "Also show it to me, the owner" in the item's watermark settings.
    await page.goto('/');
    await selectItem(page, folderName);
    await page.getByTestId('toolbar-share-link').click();
    await page.getByTestId('share-modal-watermark').click();
    const watermark = page.getByTestId('share-modal-settings-watermarkSection');
    await expect(watermark.getByTestId('watermark-save')).toBeVisible({ timeout: 30_000 });
    await watermark.locator('label[for="vd-wm-share-owner"]').click();
    await watermark.getByTestId('watermark-save').click();
    await expect(page.getByText('Watermark settings saved').first()).toBeVisible({ timeout: 30_000 });

    // The folder as a ZIP: the image and the PDF inside are stamped.
    await page.goto('/');
    await selectItem(page, folderName);
    const before = watermarkCalls(recorder, 'POST', '/watermark/events').length;
    const { path } = await readDownload(page, () => page.getByTestId('toolbar-download').click());
    const files = unzip(readFileSync(path!));
    const entry = (name: string) => [...files.entries()].find(([n]) => n.endsWith(name))?.[1];
    const image = entry(imageName)!;
    expect(image.subarray(0, 8)).toEqual(imageBytes.subarray(0, 8));
    expect(image.equals(imageBytes)).toBe(false);
    expect(entry(pdfName)!.toString('latin1')).toContain('/VDWm Do');
    expect(entry(textName)!.toString()).toContain('Nothing to see here.'); // as it was
    // Each of the four files is reported.
    await expect.poll(() => watermarkCalls(recorder, 'POST', '/watermark/events').length - before, { timeout: 15_000 }).toBeGreaterThanOrEqual(4);

    // The office editor gets the overlay.
    await openFolder(page, folderName);
    await row(page, docName).dblclick();
    await expect(page).toHaveURL(/\/office\//, { timeout: 60_000 });
    await expect(page.getByTestId('office-status')).toHaveAttribute('data-status', /^(saved|ready)$/, { timeout: 120_000 });
    const overlay = page.locator('[data-testid="office-editor"] .vd-watermark');
    await expect(overlay).toHaveCount(1);
    await expect(overlay.locator('text').first()).toContainText('CONFIDENTIAL');
    await expect(page.getByTestId('watermark-owner-sample')).toHaveCount(0);
    await page.waitForTimeout(2000);
    await page.screenshot({ path: 'results/watermark-office.png' });
    await page.getByTestId('office-close').click();
    await expect(page.getByTestId('office-editor')).toBeHidden({ timeout: 30_000 });
});

// The organization's watermark, in Proton's Account app (served for account.* hosts when it is
// built, E2E_BUILD_ACCOUNT=1). Sets up multi-user support for the test account if needed.
const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;

/** Opens a new document in Proton Docs, as the owner, and checks the organization's watermark over it. */
const checkDocs = async () => {
    const driveURL = process.env.E2E_DOCS_DRIVE_URL || `http://localhost:${port}`;
    const ctx = await page.context().browser()!.newContext({ viewport: { width: 1280, height: 860 } });
    // Drive hides "New document" for Proton Docs (the office suite makes documents); turn it back on.
    await ctx.addInitScript(() => localStorage.setItem('vd-proton-docs-create', '1'));
    try {
        const drive = await ctx.newPage();
        const signIn = async (p: Page) => {
            await p.locator('#username').fill(username);
            await p.locator('#password').fill(password);
            await p.getByRole('button', { name: 'Sign in' }).click();
        };
        await drive.goto(`${driveURL}/login`);
        await signIn(drive);
        await expect(drive.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
        const newDocument = async () => {
            const [doc] = await Promise.all([
                ctx.waitForEvent('page'),
                (async () => {
                    // The toolbar's button (the first "New..." button can be New folder, and the menu's
                    // text also matches the toolbar icon's hidden label).
                    await drive.getByTestId('toolbar-new-document').click();
                })(),
            ]);
            return doc;
        };
        // Docs keeps its own session: the first document asks to sign in there.
        let doc = await newDocument();
        await doc.waitForURL(/\/login|mode=open/, { timeout: 60_000 });
        if (new URL(doc.url()).pathname.startsWith('/login')) {
            await signIn(doc);
            await doc.waitForURL((url) => !url.pathname.startsWith('/login'), { timeout: 60_000 });
            await doc.close();
            doc = await newDocument();
        }
        await doc.waitForURL(/mode=open.*linkId=/, { timeout: 60_000 });
        await expect(doc.frameLocator('iframe').locator('[contenteditable="true"]').first()).toBeVisible({ timeout: 60_000 });
        const overlay = doc.locator('.vd-watermark');
        await expect(overlay).toHaveCount(1, { timeout: 30_000 });
        await expect(overlay.locator('text').first()).toContainText(`${username}@`);
        await doc.waitForTimeout(500);
        await doc.screenshot({ path: 'results/watermark-docs.png' });
        const title = (await doc.title()).replace(/ [-|] Proton Docs$/, '');
        await deleteForever(drive, [title]).catch((error) => console.warn(`watermark: docs cleanup failed: ${error}`));
    } finally {
        await ctx.close();
    }
};

test('watermark: the organization locks one in, owners included', async () => {
    const admin = await context.newPage();
    const served = await admin.goto(`${accountURL}/login`).then((r) => !!r?.ok() && !r.url().includes('/urls'), () => false);
    if (!served) {
        await admin.close();
    }
    test.skip(!served, 'the Account app is not served');
    const adminRecorder = new ApiRecorder();
    adminRecorder.watch(admin);
    try {
        await admin.goto(`${accountURL}/login`);
        await admin.locator('#username').fill(username);
        if (!(await admin.locator('#password').isVisible())) {
            await admin.keyboard.press('Enter');
        }
        await admin.locator('#password').fill(password);
        await admin.keyboard.press('Enter');
        await signedIn(admin);

        await admin.goto(`${accountURL}/u/0/drive/multi-user-support`);
        const enable = admin.getByRole('button', { name: /^(Set up organization|Enable multi-user support)$/ });
        // Once the organization is set up, this page sends the admin on to the users page.
        // An organization made for the admin, with a name and no key yet, asks for its setup
        // first instead (web/org-setup), with its name filled in.
        const gate = admin.getByTestId('vd-org-setup:start');
        await expect(enable.or(gate).or(admin.getByRole('button', { name: 'Add user', exact: true })).first()).toBeVisible({ timeout: 30_000 });
        const gated = await gate.isVisible();
        if (gated || (await enable.isVisible())) {
            await (gated ? gate : enable).click();
            const prompt = admin.getByRole('dialog').filter({ hasText: 'confirm it’s really you' });
            const button = prompt.getByRole('button', { name: 'Authenticate' });
            if (await button.waitFor({ timeout: 6000 }).then(() => true, () => false)) {
                await prompt.getByPlaceholder('Password').fill(password);
                await button.click();
            }
            if (!gated) {
                await admin.locator('#organization-name').fill(`Watermark Org ${run}`);
            }
            await admin.getByRole('dialog').getByRole('button', { name: 'Submit' }).click();
            await expect(admin.getByText('Organization activated').first()).toBeVisible({ timeout: 30_000 });
        }
        // Admins find it by name in the settings sidebar.
        await admin.getByRole('link', { name: 'Watermark', exact: true }).click();
        await expect(admin).toHaveURL(/\/drive\/watermark/);
        const section = admin.getByTestId('org-watermark');
        await expect(section).toBeVisible({ timeout: 30_000 });
        if (!(await section.locator('#vd-wm-org-enabled').isChecked())) {
            await section.getByText('Watermark shared files').click();
        }
        await section.getByTestId('watermark-text').fill('{email} · {date} {time}');
        for (const id of ['vd-wm-locked', 'vd-wm-owner']) {
            if (!(await section.locator(`#${id}`).isChecked())) {
                await section.locator(`label[for="${id}"]`).click();
            }
        }
        await section.scrollIntoViewIfNeeded();
        await admin.waitForTimeout(400);
        await section.screenshot({ path: 'results/watermark-organization.png' });
        await section.getByTestId('org-watermark-save').click();
        await expect(admin.getByText('Organization watermark saved').first()).toBeVisible({ timeout: 30_000 });

        // The locked policy wins over the folder's own, and now applies to the owner too.
        await page.goto('/');
        await openFolder(page, folderName);
        await row(page, textName).dblclick();
        const overlay = page.locator('[data-testid="file-preview"] .vd-watermark');
        await expect(overlay).toHaveCount(1, { timeout: 30_000 });
        await expect(overlay.locator('text').first()).toContainText(`${username}@`);
        await page.screenshot({ path: 'results/watermark-owner-text.png' });
        await page.keyboard.press('Escape');

        // Proton Docs (E2E_DOCS=1, with a built Docs app): the overlay over a new document.
        if (process.env.E2E_DOCS === '1') {
            test.setTimeout(300_000);
            await checkDocs();
        }

        // The Activity monitor lists the views.
        await admin.goto(`${accountURL}/u/0/drive/activity-monitor`);
        await admin.getByRole('tab', { name: 'Organization' }).click();
        await expect(admin.getByText('File viewed').first()).toBeVisible({ timeout: 30_000 });
        await admin.screenshot({ path: 'results/watermark-activity-monitor.png' });

    } finally {
        // Back off, so reruns start from no organization watermark.
        try {
            await admin.goto(`${accountURL}/u/0/drive/watermark`);
            const section = admin.getByTestId('org-watermark');
            await expect(section).toBeVisible({ timeout: 30_000 });
            if (await section.locator('#vd-wm-org-enabled').isChecked()) {
                await section.getByText('Watermark shared files').click();
                await expect(admin.getByText('Organization watermark saved').first()).toBeVisible({ timeout: 30_000 });
            }
        } catch (error) {
            console.warn(`watermark flow: could not turn the organization watermark off: ${String(error)}`);
        }
        await adminRecorder.attach(test.info());
        await admin.close();
    }
});

// ---- An organization and its members ----
//
// The organization's administrator (E2E_USERNAME) turns a watermark on in the Account app and
// shares a folder with a member (E2E_WM_MEMBER or E2E_SHARE_MEMBER, in the same organization
// and with the same password: scripts/sharing-users.sh makes bob; skipped when neither is set). The member sees their own address and the date on the
// preview and in the files they download; the owner does not; the member can neither change
// the policy nor read or report items that are not theirs to see; a share's manager can turn
// it off for one folder unless the organization locks it; turning it off removes it.

const memberName = process.env.E2E_WM_MEMBER || process.env.E2E_SHARE_MEMBER || '';
const emailDomain = process.env.E2E_EMAIL_DOMAIN || 'example.test';
const teamFolder = `e2e-wm-team-${run}`;
const teamText = `team-notes-${run}.txt`;
const teamTextBody = 'Board minutes\nDo not forward.\n';
const teamImage = `team-photo-${run}.png`;
const teamPdf = `team-report-${run}.pdf`;

interface Person {
    context: BrowserContext;
    page: Page;
    uid: string;
    recorder: ApiRecorder;
}

let owner: Person | undefined;
let member: Person | undefined;
let admin: Page | undefined;

const track = (context: BrowserContext, page: Page): Person => {
    const person: Person = { context, page, uid: '', recorder: new ApiRecorder() };
    person.recorder.watch(page);
    page.on('request', (r) => {
        const uid = r.headers()['x-pm-uid'];
        if (uid && new URL(r.url()).pathname.startsWith('/api/')) {
            person.uid = uid;
        }
    });
    return person;
};

/** Calls the API with a person's session, as a client that skips the UI would. */
const api = async (p: Person, method: string, path: string, data?: unknown) => {
    const response = await p.context.request.fetch(`/api/${path}`, {
        method,
        data,
        headers: { 'x-pm-uid': p.uid, 'x-pm-appversion': 'web-drive@5.0.0' },
    });
    const body = await response.json().catch(() => ({}));
    return { status: response.status(), body };
};

const signIn = async (context: BrowserContext, name: string) => {
    const page = await context.newPage();
    const person = track(context, page);
    await handleOnboarding(page);
    await page.goto('/login');
    await page.locator('#username').fill(name);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    // One API call, so the session's UID is known.
    await expect.poll(() => person.uid, { timeout: 30_000 }).not.toBe('');
    return person;
};

/** The Account app, signed in as the administrator; undefined when it is not served. */
const accountPage = async (browser: Browser): Promise<Page | undefined> => {
    if (admin && !admin.isClosed()) {
        return admin;
    }
    // A context of its own: the Account app signs in by itself.
    const p = await (await browser.newContext()).newPage();
    const served = await p.goto(`${accountURL}/login`).then((r) => !!r?.ok() && !r.url().includes('/urls'), () => false);
    if (!served) {
        await p.context().close();
        return undefined;
    }
    await p.locator('#username').fill(username);
    if (!(await p.locator('#password').isVisible())) {
        await p.keyboard.press('Enter');
    }
    await p.locator('#password').fill(password);
    await p.keyboard.press('Enter');
    await signedIn(p);
    admin = p;
    return p;
};

/** Sets the organization's watermark in Account → Organization, as an administrator would. */
const setOrgWatermark = async (p: Page, want: { enabled: boolean; text?: string; locked?: boolean; owner?: boolean }) => {
    await p.goto(`${accountURL}/u/0/drive/watermark`);
    const section = p.getByTestId('org-watermark');
    await expect(section).toBeVisible({ timeout: 30_000 });
    await expect(section.locator('#vd-wm-org-enabled')).toBeAttached({ timeout: 30_000 });
    const enabled = await section.locator('#vd-wm-org-enabled').isChecked();
    if (!want.enabled) {
        if (enabled) {
            await section.getByText('Watermark shared files').click(); // saves by itself
            await expect(p.getByText('Organization watermark saved').first()).toBeVisible({ timeout: 30_000 });
        }
        return section;
    }
    if (!enabled) {
        await section.getByText('Watermark shared files').click();
    }
    if (want.text !== undefined) {
        await section.getByTestId('watermark-text').fill(want.text);
    }
    for (const [id, on] of [
        ['vd-wm-locked', !!want.locked],
        ['vd-wm-owner', !!want.owner],
    ] as const) {
        if ((await section.locator(`#${id}`).isChecked()) !== on) {
            await section.locator(`label[for="${id}"]`).click();
        }
    }
    await section.getByTestId('org-watermark-save').click();
    await expect(p.getByText('Organization watermark saved').first()).toBeVisible({ timeout: 30_000 });
    return section;
};

/** The overlay on the open preview. */
const overlayOf = (p: Page) => p.locator('[data-testid="file-preview"] .vd-watermark');

/** Opens a file's preview from the current listing. */
const preview = async (p: Page, name: string) => {
    await row(p, name).dblclick();
    await expect(p.getByTestId('file-preview')).toBeVisible({ timeout: 30_000 });
};

const closePreview = async (p: Page) => {
    for (let i = 0; i < 3 && (await p.getByTestId('file-preview').isVisible()); i++) {
        await p.keyboard.press('Escape');
        await p.waitForTimeout(300);
    }
};

/** The member opens the shared folder afresh (a reload, so no policy is kept from before). */
const memberOpensTeamFolder = async (p: Page) => {
    await p.goto('/shared-with-me');
    const item = row(p, teamFolder);
    await expect(item).toBeVisible({ timeout: 60_000 });
    const accept = item.getByTestId('share-accept-button');
    if (await accept.isVisible().catch(() => false)) {
        await accept.click();
        await expect(accept).toBeHidden({ timeout: 30_000 });
    }
    await openFolder(p, teamFolder);
    await expect(row(p, teamText)).toBeVisible({ timeout: 60_000 });
};

const download = async (p: Page, name: string) => {
    await selectItem(p, name);
    const d = await readDownload(p, () => p.getByTestId('toolbar-download').click());
    return readFileSync(d.path);
};

/** The member's IDs of the shared folder. */
const teamLink = async (p: Person) => {
    const { body } = await api(p, 'GET', 'drive/v2/sharedwithme');
    const links = body.Links as { VolumeID: string; ShareID: string; LinkID: string }[];
    expect(links.length).toBeGreaterThan(0);
    return links[links.length - 1]; // oldest first: this run's share is the last
};

const today = () => new Date().toISOString().slice(0, 10);

test('watermark: an administrator turns it on and a member sees their own name', async ({ browser }) => {
    test.skip(!username || !password || !memberName, 'Set E2E_USERNAME, E2E_PASSWORD and E2E_WM_MEMBER.');
    const adminPage = await accountPage(browser);
    test.skip(!adminPage, 'the Account app is not served');

    // The owner makes a folder and shares it with a colleague, as a viewer.
    owner = await signIn(await browser.newContext({ acceptDownloads: true }), username);
    const p = owner.page;
    await p.getByTestId('toolbar-new-folder').click();
    await p.getByTestId('input-new-folder-name').fill(teamFolder);
    await p.getByRole('button', { name: 'Create', exact: true }).click();
    await openFolder(p, teamFolder);
    const [chooser] = await Promise.all([p.waitForEvent('filechooser'), p.getByTestId('toolbar-upload-file').click()]);
    await chooser.setFiles([
        { name: teamText, mimeType: 'text/plain', buffer: Buffer.from(teamTextBody) },
        { name: teamImage, mimeType: 'image/png', buffer: imageBytes },
        { name: teamPdf, mimeType: 'application/pdf', buffer: pdfBytes },
    ]);
    for (const n of [teamText, teamImage, teamPdf]) {
        await expect(row(p, n)).toBeVisible({ timeout: 60_000 });
    }
    await p.goBack();
    await selectItem(p, teamFolder);
    await p.getByTestId('toolbar-share-link').click();
    const dialog = p.getByRole('dialog');
    const input = dialog.getByPlaceholder(/Add people/).first();
    await expect(input).toBeVisible({ timeout: 30_000 });
    await input.fill(`${memberName}@${emailDomain}`);
    await input.press('Enter');
    await dialog.getByRole('button', { name: 'Share', exact: true }).click();
    await expect(dialog.getByTestId('share-members').filter({ hasText: `${memberName}@${emailDomain}` })).toBeVisible({ timeout: 60_000 });
    for (let i = 0; i < 4 && (await p.getByRole('dialog').count()); i++) {
        await p.keyboard.press('Escape');
        await p.waitForTimeout(300);
    }

    // The administrator turns the organization's watermark on: the viewer's address and the date.
    await setOrgWatermark(adminPage!, { enabled: true, text: '{email} · {date}' });

    // The member sees it on the text file's preview, with their own address and today's date.
    member = await signIn(await browser.newContext({ acceptDownloads: true, deviceScaleFactor: 2 }), memberName);
    const m = member.page;
    await memberOpensTeamFolder(m);
    await preview(m, teamText);
    await expect(m.getByText('Do not forward.')).toBeVisible({ timeout: 30_000 });
    await expect(overlayOf(m)).toHaveCount(1, { timeout: 30_000 });
    await expect(overlayOf(m).locator('text').first()).toHaveText(`${memberName}@${emailDomain} · ${today()}`);
    await m.screenshot({ path: 'results/watermark-member-text.png' });
    await closePreview(m);

    // The image is stamped before it is shown.
    await preview(m, teamImage);
    await expect.poll(() => stampedPixels(m), { timeout: 30_000 }).toBeGreaterThan(1000);
    await m.screenshot({ path: 'results/watermark-member-image.png' });
    await closePreview(m);

    // Downloads: the image and the PDF carry it, the text file cannot and is saved as it is.
    const image = await download(m, teamImage);
    expect(image.subarray(0, 8)).toEqual(imageBytes.subarray(0, 8));
    expect(image.equals(imageBytes)).toBe(false);
    const doc = await download(m, teamPdf);
    expect(doc.subarray(0, pdfBytes.length).equals(pdfBytes)).toBe(true);
    expect(doc.toString('latin1')).toContain('/VDWm Do');
    expect((await download(m, teamText)).toString()).toBe(teamTextBody);

    // Every view and download was reported, and accepted.
    await expect
        .poll(() => member!.recorder.find('POST', '/watermark/events').length, { timeout: 15_000 })
        .toBeGreaterThanOrEqual(5);
    expect(member.recorder.find('POST', '/watermark/events').every((e) => e.status === 200)).toBe(true);

    // The owner of the drive is left out by default: they see a labelled sample of what others
    // see (docs/watermark.md, "Owner sample"), which is never printed, not a watermark.
    await p.goto('/');
    await openFolder(p, teamFolder);
    await preview(p, teamText);
    await expect(p.getByText('Do not forward.')).toBeVisible({ timeout: 30_000 });
    await expect(p.getByTestId('watermark-owner-sample')).toBeVisible({ timeout: 15_000 });
    await expect(p.locator('[data-testid="file-preview"] .vd-watermark[data-print="1"]')).toHaveCount(0);
    await closePreview(p);

    // The organization's audit log names the member, the files and whether they were stamped.
    const events = async (type: string) => {
        const { status, body } = await api(owner!, 'GET', `account/organization/events/organization?Page=0&EventTypes[]=${type}`);
        expect(status).toBe(200);
        return (body.Items as { User: string; EventDetail: string }[]).filter((e) => e.User === `${memberName}@${emailDomain}`);
    };
    await expect.poll(async () => (await events('drive.file_view')).length, { timeout: 15_000 }).toBeGreaterThanOrEqual(2);
    const downloads = await events('drive.file_download');
    expect(downloads.length).toBeGreaterThanOrEqual(3);
    expect(downloads.filter((e) => e.EventDetail.includes('watermarked=1')).length).toBeGreaterThanOrEqual(2);
    expect(downloads.filter((e) => !e.EventDetail.includes('watermarked=1')).length).toBeGreaterThanOrEqual(1);
});

test('watermark: a member can neither change it nor reach what is not shared with them', async () => {
    test.skip(!owner || !member, 'needs the organization scenario');
    const team = await teamLink(member!);
    const base = `drive/v2/volumes/${team.VolumeID}/links/${team.LinkID}/watermark`;

    // What the member's client is told: the organization's policy, with their own identity.
    const mine = await api(member!, 'GET', base);
    expect(mine.status).toBe(200);
    expect(mine.body.Watermark.Source).toBe('org');
    expect(mine.body.Watermark.Policy.Enabled).toBe(true);
    expect(mine.body.Watermark.Exempt).toBe(false);
    expect(mine.body.Viewer.Email).toBe(`${memberName}@${emailDomain}`);
    expect(mine.body.Viewer.Time).toBeGreaterThan(0);

    // Only administrators read or change the organization's policy.
    expect((await api(member!, 'GET', 'drive/v2/organization/watermark')).status).toBe(403);
    const put = await api(member!, 'PUT', 'drive/v2/organization/watermark', {
        Policy: { ...mine.body.Watermark.Policy, Enabled: false },
    });
    expect(put.status).toBe(403);
    // A viewer does not manage the share, so cannot turn its watermark off.
    for (const path of [`${base}/settings`, `drive/v2/shares/${team.ShareID}/watermark`]) {
        expect((await api(member!, 'GET', path)).status).not.toBe(200);
        expect((await api(member!, 'PUT', path, { Mode: 'off' })).status).not.toBe(200);
    }
    // Items of the owner's that are not shared with them: no policy, no reports.
    const ownerRoot = (await api(owner!, 'GET', 'drive/v2/shares/my-files')).body;
    const rootLink = `drive/v2/volumes/${ownerRoot.Volume.VolumeID}/links/${ownerRoot.Link.Link.LinkID}/watermark`;
    expect((await api(member!, 'GET', rootLink)).status).toBe(422);
    expect((await api(member!, 'POST', `${rootLink}/events`, { Action: 'view' })).status).toBe(422);
    expect((await api(member!, 'POST', `${base}/events`, { Action: 'copy' })).status).toBe(422);
    // The policy is still on.
    expect((await api(member!, 'GET', base)).body.Watermark.Policy.Enabled).toBe(true);
});

test('watermark: a share turns it off for one folder, unless the organization locks it', async () => {
    test.skip(!owner || !member || !admin, 'needs the organization scenario');
    const p = owner!.page;
    const m = member!.page;

    // The owner picks "No watermark" in the shared folder's settings.
    await p.goto('/');
    await selectItem(p, teamFolder);
    await p.getByTestId('toolbar-share-link').click();
    await p.getByTestId('share-modal-settings').click();
    const section = p.getByTestId('share-modal-settings-watermarkSection');
    await expect(section).toBeVisible({ timeout: 30_000 });
    await expect(section.getByText('Your organization’s watermark').or(section.getByText("Your organization's watermark"))).toBeVisible({
        timeout: 30_000,
    });
    await section.locator('label[for="vd-wm-mode-off"]').click();
    await section.getByTestId('watermark-save').click();
    await expect(p.getByText('Watermark settings saved').first()).toBeVisible({ timeout: 30_000 });
    for (let i = 0; i < 4 && (await p.getByRole('dialog').count()); i++) {
        await p.keyboard.press('Escape');
        await p.waitForTimeout(300);
    }

    // The member no longer sees it in that folder.
    await memberOpensTeamFolder(m);
    await preview(m, teamText);
    await expect(m.getByText('Do not forward.')).toBeVisible({ timeout: 30_000 });
    await expect(overlayOf(m)).toHaveCount(0);
    await closePreview(m);

    // The administrator locks the organization's watermark: it wins over the folder's "off".
    await setOrgWatermark(admin!, { enabled: true, text: '{email} · {date}', locked: true });
    await memberOpensTeamFolder(m);
    await preview(m, teamText);
    await expect(overlayOf(m)).toHaveCount(1, { timeout: 30_000 });
    await expect(overlayOf(m).locator('text').first()).toContainText(`${memberName}@${emailDomain}`);
    await closePreview(m);

    // The folder's settings say so, and the server refuses a change.
    await p.goto('/');
    await selectItem(p, teamFolder);
    await p.getByTestId('toolbar-share-link').click();
    await p.getByTestId('share-modal-settings').click();
    await expect(p.getByTestId('watermark-locked')).toBeVisible({ timeout: 30_000 });
    for (let i = 0; i < 4 && (await p.getByRole('dialog').count()); i++) {
        await p.keyboard.press('Escape');
        await p.waitForTimeout(300);
    }
    const team = await teamLink(member!);
    const refused = await api(owner!, 'PUT', `drive/v2/volumes/${team.VolumeID}/links/${team.LinkID}/watermark/settings`, { Mode: 'off' });
    expect(refused.status).toBe(422);
    expect(refused.body.Code).toBe(2011);
});

test('watermark: turning it off removes it', async () => {
    test.skip(!owner || !member || !admin, 'needs the organization scenario');
    const m = member!.page;
    await setOrgWatermark(admin!, { enabled: false });

    await memberOpensTeamFolder(m);
    await preview(m, teamText);
    await expect(m.getByText('Do not forward.')).toBeVisible({ timeout: 30_000 });
    await expect(overlayOf(m)).toHaveCount(0);
    await closePreview(m);
    await preview(m, teamImage);
    await expect.poll(() => stampedPixels(m), { timeout: 30_000 }).toBe(0);
    await closePreview(m);
    expect((await download(m, teamImage)).equals(imageBytes)).toBe(true);
    expect((await download(m, teamPdf)).equals(pdfBytes)).toBe(true);

    const team = await teamLink(member!);
    const wm = await api(member!, 'GET', `drive/v2/volumes/${team.VolumeID}/links/${team.LinkID}/watermark`);
    expect(wm.body.Watermark.Policy.Enabled).toBe(false);
});

test.afterAll(async () => {
    try {
        if (admin && !admin.isClosed()) {
            await setOrgWatermark(admin, { enabled: false });
        }
    } catch (error) {
        console.warn(`watermark flow: could not turn the organization watermark off: ${String(error)}`);
    }
    try {
        if (owner && !owner.page.isClosed()) {
            await deleteForever(owner.page, [teamFolder]);
        }
    } catch (error) {
        console.warn(`watermark flow: could not delete ${teamFolder}: ${String(error)}`);
    }
    await owner?.context.close();
    await member?.context.close();
    await admin?.context().close();
});
