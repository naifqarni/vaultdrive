/**
 * A fresh on-premises install (deploy/onprem/install.sh), from the outside: sign up on the
 * Account app, land in Drive, upload a file and download it again, then sign in as the
 * first user the installer created. Runs only with E2E_ONPREM_DOMAIN set; see
 * docs/install.md, "Testing an install":
 *
 *   E2E_ONPREM_DOMAIN=onprem.test E2E_ONPREM_ADDRESS=172.30.0.10 \
 *   E2E_ONPREM_USER=admin E2E_ONPREM_PASSWORD=... \
 *   E2E_BASE_URL=https://drive.onprem.test E2E_ALLOW_REMOTE=1 \
 *   npx playwright test tests/onprem-install.spec.ts --reporter=list
 *
 * E2E_ONPREM_ADDRESS sends every host of the domain to that address without DNS records.
 * The install's certificate is accepted whatever its CA (an internal CA in tests).
 */
import { type Page, expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';

import { ApiRecorder, handleOnboarding, readDownload, row, selectItem } from './helpers';

const domain = process.env.E2E_ONPREM_DOMAIN || '';
const address = process.env.E2E_ONPREM_ADDRESS || '';
const port = process.env.E2E_ONPREM_PORT || '443';
const host = (app: string) => `${app}.${domain}${port === '443' ? '' : `:${port}`}`;
const url = (app: string, path = '/') => `https://${host(app)}${path}`;

test.skip(!domain, 'Set E2E_ONPREM_DOMAIN to test an on-premises install.');
test.describe.configure({ mode: 'serial' });
test.use({
    ignoreHTTPSErrors: true,
    launchOptions: {
        ...(process.env.E2E_CHROMIUM_PATH ? { executablePath: process.env.E2E_CHROMIUM_PATH } : {}),
        args: address ? [`--host-resolver-rules=MAP *.${domain} ${address}`] : [],
    },
});

const run = Date.now().toString(36);
const fileName = `onprem-${run}.txt`;
const fileContent = `uploaded to a fresh install ${run}\n`;

// Every answer from the server during a flow; any 5xx fails it.
const watch = (page: Page) => {
    const recorder = new ApiRecorder();
    recorder.watch(page);
    const errors: string[] = [];
    page.on('response', (r) => {
        if (r.status() >= 500) {
            errors.push(`${r.status()} ${r.request().method()} ${r.url()}`);
        }
    });
    return { recorder, errors };
};

test('sign up on a fresh install, upload and download', async ({ browser }) => {
    const context = await browser.newContext();
    const page = await context.newPage();
    const { recorder, errors } = watch(page);
    const user = `onprem${run}`;
    const password = `onprem sign-up ${run}`;
    try {
        await handleOnboarding(page);
        const domains = page.waitForResponse((r) => r.url().includes('/domains/available'));
        await page.goto(url('account', '/drive/signup'));
        await domains;
        await page.getByText('Get a new encrypted email address').click();
        // The username field is rendered inside the anti-abuse challenge frame.
        await page.frameLocator('iframe[src*="Name=email"]').locator('#username').fill(user);
        await page.locator('#password').fill(password);
        const confirm = page.locator('#password-confirm');
        if (await confirm.waitFor({ timeout: 3_000 }).then(() => true, () => false)) {
            await confirm.fill(password);
        }
        await page.getByRole('button', { name: 'Start using Proton Drive now' }).click();

        await expect(page.getByText('Save your recovery phrase to continue')).toBeVisible({ timeout: 60_000 });
        await page.locator('label:has(input[type="checkbox"])').first().click();
        await page.getByRole('button', { name: 'Continue', exact: true }).click();
        await expect(page.getByText('Set a display name')).toBeVisible();
        await page.getByRole('button', { name: 'Continue', exact: true }).click();

        // The Account app hands the session to Drive on its own host.
        await page.waitForURL((u) => u.host === host('drive') && u.pathname.startsWith('/u/'), { timeout: 60_000 });
        await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });

        const [chooser] = await Promise.all([
            page.waitForEvent('filechooser'),
            page.getByTestId('toolbar-upload-file').click(),
        ]);
        await chooser.setFiles({ name: fileName, mimeType: 'text/plain', buffer: Buffer.from(fileContent) });
        await expect(row(page, fileName)).toBeVisible({ timeout: 60_000 });

        // After a reload the file comes from the server, and its bytes decrypt to what was sent.
        await page.reload();
        await selectItem(page, fileName);
        const download = await readDownload(page, () => page.getByTestId('toolbar-download').click());
        expect(download.name).toBe(fileName);
        expect(readFileSync(download.path, 'utf8')).toBe(fileContent);
        expect(errors, 'server errors').toEqual([]);
    } finally {
        await recorder.attach(test.info());
        await context.close();
    }
});

test('sign in as the first user the installer made', async ({ browser }) => {
    const user = process.env.E2E_ONPREM_USER;
    const password = process.env.E2E_ONPREM_PASSWORD;
    test.skip(!user || !password, 'Set E2E_ONPREM_USER and E2E_ONPREM_PASSWORD (install.sh --first-user).');
    const context = await browser.newContext();
    const page = await context.newPage();
    const { recorder, errors } = watch(page);
    try {
        // Drive sends a browser without a session to the Account app, which sends it back.
        await handleOnboarding(page);
        await page.goto(url('drive'));
        await page.waitForURL((u) => u.host === host('account'), { timeout: 60_000 });
        await page.locator('#username').fill(user!);
        // The sign-in form asks for the password on a second step.
        if (!(await page.locator('#password').isVisible())) {
            await page.getByRole('button', { name: 'Continue', exact: true }).click();
        }
        await page.locator('#password').fill(password!);
        await page.getByRole('button', { name: /^(Sign in|Continue)$/ }).click();
        await handleOnboarding(page);
        await page.waitForURL((u) => u.host === host('drive') && u.pathname.startsWith('/u/'), { timeout: 60_000 });
        await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
        expect(errors, 'server errors').toEqual([]);
    } finally {
        await recorder.attach(test.info());
        await context.close();
    }
});
