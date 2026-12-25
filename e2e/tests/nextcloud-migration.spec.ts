/**
 * Moving from Nextcloud (web/nextcloud, internal/server/nextcloud.go), end to end against a real
 * Nextcloud server: a throwaway container, never a production one.
 *
 * Setup: the spec fills Nextcloud itself (users, files, shares) through its admin account, then
 * signs in to Drive, answers the first sign-in question, signs in to Nextcloud through Login Flow
 * v2 in the window Drive opens, copies everything, and checks the result: the folder tree, file
 * contents byte for byte, the shares made again, a stop and continue in the middle, a second run
 * that skips everything, and (with E2E_DATA) that no stored block holds a file's plain text.
 *
 *   docker run -d --name nc -p 127.0.0.1:8081:80 -e SQLITE_DATABASE=nc \
 *     -e NEXTCLOUD_ADMIN_USER=ncadmin -e NEXTCLOUD_ADMIN_PASSWORD=nc-admin-pass-123 \
 *     -e NEXTCLOUD_TRUSTED_DOMAINS='127.0.0.1 localhost' nextcloud:stable
 *   VAULTDRIVE_NEXTCLOUD_URL=http://127.0.0.1:8081 scripts/start-server.sh       # a default the page pre-fills
 *   # or, as a VPN-only Nextcloud the person types in (and NC_TYPED_URL, NC_HOST_MAP below):
 *   #   docker exec -u www-data nc php occ config:system:set trusted_domains 5 --value=cloud.ranlab.test
 *   #   VAULTDRIVE_NEXTCLOUD_UPSTREAMS=cloud.ranlab.test=http://127.0.0.1:8081 scripts/start-server.sh
 *   #   NC_TYPED_URL=https://cloud.ranlab.test NC_HOST_MAP='MAP cloud.ranlab.test 127.0.0.1:8081'
 *   # with a demo account on the welcome, start the server with VAULTDRIVE_NEXTCLOUD_DEMO_LOGIN and
 *   # VAULTDRIVE_NEXTCLOUD_DEMO_PASSWORD and pass the same as NC_DEMO_LOGIN and NC_DEMO_PASSWORD.
 *   VAULTDRIVE_PASSWORD='password bob' /tmp/e2edata/vaultdrive user add -data /tmp/e2edata -name bob -email bob@example.test
 *   NC_URL=http://127.0.0.1:8081 NC_ADMIN=ncadmin NC_ADMIN_PASSWORD=nc-admin-pass-123 E2E_DATA=/tmp/e2edata \
 *     API_TARGET=http://127.0.0.1:8080 E2E_USERNAME=alice E2E_PASSWORD='correct horse battery' \
 *     npx playwright test tests/nextcloud-migration.spec.ts --reporter=list
 */
import { type BrowserContext, type Page, devices, expect, test } from '@playwright/test';
import { createHash, randomBytes } from 'node:crypto';
import { readFileSync, readdirSync, statSync } from 'node:fs';
import { join } from 'node:path';

import { deleteForever, handleOnboarding, openFolder, readDownload, row, selectOnly } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const ncURL = (process.env.NC_URL || '').replace(/\/$/, '');
const ncAdmin = process.env.NC_ADMIN || '';
const ncAdminPassword = process.env.NC_ADMIN_PASSWORD || '';
const dataDir = process.env.E2E_DATA || '';
// The address the person types in the migration page. With the server's mapping
// (VAULTDRIVE_NEXTCLOUD_UPSTREAMS=cloud.ranlab.test=http://127.0.0.1:8081) and NC_HOST_MAP
// pointing the browser's Nextcloud window at the container, this runs the VPN-only setup.
const ncTyped = process.env.NC_TYPED_URL || '';
const hostMap = process.env.NC_HOST_MAP || '';
// The demo account the server is started with (VAULTDRIVE_NEXTCLOUD_DEMO_LOGIN and _PASSWORD), if any.
const demoLogin = process.env.NC_DEMO_LOGIN || '';
const demoPassword = process.env.NC_DEMO_PASSWORD || '';

// NC_MOBILE=1 runs as an iPhone (its user agent, screen and touch).
const mobile = process.env.NC_MOBILE === '1';
const { defaultBrowserType: _, ...iphone } = devices['iPhone 13'];

if (hostMap) {
    test.use({
        launchOptions: {
            ...(process.env.E2E_CHROMIUM_PATH ? { executablePath: process.env.E2E_CHROMIUM_PATH } : {}),
            args: [`--host-resolver-rules=${hostMap}`],
        },
    });
}

const run = Date.now().toString(36);
const ncUser = `${username}-${run}`.replace(/[^a-zA-Z0-9_.@-]/g, '');
const ncPassword = `nc-${randomBytes(9).toString('hex')}`;
const shareUser = process.env.NC_SHARE_WITH || 'bob';
const marker = `plaintext-marker-${run}-${randomBytes(6).toString('hex')}`;

// The Nextcloud tree, as path -> content (folders end with /).
const big = randomBytes(21 * 1024 * 1024 + 123);
const files: Record<string, Buffer> = {
    '/Readme.md': Buffer.from(`# Readme\n${marker}\n`),
    '/Projects/report é ü.txt': Buffer.from(`Quarterly report ${marker}\n`),
    '/Projects/Deep/a/b/c/notes.txt': Buffer.from('deep notes\n'),
    '/Projects/big.bin': big,
    '/Photos/empty.txt': Buffer.alloc(0),
    // A photo: the move page shows its thumbnail, made in the browser.
    '/Photos/dot.png': Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64'),
    '/Photos & Videos/raw.dat': randomBytes(70_000),
};
// What the move puts straight into My files.
const topLevel = ['Projects', 'Photos', 'Photos & Videos', 'Empty folder', 'Readme.md'];
// NC_EXTRA_MB adds a large video, to watch the move page at work.
const extraMB = Number(process.env.NC_EXTRA_MB || 0);
if (extraMB > 0) {
    files['/Videos/Big video.mp4'] = randomBytes(extraMB * 1024 * 1024);
}
const folders = ['/Projects/', '/Projects/Deep/', '/Projects/Deep/a/', '/Projects/Deep/a/b/', '/Projects/Deep/a/b/c/', '/Photos/', '/Photos & Videos/', '/Empty folder/', ...(extraMB > 0 ? ['/Videos/'] : [])];

test.describe.configure({ mode: 'serial' });

let context: BrowserContext;
let page: Page;

const basic = (u: string, p: string) => `Basic ${Buffer.from(`${u}:${p}`).toString('base64')}`;
const davURL = (p: string) => `${ncURL}/remote.php/dav/files/${encodeURIComponent(ncUser)}${p.split('/').map(encodeURIComponent).join('/')}`;

const nc = async (method: string, url: string, opts: { auth?: string; body?: BodyInit; headers?: Record<string, string> } = {}) => {
    const resp = await fetch(url, {
        method,
        body: opts.body,
        headers: { 'OCS-APIRequest': 'true', Authorization: opts.auth || basic(ncUser, ncPassword), ...opts.headers },
    });
    if (resp.status >= 400) {
        throw new Error(`${method} ${url}: ${resp.status} ${await resp.text()}`);
    }
    return resp;
};

const ocsForm = (data: Record<string, string>) => ({
    body: new URLSearchParams(data).toString(),
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
});

test.beforeAll(async ({ browser }) => {
    context = await browser.newContext(mobile ? iphone : { deviceScaleFactor: 2, viewport: { width: 1280, height: 860 } });
    page = await context.newPage();
    await handleOnboarding(page, { keepNextcloudPrompt: true });
});

test.afterAll(async () => {
    try {
        // The trash helpers drive the desktop layout: on a phone the copy stays in the throwaway account.
        if (page && !page.isClosed() && process.env.E2E_KEEP !== '1' && !mobile) {
            await deleteForever(page, topLevel);
        }
    } catch (error) {
        console.warn(`nextcloud migration: could not delete the Nextcloud folder: ${String(error)}`);
    }
    if (ncURL && process.env.E2E_KEEP !== '1') {
        await nc('DELETE', `${ncURL}/ocs/v1.php/cloud/users/${encodeURIComponent(ncUser)}`, { auth: basic(ncAdmin, ncAdminPassword) }).catch(() => undefined);
    }
    await context?.close();
});

test('nextcloud: fill a throwaway Nextcloud', async () => {
    test.skip(!username || !password || !ncURL || !ncAdmin, 'Set E2E_USERNAME, E2E_PASSWORD, NC_URL, NC_ADMIN and NC_ADMIN_PASSWORD.');
    const admin = basic(ncAdmin, ncAdminPassword);
    await nc('POST', `${ncURL}/ocs/v1.php/cloud/users`, {
        auth: admin,
        ...ocsForm({ userid: ncUser, password: ncPassword, email: `${username}@example.test`, displayName: 'Alice from Nextcloud' }),
    });
    // The person to share with, in Nextcloud, under the name of a vaultdrive account.
    await fetch(`${ncURL}/ocs/v1.php/cloud/users`, {
        method: 'POST',
        headers: { 'OCS-APIRequest': 'true', Authorization: admin, 'Content-Type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams({ userid: shareUser, password: `nc-${randomBytes(9).toString('hex')}`, email: `${shareUser}@example.test` }).toString(),
    });
    // A new Nextcloud user starts with sample files: clear them, so the tree is exactly ours.
    const listing = await (await nc('PROPFIND', davURL('/'), { headers: { Depth: '1' } })).text();
    const top = `/remote.php/dav/files/${encodeURIComponent(ncUser)}/`;
    for (const [, href] of listing.matchAll(/<d:href>([^<]+)<\/d:href>/g)) {
        if (!href.endsWith(top)) {
            await nc('DELETE', `${ncURL}${href.slice(href.indexOf('/remote.php/'))}`);
        }
    }
    for (const f of folders) {
        await nc('MKCOL', davURL(f));
    }
    for (const [p, body] of Object.entries(files)) {
        await nc('PUT', davURL(p), { body });
    }
    const share = (data: Record<string, string>) =>
        nc('POST', `${ncURL}/ocs/v2.php/apps/files_sharing/api/v1/shares?format=json`, ocsForm(data));
    await share({ path: '/Projects', shareType: '0', shareWith: shareUser, permissions: '31' });
    await share({ path: '/Readme.md', shareType: '3' });
    await share({ path: '/Photos', shareType: '3', password: `Pw-${randomBytes(8).toString('hex')}` });
});

test('nextcloud: first sign-in asks to move', async () => {
    test.skip(!username || !password || !ncURL, 'Not configured.');
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });

    const prompt = page.getByTestId('nextcloud-prompt-yes');
    if (await prompt.waitFor({ timeout: 15_000 }).then(() => true, () => false)) {
        const welcome = page.getByTestId('nextcloud-prompt');
        await expect(welcome).toContainText('end-to-end encrypted');
        // The welcome speaks of "your old drive": the software behind it is never named.
        await expect(welcome).not.toContainText(/nextcloud/i);
        if (demoLogin) {
            await expect(page.getByTestId('nextcloud-demo-login')).toContainText(demoLogin);
            await expect(page.getByTestId('nextcloud-demo-password')).toContainText(demoPassword);
        } else {
            await expect(page.getByTestId('nextcloud-demo')).toHaveCount(0);
        }
        await page.screenshot({ path: 'results/nextcloud-prompt.png' });
        await prompt.click();
    } else {
        // Answered on an earlier run: the page is in the sidebar until the move is done.
        const link = page.getByRole('link', { name: 'Move from old cloud' });
        if (await link.isVisible().catch(() => false)) {
            await link.click();
        } else {
            await page.goto('/migrate-nextcloud');
        }
    }
    await expect(page.getByTestId('nextcloud-migration')).toBeVisible();
    await expect(page.getByTestId('nextcloud-migration')).not.toContainText(/nextcloud/i);
    // The welcome can be opened again from the page.
    await page.getByTestId('nextcloud-welcome-again').click();
    await expect(page.getByTestId('nextcloud-prompt')).toBeVisible();
    await page.getByTestId('nextcloud-prompt-yes').click();
    await expect(page.getByTestId('nextcloud-prompt')).toHaveCount(0);
    const ack = page.getByTestId('nextcloud-recovery-ack');
    if (await ack.isVisible().catch(() => false)) {
        await expect(page.getByTestId('nextcloud-start')).toBeDisabled();
        await page.screenshot({ path: 'results/nextcloud-intro.png' });
        await ack.check();
    }
    await page.getByTestId('nextcloud-start').click();
});

test('nextcloud: sign in to Nextcloud with Login Flow v2', async () => {
    test.skip(!username || !password || !ncURL, 'Not configured.');
    if (ncTyped) {
        await page.getByTestId('nextcloud-server').fill(ncTyped);
    } else {
        // The operator's address is used as is, not a field to fill in.
        await expect(page.getByTestId('nextcloud-server-default')).toHaveText(new URL(ncURL).host);
    }
    let popup: Page;
    if (mobile) {
        // A phone opens no window by itself: the person taps the link to the sign-in page.
        await page.getByTestId('nextcloud-signin').click();
        await expect(page.getByTestId('nextcloud-signin-pending')).toBeVisible({ timeout: 30_000 });
        await page.screenshot({ path: 'results/nextcloud-signin-mobile.png' });
        [popup] = await Promise.all([context.waitForEvent('page'), page.getByTestId('nextcloud-signin-link').click()]);
    } else {
        [popup] = await Promise.all([context.waitForEvent('page'), page.getByTestId('nextcloud-signin').click()]);
    }
    await popup.waitForURL(/\/login\/v2\/flow/, { timeout: 30_000 });
    await popup.getByRole('button', { name: /log in/i }).first().click();
    await popup.locator('#user').fill(ncUser);
    await popup.locator('#password').fill(ncPassword);
    await popup.locator('#password').press('Enter');
    await popup.getByRole('button', { name: /grant access/i }).click();
    await expect(page.getByTestId('nextcloud-found')).toBeVisible({ timeout: 60_000 });
    const fileCount = Object.keys(files).length;
    await expect(page.getByTestId('nextcloud-found')).toContainText(`${folders.length} folders and ${fileCount} files`);
    await page.screenshot({ path: 'results/nextcloud-ready.png' });
});

test('nextcloud: copy, stop in the middle, continue', async () => {
    test.skip(!username || !password || !ncURL, 'Not configured.');
    test.setTimeout(600_000);
    await page.getByTestId('nextcloud-move').click();
    const progress = page.getByTestId('nextcloud-progress');
    await expect(progress).toBeVisible();
    // Encryption happens in this tab: the page says so, and to keep it open.
    await expect(page.getByTestId('nextcloud-keep-open')).toContainText('Keep this tab open');
    // Stop once some files are in, while the large one is still on its way.
    await expect(progress).not.toContainText(`0 of ${Object.keys(files).length} files`, { timeout: 120_000 });
    await page.screenshot({ path: 'results/nextcloud-moving.png' });
    // A fast machine may finish before the click lands: then there is nothing to stop.
    if (await page.getByTestId('nextcloud-stop').click({ timeout: 10_000 }).then(() => true, () => false)) {
        const continueButton = page.getByTestId('nextcloud-continue');
        await expect(continueButton).toBeVisible({ timeout: 60_000 });
        await page.screenshot({ path: 'results/nextcloud-stopped.png' });
        await continueButton.click();
    }
    // Nothing is shared again before the person has seen the list and said yes.
    const plan = page.getByTestId('nextcloud-shares-plan');
    await expect(plan).toBeVisible({ timeout: 480_000 });
    await expect(plan).toContainText('/Projects');
    await expect(plan).toContainText('/Readme.md');
    await expect(plan).not.toContainText('/Photos');
    await page.screenshot({ path: 'results/nextcloud-shares-plan.png', fullPage: true });
    await page.getByTestId('nextcloud-shares-confirm').click();
    await expect(page.getByTestId('nextcloud-done')).toBeVisible({ timeout: 120_000 });
    await expect(page.getByTestId('nextcloud-failures')).toHaveCount(0);
    const done = page.getByTestId('nextcloud-done');
    await expect(done).toContainText(`${Object.keys(files).length} of ${Object.keys(files).length} files copied`);
    await expect(done).toContainText('2 shares made again');
    await expect(page.getByTestId('nextcloud-skipped-shares')).toContainText('Public link with a password');
    await page.screenshot({ path: 'results/nextcloud-done.png', fullPage: true });
    // Once the move is done, the sidebar entry goes.
    if (!mobile) {
        await expect(page.getByRole('link', { name: 'Move from old cloud' })).toHaveCount(0);
    }
});

test('nextcloud: the tree and the contents are in Drive', async () => {
    test.skip(!username || !password || !ncURL, 'Not configured.');
    test.setTimeout(300_000);
    await page.getByTestId('nextcloud-open').click();
    // Straight into My files, as they were laid out: no folder of their own.
    await expect(row(page, 'Old drive')).toHaveCount(0);
    for (const name of topLevel) {
        await expect(row(page, name).first()).toBeVisible();
    }
    await openFolder(page, 'Projects');
    await expect(row(page, 'big.bin')).toBeVisible();

    const check = async (name: string, want: Buffer) => {
        await selectOnly(row(page, name));
        const { path } = await readDownload(page, () => page.getByTestId('toolbar-download').click());
        const got = readFileSync(path);
        expect(createHash('sha256').update(got).digest('hex'), name).toBe(createHash('sha256').update(want).digest('hex'));
    };
    await check('report é ü.txt', files['/Projects/report é ü.txt']);
    await check('big.bin', big);
    await openFolder(page, 'Deep');
    await openFolder(page, 'a');
    await openFolder(page, 'b');
    await openFolder(page, 'c');
    await check('notes.txt', files['/Projects/Deep/a/b/c/notes.txt']);
});

test('nextcloud: a second run skips what is there', async () => {
    test.skip(!username || !password || !ncURL, 'Not configured.');
    test.setTimeout(300_000);
    await page.goto('/migrate-nextcloud');
    // The page remembers the finished move. The Nextcloud sign-in was given back when it finished:
    // sign in again, with an app password this time.
    await expect(page.getByTestId('nextcloud-done')).toBeVisible({ timeout: 60_000 });
    await page.getByTestId('nextcloud-again').click();
    const app = await nc('GET', `${ncURL}/ocs/v2.php/core/getapppassword?format=json`);
    const appPassword = (await app.json()).ocs.data.apppassword as string;
    await page.getByTestId('nextcloud-manual').click();
    // The address typed last time is remembered.
    if (ncTyped) {
        await expect(page.getByTestId('nextcloud-server')).toHaveValue(new URL(ncTyped).origin);
    }
    await page.getByTestId('nextcloud-login').fill(ncUser);
    await page.getByTestId('nextcloud-password').fill(appPassword);
    await page.getByTestId('nextcloud-connect').click();
    await page.getByTestId('nextcloud-move').click({ timeout: 60_000 });
    // Everything was here already: nothing of it is this run's to share, so no list to confirm.
    await expect(page.getByTestId('nextcloud-done')).toBeVisible({ timeout: 120_000 });
    await expect(page.getByTestId('nextcloud-shares-plan')).toHaveCount(0);
    await expect(page.getByTestId('nextcloud-skipped-shares')).toContainText('Already in your drive before the move');
    await expect(page.getByTestId('nextcloud-done')).toContainText(`${Object.keys(files).length} files were already here and were skipped`);
});

test('nextcloud: the server holds no plain text', async () => {
    test.skip(!dataDir, 'Set E2E_DATA to the server data directory.');
    const needle = Buffer.from(marker);
    const walk = (dir: string): string[] =>
        readdirSync(dir).flatMap((n) => {
            const p = join(dir, n);
            return statSync(p).isDirectory() ? walk(p) : [p];
        });
    let scanned = 0;
    for (const f of walk(dataDir)) {
        if (statSync(f).size > 512 * 1024 * 1024) {
            continue;
        }
        scanned++;
        expect(readFileSync(f).includes(needle), f).toBe(false);
    }
    expect(scanned).toBeGreaterThan(0);
});
