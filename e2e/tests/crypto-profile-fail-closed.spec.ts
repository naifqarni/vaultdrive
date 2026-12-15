/**
 * The web client fails closed on the crypto profile (docs/crypto-cnsa.md): when it cannot read
 * the profile (GET /core/v4/crypto/profile) it makes no key at all, instead of falling back to
 * the standard profile. Once the route answers again, the next load goes on as usual.
 *
 * It needs an account without post-quantum keys and without a volume: E2E_PQ_USERNAME and
 * E2E_PQ_PASSWORD, a fresh user (scripts/pq-user.sh makes one). Without them it is skipped.
 */
import { type Page, expect, test } from '@playwright/test';

import { handleOnboarding } from './helpers';

const username = process.env.E2E_PQ_USERNAME || '';
const password = process.env.E2E_PQ_PASSWORD || '';

const signIn = async (page: Page) => {
    await page.goto('/login');
    await page.locator('#username').fill(username);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(password);
    await page.keyboard.press('Enter');
};

test('no key is made while the crypto profile cannot be read', async ({ page }) => {
    test.skip(!username || !password, 'Set E2E_PQ_USERNAME and E2E_PQ_PASSWORD (a fresh user: scripts/pq-user.sh).');

    // Every request that carries a private key, and every call that would store one.
    const keyUploads: string[] = [];
    let profileAsked = 0;
    page.on('request', (r) => {
        const path = new URL(r.url()).pathname;
        if (path.endsWith('/core/v4/crypto/profile')) {
            profileAsked++;
        }
        if (r.method() === 'GET' || path.includes('/auth/')) {
            return;
        }
        if ((r.postData() || '').includes('BEGIN PGP PRIVATE KEY BLOCK')) {
            keyUploads.push(`${r.method()} ${path}`);
        }
    });

    let broken = true;
    await page.route('**/core/v4/crypto/profile', (route) =>
        broken ? route.fulfill({ status: 503, contentType: 'application/json', body: '{"Code":503,"Error":"down"}' }) : route.continue()
    );

    await handleOnboarding(page);
    await signIn(page);
    // Signed in, and given the time the upgrade and the first volume take when all is well.
    await expect.poll(() => profileAsked, { timeout: 90_000 }).toBeGreaterThan(0);
    await page.waitForTimeout(20_000);
    expect(keyUploads, 'keys sent while the profile was unreadable').toEqual([]);
    await page.screenshot({ path: 'results/crypto-profile-fail-closed.png' });

    // The profile can be read again: the next load makes the keys.
    broken = false;
    await page.reload();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 90_000 });
    expect(keyUploads.some((k) => k === 'POST /api/core/v4/keys/user' || k.endsWith('/core/v4/keys/user'))).toBe(true);
    expect(keyUploads.some((k) => k.endsWith('/drive/volumes'))).toBe(true);
});
