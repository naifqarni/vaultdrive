/**
 * The Account app's "Sessions and devices" page (web/org-sessions), driven against the server:
 * an administrator sets up an organization, sets the session length and a browser limit, sees
 * where they are signed in (this browser and a second one), and signs the second one out.
 *
 *   API_TARGET=http://127.0.0.1:8099 PORT=4199 E2E_USERNAME=alice E2E_PASSWORD=... \
 *   npx playwright test tests/org-sessions.spec.ts --reporter=list
 *
 * The account must administer an organization or be able to set one up (multi-user support).
 * Screenshots go to test-results/org-sessions/.
 */
import { type Page, expect, test } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { signedIn } from './helpers';

const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;
const admin = { user: process.env.E2E_USERNAME || '', pass: process.env.E2E_PASSWORD || '' };
const shots = join(dirname(fileURLToPath(import.meta.url)), '..', 'test-results', 'org-sessions');

test.skip(!admin.user, 'set E2E_USERNAME/E2E_PASSWORD');

const reauth = async (page: Page, pass: string) => {
    const prompt = page.getByRole('dialog').filter({ hasText: 'confirm it’s really you' });
    const button = prompt.getByRole('button', { name: 'Authenticate' });
    if (!(await button.waitFor({ timeout: 6000 }).then(() => true, () => false))) {
        return;
    }
    await prompt.getByPlaceholder('Password').fill(pass);
    await button.click();
    await button.waitFor({ state: 'detached', timeout: 30_000 });
};

const signIn = async (page: Page) => {
    await page.goto(`${accountURL}/login`);
    await page.locator('#username').fill(admin.user);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(admin.pass);
    await page.keyboard.press('Enter');
    if (process.env.E2E_ACCOUNT_ONLY === '1') {
        // Without Drive's SSO build: the Account app's own session is enough here.
        await page.waitForURL((u) => !u.pathname.startsWith('/login'), { timeout: 60_000 }).catch(() => {});
        await page.waitForTimeout(3000);
        await page.goto(`${accountURL}/u/0/drive/account-password`);
        await expect(page.locator('#username')).toHaveCount(0, { timeout: 30_000 });
        return;
    }
    await signedIn(page);
};

const setUpOrganization = async (page: Page) => {
    await page.goto(`${accountURL}/u/0/drive/multi-user-support`);
    const enable = page.getByRole('button', { name: /^(Set up organization|Enable multi-user support)$/ });
    const users = page.getByRole('link', { name: /^Users( and addresses)?$/ });
    await expect(enable.or(users).first()).toBeVisible({ timeout: 30_000 });
    if (await enable.isVisible()) {
        await enable.click();
        await reauth(page, admin.pass);
        await page.locator('#organization-name').fill('Sessions test');
        await page.getByRole('dialog').getByRole('button', { name: 'Submit' }).click();
        await expect(page.getByText('Organization activated').first()).toBeVisible({ timeout: 30_000 });
    }
};

test('an administrator sets session rules and signs a browser out', async ({ browser }) => {
    test.setTimeout(240_000);
    mkdirSync(shots, { recursive: true });
    const a = await (await browser.newContext({ viewport: { width: 1400, height: 1000 } })).newPage();
    await signIn(a);
    await setUpOrganization(a);

    // A second browser of the same person.
    const b = await (await browser.newContext({ viewport: { width: 1400, height: 1000 } })).newPage();
    await signIn(b);

    // The page is in the organization's menu.
    await a.goto(`${accountURL}/u/0/drive/sessions-and-devices`);
    await expect(a.getByTestId('sessions-max-hours')).toBeVisible({ timeout: 30_000 });
    await expect(a.getByRole('link', { name: 'Sessions and devices' })).toBeVisible();
    await a.screenshot({ path: join(shots, '1-page.png'), fullPage: true });

    // Session length.
    await a.getByTestId('sessions-max-hours').fill('12');
    await a.getByTestId('sessions-idle-minutes').fill('30');
    await a.getByTestId('sessions-save-length').click();
    await reauth(a, admin.pass);
    await expect(a.getByText(/Now: members 12 hours and 30 minutes/)).toBeVisible({ timeout: 15_000 });

    // A browser limit, well above the two in use.
    await a.getByTestId('sessions-max-browsers').fill('5');
    await a.getByTestId('sessions-save-limits').click();
    await reauth(a, admin.pass);
    await a.waitForTimeout(1000);

    // Reloaded, the values are the server's.
    await a.reload();
    await expect(a.getByTestId('sessions-max-hours')).toHaveValue('12', { timeout: 30_000 });
    await expect(a.getByTestId('sessions-idle-minutes')).toHaveValue('30');
    await expect(a.getByTestId('sessions-max-browsers')).toHaveValue('5');

    // Where they are signed in: this browser (no button) and the other one.
    const select = a.getByTestId('sessions-view-member');
    const own = await select.locator('option').nth(1).getAttribute('value');
    await select.selectOption(own || '');
    const rows = a.locator('table tbody tr').filter({ hasText: 'Browser' });
    await expect(rows).toHaveCount(2, { timeout: 15_000 });
    await rows.first().scrollIntoViewIfNeeded();
    await a.screenshot({ path: join(shots, '2-signed-in.png') });
    const other = rows.filter({ has: a.getByRole('button', { name: 'Sign out' }) });
    await expect(other).toHaveCount(1);
    await other.getByRole('button', { name: 'Sign out' }).click();
    const confirm = a.getByRole('dialog').getByRole('button', { name: 'Sign out' });
    if (await confirm.isVisible({ timeout: 5000 }).catch(() => false)) {
        await confirm.click();
    }
    await reauth(a, admin.pass);
    await expect(rows).toHaveCount(1, { timeout: 15_000 });
    await a.screenshot({ path: join(shots, '3-signed-out.png') });

    // The other browser is signed out.
    await b.reload();
    await expect(b.locator('#username')).toBeVisible({ timeout: 30_000 });
});

const fillSignIn = async (page: Page, prefix = '') => {
    await page.goto(`${accountURL}${prefix}/login`);
    await page.locator('#username').fill(admin.user);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(admin.pass);
    await page.keyboard.press('Enter');
};

// At the browser limit, the "Session limit reached" page lists the other browser and signs out just
// that one; it offers nothing to buy. In English on a wide screen, then in Arabic on a phone.
test('at the limit, the person signs out one browser from the page', async ({ browser }) => {
    test.setTimeout(300_000);
    mkdirSync(shots, { recursive: true });
    const a = await (await browser.newContext({ viewport: { width: 1400, height: 1000 } })).newPage();
    await signIn(a);
    await setUpOrganization(a);
    await a.goto(`${accountURL}/u/0/drive/sessions-and-devices`);
    // Only this browser stays signed in (the test above left others).
    const select = a.getByTestId('sessions-view-member');
    await expect(select.locator('option').nth(1)).toBeAttached({ timeout: 30_000 });
    await select.selectOption((await select.locator('option').nth(1).getAttribute('value')) || '');
    const rows = a.locator('table tbody tr');
    await expect(rows.first()).toBeVisible({ timeout: 15_000 });
    for (let i = 0; i < 10; i++) {
        const button = rows.getByRole('button', { name: 'Sign out' }).first();
        if (!(await button.isVisible().catch(() => false))) {
            break;
        }
        const before = await rows.count();
        await button.click();
        const confirm = a.getByRole('dialog').getByRole('button', { name: 'Sign out' });
        if (await confirm.isVisible({ timeout: 5000 }).catch(() => false)) {
            await confirm.click();
        }
        await reauth(a, admin.pass);
        await expect(rows).toHaveCount(before - 1, { timeout: 15_000 });
    }
    await a.getByTestId('sessions-max-browsers').fill('1');
    await a.getByTestId('sessions-save-limits').click();
    await reauth(a, admin.pass);
    await a.reload();
    await expect(a.getByTestId('sessions-max-browsers')).toHaveValue('1', { timeout: 30_000 });

    // A second browser, wide screen, English. (An administrator's browser is held, never refused.)
    const b = await (await browser.newContext({ viewport: { width: 1400, height: 900 } })).newPage();
    await fillSignIn(b);
    await expect(b.getByRole('heading', { name: 'Session limit reached' })).toBeVisible({ timeout: 60_000 });
    const list = b.getByTestId('vd-session-choice');
    await expect(list.locator('li')).toHaveCount(1, { timeout: 15_000 });
    await expect(b.getByText(/Upgrade/)).toHaveCount(0);
    await expect(b.getByText(/Account settings/)).toHaveCount(0);
    await b.screenshot({ path: join(shots, '4-limit-wide-en.png') });
    await list.getByRole('button', { name: 'Sign out' }).click();
    await expect(b.getByRole('heading', { name: 'Signed out' })).toBeVisible({ timeout: 15_000 });
    await b.screenshot({ path: join(shots, '5-limit-signed-out-en.png') });
    // The first browser is signed out; the second goes on.
    await a.reload();
    await expect(a.locator('#username')).toBeVisible({ timeout: 30_000 });
    await b.getByRole('button', { name: /^Continue to/ }).click();
    await expect(b.getByRole('heading', { name: 'Session limit reached' })).toHaveCount(0, { timeout: 30_000 });
    // Let the app it continues to finish signing in (the fork is pulled on the way) before going
    // elsewhere: a navigation started mid-way aborts, and leaves this browser on the sign-in page.
    await signedIn(b);

    // The account's language is Arabic (the page follows it once signed in).
    await b.goto(`${accountURL}/u/0/drive/language-time`);
    const lang = b.locator('#languageSelect');
    await lang.waitFor({ timeout: 30_000 });
    const saved = b.waitForResponse((r) => r.url().includes('/core/v4/settings/locale') && r.request().method() === 'PUT', {
        timeout: 30_000,
    });
    await lang.click();
    await b.locator('[role=option][title="عربي"], button[title="عربي"]').first().click();
    expect((await saved).status()).toBe(200);

    // A third browser, a phone in Arabic: the list shows the second one.
    const ctx = await browser.newContext({
        viewport: { width: 390, height: 844 },
        deviceScaleFactor: 2,
        isMobile: true,
        hasTouch: true,
        locale: 'ar-SA',
    });
    // The language the sign-in pages read when the address has none (the redirects between the
    // apps drop the /ar prefix), as a language choice the browser kept.
    await ctx.addCookies([{ name: 'Locale', value: 'ar_SA', url: accountURL }]);
    const p = await ctx.newPage();
    await fillSignIn(p, '/ar');
    await expect(p.getByTestId('vd-session-choice').locator('li')).toHaveCount(1, { timeout: 60_000 });
    await expect(p.locator('html')).toHaveAttribute('dir', 'rtl');
    await expect(p.getByRole('heading', { name: 'بلغت الحد الأقصى للجلسات' })).toBeVisible();
    await p.screenshot({ path: join(shots, '6-limit-phone-ar.png') });
});
