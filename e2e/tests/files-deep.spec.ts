/**
 * Deeper file flows through Proton's Drive web client: versions (upload conflicts, version
 * history, download/restore/delete of an old version), a multi-block file, a folder upload,
 * copy, previews and thumbnails, the details dialog, unusual names, an empty file and a
 * folder downloaded as a zip.
 *
 * Each test is one flow; they share one signed-in page and build on each other (serial).
 * Every flow also fails on an API answer of 500 or more, and the run fails at the end when the
 * browser logged an error that came from an API call.
 */
import { type BrowserContext, type Page, expect, test } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import { createHash, randomBytes } from 'node:crypto';
import { mkdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { deflateSync } from 'node:zlib';

import { ApiRecorder, deleteForever, handleOnboarding, openFolder, readDownload, row, selectItem, selectOnly } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';

const run = Date.now().toString(36);
const folderName = `e2e-deep-${run}`;
const work = path.join(tmpdir(), `e2e-deep-${run}`);

const docName = `notes-${run}.txt`;
const v1 = `version one ${run}\n`;
const v2 = `version two, a bit longer ${run}\n`;
const v3 = `third version ${run}\n`;

test.describe.configure({ mode: 'serial' });
// Full Chromium in its headless mode for this spec: Playwright's headless shell, which the other
// specs use, has no PDF viewer, so Drive offers no PDF preview there. (Full Chromium is not used
// everywhere: with several windows open, a dialog sometimes stayed on screen after closing.)
// Only for the default Chromium: Firefox, WebKit and Edge (E2E_BROWSER) have PDF viewers.
if (!process.env.E2E_CHROMIUM_PATH && (process.env.E2E_BROWSER || 'chromium') === 'chromium') {
    test.use({ channel: 'chromium' });
}

let context: BrowserContext;
let page: Page;
let folderUrl = '';
const recorder = new ApiRecorder();
const serverErrors: string[] = [];
const consoleErrors: string[] = [];

// The file name a browser saves a download under, which is its own choice, not the client's:
// Firefox collapses each run of spaces into one (its download name sanitizing), and the WebKit
// that Playwright runs on Linux writes spaces as underscores.
const savedAs = (name: string) =>
    ({ firefox: name.replace(/\s+/g, ' '), webkit: name.replace(/ /g, '_') })[process.env.E2E_BROWSER || ''] ?? name;

const sha256 = (data: Buffer) => createHash('sha256').update(data).digest('hex');
const sha1 = (data: Buffer) => createHash('sha1').update(data).digest('hex');

/** A small valid RGB PNG with a colour gradient, so the client can make a thumbnail of it. */
const makePng = (width: number, height: number) => {
    const crcTable = Array.from({ length: 256 }, (_, n) => {
        let c = n;
        for (let k = 0; k < 8; k++) {
            c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
        }
        return c >>> 0;
    });
    const crc = (buf: Buffer) => {
        let c = 0xffffffff;
        for (const b of buf) {
            c = crcTable[(c ^ b) & 0xff] ^ (c >>> 8);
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
    ihdr.writeUInt32BE(width, 0);
    ihdr.writeUInt32BE(height, 4);
    ihdr[8] = 8; // bit depth
    ihdr[9] = 2; // RGB
    const raw = Buffer.alloc((width * 3 + 1) * height);
    for (let y = 0; y < height; y++) {
        const o = y * (width * 3 + 1);
        for (let x = 0; x < width; x++) {
            raw[o + 1 + x * 3] = (x * 255) / width;
            raw[o + 2 + x * 3] = (y * 255) / height;
            raw[o + 3 + x * 3] = 128;
        }
    }
    return Buffer.concat([
        Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
        chunk('IHDR', ihdr),
        chunk('IDAT', deflateSync(raw)),
        chunk('IEND', Buffer.alloc(0)),
    ]);
};

/** A one-page PDF with a line of text. */
const makePdf = (text: string) => {
    const objects = [
        '<< /Type /Catalog /Pages 2 0 R >>',
        '<< /Type /Pages /Kids [3 0 R] /Count 1 >>',
        '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 200] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>',
        null,
        '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>',
    ];
    const stream = `BT /F1 18 Tf 20 100 Td (${text}) Tj ET`;
    objects[3] = `<< /Length ${stream.length} >>\nstream\n${stream}\nendstream`;
    let out = '%PDF-1.4\n';
    const offsets: number[] = [];
    objects.forEach((body, i) => {
        offsets.push(out.length);
        out += `${i + 1} 0 obj\n${body}\nendobj\n`;
    });
    const xref = out.length;
    out += `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n`;
    for (const o of offsets) {
        out += `${String(o).padStart(10, '0')} 00000 n \n`;
    }
    out += `trailer\n<< /Size ${objects.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`;
    return Buffer.from(out, 'latin1');
};

/** Writes a file into the run's temporary folder (Playwright passes large files by path). */
const tempFile = (name: string, data: Buffer) => {
    mkdirSync(work, { recursive: true });
    const p = path.join(work, name);
    writeFileSync(p, data);
    return p;
};

/** Opens the toolbar's file chooser and hands it the files. */
const openChooser = async (kind: 'file' | 'folder') => {
    // With an item selected the toolbar shows that item's actions; the sidebar's New menu
    // always offers uploads.
    const [chooser] = await Promise.all([
        page.waitForEvent('filechooser'),
        (async () => {
            await page.getByRole('button', { name: 'New', exact: true }).click();
            await page.getByTestId(`dropdown-upload-${kind}`).click();
        })(),
    ]);
    return chooser;
};
const chooseFiles = async (files: Parameters<import('@playwright/test').FileChooser['setFiles']>[0]) => {
    await (await openChooser('file')).setFiles(files);
};

/** Answers the "Duplicate found" dialog with a strategy: replace (a new version), rename (keep both) or skip. */
const resolveConflict = async (strategy: 'replace' | 'rename' | 'skip', applyAll = false) => {
    const dialog = page.getByRole('dialog').filter({ hasText: 'Duplicate found' });
    await expect(dialog).toBeVisible({ timeout: 30_000 });
    const label = { replace: 'replace-existing', rename: 'keep-both', skip: 'skip-upload' }[strategy];
    await dialog.getByTestId(label).click();
    await expect(dialog.getByTestId(`strategy-${strategy}`)).toBeChecked();
    if (applyAll) {
        await dialog.getByText(/^Apply to all duplicated/).click();
    }
    await dialog.getByRole('button', { name: 'Continue', exact: true }).click();
    await expect(dialog).toBeHidden();
};

/** Waits until the transfer manager shows no upload still running, and none failed. */
const waitForUploads = async () => {
    const rows = page.getByTestId('transfer-item-row');
    const running = async () => {
        const out: string[] = [];
        for (const r of await rows.all()) {
            const status = (await r.getByTestId('transfer-row:status').textContent().catch(() => '')) || '';
            if (/Uploading|Encrypting|Preparing|Waiting|Paused/.test(status)) {
                out.push(`${await r.getByTestId('transfer-row:name').textContent().catch(() => '?')}: ${status}`);
            }
        }
        return out;
    };
    await expect.poll(running, { timeout: 180_000 }).toEqual([]);
    expect((await page.getByTestId('transfer-row:status').allTextContents()).filter((s) => /Failed/.test(s))).toEqual([]);
};

/** Exact-name row (row() matches substrings, and "a.txt" is a substring of "a (1).txt"). */
const exactRow = (name: string) =>
    page.getByTestId('drive-explorer-row').filter({ has: page.getByText(name, { exact: true }) });

const downloadSelected = async (name: string) => {
    await selectOnly(exactRow(name).first());
    return readDownload(page, () => page.getByTestId('toolbar-download').click());
};

const openContextMenu = async (name: string) => {
    await exactRow(name).first().click({ button: 'right' });
};

/** Closes a modal with its own close button (Escape does not reach it once focus left it). */
const closeDialog = async (dialog: import('@playwright/test').Locator) => {
    await dialog.getByRole('button', { name: /^Close/ }).first().click();
    await expect(dialog).toBeHidden();
};

const openRevisions = async (name: string) => {
    await openContextMenu(name);
    await page.getByTestId('context-menu-revisions').click();
    const dialog = page.getByRole('dialog').filter({ has: page.getByTestId('current-revision') });
    await expect(dialog).toBeVisible();
    return dialog;
};

test.beforeAll(async ({ browser }) => {
    context = await browser.newContext();
    page = await context.newPage();
    recorder.watch(page);
    page.on('response', (r) => {
        const u = new URL(r.url());
        if (/^\/(api|storage)\//.test(u.pathname) && r.status() >= 400) {
            serverErrors.push(`${r.request().method()} ${u.pathname} -> ${r.status()}`);
        }
    });
    page.on('console', (m) => {
        if (m.type() === 'error') {
            consoleErrors.push(`${m.text().slice(0, 300)} @ ${m.location().url}`);
        }
    });
    await handleOnboarding(page);
    // Empty files make the client ask first; this suite wants them uploaded.
    const emptyPrompt = page.getByRole('dialog').filter({ hasText: 'Upload empty file?' });
    await page.addLocatorHandler(emptyPrompt, async () => {
        await emptyPrompt.getByRole('button', { name: 'Upload anyway' }).click();
    });
});

test.afterAll(async () => {
    test.setTimeout(180_000);
    if (page && process.env.E2E_KEEP !== '1') {
        await deleteForever(page, [folderName]).catch((e) => console.warn(`cleanup of ${folderName} failed: ${e}`));
    }
    if (serverErrors.length) {
        console.log(`files-deep: API answers >= 400:\n  ${[...new Set(serverErrors)].join('\n  ')}`);
    }
    if (consoleErrors.length) {
        console.log(`files-deep: browser console errors:\n  ${[...new Set(consoleErrors)].slice(0, 40).join('\n  ')}`);
    }
    await context?.close();
});

let errorsBefore = 0;
test.beforeEach(() => {
    recorder.reset();
    errorsBefore = serverErrors.length;
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
    // A 5xx is always a server bug.
    const fatal = serverErrors.slice(errorsBefore).filter((e) => /-> 5\d\d$/.test(e));
    expect(fatal, 'server answered 5xx').toEqual([]);
});

test('log in', async () => {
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
    folderUrl = page.url();
});

test('upload a new version (replace)', async () => {
    await chooseFiles({ name: docName, mimeType: 'text/plain', buffer: Buffer.from(v1) });
    await expect(exactRow(docName)).toBeVisible({ timeout: 60_000 });
    await waitForUploads();

    await chooseFiles({ name: docName, mimeType: 'text/plain', buffer: Buffer.from(v2) });
    await resolveConflict('replace');
    await waitForUploads();
    await expect(exactRow(docName)).toHaveCount(1);

    await page.reload();
    await expect(exactRow(docName)).toHaveCount(1);
    const dl = await downloadSelected(docName);
    expect(readFileSync(dl.path, 'utf8')).toBe(v2);
});

test('upload a duplicate as a copy (keep both)', async () => {
    await chooseFiles({ name: docName, mimeType: 'text/plain', buffer: Buffer.from(v3) });
    await resolveConflict('rename');
    const copyName = `notes-${run} (1).txt`;
    await expect(exactRow(copyName)).toBeVisible({ timeout: 60_000 });
    await waitForUploads();
    const dl = await downloadSelected(copyName);
    expect(readFileSync(dl.path, 'utf8')).toBe(v3);
    // The original is untouched.
    const orig = await downloadSelected(docName);
    expect(readFileSync(orig.path, 'utf8')).toBe(v2);
});

test('skip a duplicate upload', async () => {
    await chooseFiles({ name: docName, mimeType: 'text/plain', buffer: Buffer.from('skipped\n') });
    await resolveConflict('skip');
    await page.waitForTimeout(2_000);
    await page.reload();
    await expect(exactRow(docName)).toHaveCount(1);
    const dl = await downloadSelected(docName);
    expect(readFileSync(dl.path, 'utf8')).toBe(v2);
});

test('version history lists both versions', async () => {
    const dialog = await openRevisions(docName);
    await expect(dialog.getByTestId('current-revision').locator('li')).toHaveCount(1);
    await expect(dialog.getByTestId('previous-revisions').locator('li.revision-list-item')).toHaveCount(1);
    await closeDialog(dialog);
});

test('download an old version', async () => {
    const dialog = await openRevisions(docName);
    await dialog.getByTestId('previous-revisions').getByRole('button', { name: 'More options' }).first().click();
    const dl = await readDownload(page, () => page.getByTestId('context-menu-download').click());
    expect(readFileSync(dl.path, 'utf8')).toBe(v1);
    await closeDialog(dialog);
});

test('restore an old version', async () => {
    const dialog = await openRevisions(docName);
    await dialog.getByTestId('previous-revisions').getByRole('button', { name: 'More options' }).first().click();
    await page.getByTestId('context-menu-revision-restore').click();
    const confirm = page.getByRole('dialog').filter({ hasText: 'Restore this version' });
    await confirm.getByRole('button', { name: 'Restore', exact: true }).click();
    await expect(page.getByText('Version is restored')).toBeVisible();
    await closeDialog(dialog);

    // The restored version is the current one after a reload (it came from the server), and
    // the one it replaced took its place in the history (a restore swaps them, as Proton does).
    await page.reload();
    const dl = await downloadSelected(docName);
    expect(readFileSync(dl.path, 'utf8')).toBe(v1);
    const again = await openRevisions(docName);
    const previous = again.getByTestId('previous-revisions').locator('li.revision-list-item');
    await expect(previous).toHaveCount(1);
    await previous.first().getByRole('button', { name: 'More options' }).click();
    const old = await readDownload(page, () => page.getByTestId('context-menu-download').click());
    expect(readFileSync(old.path, 'utf8')).toBe(v2);
    await closeDialog(again);
});

test('delete an old version', async () => {
    const dialog = await openRevisions(docName);
    const previous = dialog.getByTestId('previous-revisions').locator('li.revision-list-item');
    const before = await previous.count();
    expect(before).toBeGreaterThan(0);
    await previous.first().getByRole('button', { name: 'More options' }).click();
    await page.getByTestId('context-menu-revision-delete').click();
    const confirm = page.getByRole('dialog').filter({ hasText: 'Delete this version' });
    await confirm.getByRole('button', { name: 'Delete permanently', exact: true }).click();
    await expect(page.getByText('Version is deleted')).toBeVisible();
    await expect(previous).toHaveCount(before - 1);
    await closeDialog(dialog);
    // After a reload: the current version is intact and the history is one shorter.
    await page.reload();
    const dl = await downloadSelected(docName);
    expect(readFileSync(dl.path, 'utf8')).toBe(v1);
    const reopened = await openRevisions(docName);
    await expect(reopened.getByTestId('previous-revisions').locator('li.revision-list-item')).toHaveCount(before - 1);
    await closeDialog(reopened);
});

test('preview and details of an old version', async () => {
    // Make another version so there is an old one again.
    await chooseFiles({ name: docName, mimeType: 'text/plain', buffer: Buffer.from(v3) });
    await resolveConflict('replace');
    await waitForUploads();
    const dialog = await openRevisions(docName);
    const previous = dialog.getByTestId('previous-revisions').locator('li.revision-list-item');
    await expect(previous).toHaveCount(1);

    await previous.first().getByRole('button', { name: 'More options' }).click();
    await page.getByTestId('context-menu-preview').click();
    const preview = page.getByTestId('file-preview');
    await expect(preview).toBeVisible();
    await expect(preview).toContainText(v1.trim(), { timeout: 60_000 });
    await preview.getByTestId('preview:button:close').click();
    await expect(preview).toBeHidden();

    await previous.first().getByRole('button', { name: 'More options' }).click();
    await page.getByTestId('context-menu-details').click();
    const details = page.getByRole('dialog').filter({ hasText: 'Advanced details' });
    await expect(details).toBeVisible();
    await details.getByTestId('drive:advanced-details').click();
    await expect(details.getByTestId('drive:file-digest')).toContainText(sha1(Buffer.from(v1)), { timeout: 30_000 });
    await closeDialog(details);
    await closeDialog(dialog);
});

test('versions survive trash and restore', async () => {
    await selectOnly(exactRow(docName));
    await page.getByTestId('toolbar-trash').click();
    await expect(exactRow(docName)).toHaveCount(0);
    await page.goto('/trash');
    await selectOnly(exactRow(docName));
    await page.getByTestId('toolbar-restore').click();
    await expect(exactRow(docName)).toHaveCount(0);
    await page.goto(folderUrl);
    const dl = await downloadSelected(docName);
    expect(readFileSync(dl.path, 'utf8')).toBe(v3);
    const dialog = await openRevisions(docName);
    await expect(dialog.getByTestId('previous-revisions').locator('li.revision-list-item')).toHaveCount(1);
    await closeDialog(dialog);
});

test('details dialog', async () => {
    await page.reload();
    await selectOnly(exactRow(docName));
    await page.getByTestId('toolbar-details').click();
    // On a wide window Details opens the panel beside the list (web/ledger/drive/VdDetailsPanel.tsx);
    // its "All details" opens Proton's dialog.
    const panel = page.getByTestId('vd-details-panel');
    await expect(panel.getByText(docName, { exact: true })).toBeVisible();
    await panel.getByTestId('vd-details-panel:all-details').click();
    const dialog = page.getByRole('dialog').filter({ hasText: 'Advanced details' });
    await expect(dialog).toBeVisible();
    await expect(dialog.getByText(docName, { exact: true })).toBeVisible();
    await expect(dialog.getByText('Uploaded', { exact: true })).toBeVisible();
    await expect(dialog.getByTestId('drive:signature-alert').first()).toContainText('Digital signature verified');
    await dialog.getByTestId('drive:advanced-details').click();
    await expect(dialog.getByTestId('drive:file-digest')).toContainText(sha1(Buffer.from(v3)), { timeout: 30_000 });
    await expect(dialog).toContainText(`Original size in bytes${Buffer.byteLength(v3)}`);
    await closeDialog(dialog);
});

test('large multi-block file', async () => {
    test.setTimeout(600_000);
    const size = 22 * 1024 * 1024 + 12345; // 6 blocks of 4 MiB, the last one partial
    const data = randomBytes(size);
    const name = `big-${run}.bin`;
    const p = tempFile(name, data);
    await chooseFiles(p);
    await expect(exactRow(name)).toBeVisible({ timeout: 120_000 });
    await waitForUploads();
    await page.reload();
    const dl = await downloadSelected(name);
    expect(statSync(dl.path).size).toBe(size);
    expect(sha256(readFileSync(dl.path))).toBe(sha256(data));

    // A second multi-block version of a different size; the old one stays downloadable.
    const data2 = randomBytes(9 * 1024 * 1024 + 7);
    await chooseFiles({ name, mimeType: 'application/octet-stream', buffer: data2 });
    await resolveConflict('replace');
    await waitForUploads();
    await page.reload();
    const cur = await downloadSelected(name);
    expect(sha256(readFileSync(cur.path))).toBe(sha256(data2));
    const dialog = await openRevisions(name);
    await dialog.getByTestId('previous-revisions').getByRole('button', { name: 'More options' }).first().click();
    const old = await readDownload(page, () => page.getByTestId('context-menu-download').click());
    expect(sha256(readFileSync(old.path))).toBe(sha256(data));
    await closeDialog(dialog);
});

test('empty file', async () => {
    const name = `empty-${run}.txt`;
    await chooseFiles({ name, mimeType: 'text/plain', buffer: Buffer.alloc(0) });
    await expect(exactRow(name)).toBeVisible({ timeout: 60_000 });
    await waitForUploads();
    await page.reload();
    const dl = await downloadSelected(name);
    expect(dl.name).toBe(name);
    expect(statSync(dl.path).size).toBe(0);
});

test('unicode, Arabic and emoji names', async () => {
    const names = [`تقرير الميزانية ${run}.txt`, `photo 📷 ${run} – é ü ñ.txt`, `  spaced   name ${run}.txt`.trim()];
    const files = names.map((name, i) => ({ name, mimeType: 'text/plain', buffer: Buffer.from(`unicode ${i} ${run} مرحبا 🎉\n`) }));
    await chooseFiles(files);
    for (const name of names) {
        await expect(exactRow(name)).toBeVisible({ timeout: 60_000 });
    }
    await waitForUploads();
    await page.reload();
    for (const [i, name] of names.entries()) {
        const dl = await downloadSelected(name);
        // Chromium (headless) names a download from the service worker "download" when the
        // name is not ASCII, though the client sends RFC 6266 filename*; compare ASCII names.
        // (The name in the list above is exact; this is what the browser saves it as.)
        if (/^[\x20-\x7e]*$/.test(name)) {
            expect(dl.name).toBe(savedAs(name));
        }
        expect(readFileSync(dl.path, 'utf8')).toBe(files[i].buffer.toString('utf8'));
    }
    // Rename to another Arabic name and back through a reload.
    const renamed = `ملف معاد تسميته ${run} 🚀.txt`;
    await selectOnly(exactRow(names[0]));
    await page.getByTestId('toolbar-rename').click();
    await page.getByTestId('input-rename').fill(renamed);
    await page.getByRole('dialog').getByRole('button', { name: 'Rename', exact: true }).click();
    await expect(exactRow(renamed)).toBeVisible();
    await page.reload();
    await expect(exactRow(renamed)).toBeVisible();
    await expect(exactRow(names[0])).toHaveCount(0);
});

const imageName = `picture-${run}.png`;
const png = makePng(320, 240);

test('image thumbnail and preview', async () => {
    await chooseFiles({ name: imageName, mimeType: 'image/png', buffer: png });
    await expect(exactRow(imageName)).toBeVisible({ timeout: 60_000 });
    await waitForUploads();
    // The client uploads a thumbnail with the file; after a reload it comes from the server.
    await page.reload();
    await expect(exactRow(imageName).locator('img[src^="blob:"]')).toBeVisible({ timeout: 60_000 });

    await exactRow(imageName).dblclick();
    const preview = page.getByTestId('file-preview');
    await expect(preview).toBeVisible();
    await expect(preview.getByTestId('preview:file-name')).toContainText(imageName);
    await expect(preview.locator('img[src^="blob:"]').first()).toBeVisible({ timeout: 60_000 });
    await preview.getByTestId('preview:button:close').click();
    await expect(preview).toBeHidden();
});

test('text and PDF preview', async () => {
    const textName = `readme-${run}.txt`;
    const textBody = `Hello preview ${run}\nsecond line\n`;
    const pdfName = `document-${run}.pdf`;
    await chooseFiles([
        { name: textName, mimeType: 'text/plain', buffer: Buffer.from(textBody) },
        { name: pdfName, mimeType: 'application/pdf', buffer: makePdf(`PDF ${run}`) },
    ]);
    await expect(exactRow(textName)).toBeVisible({ timeout: 60_000 });
    await expect(exactRow(pdfName)).toBeVisible({ timeout: 60_000 });
    await waitForUploads();

    await exactRow(textName).dblclick();
    const preview = page.getByTestId('file-preview');
    await expect(preview).toBeVisible();
    await expect(preview).toContainText(`Hello preview ${run}`, { timeout: 60_000 });
    await preview.getByTestId('preview:button:close').click();
    await expect(preview).toBeHidden();

    await exactRow(pdfName).dblclick();
    await expect(preview).toBeVisible();
    await expect(preview.getByTestId('preview:file-name')).toContainText(pdfName);
    // The PDF renders in a frame or an object where the browser has a PDF viewer. Where it has
    // none (Firefox and WebKit under Playwright, phones) the preview says so and offers Download
    // (web/scripts/layout-fixes.mjs, canShowPdfInline); never the "not supported" screen.
    const inline = preview.locator('iframe, object, embed, canvas');
    const fallback = preview.getByTestId('file-preview:unsupported-preview-text');
    await expect(inline.or(fallback).first()).toBeVisible({ timeout: 60_000 });
    if (await fallback.isVisible()) {
        await expect(fallback).toHaveText('Preview not available on this device');
        await expect(fallback.locator('..').getByRole('button', { name: 'Download', exact: true })).toBeVisible();
    }
    await preview.getByTestId('preview:button:close').click();
    await expect(preview).toBeHidden();
});

const treeName = `tree-${run}`;
const treeFiles: Record<string, Buffer> = {
    'top.txt': Buffer.from(`top ${run}\n`),
    'sub-a/a1.txt': Buffer.from(`a1 ${run}\n`),
    'sub-a/deeper/d1.bin': randomBytes(5000),
    'sub-b/b1.txt': Buffer.from(`b1 ${run}\n`),
    'sub-b/empty.txt': Buffer.alloc(0),
};

test('folder upload with nested subfolders', async () => {
    const root = path.join(work, treeName);
    for (const [rel, data] of Object.entries(treeFiles)) {
        mkdirSync(path.dirname(path.join(root, rel)), { recursive: true });
        writeFileSync(path.join(root, rel), data);
    }
    await (await openChooser('folder')).setFiles(root);
    await expect(exactRow(treeName)).toBeVisible({ timeout: 60_000 });
    await waitForUploads();

    await page.reload();
    await openFolder(page, treeName);
    for (const n of ['top.txt', 'sub-a', 'sub-b']) {
        await expect(exactRow(n)).toBeVisible();
    }
    await openFolder(page, 'sub-a');
    await expect(exactRow('a1.txt')).toBeVisible();
    await openFolder(page, 'deeper');
    const dl = await downloadSelected('d1.bin');
    expect(sha256(readFileSync(dl.path))).toBe(sha256(treeFiles['sub-a/deeper/d1.bin']));
    await page.goto(folderUrl);
});

test('download a folder as zip', async () => {
    await page.goto(folderUrl);
    const dl = await downloadSelected(treeName);
    expect(dl.name).toMatch(/\.zip$/);
    const listing = execFileSync('unzip', ['-Z1', dl.path], { encoding: 'utf8' }).split('\n').filter(Boolean);
    for (const [rel, data] of Object.entries(treeFiles)) {
        const entry = listing.find((e) => e.endsWith(rel));
        expect(entry, `${rel} in zip (${listing.join(', ')})`).toBeTruthy();
        const content = execFileSync('unzip', ['-p', dl.path, entry!]);
        expect(sha256(content), rel).toBe(sha256(data));
    }
});

test('copy a file and a folder', async () => {
    await page.goto(folderUrl);
    const target = `copies-${run}`;
    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(target);
    await page.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(exactRow(target)).toBeVisible();

    const copyInto = async (name: string) => {
        await selectOnly(exactRow(name));
        await page.getByTestId('toolbar-copy').click();
        const dialog = page.getByRole('dialog').filter({ hasText: 'Select a folder to make the copy in' });
        const destination = dialog.getByTestId('directorytree-item-name').filter({ hasText: target });
        // The tree starts collapsed: open My files, then this run's folder.
        for (const parent of ['My files', folderName]) {
            const toggle = dialog.getByRole('button', { name: `Toggle subfolders of ${parent}`, exact: true });
            await expect(toggle).toBeVisible();
            if ((await toggle.getAttribute('aria-expanded')) === 'false') {
                await toggle.click();
            }
        }
        // The tree can still be loading when the folder first shows, and a click then does not
        // select it: click again until the button turns on.
        const make = dialog.getByRole('button', { name: 'Make a copy', exact: true });
        await expect(async () => {
            await destination.click();
            await expect(make).toBeEnabled({ timeout: 2_000 });
        }).toPass({ timeout: 30_000 });
        await make.click();
        await expect(dialog).toBeHidden({ timeout: 60_000 });
    };
    await copyInto(docName);
    await copyInto(treeName);

    // The originals stay.
    await expect(exactRow(docName)).toBeVisible();
    await expect(exactRow(treeName)).toBeVisible();
    await openFolder(page, target);
    await expect(exactRow(docName)).toBeVisible({ timeout: 30_000 });
    await expect(exactRow(treeName)).toBeVisible();
    const dl = await downloadSelected(docName);
    expect(readFileSync(dl.path, 'utf8')).toBe(v3);
    await openFolder(page, treeName);
    await openFolder(page, 'sub-b');
    const b1 = await downloadSelected('b1.txt');
    expect(readFileSync(b1.path)).toEqual(treeFiles['sub-b/b1.txt']);
    await page.goto(folderUrl);
});

test('copy keeps the image thumbnail', async () => {
    await page.goto(folderUrl);
    const target = `copies-${run}`;
    await selectOnly(exactRow(imageName));
    await page.getByTestId('toolbar-copy').click();
    const dialog = page.getByRole('dialog').filter({ hasText: 'Select a folder to make the copy in' });
    for (const parent of ['My files', folderName]) {
        const toggle = dialog.getByRole('button', { name: `Toggle subfolders of ${parent}`, exact: true });
        await expect(toggle).toBeVisible();
        if ((await toggle.getAttribute('aria-expanded')) === 'false') {
            await toggle.click();
        }
    }
    await dialog.getByTestId('directorytree-item-name').filter({ hasText: target }).click();
    await dialog.getByRole('button', { name: 'Make a copy', exact: true }).click();
    await expect(dialog).toBeHidden({ timeout: 60_000 });
    await openFolder(page, target);
    await page.reload();
    await expect(exactRow(imageName).locator('img[src^="blob:"]')).toBeVisible({ timeout: 60_000 });
    const dl = await downloadSelected(imageName);
    expect(sha256(readFileSync(dl.path))).toBe(sha256(png));
    await page.goto(folderUrl);
});

test('download several files as one zip', async () => {
    await page.goto(folderUrl);
    const names = [docName, `notes-${run} (1).txt`, imageName];
    for (const n of names) {
        await exactRow(n).locator('label:has(input[type="checkbox"])').first().click();
    }
    await expect(page.getByText(`${names.length} selected`)).toBeVisible();
    const dl = await readDownload(page, () => page.getByTestId('toolbar-download').click());
    expect(dl.name).toMatch(/\.zip$/);
    const listing = execFileSync('unzip', ['-Z1', dl.path], { encoding: 'utf8' }).split('\n').filter(Boolean);
    expect(listing.sort()).toEqual([...names].sort());
    expect(execFileSync('unzip', ['-p', dl.path, docName]).toString()).toBe(v3);
    expect(sha256(execFileSync('unzip', ['-p', dl.path, imageName]))).toBe(sha256(png));
});

test('upload a folder over an existing one (merge)', async () => {
    // One folder with one file that conflicts: with conflicts in several subfolders at once
    // the client (pinned commit) sometimes leaves a file "Waiting" with no dialog, a race in
    // its ConflictManager, unrelated to the server.
    test.setTimeout(240_000);
    await page.goto(folderUrl);
    const mergeName = `merge-${run}`;
    const root = path.join(work, mergeName);
    mkdirSync(root, { recursive: true });
    writeFileSync(path.join(root, 'keep.txt'), `keep v1 ${run}\n`);
    await (await openChooser('folder')).setFiles(root);
    await expect(exactRow(mergeName)).toBeVisible({ timeout: 60_000 });
    await waitForUploads();

    writeFileSync(path.join(root, 'keep.txt'), `keep v2 ${run}\n`);
    writeFileSync(path.join(root, 'new.txt'), `new ${run}\n`);
    await (await openChooser('folder')).setFiles(root);
    // The folder conflicts (replace = merge into it), then the file in it (replace = new version).
    const dialog = page.getByRole('dialog').filter({ hasText: 'Duplicate found' });
    const asked: string[] = [];
    const current = async () =>
        (await dialog.isVisible().catch(() => false)) ? ((await dialog.locator('strong').first().textContent({ timeout: 2_000 }).catch(() => null)) || '') : null;
    const deadline = Date.now() + 90_000;
    while (asked.length < 5 && Date.now() < deadline && (await dialog.waitFor({ timeout: 10_000 }).then(() => true, () => false))) {
        // The next question can reuse the same dialog: answer each name once.
        const name = await current();
        if (!name || asked.includes(name)) {
            await page.waitForTimeout(200);
            continue;
        }
        asked.push(name);
        await dialog.getByTestId('replace-existing').click();
        await expect(dialog.getByTestId('strategy-replace')).toBeChecked();
        await dialog.getByRole('button', { name: 'Continue', exact: true }).click();
        // Answered once the dialog closes or asks about another name. In Firefox the Continue
        // click sometimes does not take: click it again, as a person would.
        for (let tries = 0; tries < 5; tries++) {
            const gone = await expect
                .poll(current, { timeout: 4_000 })
                .not.toBe(name)
                .then(() => true, () => false);
            if (gone) {
                break;
            }
            console.log(`::warning::files-deep merge: Continue for ${name} did not take, clicking again (${tries + 1})`);
            await dialog.getByTestId('replace-existing').click().catch(() => {});
            await dialog.getByRole('button', { name: 'Continue', exact: true }).click().catch(() => {});
        }
    }
    expect(asked).toEqual([mergeName, 'keep.txt']);
    await waitForUploads();

    await page.reload();
    await expect(exactRow(mergeName)).toHaveCount(1);
    await openFolder(page, mergeName);
    await expect(exactRow('new.txt')).toBeVisible();
    await expect(exactRow('keep.txt')).toHaveCount(1);
    const keep = await downloadSelected('keep.txt');
    expect(readFileSync(keep.path, 'utf8')).toBe(`keep v2 ${run}\n`);
    const history = await openRevisions('keep.txt');
    await expect(history.getByTestId('previous-revisions').locator('li.revision-list-item')).toHaveCount(1);
    await closeDialog(history);
    await page.goto(folderUrl);
});

test('cancel an upload, then upload it again', async () => {
    test.setTimeout(600_000);
    await page.goto(folderUrl);
    const name = `cancelled-${run}.bin`;
    const data = randomBytes(60 * 1024 * 1024);
    const p = tempFile(name, data);
    const firstBlock = page.waitForResponse((r) => r.request().method() === 'POST' && /\/storage\/blocks/.test(r.url()));
    await chooseFiles(p);
    await firstBlock;
    const item = page.getByTestId('transfer-item-row').filter({ hasText: name });
    await item.hover();
    await item.getByTestId('drive-transfers-manager:item-controls-cancel').click();
    await expect(item.getByTestId('transfer-row:status')).toHaveText('Canceled');
    await page.reload();
    await expect(exactRow(name)).toHaveCount(0);

    // Again: the cancelled upload may have left a draft; the client then offers to replace it.
    await chooseFiles(p);
    const dialog = page.getByRole('dialog').filter({ hasText: 'Duplicate found' });
    const conflict = await Promise.race([
        dialog.waitFor({ timeout: 60_000 }).then(() => true),
        exactRow(name).waitFor({ timeout: 60_000 }).then(() => false),
    ]);
    if (conflict) {
        await resolveConflict('replace');
    }
    await expect(exactRow(name)).toBeVisible({ timeout: 120_000 });
    await waitForUploads();
    await page.reload();
    await expect(exactRow(name)).toHaveCount(1);
    const dl = await downloadSelected(name);
    expect(sha256(readFileSync(dl.path))).toBe(sha256(data));
});

test('a new image version gets a new thumbnail', async () => {
    await page.goto(folderUrl);
    const thumbBytes = async () => {
        const img = exactRow(imageName).locator('img[src^="blob:"]');
        await expect(img).toBeVisible({ timeout: 60_000 });
        const src = await img.getAttribute('src');
        return page.evaluate(async (u) => {
            const b = new Uint8Array(await (await fetch(u!)).arrayBuffer());
            let h = 0;
            for (const x of b) {
                h = (h * 31 + x) >>> 0;
            }
            return `${b.length}:${h}`;
        }, src);
    };
    const before = await thumbBytes();
    const png2 = makePng(200, 300); // other size, so other pixels in the thumbnail
    await chooseFiles({ name: imageName, mimeType: 'image/png', buffer: Buffer.from(png2) });
    await resolveConflict('replace');
    await waitForUploads();
    await page.reload();
    expect(await thumbBytes()).not.toBe(before);
    const dl = await downloadSelected(imageName);
    expect(sha256(readFileSync(dl.path))).toBe(sha256(Buffer.from(png2)));
});

test('no unexpected API errors', async () => {
    // Report every 4xx the flows caused; a few are expected (name-availability checks answer 422/2500).
    const unexpected = [...new Set(serverErrors)].filter((e) => !/-> (404|409|422)$/.test(e));
    expect(unexpected).toEqual([]);
});
