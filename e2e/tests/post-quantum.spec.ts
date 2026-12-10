/**
 * Post-quantum keys (docs/crypto.md, section 10), end to end:
 *  - the Account app's Encryption and keys page offers "Enable post-quantum protection";
 *  - the opt-in asks for the password, turns SupportPgpV6Keys on, adds a v6 user key, re-encrypts
 *    the address key tokens to it and adds a v6 address key;
 *  - the address then lists the v6 key first, next to the v4 one;
 *  - Drive, signed in as that user, creates a folder, uploads a file and downloads it intact.
 *
 * The opt-in cannot be undone, so it runs on its own account: E2E_PQ_USERNAME and
 * E2E_PQ_PASSWORD, a fresh user (scripts/pq-user.sh makes one). Without them it is skipped.
 * Screenshots: results/post-quantum-*.png.
 */
import { type Page, expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';

import { ApiRecorder, handleOnboarding, openFolder, readDownload, row, selectItem } from './helpers';

const username = process.env.E2E_PQ_USERNAME || '';
const password = process.env.E2E_PQ_PASSWORD || '';
const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;

const run = Date.now().toString(36);
const folderName = `e2e-pq-${run}`;
const fileName = `pq-${run}.txt`;
const fileContent = `post-quantum ${run}\n`.repeat(2000);

test.describe.configure({ mode: 'serial' });

/** The OpenPGP version of the first key in an armored key block. */
const armoredKeyVersion = (armored: string): number => {
    const body = armored
        .split('\n')
        .filter((line) => line && !line.startsWith('-----') && !line.startsWith('=') && !line.includes(':'))
        .join('');
    const data = Buffer.from(body, 'base64');
    // A new-format packet header: tag byte, then a 1, 2 or 5 byte length.
    const first = data[1];
    const lengthBytes = first < 192 ? 1 : first < 224 ? 2 : 5;
    return data[1 + lengthBytes];
};

const signIn = async (page: Page, url: string) => {
    await page.goto(url);
    await page.locator('#username').fill(username);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(password);
    await page.keyboard.press('Enter');
};

test.beforeEach(() => {
    test.skip(!username || !password, 'Set E2E_PQ_USERNAME and E2E_PQ_PASSWORD (a fresh user: scripts/pq-user.sh).');
});

test('enable post-quantum protection', async ({ page }) => {
    const recorder = new ApiRecorder();
    recorder.watch(page);
    try {
        await signIn(page, `${accountURL}/login`);
        await page.waitForURL(/\/u\/\d|\/apps/, { timeout: 60_000 });
        await page.goto(`${accountURL}/u/0/mail/encryption-keys`);
        const optIn = page.getByTestId('postQuantumOptIn');
        await expect(optIn).toBeVisible({ timeout: 60_000 });
        await page.screenshot({ path: 'results/post-quantum-settings.png' });
        await optIn.click();

        const confirm = page.locator('.modal-two-dialog').last();
        await expect(confirm).toContainText('Enable post-quantum protection?');
        // "I understand that I will no longer be able to sign in to older versions of Proton apps."
        await confirm.getByRole('checkbox').check();
        await confirm.getByRole('button', { name: 'Enable and generate keys' }).click();
        // The password prompt.
        const auth = page.locator('.modal-two-dialog').last();
        await expect(auth).toContainText('Verify it’s you');
        await auth.locator('input[type=password]').fill(password);
        await page.keyboard.press('Enter');

        const addresses = page.waitForResponse(
            (r) => r.url().includes('/core/v4/addresses') && r.request().method() === 'GET' && recorder.find('POST', '/core/v4/keys/address').length > 0,
            { timeout: 120_000 }
        );
        await expect(page.getByText('Post-quantum protection is on')).toBeVisible({ timeout: 120_000 });
        await page.screenshot({ path: 'results/post-quantum-enabled.png' });

        for (const [method, path] of [
            ['PUT', '/core/v4/settings/flags'],
            ['POST', '/core/v4/keys/user'],
            ['PUT', '/core/v4/keys/tokens'],
            ['POST', '/core/v4/keys/address'],
        ]) {
            const calls = recorder.find(method, path);
            expect(calls.length, `${method} ${path} called`).toBeGreaterThan(0);
            expect(calls.every((c) => c.status === 200), `${method} ${path} answered 200`).toBe(true);
        }

        // The address now has a v6 primary key, listed first, and keeps its v4 primary key.
        const { Addresses } = await (await addresses).json();
        const keys = Addresses[0].Keys as { Primary: number; PublicKey: string }[];
        expect(keys.map((k) => armoredKeyVersion(k.PublicKey))).toEqual([6, 4]);
        expect(keys.map((k) => k.Primary)).toEqual([1, 1]);
        await page.getByRole('button', { name: 'Done' }).click();
    } finally {
        await recorder.attach(test.info());
    }
});

test('Drive works with post-quantum keys', async ({ page }) => {
    const recorder = new ApiRecorder();
    recorder.watch(page);
    try {
        await handleOnboarding(page);
        await signIn(page, '/login');
        await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 90_000 });

        await page.getByTestId('toolbar-new-folder').click();
        await page.getByTestId('input-new-folder-name').fill(folderName);
        await page.getByRole('button', { name: 'Create', exact: true }).click();
        await expect(row(page, folderName)).toBeVisible();
        await openFolder(page, folderName);

        const [chooser] = await Promise.all([
            page.waitForEvent('filechooser'),
            page.getByTestId('toolbar-upload-file').click(),
        ]);
        await chooser.setFiles({ name: fileName, mimeType: 'text/plain', buffer: Buffer.from(fileContent) });
        await expect(row(page, fileName)).toBeVisible({ timeout: 60_000 });

        await selectItem(page, fileName);
        const download = await readDownload(page, () => page.getByTestId('toolbar-download').click());
        expect(download.name).toBe(fileName);
        expect(readFileSync(download.path, 'utf8')).toBe(fileContent);
        await page.screenshot({ path: 'results/post-quantum-drive.png' });
    } finally {
        await recorder.attach(test.info());
    }
});
