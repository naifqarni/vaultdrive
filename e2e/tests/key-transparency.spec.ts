/**
 * Key transparency in the real web client (docs/key-transparency.md, phase 4): the Account app's
 * self-audit and Drive's key lookups verify keys against this server's log, with Proton's own
 * verification code (web/scripts/key-transparency.mjs only points it at the server's KT domain
 * and VRF key).
 *
 *   1. An honest server: the apps fetch the epochs and proofs, and nothing fails verification.
 *   2. A server that lies about an epoch (here the browser rewrites the epochs it receives, as a
 *      compromised server would answer): the self-audit catches it.
 *
 * ci-run.sh key-transparency runs it with Pebble, Let's Encrypt's test authority, issuing the
 * epoch certificates, and a test build of the apps (E2E_KT_TEST=1 npm run build:client) that trusts Pebble's root and
 * logs key transparency errors to the console, since Pebble's certificates carry no SCTs.
 *
 * Needs the Account app (E2E_BUILD_ACCOUNT=1).
 */
import { type Browser, type Page, expect, test } from '@playwright/test';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;

test.describe.configure({ mode: 'serial' });
test.skip(!username || !password, 'set E2E_USERNAME and E2E_PASSWORD');
test.skip(!process.env.KT_TEST_ROOTS, 'run by ci-run.sh key-transparency (KT_TEST_ROOTS)');

interface Watch {
    page: Page;
    ktErrors: string[];
    proofs: number[];
    epochs: number[];
}

const open = async (browser: Browser, tamper: boolean): Promise<Watch> => {
    const context = await browser.newContext({ viewport: { width: 1400, height: 900 } });
    const page = await context.newPage();
    const w: Watch = { page, ktErrors: [], proofs: [], epochs: [] };
    page.on('console', (m) => {
        if (m.text().includes('[KeyTransparency]')) {
            w.ktErrors.push(m.text());
        }
    });
    page.on('response', (r) => {
        const path = new URL(r.url()).pathname;
        if (/^\/api\/kt\/v1\/epochs\/\d+\/proof/.test(path)) {
            w.proofs.push(r.status());
        } else if (/^\/api\/kt\/epochs/.test(path)) {
            w.epochs.push(r.status());
        }
    });
    if (tamper) {
        // A server showing a tree it did not publish: the chain hash no longer follows from
        // the tree hash, and the certificate no longer names it.
        await page.route(/\/api\/kt\/epochs(\/\d+)?(\?.*)?$/, async (route) => {
            // Fetched from Node, which does not resolve *.localhost; the API is the same on any host.
            const url = new URL(route.request().url());
            url.hostname = '127.0.0.1';
            const res = await route.fetch({ url: url.toString() });
            const body = await res.json();
            const flip = (e: { TreeHash: string }) => {
                e.TreeHash = (e.TreeHash[0] === '0' ? '1' : '0') + e.TreeHash.slice(1);
            };
            if (Array.isArray(body.Epochs)) {
                body.Epochs.forEach(flip);
            } else if (body.Epoch) {
                flip(body.Epoch);
            } else if (body.TreeHash) {
                flip(body);
            }
            await route.fulfill({ response: res, json: body });
        });
    }
    await page.goto(`${accountURL}/login`);
    await page.locator('#username').fill(username);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(password);
    await page.keyboard.press('Enter');
    await page.waitForURL(/\/u\/\d|\/apps/, { timeout: 60_000 });
    // The Account app runs the self-audit of the user's own addresses.
    await page.goto(`${accountURL}/u/0/mail/encryption-keys`);
    await expect(page.getByRole('heading', { name: 'Encryption and keys', level: 1 })).toBeVisible({ timeout: 60_000 });
    return w;
};

test('the server gives the apps its KT domain and VRF key, and turns key transparency on', async ({ page }) => {
    // Through the browser, which resolves *.localhost.
    await page.goto(`${accountURL}/login`);
    const get = (path: string) => page.evaluate(async (p) => (await fetch(p)).text(), path);
    const config = await get('/api/kt/config.js');
    expect(config).toMatch(/^window\.__vaultdriveKT = \{"domain":"kt\.vaultdrive\.localhost","vrfKey":"[0-9a-f]{64}"\};/);
    const flags = JSON.parse(await get('/api/feature/v2/frontend'));
    const names = flags.toggles.map((t: { name: string }) => t.name);
    expect(names).toEqual(expect.arrayContaining(['KeyTransparencyLogOnly', 'KeyTransparencyShowUI']));
});

test('an honest server: the self-audit verifies the epochs and proofs', async ({ browser }) => {
    test.setTimeout(420_000);
    // The first sign-ins make the user's keys, then the address's keys and key list. The server
    // checks each minute whether an epoch is due (every 15 s here), so within a minute the list
    // is in an epoch. The self-audit runs at sign-in and then waits hours (its result is kept in
    // local storage), so a new browser signs in again until one's self-audit proves the list.
    let w = await open(browser, false);
    for (let attempt = 1; ; attempt++) {
        const proved = await expect
            .poll(() => w.proofs.filter((s) => s === 200).length, { timeout: 75_000, intervals: [2000] })
            .toBeGreaterThan(0)
            .then(() => true, () => false);
        if (proved) {
            break;
        }
        expect(w.ktErrors, 'no key transparency errors while the list waits for an epoch').toEqual([]);
        expect(attempt, 'a self-audit that proves the key list').toBeLessThan(5);
        await w.page.context().close();
        w = await open(browser, false);
    }
    expect(w.epochs.length).toBeGreaterThan(0);
    await w.page.waitForTimeout(5000);
    expect(w.ktErrors, 'no key transparency errors').toEqual([]);
    await w.page.context().close();
});

test('a server that lies about an epoch is caught', async ({ browser }) => {
    test.setTimeout(240_000);
    const w = await open(browser, true);
    await expect.poll(() => w.ktErrors.length, { timeout: 150_000, intervals: [2000] }).toBeGreaterThan(0);
    expect(w.ktErrors.join('\n')).toMatch(/[Cc]hain hash|alternative name|certificate/);
    await w.page.context().close();
});
