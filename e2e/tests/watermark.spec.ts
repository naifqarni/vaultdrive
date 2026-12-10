/**
 * Watermarks (docs/watermark.md, web/scripts/watermark.mjs), end to end:
 *  - the owner shares a folder with a public link and sets a custom watermark for it in the
 *    sharing settings;
 *  - the owner's own preview has none (owners are left out by default);
 *  - a visitor of the public link sees the image stamped and the text file overlaid, with
 *    "Anonymous" in the text, and downloads a stamped image and a stamped PDF;
 *  - every view and download is reported to the server.
 *
 * Independent of the other specs: it signs in by itself and deletes its folder at the end.
 * Screenshots: results/watermark-*.png.
 */
import { type BrowserContext, type Page, expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { deflateSync } from 'node:zlib';

import { ApiRecorder, handleOnboarding, openFolder, readDownload, row, selectItem } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';

const run = Date.now().toString(36);
const folderName = `e2e-watermark-${run}`;
const imageName = `photo-${run}.png`;
const textName = `notes-${run}.txt`;
const pdfName = `report-${run}.pdf`;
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
const recorder = new ApiRecorder();

test.beforeAll(async ({ browser }) => {
    context = await browser.newContext({ deviceScaleFactor: 2, viewport: { width: 1280, height: 860 }, acceptDownloads: true });
    page = await context.newPage();
    recorder.watch(page);
    await handleOnboarding(page);
});

test.afterAll(async () => {
    try {
        if (page && !page.isClosed()) {
            await page.goto('/');
            await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
            const item = row(page, folderName);
            if (await item.isVisible({ timeout: 15_000 }).catch(() => false)) {
                await item.click();
                await page.getByTestId('toolbar-trash').click();
                await expect(item).toBeHidden();
                await page.getByRole('link', { name: 'Deleted files' }).click();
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
    await openFolder(page, folderName);
    const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.getByTestId('toolbar-upload-file').click()]);
    await chooser.setFiles([
        { name: imageName, mimeType: 'image/png', buffer: imageBytes },
        { name: textName, mimeType: 'text/plain', buffer: Buffer.from('Meeting notes\nNothing to see here.\n') },
        { name: pdfName, mimeType: 'application/pdf', buffer: pdfBytes },
    ]);
    for (const n of [imageName, textName, pdfName]) {
        await expect(row(page, n)).toBeVisible({ timeout: 60_000 });
    }
    await page.goBack();
    await selectItem(page, folderName);
    await page.getByTestId('toolbar-share-link').click();
    const section = page.getByTestId('share-modal-shareWithAnyoneSection');
    await expect(section).toBeVisible();
    await section.locator('label:has(input[type="checkbox"])').first().click();
    await expect(section.getByRole('checkbox')).toBeChecked({ timeout: 60_000 });
    const link = page.getByTestId('share-anyone-url');
    await expect(link).toHaveValue(/\/urls\/[^#]+#.+/);
    publicUrl = await link.inputValue();
});

test('watermark: set a custom watermark in the sharing settings', async () => {
    await page.getByTestId('share-modal-settings').click();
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

test('watermark: the owner sees no watermark', async () => {
    await page.goto('/');
    await openFolder(page, folderName);
    await row(page, imageName).dblclick();
    await expect(page.getByTestId('file-preview')).toBeVisible({ timeout: 30_000 });
    await expect(page.locator('[data-testid="file-preview"] img').first()).toBeVisible({ timeout: 30_000 });
    expect(await stampedPixels(page)).toBe(0);
    await expect(page.locator('.vd-watermark')).toHaveCount(0);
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
        const events = watermarkCalls(guestRecorder, 'POST', '/watermark/events');
        expect(events.length).toBeGreaterThanOrEqual(4);
        expect(events.every((e) => e.status === 200)).toBe(true);
    } finally {
        await guestRecorder.attach(test.info());
        await guestContext.close();
    }
});

// The organization's watermark, in Proton's Account app (served for account.* hosts when it is
// built, E2E_BUILD_ACCOUNT=1). Sets up multi-user support for the test account if needed.
const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;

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
        await admin.waitForURL(/\/u\/\d|\/apps/, { timeout: 60_000 });

        await admin.goto(`${accountURL}/u/0/drive/multi-user-support`);
        const enable = admin.getByRole('button', { name: 'Enable multi-user support' });
        // Once the organization is set up, this page sends the admin on to the users page.
        await expect(enable.or(admin.getByRole('button', { name: 'Add user', exact: true })).first()).toBeVisible({ timeout: 30_000 });
        if (await enable.isVisible()) {
            await enable.click();
            const prompt = admin.getByRole('dialog').filter({ hasText: 'confirm it’s really you' });
            const button = prompt.getByRole('button', { name: 'Authenticate' });
            if (await button.waitFor({ timeout: 6000 }).then(() => true, () => false)) {
                await prompt.getByPlaceholder('Password').fill(password);
                await button.click();
            }
            await admin.locator('#organization-name').fill(`Watermark Org ${run}`);
            await admin.getByRole('dialog').getByRole('button', { name: 'Submit' }).click();
            await expect(admin.getByText('Organization activated')).toBeVisible({ timeout: 30_000 });
        }
        await admin.goto(`${accountURL}/u/0/drive/organization-keys#vd-watermark`);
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

        // The Activity monitor lists the views.
        await admin.goto(`${accountURL}/u/0/drive/activity-monitor`);
        await admin.getByRole('tab', { name: 'Organization' }).click();
        await expect(admin.getByText('File viewed').first()).toBeVisible({ timeout: 30_000 });
        await admin.screenshot({ path: 'results/watermark-activity-monitor.png' });

    } finally {
        // Back off, so reruns start from no organization watermark.
        try {
            await admin.goto(`${accountURL}/u/0/drive/organization-keys#vd-watermark`);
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
