/**
 * Real user flows, driven through Proton's Drive web client against the server under test.
 * Each test is one flow, and its title is the flow's name in the report.
 *
 * The flows share one signed-in page and build on each other, so they run in order and a
 * failure stops the ones after it (reported as "not run").
 */
import { type BrowserContext, type Page, expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';
import http from 'node:http';

import { ApiRecorder, deleteForever, handleOnboarding, openFolder, readDownload, row, selectItem, skipRecoveryMethod } from './helpers';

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

// The apps on sibling hosts, as Proton deploys them: the Account app (sign-in, sign-up) on
// account.<domain> and Drive on drive.<domain>. serve-client.mjs answers both on its port.
const domain = 'vaultdrive.localhost';
const port = process.env.E2E_BASE_URL ? new URL(process.env.E2E_BASE_URL).port || '80' : process.env.PORT || '4173';
const hostUrl = (app: string, path = '/') => `http://${app}.${domain}:${port}${path}`;

// GET a path from the proxy for a given host name. Asks 127.0.0.1 with that Host header, since
// Node may not resolve *.localhost the way the browser does. Resolves to '' unless 200.
const fetchFromHost = (app: string, path: string) =>
    new Promise<string>((resolve) => {
        http.get({ host: '127.0.0.1', port, path, headers: { host: `${app}.${domain}:${port}` } }, (res) => {
            let body = '';
            res.on('data', (chunk) => (body += chunk));
            res.on('end', () => resolve(res.statusCode === 200 ? body : ''));
        }).on('error', () => resolve(''));
    });

const accountServed = async () => (await fetchFromHost('account', '/drive/signup')).includes('Sign-up');
// Drive built in SSO mode (E2E_APP_MODE=sso) has no sign-in page of its own; the standalone
// build, which the proxy serves for drive.* when there is no SSO build, has one.
const ssoDriveServed = async () => !(await fetchFromHost('drive', '/login.html')) && !!(await fetchFromHost('drive', '/'));

test('sign up', async ({ browser }) => {
    // Sign-up lives in Proton's Account app (E2E_BUILD_ACCOUNT=1), served for account.* hosts.
    // It hands the new session to Drive on drive.<domain>. Drive built in SSO mode takes it over
    // (a session fork through the API): the flow then expects the file list with no second
    // sign-in. The standalone Drive build cannot, so with it the flow signs in there again.
    // The server must allow sign-up.
    test.skip(!(await accountServed()), 'Account app not served (build it with E2E_BUILD_ACCOUNT=1).');
    const sso = await ssoDriveServed();
    const accountUrl = hostUrl('account', '/drive/signup');

    const newUser = `e2esu${run}`;
    const newPassword = `e2e sign-up ${run}`;
    const guestContext = await browser.newContext();
    const guest = await guestContext.newPage();
    const guestRecorder = new ApiRecorder();
    guestRecorder.watch(guest);
    try {
        // Until the server names its sign-up domain the form offers a guessed one, which the
        // server refuses; wait for the answer before typing.
        const domains = guest.waitForResponse((r) => r.url().includes('/domains/available'));
        await guest.goto(accountUrl);
        await domains;
        // A username on this server (web/scripts/minimal.mjs, section 7a: Proton's "Get a new
        // encrypted email address").
        await guest.getByText('Sign up with a username instead').click();
        // The username field is rendered inside the anti-abuse challenge frame.
        const username = guest.frameLocator('iframe[src*="Name=email"]').locator('#username');
        await username.fill(newUser);
        await guest.locator('#password').fill(newPassword);
        // Some variants of the form ask for the password twice.
        const confirm = guest.locator('#password-confirm');
        if (await confirm.waitFor({ timeout: 3_000 }).then(() => true, () => false)) {
            await confirm.fill(newPassword);
        }
        await guest.getByRole('button', { name: /^(Start using FSS Drive now|Create account)$/ }).click();

        // No recovery phrase step: the first phrase is made after the post-quantum keys exist,
        // from the Account app (web/scripts/pqc-default.mjs). Display name: keep the suggested one.
        await expect(guest.getByText('Set a display name')).toBeVisible({ timeout: 60_000 });
        await guest.getByRole('button', { name: 'Continue', exact: true }).click();
        await skipRecoveryMethod(guest);

        await handleOnboarding(guest);
        if (sso) {
            // Signed in on Drive's own host, without typing the password again.
            await guest.waitForURL((url) => url.host === `drive.${domain}:${port}` && url.pathname.startsWith('/u/'), { timeout: 60_000 });
            await expect(guest.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
            expect(guest.url()).not.toContain('account.');
        } else {
            await guest.waitForURL(/drive\.vaultdrive\.localhost.*\/login/, { timeout: 60_000 });
            await guest.locator('#username').fill(newUser);
            await guest.locator('#password').fill(newPassword);
            await guest.getByRole('button', { name: 'Sign in' }).click();
            await expect(guest.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
        }
    } finally {
        await guestRecorder.attach(test.info());
        await guestContext.close();
    }
});

test('log in', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
});

test('sign in through the Account app', async ({ browser }) => {
    // Drive in SSO mode on drive.<domain> sends the browser to account.<domain>, which signs in
    // and hands a forked session back to Drive.
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    test.skip(!(await accountServed()) || !(await ssoDriveServed()), 'Needs the Account app and Drive built with E2E_APP_MODE=sso.');
    const ssoContext = await browser.newContext();
    const sso = await ssoContext.newPage();
    const ssoRecorder = new ApiRecorder();
    ssoRecorder.watch(sso);
    try {
        await handleOnboarding(sso);
        await sso.goto(hostUrl('drive'));
        await sso.waitForURL((url) => url.host === `account.${domain}:${port}`, { timeout: 60_000 });
        await sso.locator('#username').fill(username);
        // The sign-in form asks for the password on a second step.
        if (!(await sso.locator('#password').isVisible())) {
            await sso.getByRole('button', { name: 'Continue', exact: true }).click();
        }
        await sso.locator('#password').fill(password);
        await sso.getByRole('button', { name: /^(Sign in|Continue)$/ }).click();
        await sso.waitForURL((url) => url.host === `drive.${domain}:${port}` && url.pathname.startsWith('/u/'), { timeout: 60_000 });
        await expect(sso.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    } finally {
        await ssoRecorder.attach(test.info());
        await ssoContext.close();
    }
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

    await page.getByRole('link', { name: 'Trash', exact: true }).click();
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
    await expect(section.getByRole('checkbox').first()).toBeChecked({ timeout: 60_000 });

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
