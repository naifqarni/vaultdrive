/**
 * Drive's phone layout (web/scripts/phone-layout.mjs, web/files-look/components/VdPhoneNav.tsx,
 * web/files-look/files-look-phone.scss), end to end on a phone-sized touch screen: the one-line
 * top bar with the section's title and the account, the search field under it, the bottom tabs
 * (Files, Recent, Shared, Photos) and the + button. Makes a folder from the + button's sheet, sees
 * it as a two-line row, moves between the tabs, and checks that a desktop-sized window has none
 * of it.
 *
 * Independent of the other specs: it signs in by itself and deletes its folder at the end.
 */
import { readFileSync } from 'node:fs';

import { type BrowserContext, type Page, devices, expect, test } from '@playwright/test';

import { ApiRecorder, deleteForever, handleOnboarding, readDownload, row } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';

const run = Date.now().toString(36);
const folderName = `e2e-phone-${run}`;
// Not a prefix of folderName's row: Drive shows a name and its extension apart.
const pdfName = `phone-pdf-${run}.pdf`;

test.describe.configure({ mode: 'serial' });

let context: BrowserContext;
let page: Page;
const recorder = new ApiRecorder();

test.beforeAll(async ({ browser }) => {
    // An iPhone-sized screen with touch, the way the mobile browsers report it.
    context = await browser.newContext({
        viewport: { width: 390, height: 844 },
        deviceScaleFactor: 2,
        isMobile: true,
        hasTouch: true,
    });
    page = await context.newPage();
    recorder.watch(page);
    await handleOnboarding(page);
});

test.afterAll(async () => {
    try {
        if (page && !page.isClosed()) {
            await page.setViewportSize({ width: 1280, height: 800 });
            await deleteForever(page, [folderName, pdfName]);
        }
    } catch (error) {
        console.warn(`phone layout flow: could not delete ${folderName} and ${pdfName}: ${String(error)}`);
    }
    await context?.close();
});

test.beforeEach(() => {
    recorder.reset();
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
});

const tabs = () => page.getByRole('navigation', { name: 'Sections' });
const tab = (name: string) => tabs().getByRole('link', { name });
const title = () => page.getByTestId('vd-phone-header').getByRole('heading', { level: 1 });

test('phone layout: top bar, tabs and + button', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();

    // The top bar: menu, title, account; the search field below it.
    await expect(title()).toHaveText('My files', { timeout: 60_000 });
    await expect(page.getByTestId('vd-phone-header').getByTestId('heading:userdropdown')).toBeVisible();
    await expect(page.locator('.vd-phone-search input')).toBeVisible();

    // Four tabs along the bottom edge, Files current.
    await expect(tabs().getByRole('link')).toHaveText(['Files', 'Recent', 'Shared', 'Photos']);
    await expect(tab('Files')).toHaveAttribute('aria-current', 'page');
    const bar = await tabs().boundingBox();
    expect(bar && bar.y + bar.height).toBeGreaterThan(844 - 2);

    // The + button sits above the tabs, at the end of the line, and the toolbar's own New folder
    // and Upload buttons give way to it.
    const plus = page.getByTestId('vd-phone-new').getByRole('button', { name: 'New' });
    await expect(plus).toBeVisible();
    const fab = await plus.boundingBox();
    expect(fab && bar && fab.y + fab.height).toBeLessThanOrEqual(bar!.y);
    expect(fab && fab.x).toBeGreaterThan(390 / 2);
    await expect(page.getByTestId('toolbar-new-folder')).toBeHidden();
});

test('phone layout: + makes a folder, shown as a two-line row', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await page.getByTestId('vd-phone-new').getByRole('button', { name: 'New' }).tap();
    // The New menu is a sheet along the bottom edge, the full width of the screen.
    const newFolder = page.getByTestId('dropdown-new-folder');
    await expect(newFolder).toBeVisible();
    await expect(page.getByTestId('dropdown-upload-file')).toBeVisible();
    const sheet = await page.locator('.dropdown:has([data-testid="dropdown-upload-file"]) .dropdown-content').boundingBox();
    expect(sheet && Math.round(sheet.width)).toBe(390);
    expect(sheet && Math.round(sheet.y + sheet.height)).toBeGreaterThanOrEqual(844 - 1);

    await newFolder.tap();
    const dialog = page.getByRole('dialog');
    await dialog.getByRole('textbox').fill(folderName);
    await dialog.getByRole('button', { name: 'Create' }).click();

    const item = row(page, folderName);
    await expect(item).toBeVisible({ timeout: 30_000 });
    // Name on the first line, the modified time on the second, no check box until one is chosen.
    const box = await item.boundingBox();
    expect(box && box.height).toBeGreaterThanOrEqual(60);
    const name = await item.getByTestId('name-cell').boundingBox();
    const modified = await item.locator('[data-cell-id="modified"]').boundingBox();
    expect(name && modified && modified.y).toBeGreaterThanOrEqual(name!.y + name!.height - 1);
    await expect(item.getByTestId('checkbox')).toBeHidden();

    // Rows do not overlap: each starts where the one before it ends.
    const rows = page.getByTestId('drive-explorer-row');
    const count = await rows.count();
    const tops = [];
    for (let i = 0; i < count; i++) {
        const b = await rows.nth(i).boundingBox();
        if (b) {
            tops.push([b.y, b.height]);
        }
    }
    tops.sort((a, b) => a[0] - b[0]);
    for (let i = 1; i < tops.length; i++) {
        expect(tops[i][0]).toBeGreaterThanOrEqual(tops[i - 1][0] + tops[i - 1][1] - 1);
    }
});

/** Holds a finger on the element's centre for `ms`, the way a phone reports it. */
const longPress = async (locator: ReturnType<Page['locator']>, ms = 700) => {
    const box = await locator.boundingBox();
    if (!box) {
        throw new Error('long press: the element is not on screen');
    }
    const point = { x: Math.round(box.x + box.width / 2), y: Math.round(box.y + box.height / 2) };
    const cdp = await context.newCDPSession(page);
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [point] });
    await page.waitForTimeout(ms);
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
    await cdp.detach();
};

test('phone layout: a long press selects, a tap opens', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    const item = row(page, folderName);
    const checkbox = item.getByTestId('checkbox').locator('input');

    // Long press: selected, and every row shows its check box.
    await longPress(item);
    await expect(checkbox).toBeVisible();
    await expect(checkbox).toBeChecked();
    // While something is selected, a tap takes it out again (and does not open it).
    await item.tap();
    await expect(item.getByTestId('checkbox')).toBeHidden();
    await expect(title()).toHaveText('My files');

    // One tap opens the folder.
    const before = page.url();
    await item.tap();
    await expect(page).not.toHaveURL(before);
    await expect(page.getByTestId('drive-explorer-row')).toHaveCount(0, { timeout: 30_000 });
    await tab('Files').tap();
    await expect(row(page, folderName)).toBeVisible({ timeout: 30_000 });
});

test('phone layout: tabs move between sections', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await tab('Recent').tap();
    await expect(page).toHaveURL(/\/recent$/);
    await expect(title()).toHaveText('Recent');
    await expect(tab('Recent')).toHaveAttribute('aria-current', 'page');

    await tab('Shared').tap();
    await expect(page).toHaveURL(/\/shared-urls$/);
    await expect(title()).toHaveText('Shared');

    await tab('Photos').tap();
    await expect(page).toHaveURL(/\/photos$/);
    await expect(title()).toHaveText('Photos');
    // Photos has its own upload button.
    await expect(page.getByTestId('vd-phone-new')).toBeHidden();

    await tab('Files').tap();
    await expect(title()).toHaveText('My files');
    await expect(row(page, folderName)).toBeVisible({ timeout: 30_000 });
});

test('phone layout: the app switcher hangs from the top bar', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    const button = page.locator('.vd-phone-switcher button').first();
    test.skip((await button.count()) === 0, 'This build has no app switcher (web/apps).');
    await button.tap();
    const sheet = page.locator('.dropdown.vd-switcher .dropdown-content');
    await expect(sheet).toBeVisible();
    // Under the top bar, the width of the screen less 8px on each side (once it has opened).
    await expect.poll(async () => Math.round((await sheet.boundingBox())?.width ?? 0)).toBeGreaterThanOrEqual(390 - 18);
    expect((await sheet.boundingBox())?.y).toBeGreaterThanOrEqual(48);
    await page.keyboard.press('Escape');
    await expect(sheet).toBeHidden();
});

/** A one-page PDF with a line of text. */
const makePdf = (text: string) => {
    const objects = [
        '<< /Type /Catalog /Pages 2 0 R >>',
        '<< /Type /Pages /Kids [3 0 R] /Count 1 >>',
        '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 200] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>',
        '',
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

// Android Chrome has no PDF viewer of its own, and a phone browser shows at most the first page
// of a PDF embedded in a page. A PDF opened on a phone shows either its first page drawn in the
// page or "Preview not available on this device" with a Download that saves the file
// (web/scripts/layout-fixes.mjs), never an endless "Loading preview" or the plugin's error.
test('phone layout: a PDF opened on a phone offers Download', async ({ browser }) => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    test.setTimeout(240_000);
    const pdf = makePdf(`Phone PDF ${run}`);
    const [chooser] = await Promise.all([
        page.waitForEvent('filechooser'),
        (async () => {
            await page.getByTestId('vd-phone-new').getByRole('button', { name: 'New' }).tap();
            await page.getByTestId('dropdown-upload-file').tap();
        })(),
    ]);
    await chooser.setFiles({ name: pdfName, mimeType: 'application/pdf', buffer: pdf });
    await expect(row(page, pdfName)).toBeVisible({ timeout: 60_000 });

    // The phones as Playwright describes them (screen, touch and the browser's user agent), in
    // the browser this run uses.
    for (const name of ['Pixel 7', 'iPhone 15'] as const) {
        const { defaultBrowserType: _, ...device } = devices[name];
        const phone = await browser.newContext(device);
        try {
            const p = await phone.newPage();
            await handleOnboarding(p);
            await p.goto('/login');
            await p.locator('#username').fill(username);
            await p.locator('#password').fill(password);
            await p.getByRole('button', { name: 'Sign in' }).click();
            const item = row(p, pdfName);
            await expect(item).toBeVisible({ timeout: 60_000 });
            await item.tap();

            const preview = p.getByTestId('file-preview');
            await expect(preview).toBeVisible();
            await expect(preview.getByTestId('preview:file-name')).toContainText(pdfName);
            const fallback = preview.getByTestId('file-preview:unsupported-preview-text');
            // A first page drawn in the page (pdf.js); an <object> is the browser plugin a phone lacks.
            const inline = preview.locator('canvas');
            await expect(fallback.or(inline).first()).toBeVisible({ timeout: 60_000 });
            await expect(preview.getByText('Loading preview')).toHaveCount(0);
            if (await fallback.isVisible()) {
                await expect(fallback).toHaveText('Preview not available on this device');
                // Download gives the file itself.
                const buttons = fallback.locator('..');
                const saved = await readDownload(p, () => buttons.getByRole('button', { name: 'Download', exact: true }).tap());
                expect(saved.name).toBe(pdfName);
                expect(readFileSync(saved.path).equals(pdf)).toBe(true);
                // An iPhone has the file in the page already, and can open it in its own viewer.
                if (name === 'iPhone 15') {
                    await expect(buttons.getByRole('button', { name: 'Open', exact: true })).toBeVisible();
                }
            }
            await p.screenshot({ path: test.info().outputPath(`pdf-${name.replace(/ /g, '-')}.png`) });
        } finally {
            await phone.close();
        }
    }
});

test('phone layout: none of it on a wide screen', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await page.setViewportSize({ width: 1280, height: 800 });
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 30_000 });
    await expect(tabs()).toBeHidden();
    await expect(page.getByTestId('vd-phone-new')).toBeHidden();
    await expect(page.getByTestId('vd-phone-header')).toBeHidden();
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(tabs()).toBeVisible();
});
