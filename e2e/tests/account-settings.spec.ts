/**
 * Account settings that Proton files under Mail but that belong to every account: Encryption and
 * keys (account and address keys, post-quantum opt-in, key transparency) and Identity and
 * addresses. The app switcher lists only Drive, Calendar and Docs (GET /core/v4/users/apps), and
 * the Account app sends a page of an app the user can't switch to on to the first one they can,
 * which turned /mail/encryption-keys into the dashboard. web/scripts/account-settings.mjs keeps
 * these two pages; every other Mail page still redirects, and Mail stays out of the switcher.
 *
 *   API_TARGET=http://127.0.0.1:8080 E2E_USERNAME=alice E2E_PASSWORD=... \
 *   npx playwright test tests/account-settings.spec.ts
 *
 * Needs the Account app (E2E_BUILD_ACCOUNT=1). E2E_BRANDED=1 also checks what web/scripts/minimal.mjs
 * takes out of a branded build.
 */
import { type Page, expect, test } from '@playwright/test';

import { signedIn } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;
// Set E2E_BRANDED=1 for a client built with BRAND_DOMAIN (README, "Run it").
const branded = process.env.E2E_BRANDED === '1';

test.describe.configure({ mode: 'serial' });
test.skip(!username || !password, 'set E2E_USERNAME and E2E_PASSWORD');

let page: Page;
const failures: string[] = [];

test.beforeAll(async ({ browser }) => {
    page = await (await browser.newContext({ viewport: { width: 1400, height: 900 } })).newPage();
    page.on('response', (r) => {
        if (r.status() >= 500 && new URL(r.url()).pathname.startsWith('/api/')) {
            failures.push(`${r.request().method()} ${new URL(r.url()).pathname} ${r.status()}`);
        }
    });
    await page.goto(`${accountURL}/login`);
    await page.locator('#username').fill(username);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(password);
    await page.keyboard.press('Enter');
    await signedIn(page);
});

test.afterEach(() => {
    expect(failures, 'no 5xx from the server').toEqual([]);
});

test('Encryption and keys opens and lists the account keys', async () => {
    await page.goto(`${accountURL}/u/0/mail/encryption-keys`);
    await expect(page.getByRole('heading', { name: 'Encryption and keys', level: 1 })).toBeVisible({ timeout: 60_000 });
    // Still there once the app has loaded the available apps and decided about the redirect.
    await page.waitForTimeout(2000);
    expect(new URL(page.url()).pathname).toBe('/u/0/mail/encryption-keys');
    // The key tables: the account's own key and the address keys, each with a fingerprint.
    await expect(page.getByRole('heading', { name: /Account keys/ })).toBeVisible();
    await expect(page.getByText(/^[0-9a-f]{40,64}$/i).first()).toBeVisible({ timeout: 30_000 });
});

test('Identity and addresses opens', async () => {
    await page.goto(`${accountURL}/u/0/mail/identity-addresses`);
    await expect(page.getByRole('heading', { name: 'Identity and addresses', level: 1 })).toBeVisible({ timeout: 60_000 });
    await expect(page.getByText('Display name', { exact: true })).toBeVisible();
    await page.waitForTimeout(2000);
    expect(new URL(page.url()).pathname).toBe('/u/0/mail/identity-addresses');
    // A branded build (build-client.sh with BRAND_DOMAIN, which runs web/scripts/minimal.mjs)
    // has no Mail plan offers, and its address table offers nothing the server can't do.
    if (branded) {
        await expect(page.getByText(/People share files, folders and calendars with you/)).toBeVisible();
        await expect(page.getByText(/Get more addresses|Short domain|Proton Pass/)).toHaveCount(0);
        await expect(page.getByRole('button', { name: /^Edit address/ })).toHaveCount(0);
    }
});

test('other Mail pages still go to Drive, and the switcher has no Mail', async () => {
    await page.goto(`${accountURL}/u/0/mail/filters`);
    await page.waitForURL((url) => !url.pathname.startsWith('/u/0/mail/'), { timeout: 60_000 });
    const apps = await page.evaluate(async () => {
        const res = await fetch('/api/core/v4/users/apps', { credentials: 'include', headers: { 'x-pm-appversion': 'web-account@5.0.999.999' } }).catch(() => null);
        return res && res.ok ? ((await res.json()).Apps as { Product: string }[]).map((a) => a.Product) : null;
    });
    if (apps) {
        expect(apps).not.toContain('Mail');
    }
});

// Proton's paid services and upsells stay out of every Settings page (web/scripts/minimal.mjs).
// Proton moved Sentinel and Dark Web Monitoring into subpages of the Security page's cards in its
// Dec 2026 release, which put them back with "Activate" badges until minimal.mjs hid them by
// subroute id: this catches the next move like it.
const protonServices = /Proton Sentinel|Sentinel|Dark Web Monitoring|Threat protection|Restrict sign-in/;

test('Security shows no Proton services, and their pages redirect to it', async () => {
    await page.goto(`${accountURL}/u/0/drive/security`);
    await expect(page.getByRole('heading', { name: 'Security', level: 1 })).toBeVisible({ timeout: 60_000 });
    // The page's cards are there (two-factor, where you are signed in) before it is read.
    await expect(page.getByText('Two-factor authentication').first()).toBeVisible({ timeout: 30_000 });
    expect(await page.locator('main').innerText()).not.toMatch(protonServices);
    for (const sub of ['sentinel', 'breaches', 'sign-in-restriction']) {
        await page.goto(`${accountURL}/u/0/drive/security/${sub}`);
        await page.waitForURL((url) => url.pathname === '/u/0/drive/security', { timeout: 30_000 });
    }
});

test('no Settings page offers a Proton service or an upgrade', async () => {
    await page.goto(`${accountURL}/u/0/drive/security`);
    await expect(page.getByRole('heading', { name: 'Security', level: 1 })).toBeVisible({ timeout: 60_000 });
    const links = await page.$$eval('nav a[href^="/u/0/"]', (as) => [...new Set(as.map((a) => a.getAttribute('href') || ''))]);
    expect(links.length, 'the Settings sidebar lists its pages').toBeGreaterThan(3);
    const offending: string[] = [];
    for (const href of links) {
        await page.goto(`${accountURL}${href}`);
        await page.locator('main').waitFor({ timeout: 30_000 });
        await page.waitForLoadState('networkidle', { timeout: 10_000 }).catch(() => {});
        const text = await page.locator('main').innerText();
        const hit = text.match(protonServices) || text.match(/\b(Upgrade|Activate)\b/);
        if (hit) {
            offending.push(`${href}: "${hit[0]}"`);
        }
    }
    expect(offending).toEqual([]);
});
