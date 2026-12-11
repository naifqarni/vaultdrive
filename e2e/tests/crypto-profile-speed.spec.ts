/**
 * Speed of a crypto profile (docs/crypto-cnsa.md): signs in, uploads many small files at once
 * through the real web client, then opens the folder fresh and times until every name is shown
 * (each name needs its node key unlocked and the name decrypted). Run it once against a server
 * with VAULTDRIVE_CRYPTO_PROFILE=standard and once with cnsa, with an account whose keys are of
 * that profile, and compare.
 *
 * Opt in with E2E_PROFILE_BENCH=1. Settings:
 *   E2E_PROFILE_FILES  number of small files (default 50)
 *   E2E_PROFILE_ROUNDS times the folder is opened fresh; the median is reported (default 5)
 * Results go to stdout and to results/crypto-profile-speed-<profile>.json.
 */
import { type Page, expect, test } from '@playwright/test';
import { randomBytes } from 'node:crypto';
import { mkdirSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

import { deleteForever, handleOnboarding, openFolder, row } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const count = Number(process.env.E2E_PROFILE_FILES || 50);
const rounds = Number(process.env.E2E_PROFILE_ROUNDS || 5);
const run = Date.now().toString(36);
const folderName = `e2e-profile-${run}`;
const names = Array.from({ length: count }, (_, i) => `f${String(i).padStart(3, '0')}-${run}.txt`);

test.describe.configure({ mode: 'serial' });
test.skip(process.env.E2E_PROFILE_BENCH !== '1', 'Set E2E_PROFILE_BENCH=1 to measure a crypto profile.');

const results: Record<string, unknown> = {};
let page: Page;

test.beforeAll(async ({ browser }) => {
    // Tall enough that the list renders every row without scrolling.
    page = await (await browser.newContext({ viewport: { width: 1280, height: 200 + 50 * count } })).newPage();
    await handleOnboarding(page);
});

test.afterAll(async () => {
    test.setTimeout(180_000);
    if (page && process.env.E2E_KEEP !== '1') {
        await deleteForever(page, [folderName]).catch((e) => console.warn(`cleanup failed: ${e}`));
    }
    const profile = String(results.profile || 'unknown');
    mkdirSync(path.resolve('results'), { recursive: true });
    writeFileSync(path.resolve('results', `crypto-profile-speed-${profile}.json`), JSON.stringify(results, null, 2) + '\n');
    console.log(`crypto-profile-speed ${JSON.stringify(results)}`);
});

test('sign in and open a folder', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    const profile = page.waitForResponse((r) => r.url().includes('/core/v4/crypto/profile'));
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    results.profile = (await (await profile).json()).Profile;
    const t0 = Date.now();
    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(folderName);
    await page.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(row(page, folderName)).toBeVisible();
    results.createFolderSeconds = (Date.now() - t0) / 1000;
    await openFolder(page, folderName);
});

test('upload many small files at once', async () => {
    test.setTimeout(600_000);
    const dir = path.join(tmpdir(), folderName);
    mkdirSync(dir, { recursive: true });
    const paths = names.map((n) => {
        const p = path.join(dir, n);
        writeFileSync(p, randomBytes(4096));
        return p;
    });
    let commits = 0;
    const allCommitted = new Promise<void>((resolve) => {
        page.on('response', (res) => {
            if (res.request().method() === 'PUT' && /\/revisions\/[^/]+$/.test(new URL(res.url()).pathname) && res.ok()) {
                if (++commits === count) {
                    resolve();
                }
            }
        });
    });
    const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.getByTestId('toolbar-upload-file').click()]);
    const t0 = Date.now();
    await chooser.setFiles(paths);
    await allCommitted;
    const seconds = (Date.now() - t0) / 1000;
    results.uploadFiles = count;
    results.uploadSeconds = seconds;
    results.uploadFilesPerSecond = count / seconds;
    for (const n of [names[0], names[count - 1]]) {
        await expect(row(page, n)).toBeVisible({ timeout: 60_000 });
    }
});

test('open the folder fresh until every name shows', async () => {
    test.setTimeout(600_000);
    const url = page.url();
    const times: number[] = [];
    for (let i = 0; i < rounds; i++) {
        await page.goto('about:blank');
        const t0 = Date.now();
        await page.goto(url);
        for (const n of names) {
            await expect(row(page, n)).toBeVisible({ timeout: 120_000 });
        }
        times.push((Date.now() - t0) / 1000);
    }
    times.sort((a, b) => a - b);
    results.listingItems = count;
    results.listingSecondsAll = times;
    results.listingSecondsMedian = times[Math.floor(times.length / 2)];
});
