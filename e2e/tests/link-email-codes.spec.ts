/**
 * Email codes on public links (internal/server/public_email.go, web/link-email-codes), driven
 * through Proton's Drive web client with vaultdrive's two additions: the owner restricts a
 * public link to one email address in the sharing dialog; a visitor with the link is asked for
 * that address and the code the server mails to it, and only then sees the folder.
 *
 * Run it on its own. The server must send mail to the sink this test runs on E2E_SMTP_PORT:
 *
 *   VAULTDRIVE_SMTP_HOST=127.0.0.1 VAULTDRIVE_SMTP_PORT=2525 VAULTDRIVE_SMTP_SECURITY=none \
 *   VAULTDRIVE_SMTP_FROM=drive@example.test scripts/start-server.sh
 *   E2E_SMTP_PORT=2525 API_TARGET=http://127.0.0.1:8080 E2E_USERNAME=alice E2E_PASSWORD=... \
 *   npx playwright test tests/link-email-codes.spec.ts --reporter=list
 *
 * Screenshots go to results/link-email-codes-*.png. The run's folder is deleted at the end.
 */
import { type BrowserContext, type Page, expect, test } from '@playwright/test';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { ApiRecorder, deleteForever, handleOnboarding, row, selectItem, startMailSink } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const smtpPort = Number(process.env.E2E_SMTP_PORT || 0);
const run = Date.now().toString(36);
const folderName = `e2e-codes-${run}`;
const guestEmail = `guest-${run}@example.com`;
const results = join(dirname(fileURLToPath(import.meta.url)), '..', 'results');

test.describe.configure({ mode: 'serial' });
test.skip(!username || !password || !smtpPort, 'set E2E_USERNAME, E2E_PASSWORD and E2E_SMTP_PORT (see the top of this file)');

let context: BrowserContext;
let page: Page;
let publicUrl = '';
let mail: Awaited<ReturnType<typeof startMailSink>>;
const recorder = new ApiRecorder();

test.beforeAll(async ({ browser }) => {
    mail = await startMailSink(smtpPort);
    context = await browser.newContext({ viewport: { width: 1280, height: 860 } });
    page = await context.newPage();
    recorder.watch(page);
    await handleOnboarding(page);
});

test.afterAll(async () => {
    test.setTimeout(180_000);
    if (page && process.env.E2E_KEEP !== '1') {
        await deleteForever(page, [folderName]).catch((e) => console.warn(`cleanup failed: ${e}`));
    }
    await context?.close();
    mail?.close();
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
    recorder.reset();
});

test('owner restricts a public link to an email address', async () => {
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });

    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(folderName);
    await page.getByRole('button', { name: 'Create', exact: true }).click();
    await selectItem(page, folderName);

    await page.getByTestId('toolbar-share-link').click();
    const section = page.getByTestId('share-modal-shareWithAnyoneSection');
    await section.locator('label:has(input[type="checkbox"])').first().click();
    await expect(section.getByRole('checkbox').first()).toBeChecked({ timeout: 60_000 });
    publicUrl = await page.getByTestId('share-anyone-url').inputValue();

    const restriction = page.getByTestId('link-email-restriction');
    await expect(restriction).toBeVisible();
    await restriction.locator('label:has(input[type="checkbox"])').click();
    await restriction.locator('textarea').fill(guestEmail);
    const saved = page.waitForResponse((r) => r.url().includes('/emails') && r.request().method() === 'PUT');
    await restriction.getByRole('button', { name: 'Save' }).click();
    expect((await saved).status()).toBe(200);
    await expect(page.getByText('Only the listed email addresses can open the link')).toBeVisible();
    await page.getByRole('dialog').screenshot({ path: join(results, 'link-email-codes-dialog.png') });
    await page.keyboard.press('Escape');
});

test('visitor opens the link with an emailed code', async ({ browser }) => {
    const { pathname, hash } = new URL(publicUrl);
    const guestContext = await browser.newContext({ viewport: { width: 1280, height: 860 } });
    const guest = await guestContext.newPage();
    const guestRecorder = new ApiRecorder();
    guestRecorder.watch(guest);
    try {
        await guest.goto(`${pathname}${hash}`);
        const gate = guest.getByTestId('link-email-code');
        await expect(gate.getByText('Verify your email')).toBeVisible({ timeout: 60_000 });
        await guest.screenshot({ path: join(results, 'link-email-codes-email.png') });
        // Nothing about the link was handed out yet.
        await expect(guest.getByText(folderName)).toHaveCount(0);

        await gate.locator('#link-email').fill(guestEmail);
        await gate.getByRole('button', { name: 'Send code' }).click();
        await expect(gate.getByText('Check your inbox')).toBeVisible();
        const code = (await mail.waitFor(guestEmail)).match(/code is:\s+(\d{6})/)?.[1] ?? '';
        expect(code).toMatch(/^\d{6}$/);

        // One box per digit, as for a two-factor code.
        const enter = async (digits: string) => {
            for (let i = 0; i < 6; i++) {
                await gate.locator('input').nth(i).fill(digits[i]);
            }
        };
        // A wrong code is refused.
        const wrong = code === '000000' ? '111111' : '000000';
        await enter(wrong);
        await gate.getByRole('button', { name: 'Verify and open' }).click();
        await expect(gate.getByText('Invalid or expired code')).toBeVisible();

        await enter(code);
        await guest.screenshot({ path: join(results, 'link-email-codes-code.png') });
        await gate.getByRole('button', { name: 'Verify and open' }).click();
        await expect(guest.getByText(folderName).first()).toBeVisible({ timeout: 60_000 });
        await guest.screenshot({ path: join(results, 'link-email-codes-open.png') });

        // A reload keeps working: the grant is a cookie for this link.
        await guest.reload();
        await expect(guest.getByText(folderName).first()).toBeVisible({ timeout: 60_000 });
        await expect(guest.getByTestId('link-email-code')).toHaveCount(0);
    } finally {
        await guestRecorder.attach(test.info());
        await guestContext.close();
    }
});

test('another visitor with the forwarded link is stopped', async ({ browser }) => {
    const { pathname, hash } = new URL(publicUrl);
    const other = await browser.newContext();
    const page2 = await other.newPage();
    try {
        await page2.goto(`${pathname}${hash}`);
        const gate = page2.getByTestId('link-email-code');
        await gate.locator('#link-email').fill(`someone-else-${run}@example.com`);
        await gate.getByRole('button', { name: 'Send code' }).click();
        // Same answer as for a listed address, so the list cannot be probed; no code arrives.
        await expect(gate.getByText('Check your inbox')).toBeVisible();
        await page2.waitForTimeout(1500);
        expect(mail.messages.some((m) => m.toLowerCase().includes(`someone-else-${run}`))).toBe(false);
        await expect(page2.getByText(folderName)).toHaveCount(0);
    } finally {
        await other.close();
    }
    // Leave My files for the cleanup.
    await page.goto('/');
    await expect(row(page, folderName)).toBeVisible({ timeout: 60_000 });
});
