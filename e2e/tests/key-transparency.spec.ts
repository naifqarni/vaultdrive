/**
 * Key transparency in the real web client (docs/key-transparency.md, phase 4): the Account app's
 * self-audit and Drive's key lookups verify keys against this server's log, with Proton's own
 * verification code (web/scripts/key-transparency.mjs only points it at the server's KT domain
 * and VRF key).
 *
 *   1. An honest server: the apps fetch the epochs and proofs, and nothing fails verification.
 *   2. A server that lies about an epoch (here the browser rewrites the epochs it receives, as a
 *      compromised server would answer): the self-audit catches it.
 *   3. The CT log list from the server: the apps fetch it and check Google's signature on it, ignore
 *      one Google did not sign, use a signed one newer than their compiled list and ignore an older
 *      one (the spec signs lists with its own key, which only the test build takes, on loopback).
 *
 * ci-run.sh key-transparency runs it with Pebble, Let's Encrypt's test authority, issuing the
 * epoch certificates, and a test build of the apps (E2E_KT_TEST=1 npm run build:client) that trusts Pebble's root and
 * logs key transparency errors to the console, since Pebble's certificates carry no SCTs.
 *
 * Needs the Account app (E2E_BUILD_ACCOUNT=1).
 */
import { type Browser, type Page, expect, test } from '@playwright/test';
import { generateKeyPairSync, randomBytes, sign } from 'node:crypto';

import { signedIn } from './helpers';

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
    // The test build's "[vaultdrive-kt-test] CT log list: ..." lines: which CT log list the
    // client chose (web/scripts/key-transparency.mjs, KT_E2E_TEST).
    ctLists: string[];
    // The statuses of GET /api/kt/ct-log-list.
    ctListFetches: number[];
}

const open = async (browser: Browser, tamper: boolean, setup?: (page: Page) => Promise<void>): Promise<Watch> => {
    const context = await browser.newContext({ viewport: { width: 1400, height: 900 } });
    const page = await context.newPage();
    const w: Watch = { page, ktErrors: [], proofs: [], epochs: [], ctLists: [], ctListFetches: [] };
    page.on('console', (m) => {
        if (m.text().includes('[KeyTransparency]')) {
            w.ktErrors.push(m.text());
        } else if (m.text().startsWith('[vaultdrive-kt-test] CT log list: ')) {
            w.ctLists.push(m.text().slice('[vaultdrive-kt-test] CT log list: '.length));
        }
    });
    page.on('response', (r) => {
        const path = new URL(r.url()).pathname;
        if (path === '/api/kt/ct-log-list') {
            w.ctListFetches.push(r.status());
        } else if (/^\/api\/kt\/v1\/epochs\/\d+\/proof/.test(path)) {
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
    await setup?.(page);
    await page.goto(`${accountURL}/login`);
    await page.locator('#username').fill(username);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(password);
    await page.keyboard.press('Enter');
    await signedIn(page);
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

// The CT log list from the server (GET /api/kt/ct-log-list, internal/server/kt_ctlist.go): the
// clients check Google's signature on it themselves, with the key compiled into them, and use
// it only when it is newer than their compiled list.

/** A CT log list of the v3 shape the clients check. */
const ctLogList = (timestamp: string) =>
    Buffer.from(
        JSON.stringify({
            version: '999.1',
            log_list_timestamp: timestamp,
            operators: [
                {
                    name: 'vaultdrive test',
                    email: ['kt@vaultdrive.localhost'],
                    logs: [
                        {
                            description: 'vaultdrive test log',
                            log_id: randomBytes(32).toString('base64'),
                            key: randomBytes(91).toString('base64'),
                            url: 'https://ct.vaultdrive.localhost/',
                            mmd: 86400,
                            state: { usable: { timestamp: '2026-01-01T00:00:00Z' } },
                        },
                    ],
                    tiled_logs: [],
                },
            ],
        })
    );

/** Answers GET /api/kt/ct-log-list with list and sig, as a server or mirror could. */
const serveCTLogList = (list: Buffer, sig: Buffer) => async (page: Page) => {
    await page.route(/\/api\/kt\/ct-log-list$/, (route) =>
        route.fulfill({
            json: {
                Code: 1000,
                LogList: list.toString('base64'),
                Signature: sig.toString('base64'),
                LogListTimestamp: JSON.parse(list.toString()).log_list_timestamp,
            },
        })
    );
};

/** A key for the spec to sign lists with, which the test build takes on a loopback host. */
const testLogListKey = () => {
    const { publicKey, privateKey } = generateKeyPairSync('rsa', { modulusLength: 2048 });
    const spki = publicKey.export({ type: 'spki', format: 'der' }).toString('base64');
    return {
        privateKey,
        trust: async (page: Page) => {
            await page.addInitScript((k) => {
                (globalThis as any).__vaultdriveKTTestLogListKey = k;
            }, spki);
        },
    };
};

// Now: newer than any list compiled into the build.
const now = () => new Date().toISOString().replace(/\.\d+Z$/, 'Z');

test("the apps fetch the server's CT log list and check Google's signature on it", async ({ browser }) => {
    test.setTimeout(180_000);
    const w = await open(browser, false);
    await expect.poll(() => w.ctListFetches.length, { timeout: 60_000, intervals: [1000] }).toBeGreaterThan(0);
    // The server fetches Google's list at start-up; without network it has none (404).
    expect([200, 404]).toContain(w.ctListFetches[0]);
    if (w.ctListFetches[0] === 200) {
        // Google's genuine list passes the browser's check of Google's signature, and is the
        // client's choice when newer than the compiled one.
        await expect.poll(() => w.ctLists.length, { timeout: 30_000, intervals: [1000] }).toBeGreaterThan(0);
    }
    expect(w.ktErrors.join('\n')).not.toMatch(/without a valid Google signature/);
    await w.page.context().close();
});

test('a CT log list that Google did not sign is ignored', async ({ browser }) => {
    test.setTimeout(180_000);
    // A newer list the server made up: its signature is not Google's.
    const list = ctLogList(now());
    const w = await open(browser, false, serveCTLogList(list, randomBytes(512)));
    await expect
        .poll(() => w.ktErrors.join('\n'), { timeout: 60_000, intervals: [1000] })
        .toMatch(/the server sent a CT log list without a valid Google signature; ignored/);
    expect(w.ctLists.filter((l) => l.startsWith("the server's"))).toEqual([]);
    await w.page.context().close();
});

test('a validly signed CT log list newer than the compiled one is used', async ({ browser }) => {
    test.setTimeout(180_000);
    const key = testLogListKey();
    const ts = now();
    const list = ctLogList(ts);
    const w = await open(browser, false, async (page) => {
        await key.trust(page);
        await serveCTLogList(list, sign('sha256', list, key.privateKey))(page);
    });
    await expect.poll(() => w.ctLists, { timeout: 60_000, intervals: [1000] }).toContain(`the server's ${ts}`);
    expect(w.ktErrors.join('\n')).not.toMatch(/without a valid Google signature|\[KeyTransparency\] off:/);
    await w.page.context().close();
});

test('a validly signed CT log list older than the compiled one is not used (no rollback)', async ({ browser }) => {
    test.setTimeout(180_000);
    const key = testLogListKey();
    const list = ctLogList('2020-01-01T00:00:00Z');
    const w = await open(browser, false, async (page) => {
        await key.trust(page);
        await serveCTLogList(list, sign('sha256', list, key.privateKey))(page);
    });
    await expect
        .poll(() => w.ctLists.join('\n'), { timeout: 60_000, intervals: [1000] })
        .toMatch(/^compiled \S+, not the server's 2020-01-01T00:00:00Z$/m);
    expect(w.ctLists.filter((l) => l.startsWith("the server's"))).toEqual([]);
    await w.page.context().close();
});
