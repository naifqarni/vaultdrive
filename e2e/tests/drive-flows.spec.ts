/**
 * Real user flows, driven through Proton's Drive web client against the server under test.
 * Each test is one flow, and its title is the flow's name in the report.
 *
 * The flows share one signed-in page and build on each other, so they run in order and a
 * failure stops the ones after it (reported as "not run").
 */
import { type BrowserContext, type Page, expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';

import { ApiRecorder, deleteForever, handleOnboarding, openFolder, readDownload, row, selectItem } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';

const run = Date.now().toString(36);
const folderName = `e2e-${run}`;
const destinationName = `dest-${run}`;
const fileName = `hello-${run}.txt`;
const renamedName = `renamed-${run}.txt`;
const fileContent = `vaultdrive e2e ${run}\n`;

test.describe.configure({ mode: 'serial' });

let context: BrowserContext;
let page: Page;
let folderUrl = '';
let publicUrl = '';
const recorder = new ApiRecorder();

test.beforeAll(async ({ browser }) => {
    context = await browser.newContext();
    page = await context.newPage();
    recorder.watch(page);
    await handleOnboarding(page);
});

test.afterAll(async () => {
    // Leave the account as it was: delete this run's folder (everything the flows made is
    // inside it) for good. E2E_KEEP=1 keeps it for inspection.
    test.setTimeout(180_000);
    if (page && process.env.E2E_KEEP !== '1') {
        const names = [folderName, ...(process.env.E2E_CLEAN_EXTRA || '').split(',').filter(Boolean)];
        await deleteForever(page, names).catch(async (e) => {
            console.warn(`cleanup of ${names.join(', ')} failed: ${e}`);
            await page.screenshot({ path: test.info().outputPath('cleanup-failed.png') }).catch(() => {});
        });
    }
    await context?.close();
});

test.beforeEach(() => {
    recorder.reset();
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
});

test('sign up', async () => {
    // The standalone Drive build has no sign-up page: Proton keeps sign-up in the separate
    // Account app. Until the rig also builds that app, the account has to exist already.
    test.skip(true, 'Needs the Account app; not part of the standalone Drive build yet.');
});

test('log in', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
});

test('create folder', async () => {
    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(folderName);
    await page.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(row(page, folderName)).toBeVisible();

    await openFolder(page, folderName);
    folderUrl = page.url();
});

test('upload', async () => {
    const [chooser] = await Promise.all([
        page.waitForEvent('filechooser'),
        page.getByTestId('toolbar-upload-file').click(),
    ]);
    await chooser.setFiles({ name: fileName, mimeType: 'text/plain', buffer: Buffer.from(fileContent) });
    await expect(row(page, fileName)).toBeVisible({ timeout: 60_000 });
});

test('download', async () => {
    await selectItem(page, fileName);
    const download = await readDownload(page, () => page.getByTestId('toolbar-download').click());
    expect(download.name).toBe(fileName);
    expect(readFileSync(download.path, 'utf8')).toBe(fileContent);
});

test('rename', async () => {
    await selectItem(page, fileName);
    await page.getByTestId('toolbar-rename').click();
    await page.getByTestId('input-rename').fill(renamedName);
    await page.getByRole('dialog').getByRole('button', { name: 'Rename', exact: true }).click();
    await expect(row(page, renamedName)).toBeVisible();
    await expect(row(page, fileName)).toBeHidden();

    // A reload proves the new name came back from the server, not from local state.
    await page.reload();
    await expect(row(page, renamedName)).toBeVisible();
});

test('move', async () => {
    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(destinationName);
    await page.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(row(page, destinationName)).toBeVisible();

    await selectItem(page, renamedName);
    await page.getByTestId('toolbar-move').click();
    // The destination is inside the current folder: open that folder's branch of the tree.
    const dialog = page.getByRole('dialog');
    const destination = dialog.getByTestId('directorytree-item-name').filter({ hasText: destinationName });
    if (!(await destination.isVisible().catch(() => false))) {
        await dialog.getByRole('button', { name: `Toggle subfolders of ${folderName}` }).click();
    }
    await destination.click();
    await page.getByRole('dialog').getByRole('button', { name: 'Move', exact: true }).click();
    await expect(row(page, renamedName)).toBeHidden();

    await openFolder(page, destinationName);
    await expect(row(page, renamedName)).toBeVisible();
    folderUrl = page.url();
});

test('trash', async () => {
    await selectItem(page, renamedName);
    await page.getByTestId('toolbar-trash').click();
    await expect(row(page, renamedName)).toBeHidden();

    await page.getByRole('link', { name: 'Trash' }).click();
    await expect(row(page, renamedName)).toBeVisible();
});

test('restore', async () => {
    await selectItem(page, renamedName);
    await page.getByTestId('toolbar-restore').click();
    await expect(row(page, renamedName)).toBeHidden();

    await page.goto(folderUrl);
    await expect(row(page, renamedName)).toBeVisible();
});

test('share', async () => {
    await selectItem(page, renamedName);
    await page.getByTestId('toolbar-share-link').click();
    const section = page.getByTestId('share-modal-shareWithAnyoneSection');
    await expect(section).toBeVisible();
    // The switch is a visually hidden checkbox inside a <label>; click the label like a user.
    await section.locator('label:has(input[type="checkbox"])').first().click();
    await expect(section.getByRole('checkbox')).toBeChecked({ timeout: 60_000 });

    const link = page.getByTestId('share-anyone-url');
    await expect(link).toHaveValue(/\/urls\/[^#]+#.+/);
    publicUrl = await link.inputValue();
    await page.keyboard.press('Escape');
    await expect(section).toBeHidden();
});

test('open public link', async ({ browser }) => {
    // The client builds the link for Proton's production host. Keep the token and the key
    // (the part after #, which never reaches the server) and open them on the rig's origin.
    const { pathname, hash } = new URL(publicUrl);

    // A fresh context: no session, as for somebody who only received the link.
    const guestContext = await browser.newContext();
    const guest = await guestContext.newPage();
    const guestRecorder = new ApiRecorder();
    guestRecorder.watch(guest);
    try {
        await guest.goto(`${pathname}${hash}`);
        await expect(guest.getByText(renamedName).first()).toBeVisible({ timeout: 60_000 });
        const download = await readDownload(guest, async () => {
            // A single file has a plain Download button; with virus scanning on it opens a menu.
            await guest.getByRole('button', { name: 'Download', exact: true }).first().click();
            const item = guest.getByTestId('download-button');
            await item
                .waitFor({ timeout: 3_000 })
                .then(() => item.click())
                .catch(() => {});
        });
        expect(readFileSync(download.path, 'utf8')).toBe(fileContent);
    } finally {
        await guestRecorder.attach(test.info());
        await guestContext.close();
    }
});
