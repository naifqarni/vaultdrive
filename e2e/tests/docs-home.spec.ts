/**
 * Docs, the office suite's home (web/office/drive/VdDocsApp.tsx, GET /drive/v2/office/files):
 * reached from the app switcher, it starts blank documents, spreadsheets and presentations,
 * uploads office files, and lists every office file the person has, to filter, search and open.
 * Proton Docs is nowhere: no Proton "New document", no "Open in Docs".
 *
 * Independent of the other flows: it signs in by itself, and deletes the files it made (at the
 * top of My files, where the Docs page puts them) at the end.
 */
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { type BrowserContext, type Page, expect, test } from '@playwright/test';

import { ApiRecorder, deleteForever, handleOnboarding } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const run = Date.now().toString(36);
const slidesName = `docs-home-${run}.pptx`;
const sheetName = `docs-home-${run}.xlsx`;
const templates = join(dirname(fileURLToPath(import.meta.url)), '../../web/office/templates');
const shots = 'test-results/docs-home';

test.describe.configure({ mode: 'serial' });
test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');

let context: BrowserContext;
let page: Page;
const recorder = new ApiRecorder();
const errors: string[] = [];
const made: string[] = [slidesName, sheetName];

const files = () => page.getByTestId('vd-docs-file');
const card = (name: string) => files().filter({ has: page.getByTitle(name, { exact: true }) });

const backToDocs = async () => {
    await page.getByTestId('office-close').click();
    await expect(page.getByTestId('vd-docs-app')).toBeVisible({ timeout: 30_000 });
};

const waitForEditor = async () => {
    await expect(page).toHaveURL(/\/office\//, { timeout: 60_000 });
    await expect(page.getByTestId('office-status')).toHaveAttribute('data-status', /^(saved|ready)$/, { timeout: 120_000 });
};

test.beforeAll(async ({ browser }) => {
    context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
    page = await context.newPage();
    page.on('pageerror', (e) => errors.push(e.message));
    recorder.watch(page);
    await handleOnboarding(page);
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page).toHaveURL(/\/folder\//, { timeout: 60_000 });
});

test.afterAll(async () => {
    try {
        if (page && !page.isClosed()) {
            await deleteForever(page, made);
        }
    } catch (error) {
        console.warn(`docs home: could not delete ${made.join(', ')}: ${String(error)}`);
    }
    await context?.close();
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
    recorder.reset();
});

test('Docs opens from the app switcher', async () => {
    // Drive's first load moves the top bar about; open the switcher once the file list is there.
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    await expect(async () => {
        await page.getByTestId('vd-app-switcher').filter({ visible: true }).first().click();
        await page.locator('.vd-switcher').getByTestId('vd-app-switcher-docs').click({ timeout: 5_000 });
        await expect(page).toHaveURL(/\/docs$/, { timeout: 5_000 });
    }).toPass({ timeout: 60_000 });
    await expect(page).toHaveURL(/\/docs$/);
    await expect(page.getByTestId('vd-docs-app')).toBeVisible({ timeout: 30_000 });
    for (const kind of ['document', 'spreadsheet', 'presentation']) {
        await expect(page.getByTestId(`vd-docs-new-${kind}`)).toBeVisible();
    }
    // No Drive around it.
    await expect(page.getByRole('link', { name: 'My files' })).toHaveCount(0);
    // Here, Docs is the current app.
    await page.getByTestId('vd-app-switcher').filter({ visible: true }).first().click();
    await expect(page.locator('.vd-switcher').getByTestId('vd-app-switcher-docs')).toHaveAttribute('aria-current', 'page');
    await page.keyboard.press('Escape');
    await page.screenshot({ path: `${shots}/1-docs.png` });
});

test('a blank document opens in the editor and is listed', async () => {
    await page.getByTestId('vd-docs-new-document').click();
    await waitForEditor();
    await backToDocs();
    await expect(page).toHaveURL(/\/docs$/);
    // Newest first: the new document leads the list.
    const first = files().first();
    await expect(first).toBeVisible({ timeout: 30_000 });
    const name = await first.locator('[title$=".docx"]').first().getAttribute('title');
    expect(name).toMatch(/\.docx$/);
    made.push(name!);
});

test('an uploaded file opens, and the list filters and searches', async () => {
    await page.getByTestId('vd-docs-upload-input').setInputFiles({
        name: slidesName,
        mimeType: 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
        buffer: readFileSync(join(templates, 'blank.pptx')),
    });
    await waitForEditor();
    await backToDocs();

    // Two at once are listed, not opened.
    await page.getByTestId('vd-docs-upload-input').setInputFiles([
        {
            name: sheetName,
            mimeType: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
            buffer: readFileSync(join(templates, 'blank.xlsx')),
        },
        { name: `not-office-${run}.txt`, mimeType: 'text/plain', buffer: Buffer.from('plain') },
    ]);
    await expect(card(sheetName)).toBeVisible({ timeout: 60_000 });
    await expect(card(slidesName)).toBeVisible();
    await expect(card(`not-office-${run}.txt`)).toHaveCount(0);

    await page.getByTestId('vd-docs-filter-presentation').click();
    await expect(card(slidesName)).toBeVisible();
    await expect(card(sheetName)).toHaveCount(0);
    await page.getByTestId('vd-docs-filter-all').click();

    await page.getByTestId('vd-docs-search').fill(`docs-home-${run}`);
    await expect(files()).toHaveCount(2);
    await page.screenshot({ path: `${shots}/2-search.png` });
    await page.getByTestId('vd-docs-search').fill('');

    await page.getByTestId('vd-docs-layout-list').click();
    await expect(page.locator('table.vd-docs-table')).toBeVisible();
    await page.screenshot({ path: `${shots}/3-list.png` });
    await page.getByTestId('vd-docs-layout-grid').click();

    // A file opens from the list, and closing comes back here.
    await card(sheetName).click();
    await waitForEditor();
    await backToDocs();
});

test('"Show in folder" goes to the folder of the file in Drive', async () => {
    await card(sheetName).getByTestId('vd-docs-show-in-folder').click();
    await expect(page).toHaveURL(/\/folder\//, { timeout: 30_000 });
    await expect(page.getByTestId('drive-explorer-row').filter({ hasText: `docs-home-${run}` }).first()).toBeVisible({ timeout: 30_000 });
});

test('no Proton Docs in Drive', async () => {
    await page.getByRole('button', { name: /^New/ }).first().click();
    await expect(page.getByTestId('dropdown-office-new-document')).toBeVisible();
    await expect(page.getByTestId('dropdown-create-document')).toHaveCount(0);
    await page.keyboard.press('Escape');
    // A .docx has no "Open in Docs" (which would convert it into a Proton document).
    const docx = page.getByTestId('drive-explorer-row').filter({ hasText: '.docx' }).first();
    await docx.click({ button: 'right' });
    await expect(page.getByTestId('context-menu-open-in-docs')).toHaveCount(0);
    await page.keyboard.press('Escape');
});

test('an old Proton document says why it does not open', async () => {
    // Drive sends opening one here (web/scripts/office.mjs); the notice explains it.
    await page.goto('/docs?old-doc=1');
    await expect(page.getByTestId('vd-docs-old-doc')).toContainText('no longer available', { timeout: 30_000 });
    await page.screenshot({ path: `${shots}/4-old-doc.png` });
});

test('no page errors', () => {
    expect(errors).toEqual([]);
});
