/**
 * Upload speed: signs in, uploads files through the real web client and reports how fast
 * the bytes went, measured from choosing the files to the last revision commit.
 *
 * Opt in with E2E_UPLOAD_BENCH=1 (it moves hundreds of MiB). Settings:
 *   E2E_UPLOAD_MB      size of the one large file, MiB (default 256)
 *   E2E_UPLOAD_FILES   number of extra 8 MiB files uploaded together afterwards (default 10)
 * Results go to stdout and to results/upload-speed.json.
 */
import { type Page, type Request, expect, test } from '@playwright/test';
import { randomBytes } from 'node:crypto';
import { mkdirSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

import { deleteForever, handleOnboarding, openFolder, row } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const bigMiB = Number(process.env.E2E_UPLOAD_MB || 256);
const smallCount = Number(process.env.E2E_UPLOAD_FILES || 10);
const run = Date.now().toString(36);
const folderName = `e2e-speed-${run}`;

test.describe.configure({ mode: 'serial' });
test.skip(process.env.E2E_UPLOAD_BENCH !== '1', 'Set E2E_UPLOAD_BENCH=1 to measure upload speed.');

interface Result {
    name: string;
    bytes: number;
    seconds: number;
    mibPerSecond: number;
    blocks: number;
    blockSecondsP50: number;
    blockSecondsMax: number;
}
const results: Result[] = [];

let page: Page;

test.beforeAll(async ({ browser }) => {
    page = await (await browser.newContext()).newPage();
    await handleOnboarding(page);
});

test.afterAll(async () => {
    test.setTimeout(180_000);
    if (page && process.env.E2E_KEEP !== '1') {
        await deleteForever(page, [folderName]).catch((e) => console.warn(`cleanup failed: ${e}`));
    }
    const out = path.resolve('results');
    mkdirSync(out, { recursive: true });
    writeFileSync(path.join(out, 'upload-speed.json'), JSON.stringify(results, null, 2) + '\n');
    for (const r of results) {
        console.log(
            `upload-speed ${r.name}: ${(r.bytes / 2 ** 20).toFixed(0)} MiB in ${r.seconds.toFixed(2)} s = ` +
                `${r.mibPerSecond.toFixed(1)} MiB/s (${r.blocks} blocks, block p50 ${r.blockSecondsP50.toFixed(2)} s, max ${r.blockSecondsMax.toFixed(2)} s)`
        );
    }
});

/** Uploads files through the toolbar and waits until every one of them is committed. */
const measure = async (name: string, files: { name: string; buffer: Buffer }[]) => {
    // Playwright passes large files by path only.
    const dir = path.join(tmpdir(), `e2e-speed-${run}`);
    mkdirSync(dir, { recursive: true });
    const paths = files.map((f) => {
        const p = path.join(dir, f.name);
        writeFileSync(p, f.buffer);
        return p;
    });
    const blockTimes: number[] = [];
    const started = new Map<Request, number>();
    const onRequest = (req: Request) => {
        if (req.method() === 'POST' && /\/storage\/blocks\//.test(req.url())) {
            started.set(req, Date.now());
        }
    };
    const onFinished = (req: Request) => {
        const t = started.get(req);
        if (t !== undefined) {
            blockTimes.push((Date.now() - t) / 1000);
        }
    };
    page.on('request', onRequest);
    page.on('requestfinished', onFinished);
    let commits = 0;
    const allCommitted = new Promise<void>((resolve) => {
        page.on('response', (res) => {
            // Committing a revision: PUT .../files/{id}/revisions/{id} (v1 and v2 paths).
            if (res.request().method() === 'PUT' && /\/revisions\/[^/]+$/.test(new URL(res.url()).pathname) && res.ok()) {
                if (++commits === files.length) {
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
    page.off('request', onRequest);
    page.off('requestfinished', onFinished);
    for (const f of files) {
        await expect(row(page, f.name)).toBeVisible({ timeout: 60_000 });
    }
    const bytes = files.reduce((n, f) => n + f.buffer.length, 0);
    blockTimes.sort((a, b) => a - b);
    results.push({
        name,
        bytes,
        seconds,
        mibPerSecond: bytes / 2 ** 20 / seconds,
        blocks: blockTimes.length,
        blockSecondsP50: blockTimes[Math.floor(blockTimes.length / 2)] ?? 0,
        blockSecondsMax: blockTimes[blockTimes.length - 1] ?? 0,
    });
};

test('sign in and open a folder', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(folderName);
    await page.getByRole('button', { name: 'Create', exact: true }).click();
    await openFolder(page, folderName);
});

test('upload one large file', async () => {
    test.setTimeout(900_000);
    await measure(`1 file of ${bigMiB} MiB`, [{ name: `big-${run}.bin`, buffer: randomBytes(bigMiB * 2 ** 20) }]);
});

test('upload many files at once', async () => {
    test.skip(smallCount < 1);
    test.setTimeout(900_000);
    const files = Array.from({ length: smallCount }, (_, i) => ({ name: `small-${run}-${i}.bin`, buffer: randomBytes(8 * 2 ** 20) }));
    await measure(`${smallCount} files of 8 MiB`, files);
});
