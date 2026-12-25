/**
 * Large and resumable uploads, and concurrent edits, through Proton's Drive web client.
 *
 * Uploads (one signed-in tab):
 *  - a large file (E2E_CC_LARGE_MB, default 300 MiB) uploaded and downloaded, compared by SHA-256;
 *  - an upload cut by the network going offline mid-way, then coming back;
 *  - an upload whose first block answer is a 500 (the client must retry the block);
 *  - an upload across a server restart (needs E2E_VAULTDRIVE_BIN and E2E_DATA);
 *  - 50 small files at once: every one arrives, none twice;
 *  - an upload into a folder that another tab moves while the upload runs.
 *
 * Concurrency (two tabs of one user, and the owner plus an editor of a shared folder):
 *  - both rename the same file at once; one trashes while the other renames;
 *  - both create a folder with the same name at once;
 *  - both upload a new version of the same file at once;
 *  - one moves a folder while the other uploads into it (owner and editor);
 *  - a change in one tab shows up in the other without a reload (event loop).
 *
 * The server must never answer 5xx, never lose or duplicate a file, and answer conflicts with
 * the codes Proton's clients expect (2500 for a taken name, docs/server-behavior.md 2.2).
 * The editor (E2E_SHARE_MEMBER, default bob) must be in the owner's organization:
 * scripts/sharing-users.sh sets that up. Without E2E_SHARE_MEMBER the two-user flows are skipped.
 */
import { type Browser, type BrowserContext, type Page, expect, test } from '@playwright/test';
import { type ChildProcess, execFileSync, spawn } from 'node:child_process';
import { createHash, randomBytes } from 'node:crypto';
import { closeSync, mkdirSync, openSync, readFileSync, rmSync, statSync, writeSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

import { deleteForever, handleOnboarding, openFolder, readDownload, selectOnly } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const memberName = process.env.E2E_SHARE_MEMBER || '';
const emailDomain = process.env.E2E_EMAIL_DOMAIN || 'example.test';
const serverBin = process.env.E2E_VAULTDRIVE_BIN || '';
const serverData = process.env.E2E_DATA || '';
const apiTarget = process.env.API_TARGET || 'http://127.0.0.1:8080';
const largeMB = Number(process.env.E2E_CC_LARGE_MB || 300);

const run = Date.now().toString(36);
const root = `e2e-cc-${run}`;
const shared = `e2e-cc-shared-${run}`;
const work = path.join(tmpdir(), `e2e-cc-${run}`);
const MiB = 1024 * 1024;

test.describe.configure({ mode: 'serial' });

interface Tab {
    label: string;
    page: Page;
    failures: string[]; // API and storage answers of 400 and up
    uid: string;
}

let aliceContext: BrowserContext;
let bobContext: BrowserContext | undefined;
let a: Tab; // alice, first tab
let b: Tab; // alice, second tab
let bob: Tab | undefined;
let rootUrl = '';
let volumeID = '';
let rootLinkID = '';

const sha256 = (data: Buffer) => createHash('sha256').update(data).digest('hex');
const sha256File = (p: string) => {
    const h = createHash('sha256');
    h.update(readFileSync(p));
    return h.digest('hex');
};

/** Writes size random bytes to a file in chunks and returns its path and SHA-256. */
const randomFile = (name: string, size: number) => {
    mkdirSync(work, { recursive: true });
    const p = path.join(work, name);
    const fd = openSync(p, 'w');
    const h = createHash('sha256');
    for (let left = size; left > 0; ) {
        const chunk = randomBytes(Math.min(left, 8 * MiB));
        writeSync(fd, chunk);
        h.update(chunk);
        left -= chunk.length;
    }
    closeSync(fd);
    return { path: p, sha: h.digest('hex'), size };
};

const watch = (label: string, page: Page): Tab => {
    const tab: Tab = { label, page, failures: [], uid: '' };
    page.on('request', (r) => {
        const uid = r.headers()['x-pm-uid'];
        if (uid) {
            tab.uid = uid;
        }
    });
    page.on('response', (r) => {
        const u = new URL(r.url());
        if (/^\/(api|storage)\//.test(u.pathname) && r.status() >= 400) {
            tab.failures.push(`${r.request().method()} ${u.pathname} -> ${r.status()}`);
        }
    });
    return tab;
};

const signIn = async (page: Page, name: string) => {
    await handleOnboarding(page);
    await page.goto('/login');
    await page.locator('#username').fill(name);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
};

/** Calls the API with a tab's session, as a client that skips the UI would. */
const api = async (t: Tab, method: string, p: string, data?: unknown) => {
    const response = await t.page.context().request.fetch(`/api/${p}`, {
        method,
        data,
        headers: { 'x-pm-uid': t.uid, 'x-pm-appversion': 'web-drive@5.0.0' },
    });
    const body = await response.json().catch(() => ({}));
    return { status: response.status(), body };
};

/** IDs from a Drive folder URL: /{shareID}/folder/{linkID}. */
const linkFromUrl = (url: string) => {
    const m = /\/folder\/([^/?#]+)/.exec(new URL(url).pathname);
    return m ? m[1] : '';
};

/** The number of active children of a folder, straight from the server. */
const childCount = async (t: Tab, folderLinkID: string) => {
    const ids: string[] = [];
    let anchor = '';
    for (;;) {
        const q = anchor ? `?AnchorID=${encodeURIComponent(anchor)}` : '';
        const { status, body } = await api(t, 'GET', `drive/v2/volumes/${volumeID}/folders/${folderLinkID}/children${q}`);
        expect(status, JSON.stringify(body)).toBe(200);
        ids.push(...(body.LinkIDs as string[]));
        if (!body.More || !body.AnchorID) {
            break;
        }
        anchor = body.AnchorID;
    }
    expect(new Set(ids).size, 'a child listed twice').toBe(ids.length);
    return ids.length;
};

const exactRow = (page: Page, name: string) =>
    page.getByTestId('drive-explorer-row').filter({ has: page.getByText(name, { exact: true }) });

const newFolder = async (page: Page, name: string) => {
    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(name);
    await page.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(exactRow(page, name)).toBeVisible();
};

const chooseFiles = async (page: Page, files: Parameters<import('@playwright/test').FileChooser['setFiles']>[0]) => {
    const [chooser] = await Promise.all([
        page.waitForEvent('filechooser'),
        (async () => {
            // The toolbar's upload button where the folder view shows it (the editor's step
            // checks for it): in CI the New menu never opened a file chooser for the editor.
            const toolbar = page.getByTestId('toolbar-upload-file');
            if (await toolbar.isVisible()) {
                await toolbar.click();
                return;
            }
            await page.getByRole('button', { name: 'New', exact: true }).click();
            await page.getByTestId('dropdown-upload-file').click();
        })(),
    ]);
    await chooser.setFiles(files);
};

const transferRow = (page: Page, name: string) => page.getByTestId('transfer-item-row').filter({ hasText: name });

const statusOf = async (page: Page, name: string) =>
    ((await transferRow(page, name).first().getByTestId('transfer-row:status').textContent().catch(() => '')) || '').trim();

/**
 * Waits until the named upload finished. A failed or cancelled one is retried with the
 * transfer manager's Retry button, as a user would, at most `retries` times; the number of
 * retries used is returned.
 */
const finishUpload = async (page: Page, name: string, { timeout = 300_000, retries = 0 } = {}) => {
    const end = Date.now() + timeout;
    let used = 0;
    for (;;) {
        const status = await statusOf(page, name);
        if (/^Uploaded/.test(status)) {
            return used;
        }
        if (/Failed|Canceled/.test(status)) {
            const msg = await transferRow(page, name).first().getByTestId('transfer-row:transferred-data').getAttribute('title').catch(() => '');
            if (used >= retries) {
                throw new Error(`upload of ${name}: ${status} (${msg})`);
            }
            console.log(`[concurrency] ${name}: ${status} (${msg}); retrying`);
            used++;
            const item = transferRow(page, name).first();
            await item.hover();
            await item.getByTestId('drive-transfers-manager:item-controls-restart').click();
        }
        if (Date.now() > end) {
            throw new Error(`upload of ${name} did not finish: ${status}`);
        }
        await page.waitForTimeout(1_000);
    }
};

/**
 * Waits until no upload is running or waiting in a tab. A running upload reads "Encrypting on
 * this device as it uploads" (web/scripts/ledger-drive.mjs).
 */
const waitIdle = async (page: Page, timeout = 300_000) => {
    await expect
        .poll(
            async () => {
                const out: string[] = [];
                for (const s of await page.getByTestId('transfer-row:status').allTextContents()) {
                    if (/Uploading|Encrypting|Preparing|Waiting|Paused/.test(s)) {
                        out.push(s);
                    }
                }
                return out.length;
            },
            { timeout }
        )
        .toBe(0);
};

const downloadRow = async (page: Page, name: string) => {
    await selectOnly(exactRow(page, name).first());
    return readDownload(page, () => page.getByTestId('toolbar-download').click());
};

/** Fails on 5xx answers a tab saw since the last check and prints the 4xx ones. */
const check = (title: string, ...tabs: (Tab | undefined)[]) => {
    const fatal: string[] = [];
    for (const t of tabs) {
        if (!t) {
            continue;
        }
        const seen = t.failures.splice(0);
        if (seen.length) {
            console.log(`[${title}] ${t.label}: answers >= 400:\n  ${[...new Set(seen)].join('\n  ')}`);
        }
        fatal.push(...seen.filter((f) => /-> 5\d\d$/.test(f)).map((f) => `${t.label}: ${f}`));
    }
    return fatal;
};

const goTo = async (page: Page, url: string) => {
    await page.goto(url);
    await expect(page.getByTestId('toolbar-new-folder').or(page.getByTestId('toolbar-upload-file')).first()).toBeVisible({ timeout: 60_000 });
};

const renameVia = async (page: Page, from: string) => {
    await selectOnly(exactRow(page, from).first());
    await page.getByTestId('toolbar-rename').click();
    return page.getByTestId('input-rename');
};

const moveVia = async (page: Page, name: string, destination: string, parent: string) => {
    const dialog = page.getByRole('dialog');
    const dest = dialog.getByTestId('directorytree-item-name').filter({ hasText: destination });
    const toggle = dialog.getByRole('button', { name: `Toggle subfolders of ${parent}` });
    // The tree loads after the dialog opens and may expand the parent itself, and a folder made
    // in another tab moments ago may not be in this tab's tree yet: expand the parent while the
    // destination is not listed, and after a few tries close the dialog, reload and open it again.
    for (let attempt = 0; ; attempt++) {
        await selectOnly(exactRow(page, name).first());
        await page.getByTestId('toolbar-move').click();
        const found = await expect(async () => {
            if (!(await dest.isVisible())) {
                if ((await toggle.getAttribute('aria-expanded', { timeout: 2_000 }).catch(() => null)) !== 'true') {
                    await toggle.click({ timeout: 2_000 }).catch(() => {});
                }
            }
            await expect(dest).toBeVisible({ timeout: 3_000 });
        })
            .toPass({ timeout: 30_000 })
            .then(
                () => true,
                async (e) => {
                    // Say what the tree listed instead (CI artifacts are not readable here).
                    const items = await dialog.getByTestId('directorytree-item-name').allInnerTexts().catch(() => []);
                    const dialogs = await page.getByRole('dialog').count().catch(() => -1);
                    console.log(`::warning::concurrency moveVia attempt ${attempt}: ${destination} not in the tree; ${dialogs} dialog(s), tree: ${JSON.stringify(items).slice(0, 300)}`);
                    return attempt >= 2 ? Promise.reject(e) : false;
                }
            );
        if (found) {
            break;
        }
        await page.keyboard.press('Escape');
        await page.reload();
        await expect(exactRow(page, name).first()).toBeVisible({ timeout: 60_000 });
    }
    await dest.click();
    await dialog.getByRole('button', { name: 'Move', exact: true }).click();
};

/**
 * Lets the first `pass` block uploads of a page through and holds the rest until release() is
 * called, so that what another tab does meanwhile surely happens while the upload is running.
 * `started` resolves once a held block waits.
 */
const holdBlocks = async (page: Page, pass = 2) => {
    let n = 0;
    let open!: () => void;
    let waiting!: () => void;
    const gate = new Promise<void>((r) => (open = r));
    const started = new Promise<void>((r) => (waiting = r));
    const pattern = '**/storage/blocks/**';
    await page.route(pattern, async (route) => {
        if (route.request().method() === 'POST' && ++n > pass) {
            waiting();
            await gate;
        }
        await route.continue().catch(() => {});
    });
    return {
        started,
        release: async () => {
            open();
            await page.unroute(pattern);
        },
    };
};

let fatalBefore: string[] = [];
test.beforeEach(() => {
    fatalBefore = [];
});
test.afterEach(async ({}, testInfo) => {
    const fatal = [...fatalBefore, ...check(testInfo.title, a, b, bob)];
    expect(fatal, 'server answered 5xx').toEqual([]);
});

test.beforeAll(async ({ browser }) => {
    aliceContext = await browser.newContext();
    a = watch('alice-1', await aliceContext.newPage());
});

test.afterAll(async () => {
    test.setTimeout(240_000);
    if (process.env.E2E_KEEP !== '1') {
        if (a?.page) {
            await deleteForever(a.page, [root, shared]).catch((e) => console.warn(`cleanup failed: ${e}`));
        }
        rmSync(work, { recursive: true, force: true });
    }
    await bobContext?.close();
    await aliceContext?.close();
});

test('sign in, two tabs', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await signIn(a.page, username);
    await newFolder(a.page, root);
    await openFolder(a.page, root);
    rootUrl = a.page.url();
    rootLinkID = linkFromUrl(rootUrl);
    const my = await api(a, 'GET', 'drive/v2/shares/my-files');
    volumeID = my.body.Volume.VolumeID;
    expect(rootLinkID).not.toBe('');

    // The second tab shares the first one's session, as a second browser tab does.
    b = watch('alice-2', await aliceContext.newPage());
    await handleOnboarding(b.page);
    await goTo(b.page, rootUrl);
});

test(`large upload (${largeMB} MiB) comes back byte for byte`, async () => {
    test.setTimeout(1_200_000);
    const f = randomFile(`large-${run}.bin`, largeMB * MiB);
    const started = Date.now();
    await chooseFiles(a.page, f.path);
    await finishUpload(a.page, path.basename(f.path), { timeout: 900_000 });
    console.log(`[concurrency] ${largeMB} MiB uploaded in ${((Date.now() - started) / 1000).toFixed(1)} s`);
    await a.page.reload();
    const dl = await downloadRow(a.page, path.basename(f.path));
    expect(statSync(dl.path).size).toBe(f.size);
    expect(sha256File(dl.path)).toBe(f.sha);
    rmSync(f.path);
});

test('upload survives the network going offline mid-way', async () => {
    test.setTimeout(600_000);
    const f = randomFile(`offline-${run}.bin`, 48 * MiB + 321);
    const name = path.basename(f.path);
    let blocks = 0;
    const twoBlocks = new Promise<void>((resolve) => {
        const on = (r: import('@playwright/test').Response) => {
            if (r.request().method() === 'POST' && /\/storage\/blocks\//.test(r.url()) && r.ok() && ++blocks === 2) {
                a.page.off('response', on);
                resolve();
            }
        };
        a.page.on('response', on);
    });
    await goTo(a.page, rootUrl);
    await chooseFiles(a.page, f.path);
    await twoBlocks;
    await aliceContext.setOffline(true);
    await a.page.waitForTimeout(8_000);
    console.log(`[concurrency] offline: upload status ${await statusOf(a.page, name)}`);
    await aliceContext.setOffline(false);
    // The client may pause and go on by itself, or fail; then the user presses Retry.
    const retries = await finishUpload(a.page, name, { timeout: 300_000, retries: 2 });
    console.log(`[concurrency] offline upload finished after ${retries} retries`);
    // The failures while offline never reached the server.
    a.failures.splice(0);
    await a.page.reload();
    await expect(exactRow(a.page, name)).toHaveCount(1);
    const dl = await downloadRow(a.page, name);
    expect(sha256File(dl.path)).toBe(f.sha);
    await expect.poll(() => countNamed(a, name), { timeout: 90_000 }).toBe(1);
});

/** How many rows with this exact name the current folder lists after a reload. */
const countNamed = async (t: Tab, name: string) => {
    await t.page.reload();
    await expect(t.page.getByTestId('drive-explorer-row').first()).toBeVisible({ timeout: 60_000 });
    return exactRow(t.page, name).count();
};

test('block uploads answered with 500 are retried', async () => {
    test.setTimeout(300_000);
    const f = randomFile(`flaky-${run}.bin`, 13 * MiB + 5);
    const name = path.basename(f.path);
    let failed = 0;
    await a.page.route('**/storage/blocks/**', async (route) => {
        if (route.request().method() === 'POST' && failed < 2) {
            failed++;
            await route.fulfill({ status: 500, contentType: 'application/json', body: JSON.stringify({ Code: 2902, Error: 'injected' }) });
            return;
        }
        await route.continue();
    });
    try {
        await chooseFiles(a.page, f.path);
        const retries = await finishUpload(a.page, name, { timeout: 240_000, retries: 1 });
        console.log(`[concurrency] after two injected 500s the upload needed ${retries} manual retries`);
    } finally {
        await a.page.unroute('**/storage/blocks/**');
    }
    expect(failed).toBe(2);
    // The injected 500s are ours, not the server's.
    a.failures = a.failures.filter((x) => !/storage\/blocks.*-> 500$/.test(x));
    const dl = await downloadRow(a.page, name);
    expect(sha256File(dl.path)).toBe(f.sha);
});

let server: ChildProcess | undefined;
const restartServer = async () => {
    const port = new URL(apiTarget).port;
    // Stop the running server (whoever started it) and start it again with the same data.
    try {
        execFileSync('pkill', ['-f', `${serverBin} serve -data ${serverData}`]);
    } catch {
        // not running
    }
    for (let i = 0; i < 50; i++) {
        try {
            execFileSync('pgrep', ['-f', `${serverBin} serve -data ${serverData}`]);
            await new Promise((r) => setTimeout(r, 100));
        } catch {
            break;
        }
    }
    await new Promise((r) => setTimeout(r, 3_000));
    const log = openSync(path.join(serverData, 'server.log'), 'a');
    server = spawn(serverBin, ['serve', '-data', serverData, '-listen', `127.0.0.1:${port}`, '-rate-limit', '-1'], {
        detached: true,
        stdio: ['ignore', log, log],
    });
    server.unref();
    for (let i = 0; i < 100; i++) {
        const ok = await fetch(`${apiTarget}/core/v4/auth/modulus`).then((r) => r.ok).catch(() => false);
        if (ok) {
            return;
        }
        await new Promise((r) => setTimeout(r, 200));
    }
    throw new Error('server did not come back');
};

test('upload across a server restart', async () => {
    test.skip(!serverBin || !serverData, 'Set E2E_VAULTDRIVE_BIN and E2E_DATA to restart the server.');
    test.setTimeout(600_000);
    const f = randomFile(`restart-${run}.bin`, 64 * MiB + 99);
    const name = path.basename(f.path);
    let blocks = 0;
    const someBlocks = new Promise<void>((resolve) => {
        const on = (r: import('@playwright/test').Response) => {
            if (r.request().method() === 'POST' && /\/storage\/blocks\//.test(r.url()) && r.ok() && ++blocks === 3) {
                a.page.off('response', on);
                resolve();
            }
        };
        a.page.on('response', on);
    });
    await chooseFiles(a.page, f.path);
    await someBlocks;
    await restartServer();
    const retries = await finishUpload(a.page, name, { timeout: 300_000, retries: 2 });
    console.log(`[concurrency] upload across a restart finished after ${retries} retries`);
    // While the server was down the proxy answered 502/503 for it; those are not server bugs.
    a.failures = a.failures.filter((x) => !/-> 50[234]$/.test(x));
    b.failures = b.failures.filter((x) => !/-> 50[234]$/.test(x));
    await expect.poll(() => countNamed(a, name), { timeout: 90_000 }).toBe(1);
    const dl = await downloadRow(a.page, name);
    expect(sha256File(dl.path)).toBe(f.sha);
});

test('50 small files at once: none lost, none twice', async () => {
    test.setTimeout(600_000);
    await goTo(a.page, rootUrl);
    const sub = `many-${run}`;
    await newFolder(a.page, sub);
    await openFolder(a.page, sub);
    const subID = linkFromUrl(a.page.url());
    const files = Array.from({ length: 50 }, (_, i) => ({
        name: `small-${String(i).padStart(2, '0')}-${run}.txt`,
        mimeType: 'text/plain',
        buffer: Buffer.from(`small file ${i} ${run} ${randomBytes(8 + i * 37).toString('hex')}\n`),
    }));
    await chooseFiles(a.page, files);
    await waitIdle(a.page, 300_000);
    const failed = (await a.page.getByTestId('transfer-row:status').allTextContents()).filter((s) => /Failed/.test(s));
    expect(failed).toEqual([]);
    expect(await childCount(a, subID)).toBe(50);
    // The list is virtual: make the window tall enough for all 50 rows.
    const viewport = a.page.viewportSize();
    await a.page.setViewportSize({ width: 1280, height: 3200 });
    await a.page.reload();
    for (const f of files) {
        await expect(exactRow(a.page, f.name)).toHaveCount(1, { timeout: 60_000 });
    }
    for (const i of [0, 17, 49]) {
        const dl = await downloadRow(a.page, files[i].name);
        expect(sha256(readFileSync(dl.path))).toBe(sha256(files[i].buffer));
    }
    if (viewport) {
        await a.page.setViewportSize(viewport);
    }
});

test('upload into a folder that the other tab moves meanwhile', async () => {
    test.setTimeout(600_000);
    await goTo(a.page, rootUrl);
    const src = `moving-${run}`;
    const dst = `target-${run}`;
    await newFolder(a.page, src);
    await newFolder(a.page, dst);
    await openFolder(a.page, src);
    const srcUrl = a.page.url();
    const f = randomFile(`into-moving-${run}.bin`, 40 * MiB + 17);
    const name = path.basename(f.path);
    const hold = await holdBlocks(a.page);
    await chooseFiles(a.page, f.path);
    await hold.started;
    // The other tab moves the folder while blocks are still going up.
    await goTo(b.page, rootUrl);
    await moveVia(b.page, src, dst, root);
    await expect(exactRow(b.page, src)).toHaveCount(0);
    await hold.release();
    await finishUpload(a.page, name, { timeout: 300_000 });
    // The file is in the folder, now under the target.
    await goTo(b.page, rootUrl);
    await openFolder(b.page, dst);
    await openFolder(b.page, src);
    await expect(exactRow(b.page, name)).toHaveCount(1);
    const dl = await downloadRow(b.page, name);
    expect(sha256File(dl.path)).toBe(f.sha);
    expect(linkFromUrl(b.page.url())).toBe(linkFromUrl(srcUrl));
});

const usedSpace = async (t: Tab) => {
    const { body } = await api(t, 'GET', 'core/v4/users');
    return Number(body.User.UsedSpace);
};

test('the other tab deletes the folder for good while an upload goes into it', async () => {
    test.setTimeout(600_000);
    await goTo(a.page, rootUrl);
    const doomed = `doomed-${run}`;
    await newFolder(a.page, doomed);
    const before = await usedSpace(a);
    await openFolder(a.page, doomed);
    const f = randomFile(`into-doomed-${run}.bin`, 60 * MiB + 3);
    const name = path.basename(f.path);
    const hold = await holdBlocks(a.page);
    await chooseFiles(a.page, f.path);
    await hold.started;
    await goTo(b.page, rootUrl);
    await selectOnly(exactRow(b.page, doomed));
    await b.page.getByTestId('toolbar-trash').click();
    await expect(exactRow(b.page, doomed)).toHaveCount(0);
    await b.page.goto('/trash');
    await selectOnly(exactRow(b.page, doomed));
    await b.page.getByTestId('toolbar-delete').click();
    await b.page.getByRole('dialog').getByRole('button', { name: 'Delete permanently', exact: true }).click();
    await expect(exactRow(b.page, doomed)).toHaveCount(0);
    await hold.release();
    // The upload ends (it fails: its folder is gone) and leaves nothing behind.
    await expect.poll(() => statusOf(a.page, name), { timeout: 300_000 }).toMatch(/Failed|Canceled/);
    console.log(`[concurrency] upload into a deleted folder: ${await statusOf(a.page, name)}`);
    await expect.poll(() => usedSpace(a), { timeout: 60_000 }).toBe(before);
    // Refusals for the vanished folder are 4xx (2501, or 404 for a block URL); never 5xx.
    a.failures = a.failures.filter((x) => !/-> (404|422)$/.test(x));
    await goTo(a.page, rootUrl);
});

test('a new file in one tab shows up in the other without a reload', async () => {
    await goTo(a.page, rootUrl);
    await goTo(b.page, rootUrl);
    const name = `live-${run}.txt`;
    await chooseFiles(a.page, { name, mimeType: 'text/plain', buffer: Buffer.from(`live ${run}\n`) });
    await finishUpload(a.page, name);
    await expect(exactRow(b.page, name)).toBeVisible({ timeout: 90_000 });
    // And a rename in the second tab reaches the first.
    const input = await renameVia(b.page, name);
    await input.fill(`live-renamed-${run}.txt`);
    await b.page.getByRole('dialog').getByRole('button', { name: 'Rename', exact: true }).click();
    await expect(exactRow(a.page, `live-renamed-${run}.txt`)).toBeVisible({ timeout: 90_000 });
    await expect(exactRow(a.page, name)).toHaveCount(0);
});

test('both tabs rename the same file at once', async () => {
    await goTo(a.page, rootUrl);
    await goTo(b.page, rootUrl);
    const name = `race-rename-${run}.txt`;
    await chooseFiles(a.page, { name, mimeType: 'text/plain', buffer: Buffer.from(`rename race ${run}\n`) });
    await finishUpload(a.page, name);
    await expect(exactRow(b.page, name)).toBeVisible({ timeout: 90_000 });
    const [ia, ib] = [await renameVia(a.page, name), await renameVia(b.page, name)];
    await ia.fill(`by-tab-1-${run}.txt`);
    await ib.fill(`by-tab-2-${run}.txt`);
    const renames: { status: number; body: string }[] = [];
    for (const t of [a, b]) {
        t.page.on('response', async (r) => {
            if (/\/links\/[^/]+\/rename$/.test(new URL(r.url()).pathname)) {
                renames.push({ status: r.status(), body: await r.text().catch(() => '') });
            }
        });
    }
    await Promise.all([
        a.page.getByRole('dialog').getByRole('button', { name: 'Rename', exact: true }).click(),
        b.page.getByRole('dialog').getByRole('button', { name: 'Rename', exact: true }).click(),
    ]);
    await expect.poll(() => renames.length, { timeout: 30_000 }).toBeGreaterThanOrEqual(2);
    console.log(`[concurrency] rename race answers: ${JSON.stringify(renames)}`);
    for (const t of [a, b]) {
        for (let i = 0; i < 5 && (await t.page.getByRole('dialog').count()); i++) {
            await t.page.keyboard.press('Escape');
        }
    }
    // Exactly one file, under one of the two names, in both tabs after a reload.
    const names = [`by-tab-1-${run}.txt`, `by-tab-2-${run}.txt`];
    // Names decrypt after the rows show, so count again until they have.
    await expect
        .poll(
            async () => {
                let total = 0;
                for (const n of [...names, name]) {
                    total += await countNamed(a, n);
                }
                return total;
            },
            { timeout: 90_000 }
        )
        .toBe(1);
    expect(await countNamed(a, name)).toBe(0);
    // A refused rename is a conflict (4xx), never a 5xx.
    for (const r of renames) {
        expect(r.status, r.body).toBeLessThan(500);
    }
});

test('both tabs create a folder with the same name at once', async () => {
    await goTo(a.page, rootUrl);
    await goTo(b.page, rootUrl);
    const name = `same-${run}`;
    const creates: { status: number; code: number; conflict: string }[] = [];
    for (const t of [a, b]) {
        await t.page.getByTestId('toolbar-new-folder').click();
        await t.page.getByTestId('input-new-folder-name').fill(name);
        t.page.on('response', async (r) => {
            if (r.request().method() === 'POST' && /\/folders$/.test(new URL(r.url()).pathname)) {
                const body = await r.json().catch(() => ({}));
                creates.push({ status: r.status(), code: body.Code, conflict: body.Details?.ConflictLinkID || '' });
            }
        });
    }
    await Promise.all([
        a.page.getByRole('button', { name: 'Create', exact: true }).click(),
        b.page.getByRole('button', { name: 'Create', exact: true }).click(),
    ]);
    await expect.poll(() => creates.length, { timeout: 30_000 }).toBeGreaterThanOrEqual(2);
    console.log(`[concurrency] same-name create answers: ${JSON.stringify(creates)}`);
    expect(creates.filter((c) => c.status === 200).length).toBe(1);
    const lost = creates.find((c) => c.status !== 200)!;
    expect(lost.status).toBe(422);
    expect(lost.code).toBe(2500);
    expect(lost.conflict).not.toBe('');
    for (const t of [a, b]) {
        for (let i = 0; i < 5 && (await t.page.getByRole('dialog').count()); i++) {
            await t.page.keyboard.press('Escape');
        }
        // The name check before creating answers 422/2500 too: expected here.
        t.failures = t.failures.filter((x) => !/folders -> 422$/.test(x));
    }
    await expect.poll(() => countNamed(a, name), { timeout: 90_000 }).toBe(1);
});

test('one tab trashes while the other renames', async () => {
    await goTo(a.page, rootUrl);
    await goTo(b.page, rootUrl);
    const name = `trash-rename-${run}.txt`;
    await chooseFiles(a.page, { name, mimeType: 'text/plain', buffer: Buffer.from(`trash race ${run}\n`) });
    await finishUpload(a.page, name);
    await expect(exactRow(b.page, name)).toBeVisible({ timeout: 90_000 });
    const input = await renameVia(b.page, name);
    await input.fill(`trash-renamed-${run}.txt`);
    await selectOnly(exactRow(a.page, name));
    await Promise.all([
        a.page.getByTestId('toolbar-trash').click(),
        b.page.getByRole('dialog').getByRole('button', { name: 'Rename', exact: true }).click(),
    ]);
    await a.page.waitForTimeout(3_000);
    for (const t of [a, b]) {
        for (let i = 0; i < 5 && (await t.page.getByRole('dialog').count()); i++) {
            await t.page.keyboard.press('Escape');
        }
    }
    // Gone from the folder, in the trash exactly once under one of the names.
    expect(await countNamed(a, name)).toBe(0);
    expect(await countNamed(a, `trash-renamed-${run}.txt`)).toBe(0);
    await a.page.goto('/trash');
    const inTrash = exactRow(a.page, name).or(exactRow(a.page, `trash-renamed-${run}.txt`));
    await expect(inTrash).toHaveCount(1, { timeout: 60_000 });
});

test('both tabs upload a new version of the same file at once', async () => {
    test.setTimeout(300_000);
    await goTo(a.page, rootUrl);
    await goTo(b.page, rootUrl);
    const name = `versions-${run}.bin`;
    const v1 = randomBytes(5 * MiB + 1);
    await chooseFiles(a.page, { name, mimeType: 'application/octet-stream', buffer: v1 });
    await finishUpload(a.page, name);
    await expect(exactRow(b.page, name)).toBeVisible({ timeout: 90_000 });
    const va = randomBytes(6 * MiB + 2);
    const vb = randomBytes(7 * MiB + 3);
    const replace = async (t: Tab) => {
        const dialog = t.page.getByRole('dialog').filter({ hasText: 'Duplicate found' });
        await expect(dialog).toBeVisible({ timeout: 30_000 });
        await dialog.getByTestId('replace-existing').click();
        return dialog;
    };
    await chooseFiles(a.page, { name, mimeType: 'application/octet-stream', buffer: va });
    await chooseFiles(b.page, { name, mimeType: 'application/octet-stream', buffer: vb });
    const [da, db] = [await replace(a), await replace(b)];
    await Promise.all([
        da.getByRole('button', { name: 'Continue', exact: true }).click(),
        db.getByRole('button', { name: 'Continue', exact: true }).click(),
    ]);
    // One tab's new version wins. The other either lands after it, or fails cleanly: its
    // CurrentRevisionID went stale (422/2000) or the winner's draft was in the way (422/2500).
    // Once the event loop told that tab about the new version, Retry makes it a version too.
    const settle = async (t: Tab) => {
        for (let attempt = 0; ; attempt++) {
            try {
                return await finishUpload(t.page, name, { timeout: 180_000 });
            } catch (e) {
                if (attempt >= 6) {
                    throw e;
                }
                console.log(`[concurrency] ${t.label}: ${String(e).split('\n')[0]}; retrying in 15 s`);
                await t.page.waitForTimeout(15_000);
                const item = transferRow(t.page, name).first();
                await item.hover();
                await item.getByTestId('drive-transfers-manager:item-controls-restart').click();
                const dialog = t.page.getByRole('dialog').filter({ hasText: 'Duplicate found' });
                if (await dialog.waitFor({ timeout: 5_000 }).then(() => true, () => false)) {
                    await dialog.getByTestId('replace-existing').click();
                    await dialog.getByRole('button', { name: 'Continue', exact: true }).click();
                }
            }
        }
    };
    const retries = await Promise.all([settle(a), settle(b)]);
    console.log(`[concurrency] concurrent versions: retries ${JSON.stringify(retries)}`);
    await expect.poll(() => countNamed(a, name), { timeout: 90_000 }).toBe(1);
    // Both versions were kept: the history lists v1 and the two new ones, each once.
    await exactRow(a.page, name).click({ button: 'right' });
    await a.page.getByTestId('context-menu-revisions').click();
    const history = a.page.getByRole('dialog').filter({ has: a.page.getByTestId('current-revision') });
    await expect(history).toBeVisible();
    await expect(history.getByTestId('current-revision').locator('li')).toHaveCount(1);
    await expect(history.getByTestId('previous-revisions').locator('li.revision-list-item')).toHaveCount(2);
    await history.getByRole('button', { name: /^Close/ }).first().click();
    const dl = await downloadRow(a.page, name);
    expect([sha256(va), sha256(vb)]).toContain(sha256File(dl.path));
    for (const t of [a, b]) {
        t.failures = t.failures.filter((x) => !/(revisions|files) -> 422$/.test(x));
    }
});

const twoUsers = () => test.skip(!memberName, 'Set E2E_SHARE_MEMBER (scripts/sharing-users.sh) for the two-user flows.');

test('owner shares a folder with an editor', async ({ browser }) => {
    twoUsers();
    test.setTimeout(240_000);
    bobContext = await (browser as Browser).newContext();
    bob = watch('bob', await bobContext.newPage());
    await signIn(bob.page, memberName);
    await goTo(a.page, '/');
    await newFolder(a.page, shared);
    await selectOnly(exactRow(a.page, shared));
    await a.page.getByTestId('toolbar-share-link').click();
    const dialog = a.page.getByRole('dialog');
    const input = dialog.getByPlaceholder(/Add people/).first();
    await input.fill(`${memberName}@${emailDomain}`);
    await input.press('Enter');
    const roleButton = dialog.getByRole('button', { name: /^can (view|edit)$/i }).first();
    if (!(await roleButton.textContent())?.includes('edit')) {
        await roleButton.click();
        await a.page.getByRole('button', { name: /^Editor/ }).click();
    }
    await dialog.getByRole('button', { name: 'Share', exact: true }).click();
    await expect(dialog.getByTestId('share-members').filter({ hasText: `${memberName}@` })).toContainText(/can edit/i, { timeout: 60_000 });
    for (let i = 0; i < 5 && (await a.page.getByRole('dialog').count()); i++) {
        await a.page.keyboard.press('Escape');
        await a.page.waitForTimeout(300);
    }
    await bob.page.goto('/shared-with-me');
    const item = exactRow(bob.page, shared);
    await expect(item).toBeVisible({ timeout: 60_000 });
    const accept = item.getByTestId('share-accept-button');
    if (await accept.isVisible().catch(() => false)) {
        await accept.click();
        await expect(accept).toBeHidden({ timeout: 30_000 });
    }
    await openFolder(bob.page, shared);
    await expect(bob.page.getByTestId('toolbar-upload-file')).toBeVisible({ timeout: 30_000 });
});

test('editor uploads into the shared folder while the owner moves it', async () => {
    twoUsers();
    test.setTimeout(600_000);
    const p = bob!.page;
    const sharedUrl = p.url();
    const f = randomFile(`bob-big-${run}.bin`, 32 * MiB + 1);
    const name = path.basename(f.path);
    const hold = await holdBlocks(p);
    await chooseFiles(p, f.path);
    await hold.started;
    // The owner moves the shared folder into the run's folder.
    await goTo(a.page, '/');
    await moveVia(a.page, shared, root, root);
    await expect(exactRow(a.page, shared)).toHaveCount(0);
    await hold.release();
    await finishUpload(p, name, { timeout: 300_000 });
    await goTo(a.page, rootUrl);
    await openFolder(a.page, shared);
    await expect(exactRow(a.page, name)).toHaveCount(1, { timeout: 60_000 });
    const dl = await downloadRow(a.page, name);
    expect(sha256File(dl.path)).toBe(f.sha);
    await goTo(p, sharedUrl);
    await expect(exactRow(p, name)).toHaveCount(1);
});

test('owner and editor rename the same file at once', async () => {
    twoUsers();
    const p = bob!.page;
    const name = `shared-race-${run}.txt`;
    await chooseFiles(p, { name, mimeType: 'text/plain', buffer: Buffer.from(`shared race ${run}\n`) });
    await finishUpload(p, name);
    await expect(exactRow(a.page, name)).toBeVisible({ timeout: 90_000 });
    const [ia, ib] = [await renameVia(a.page, name), await renameVia(p, name)];
    await ia.fill(`by-owner-${run}.txt`);
    await ib.fill(`by-editor-${run}.txt`);
    await Promise.all([
        a.page.getByRole('dialog').getByRole('button', { name: 'Rename', exact: true }).click(),
        p.getByRole('dialog').getByRole('button', { name: 'Rename', exact: true }).click(),
    ]);
    await a.page.waitForTimeout(3_000);
    for (const page of [a.page, p]) {
        for (let i = 0; i < 5 && (await page.getByRole('dialog').count()); i++) {
            await page.keyboard.press('Escape');
        }
    }
    let total = 0;
    for (const n of [`by-owner-${run}.txt`, `by-editor-${run}.txt`, name]) {
        total += await countNamed(a, n);
    }
    expect(total).toBe(1);
    // Both see the same name.
    const seenByOwner = (await countNamed(a, `by-owner-${run}.txt`)) ? `by-owner-${run}.txt` : `by-editor-${run}.txt`;
    await expect.poll(() => countNamed(bob!, seenByOwner), { timeout: 90_000 }).toBe(1);
});

test('editor trashes while the owner renames', async () => {
    twoUsers();
    const p = bob!.page;
    const name = `shared-trash-${run}.txt`;
    await chooseFiles(a.page, { name, mimeType: 'text/plain', buffer: Buffer.from(`shared trash ${run}\n`) });
    await finishUpload(a.page, name);
    await expect(exactRow(p, name)).toBeVisible({ timeout: 90_000 });
    const input = await renameVia(a.page, name);
    await input.fill(`owner-renamed-${run}.txt`);
    await selectOnly(exactRow(p, name));
    await Promise.all([
        p.getByTestId('toolbar-trash').click(),
        a.page.getByRole('dialog').getByRole('button', { name: 'Rename', exact: true }).click(),
    ]);
    await a.page.waitForTimeout(3_000);
    for (const page of [a.page, p]) {
        for (let i = 0; i < 5 && (await page.getByRole('dialog').count()); i++) {
            await page.keyboard.press('Escape');
        }
    }
    expect(await countNamed(a, name)).toBe(0);
    expect(await countNamed(a, `owner-renamed-${run}.txt`)).toBe(0);
    expect(await countNamed(bob!, name)).toBe(0);
});
