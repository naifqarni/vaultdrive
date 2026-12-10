/**
 * Recent and Favorites of the Files page (web/files-look, GET /drive/v2/recent and
 * /drive/v2/favorites), end to end: sign in, make a folder and upload a file into it, star both
 * from the item menu, see the star in the list and both on the Favorites page with decrypted
 * names, open one from there, unstar it, then find the file on the Recent page.
 *
 * Independent of the other specs: it signs in by itself and deletes its folder at the end.
 */
import { type BrowserContext, type Page, expect, test } from '@playwright/test';

import { ApiRecorder, handleOnboarding, openFolder, row, selectItem } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';

const run = Date.now().toString(36);
const folderName = `e2e-fav-${run}`;
const fileName = `starred-${run}.txt`;

test.describe.configure({ mode: 'serial' });

let context: BrowserContext;
let page: Page;
const recorder = new ApiRecorder();

test.beforeAll(async ({ browser }) => {
    context = await browser.newContext({ deviceScaleFactor: 2, viewport: { width: 1280, height: 800 } });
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
        console.warn(`favorites flow: could not delete ${folderName}: ${String(error)}`);
    }
    await context?.close();
});

test.beforeEach(() => {
    recorder.reset();
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
});

const nav = () => page.getByRole('navigation', { name: 'Main' });
const listed = (name: string) => page.getByTestId('vd-node-row').filter({ hasText: name });

const star = async (name: string) => {
    await row(page, name).click({ button: 'right' });
    await page.getByTestId('context-menu-favorite').filter({ hasText: 'Add to favorites' }).click();
    await expect(row(page, name).getByTestId('favorite-star')).toBeVisible({ timeout: 30_000 });
};

test('favorites: set up', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });

    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(folderName);
    await page.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(row(page, folderName)).toBeVisible({ timeout: 30_000 });
    await star(folderName);

    await openFolder(page, folderName);
    const [chooser] = await Promise.all([
        page.waitForEvent('filechooser'),
        page.getByTestId('toolbar-upload-file').click(),
    ]);
    await chooser.setFiles({ name: fileName, mimeType: 'text/plain', buffer: Buffer.from('favorite\n') });
    await expect(row(page, fileName)).toBeVisible({ timeout: 60_000 });
    await star(fileName);
});

test('favorites: the page lists the starred items with decrypted names', async () => {
    await nav().getByRole('link', { name: 'Favorites' }).click();
    await expect(page).toHaveURL(/\/favorites$/);
    await expect(listed(fileName)).toBeVisible({ timeout: 30_000 });
    await expect(listed(folderName)).toBeVisible();
    // Newest star first.
    await expect(page.getByTestId('vd-node-row').first()).toContainText(fileName);
    await page.screenshot({ path: 'results/favorites.png' });
});

test('favorites: clicking an item opens it', async () => {
    await listed(folderName).click();
    await expect(row(page, fileName)).toBeVisible({ timeout: 30_000 });
    await nav().getByRole('link', { name: 'Favorites' }).click();
    await expect(listed(folderName)).toBeVisible({ timeout: 30_000 });
});

test('favorites: unstar from the page and from the menu', async () => {
    await listed(fileName).getByRole('button', { name: 'Remove from favorites' }).click();
    await expect(listed(fileName)).toBeHidden({ timeout: 30_000 });
    await page.reload();
    await expect(listed(folderName)).toBeVisible({ timeout: 60_000 });
    await expect(listed(fileName)).toBeHidden();

    await page.goto('/');
    await expect(row(page, folderName).getByTestId('favorite-star')).toBeVisible({ timeout: 60_000 });
    await row(page, folderName).click({ button: 'right' });
    await page.getByTestId('context-menu-favorite').filter({ hasText: 'Remove from favorites' }).click();
    await expect(row(page, folderName).getByTestId('favorite-star')).toBeHidden({ timeout: 30_000 });
});

test('recent: the uploaded file is listed', async () => {
    await nav().getByRole('link', { name: 'Recent' }).click();
    await expect(page).toHaveURL(/\/recent$/);
    await expect(listed(fileName)).toBeVisible({ timeout: 30_000 });
    await page.screenshot({ path: 'results/recent.png' });
});
