/**
 * Screenshots of the organization console pages (Overview, Single sign-on, Outside sharing)
 * in English and in Arabic, for .github/workflows/pr-screenshots.yml. It is copied into the
 * pull request's e2e/tests and run against a local server that start-server.sh and
 * sharing-users.sh set up (alice, the admin of "Acme", with bob and carol as members).
 *
 *   SHOTS_DIR=/tmp/shots API_TARGET=http://127.0.0.1:8080 E2E_USERNAME=alice E2E_PASSWORD=... \
 *   npx playwright test tests/zz-pr-screenshots.spec.ts --reporter=list
 */
import { type Page, expect, test } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { join } from 'node:path';

const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;
const admin = { user: process.env.E2E_USERNAME || 'alice', pass: process.env.E2E_PASSWORD || '' };
const shots = process.env.SHOTS_DIR || join(process.cwd(), 'test-results', 'pr-screenshots');

const pages = [
    { name: 'overview', path: '/u/0/drive/organization-overview', ready: '[data-testid="org-overview-cards"]' },
    { name: 'single-sign-on', path: '/u/0/drive/single-sign-on', ready: 'main h1, [data-testid="org-sso-none"], [data-testid="org-scim"]' },
    { name: 'outside-sharing', path: '/u/0/drive/outside-sharing', ready: '[data-testid="outside-sharing-policy"]' },
    { name: 'sessions-and-devices', path: '/u/0/drive/sessions-and-devices', ready: '[data-testid="sessions-max-hours"]' },
];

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
    await page.waitForURL(/\/u\/\d|\/apps/, { timeout: 60_000 });
};

// sharing-users.sh has already made alice an organization admin; this only steps in if the
// server wants multi-user support turned on first.
const ensureOrganization = async (page: Page) => {
    await page.goto(`${accountURL}/u/0/drive/multi-user-support`);
    const enable = page.getByRole('button', { name: 'Enable multi-user support' });
    const users = page.getByRole('link', { name: /^Users( and addresses)?$/ });
    await expect(enable.or(users).first()).toBeVisible({ timeout: 30_000 });
    if (await enable.isVisible()) {
        await enable.click();
        await reauth(page, admin.pass);
        await page.locator('#organization-name').fill('Acme');
        await page.getByRole('dialog').getByRole('button', { name: 'Submit' }).click();
        await expect(page.getByText('Organization activated')).toBeVisible({ timeout: 30_000 });
    }
};

const setLanguage = async (page: Page, title: string) => {
    await page.goto(`${accountURL}/u/0/drive/language-time`);
    const select = page.locator('#languageSelect');
    await expect(select).toBeVisible({ timeout: 30_000 });
    if ((await select.innerText()).trim() === title) {
        return;
    }
    const saved = page.waitForResponse(
        (r) => r.url().includes('/core/v4/settings/locale') && r.request().method() === 'PUT',
        { timeout: 30_000 }
    );
    await select.click();
    // The list is a dropdown of buttons in this version of the client, options in others.
    await page.locator(`[role=option][title="${title}"], button[title="${title}"]`).first().click();
    expect((await saved).status()).toBe(200);
};

const shoot = async (page: Page, lang: string) => {
    for (const p of pages) {
        await page.goto(`${accountURL}${p.path}`);
        await expect(page.locator(p.ready).first()).toBeVisible({ timeout: 30_000 });
        await page.waitForLoadState('networkidle').catch(() => {});
        // Let the last requests render and any toast fade.
        await page.waitForTimeout(1500);
        // The settings pages scroll inside their own panel, so a full-page shot is only the
        // window: the tall window above is what fits the whole page in.
        await page.screenshot({ path: join(shots, `${p.name}-${lang}.png`) });
    }
};

test('organization console pages in English and Arabic', async ({ browser }) => {
    test.setTimeout(300_000);
    mkdirSync(shots, { recursive: true });
    const context = await browser.newContext({ viewport: { width: 1400, height: 1700 } });
    const page = await context.newPage();

    await signIn(page);
    await ensureOrganization(page);

    await shoot(page, 'en');

    await setLanguage(page, 'عربي');
    await page.reload();
    await expect(page.locator('html')).toHaveAttribute('dir', 'rtl', { timeout: 30_000 });
    await shoot(page, 'ar');

    await setLanguage(page, 'English').catch(() => {});
    await context.close();
});
