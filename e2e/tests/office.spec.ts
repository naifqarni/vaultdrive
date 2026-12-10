/**
 * The office editor (web/office), end to end: a new spreadsheet from the "New" menu, an uploaded
 * document and presentation, each opened in the editor that runs in the browser. Edits are
 * typed into the editor, saved as new revisions of the files (encrypted by the Drive app), and
 * read back by downloading the files and unzipping them here.
 *
 * With E2E_DATA set to the server's data directory (scripts/start-server.sh), it also checks
 * that the text typed into the files appears nowhere in what the server stored.
 *
 * Independent of drive-flows.spec.ts: it signs in by itself and deletes its folder at the end.
 */
import { readFileSync, readdirSync, statSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { inflateRawSync } from 'node:zlib';

import { type BrowserContext, type Page, expect, test } from '@playwright/test';

import { ApiRecorder, handleOnboarding, openFolder, readDownload, row, selectItem } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';

const run = Date.now().toString(36);
const folderName = `e2e-office-${run}`;
const sheetText = `Budget${run}`;
const docText = `Minutes${run}`;
const docName = `report-${run}.docx`;
const slidesName = `slides-${run}.pptx`;
const templates = join(dirname(fileURLToPath(import.meta.url)), '../../web/office/templates');

test.describe.configure({ mode: 'serial' });

let context: BrowserContext;
let page: Page;
const recorder = new ApiRecorder();

/** The entries of a zip file, inflated. Enough for .xlsx, .docx and .pptx. */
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

const zipText = (path: string) =>
    [...unzip(readFileSync(path)).values()].map((b) => b.toString('utf8')).join('\n');

const status = () => page.getByTestId('office-status');

/** Waits for the editor to open the document. */
const waitForEditor = async () => {
    await expect(page).toHaveURL(/\/office\//, { timeout: 60_000 });
    await expect(status()).toHaveAttribute('data-status', /^(saved|ready)$/, { timeout: 120_000 });
    // The editor's own frame inside ours, and its canvas.
    const editor = page.frameLocator('iframe[src*="/assets/office/editor.html"]').frameLocator('iframe[name="frameEditor"]');
    await expect(editor.locator('#editor_sdk, #ws-canvas-outer').first()).toBeVisible({ timeout: 60_000 });
    // Tips that open over the document on first use.
    await page.waitForTimeout(1500);
    await page.keyboard.press('Escape');
};

/** Clicks into the document, types a line and waits until it is saved as a new revision. */
const typeAndSave = async (x: number, y: number, text: string) => {
    await page.mouse.click(x, y);
    await page.keyboard.type(text, { delay: 20 });
    await page.keyboard.press('Enter');
    await expect(status()).toHaveAttribute('data-status', /^(unsaved|saving)$/, { timeout: 30_000 });
    await page.getByTestId('office-save').click();
    await expect(status()).toHaveAttribute('data-status', 'saved', { timeout: 60_000 });
};

const closeEditor = async () => {
    await page.getByTestId('office-close').click();
    await expect(page.getByTestId('office-editor')).toBeHidden({ timeout: 30_000 });
};

const download = async (name: string) => {
    await selectItem(page, name);
    const { path } = await readDownload(page, () => page.getByTestId('toolbar-download').click());
    return path!;
};

const upload = async (name: string, template: string, mimeType: string, dir = templates) => {
    // The sidebar's "New" menu: the toolbar shows file actions while a file is selected.
    await page.getByRole('button', { name: 'New', exact: true }).first().click();
    const [chooser] = await Promise.all([
        page.waitForEvent('filechooser'),
        page.getByTestId('dropdown-upload-file').click(),
    ]);
    await chooser.setFiles({ name, mimeType, buffer: readFileSync(join(dir, template)) });
    await expect(row(page, name)).toBeVisible({ timeout: 60_000 });
};

test.beforeAll(async ({ browser }) => {
    context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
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
                await page.getByRole('link', { name: /^(Trash|Deleted files)$/ }).click();
                await selectItem(page, folderName);
                await page.getByTestId('toolbar-delete').click();
                await page.getByRole('dialog').getByRole('button', { name: 'Delete permanently' }).click();
                await expect(row(page, folderName)).toBeHidden();
            }
        }
    } catch (error) {
        console.warn(`office flow: could not delete ${folderName}: ${String(error)}`);
    }
    await context?.close();
});

test.beforeEach(() => {
    recorder.reset();
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
});

test('office: set up', async () => {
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
});

test('office: new spreadsheet from the New menu, edited and saved', async () => {
    await page.getByRole('button', { name: 'New', exact: true }).first().click();
    await page.getByTestId('dropdown-office-new-spreadsheet').click();
    await waitForEditor();
    await page.screenshot({ path: 'results/office-sheet-open.png' });
    // A cell a little way into the grid.
    await typeAndSave(400, 300, sheetText);
    await page.screenshot({ path: 'results/office-sheet.png' });
    await closeEditor();
    await expect(row(page, 'New spreadsheet.xlsx')).toBeVisible({ timeout: 30_000 });
    expect(zipText(await download('New spreadsheet.xlsx'))).toContain(sheetText);
});

test('office: an uploaded document opens on double-click, edited and saved', async () => {
    await upload(docName, 'blank.docx', 'application/vnd.openxmlformats-officedocument.wordprocessingml.document');
    await row(page, docName).dblclick();
    await waitForEditor();
    await typeAndSave(640, 300, docText);
    await page.screenshot({ path: 'results/office-doc.png' });
    await closeEditor();
    await expect(row(page, docName)).toBeVisible({ timeout: 30_000 });
    expect(zipText(await download(docName))).toContain(docText);
});

test('office: an uploaded presentation opens', async () => {
    await upload(slidesName, 'blank.pptx', 'application/vnd.openxmlformats-officedocument.presentationml.presentation');
    await row(page, slidesName).dblclick();
    await waitForEditor();
    await page.screenshot({ path: 'results/office-slides.png' });
    await closeEditor();
});

test('office: a spreadsheet with inline strings keeps its text', async () => {
    // Written by openpyxl, which stores text as inline strings; x2t alone would show every
    // such cell as the sheet's first string (web/office/README.md, "Known limits").
    const name = `inline-${run}.xlsx`;
    const fixtures = join(dirname(fileURLToPath(import.meta.url)), 'fixtures');
    await upload(name, 'inline-strings.xlsx', 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet', fixtures);
    await row(page, name).dblclick();
    await waitForEditor();
    await typeAndSave(400, 300, `Inline${run}`);
    await closeEditor();
    const text = zipText(await download(name));
    for (const word of ['Item', 'Cost', 'Rent', 'Food', 'Total', `Inline${run}`]) {
        expect(text).toContain(word);
    }
});

test('office: the server stored none of the text', async () => {
    const data = process.env.E2E_DATA;
    test.skip(!data, 'Set E2E_DATA to the server data directory to check what it stored.');
    const needles = [sheetText, docText].map((t) => Buffer.from(t));
    const walk = (dir: string): string[] =>
        readdirSync(dir).flatMap((f) => {
            const p = join(dir, f);
            return statSync(p).isDirectory() ? walk(p) : [p];
        });
    for (const file of walk(data!)) {
        if (file.endsWith('.log')) {
            continue;
        }
        const bytes = readFileSync(file);
        for (const n of needles) {
            expect(bytes.includes(n), `${file} contains ${n.toString()}`).toBe(false);
        }
    }
});
