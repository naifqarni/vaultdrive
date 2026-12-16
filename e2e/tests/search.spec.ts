/**
 * Drive's in-browser search, end to end: sign in, upload a file with a unique name, turn search
 * on, and find the file by part of its name and by its name with a typo.
 *
 * The client indexes decrypted names in the browser (a SharedWorker running the search engine,
 * with the index encrypted in IndexedDB) and the server only serves the usual listing calls. The
 * flow checks that no request carries the searched-for name, so the search really stayed local.
 *
 * Independent of drive-flows.spec.ts: it signs in by itself and deletes its folder at the end.
 */
import { type BrowserContext, type Page, expect, test } from '@playwright/test';

import { ApiRecorder, handleOnboarding, openFolder, row, selectItem } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';

const run = Date.now().toString(36);
const folderName = `e2e-search-${run}`;
const word = `zephyr${run}`;
const fileName = `${word}-quarterly-report.txt`;

test.describe.configure({ mode: 'serial' });

let context: BrowserContext;
let page: Page;
const recorder = new ApiRecorder();
const requestBodies: string[] = [];

test.beforeAll(async ({ browser }) => {
    context = await browser.newContext();
    page = await context.newPage();
    recorder.watch(page);
    await handleOnboarding(page);
    page.on('request', (request) => {
        requestBodies.push(`${request.url()} ${request.postData() ?? ''}`);
    });
});

test.afterAll(async () => {
    // Remove what this run made: trash the folder, then delete it from the trash for good.
    try {
        if (page && !page.isClosed()) {
            await page.goto('/');
            await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
            await dismissWelcome();
            const item = row(page, folderName);
            if (await item.isVisible({ timeout: 15_000 }).catch(() => false)) {
                await item.click();
                await page.getByTestId('toolbar-trash').click();
                await expect(item).toBeHidden();
                await page.getByRole('link', { name: 'Trash', exact: true }).click();
                await dismissWelcome();
                await selectItem(page, folderName);
                await page.getByTestId('toolbar-delete').click();
                await page.getByRole('dialog').getByRole('button', { name: 'Delete permanently' }).click();
                await expect(row(page, folderName)).toBeHidden();
            }
        }
    } catch (error) {
        // Best effort: a failed cleanup must not hide the flow's own result.
        console.warn(`search flow: could not delete ${folderName}: ${String(error)}`);
    }
    await context?.close();
});

test.beforeEach(() => {
    recorder.reset();
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
});

/** Steps through or closes the welcome dialogs a new account gets, whatever their order. */
const dismissWelcome = async () => {
    // The Drive welcome dialog is handled by handleOnboarding (installed in beforeAll).
    for (let i = 0; i < 8; i++) {
        const dialog = page.getByRole('dialog');
        await page.waitForTimeout(1_000);
        if (!(await dialog.first().isVisible().catch(() => false))) {
            return;
        }
        const button = dialog
            .getByRole('button', { name: /^(Get started|Next|Skip|Done|Close|Maybe later|Got it|Continue|Dismiss)$/ })
            .last();
        if (await button.isVisible().catch(() => false)) {
            // handleOnboarding's handlers may close this dialog first: then there is nothing to click.
            await button.click({ timeout: 5_000 }).catch(() => undefined);
        } else {
            await page.keyboard.press('Escape');
        }
        await page.waitForTimeout(500);
    }
};

const searchField = () => page.locator('.searchfield-container input');

const search = async (query: string) => {
    // Start from the root, where the file (inside the run's folder) is not listed, so a visible
    // row can only come from the search results.
    await page.goto('/');
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    await dismissWelcome();
    await expect(row(page, folderName)).toBeVisible();
    await expect(row(page, fileName)).toBeHidden();
    await expect(searchField()).not.toHaveAttribute('readonly', /.*/, { timeout: 120_000 });
    await searchField().fill(query);
    await searchField().press('Enter');
    await expect(page).toHaveURL(/\/search/);
};

test('search: set up', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    await dismissWelcome();

    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(folderName);
    await page.getByRole('button', { name: 'Create', exact: true }).click();
    await openFolder(page, folderName);

    const [chooser] = await Promise.all([
        page.waitForEvent('filechooser'),
        page.getByTestId('toolbar-upload-file').click(),
    ]);
    await chooser.setFiles({ name: fileName, mimeType: 'text/plain', buffer: Buffer.from('search me\n') });
    await expect(row(page, fileName)).toBeVisible({ timeout: 60_000 });
});

test('search: enable', async () => {
    // Focusing the field opts in and starts indexing; it becomes editable once the index is ready.
    await searchField().click();
    await expect(searchField()).not.toHaveAttribute('readonly', /.*/, { timeout: 120_000 });
    await page.keyboard.press('Escape');
});

test('search: find by part of the name', async () => {
    await search(word);
    await expect(row(page, fileName)).toBeVisible({ timeout: 60_000 });
    // Only the file: its folder's name is in the row's Location column, not a result of its own.
    await expect(page.getByText('Found 1 result')).toBeVisible();
    await page.screenshot({ path: 'results/search.png' });
});

test('search: find by a word with a typo', async () => {
    // "quarterly" with two adjacent letters swapped; matched by the typo variants the client builds.
    await search('quartrely');
    await expect(row(page, fileName)).toBeVisible({ timeout: 60_000 });
});

test('search: no match for an unrelated word', async () => {
    await search(`nothing${run}here`);
    await expect(row(page, fileName)).toBeHidden();
});

test('search: names never reach the server', async () => {
    const leaked = requestBodies.filter((r) => r.includes(word) || r.includes('quartrely'));
    expect(leaked).toEqual([]);
});
