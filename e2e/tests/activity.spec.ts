/**
 * The Activity page (web/activity, GET /drive/v2/activity), end to end: sign in, make a folder,
 * upload a file and rename it, then read the Activity page. The names in it are decrypted in the
 * browser: the server only has IDs. Then the filters and the settings dialog.
 *
 * Independent of drive-flows.spec.ts: it signs in by itself and deletes its folder at the end.
 */
import { type BrowserContext, type Page, expect, test } from '@playwright/test';

import { ApiRecorder, handleOnboarding, openFolder, row, selectItem, selectOnly } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';

const run = Date.now().toString(36);
const folderName = `e2e-activity-${run}`;
const fileName = `notes-${run}.txt`;
const renamed = `minutes-${run}.txt`;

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
                await selectOnly(item);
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
        console.warn(`activity flow: could not delete ${folderName}: ${String(error)}`);
    }
    await context?.close();
});

test.beforeEach(() => {
    recorder.reset();
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
});

const entries = () => page.getByTestId('activity-entry');

test('activity: set up', async () => {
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

    const [chooser] = await Promise.all([
        page.waitForEvent('filechooser'),
        page.getByTestId('toolbar-upload-file').click(),
    ]);
    await chooser.setFiles({ name: fileName, mimeType: 'text/plain', buffer: Buffer.from('activity\n') });
    await expect(row(page, fileName)).toBeVisible({ timeout: 60_000 });

    await selectItem(page, fileName);
    await page.getByTestId('toolbar-rename').click();
    await page.getByTestId('input-rename').fill(renamed);
    await page.getByRole('dialog').getByRole('button', { name: 'Rename', exact: true }).click();
    await expect(row(page, renamed)).toBeVisible({ timeout: 30_000 });
});

test('activity: the page lists what happened, with decrypted names', async () => {
    await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Activity' }).first().click();
    await expect(page).toHaveURL(/\/activity/);
    await expect(entries().first()).toBeVisible({ timeout: 30_000 });
    // Newest first: the rename, the upload (under the file's current name), the folder.
    await expect(entries().nth(0)).toContainText(`You renamed ${renamed}`, { timeout: 30_000 });
    await expect(entries().nth(1)).toContainText(`You uploaded ${renamed} to ${folderName}`);
    await expect(entries().nth(2)).toContainText(`You created ${folderName} in My files`);
    await expect(page.getByRole('heading', { name: 'Today' })).toBeVisible();
    await page.screenshot({ path: 'results/activity.png' });
});

test('activity: clicking an item opens it', async () => {
    await entries().nth(2).getByRole('button', { name: folderName }).click();
    await expect(row(page, renamed)).toBeVisible({ timeout: 30_000 });
    await page.goBack();
    await expect(entries().first()).toBeVisible({ timeout: 30_000 });
});

test('activity: filters', async () => {
    await page.getByRole('tab', { name: 'By others' }).click();
    await expect(page.getByTestId('activity-empty')).toBeVisible({ timeout: 30_000 });
    await page.getByRole('tab', { name: 'By you' }).click();
    await expect(entries().first()).toContainText(`You renamed ${renamed}`, { timeout: 30_000 });
    await page.getByRole('tab', { name: 'All activities' }).click();
    await expect(entries().first()).toBeVisible({ timeout: 30_000 });
});

test('activity: settings', async () => {
    await page.getByRole('button', { name: 'Activity settings' }).click();
    const dialog = page.getByRole('dialog');
    await expect(dialog.getByTestId('activity-settings')).toBeVisible({ timeout: 30_000 });
    await expect(dialog.getByText('This server does not send email.')).toBeVisible();
    await page.waitForTimeout(500); // the dialog's fade-in
    await page.screenshot({ path: 'results/activity-settings.png' });
    // Hide file changes from the stream, then show them again.
    await dialog.locator('label[for="stream-file_changed"]').click();
    await expect(page.getByText('Activity settings saved').first()).toBeVisible();
    await dialog.getByRole('button', { name: 'Close' }).last().click();
    await expect(page.getByTestId('activity-empty')).toBeVisible({ timeout: 30_000 });
    await page.getByRole('button', { name: 'Activity settings' }).click();
    await page.getByRole('dialog').locator('label[for="stream-file_changed"]').click();
    await expect(page.getByText('Activity settings saved').first()).toBeVisible();
    await page.getByRole('dialog').getByRole('button', { name: 'Close' }).last().click();
    await expect(entries().first()).toBeVisible({ timeout: 30_000 });
});

test('activity: a file deleted for good is "a deleted file", and the photos API is not asked about it', async () => {
    const gone = `gone-${run}.txt`;
    const consoleErrors: string[] = [];
    const onConsole = (m: { type(): string; text(): string }) => {
        if (m.type() === 'error') {
            consoleErrors.push(m.text());
        }
    };
    await page.goto('/');
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    await openFolder(page, folderName);
    const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.getByTestId('toolbar-upload-file').click()]);
    await chooser.setFiles({ name: gone, mimeType: 'text/plain', buffer: Buffer.from('gone\n') });
    await expect(row(page, gone)).toBeVisible({ timeout: 60_000 });
    await selectItem(page, gone);
    await page.getByTestId('toolbar-trash').click();
    await expect(row(page, gone)).toBeHidden();
    await page.getByRole('link', { name: 'Trash', exact: true }).click();
    await selectItem(page, gone);
    await page.getByTestId('toolbar-delete').click();
    await page.getByRole('dialog').getByRole('button', { name: 'Delete permanently' }).click();
    await expect(row(page, gone)).toBeHidden();

    recorder.reset();
    page.on('console', onConsole);
    try {
        await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Activity' }).first().click();
        await expect(entries().first()).toContainText('You deleted a deleted file permanently', { timeout: 30_000 });
        await expect(entries().filter({ hasText: `You renamed ${renamed}` })).toBeVisible();
    } finally {
        page.off('console', onConsole);
    }
    // The item is in the regular volume: asking the photos API about it was refused (422) and
    // logged an error before the page knew each entry's volume type.
    expect(recorder.find('POST', '/drive/photos/volumes/')).toEqual([]);
    expect(consoleErrors.filter((e) => /photo volume|photos\/volumes/i.test(e))).toEqual([]);
});
