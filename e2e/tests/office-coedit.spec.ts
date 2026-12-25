/**
 * Co-editing in the office editor (web/office, docs/office-relay.md), end to end: one
 * spreadsheet open in two browsers at once. Each types into its own cell; the other sees the
 * edit through the relay, end-to-end encrypted. One of them saves the file for both, and the
 * downloaded file has both edits.
 *
 * The two browsers sign in as the same account (two sessions are two editors to the relay).
 * With E2E_DATA set to the server's data directory it also checks that the server stored none of
 * the typed text.
 */
import { readFileSync, readdirSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { inflateRawSync } from 'node:zlib';

import { type BrowserContext, type Frame, type Page, expect, test } from '@playwright/test';

import { handleOnboarding, openFolder, readDownload, row, selectItem, selectOnly } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';

const run = Date.now().toString(36);
const folderName = `e2e-coedit-${run}`;
const fileName = 'New spreadsheet.xlsx';
const textA = `Alpha${run}`;
const textB = `Bravo${run}`;

test.describe.configure({ mode: 'serial' });

let contextA: BrowserContext;
let contextB: BrowserContext;
let a: Page;
let b: Page;

const unzipText = (buf: Buffer) => {
    const out: string[] = [];
    let eocd = buf.length - 22;
    while (eocd >= 0 && buf.readUInt32LE(eocd) !== 0x06054b50) {
        eocd--;
    }
    const count = buf.readUInt16LE(eocd + 10);
    let p = buf.readUInt32LE(eocd + 16);
    for (let i = 0; i < count; i++) {
        const method = buf.readUInt16LE(p + 10);
        const size = buf.readUInt32LE(p + 20);
        const nameLen = buf.readUInt16LE(p + 28);
        const local = buf.readUInt32LE(p + 42);
        const start = local + 30 + buf.readUInt16LE(local + 26) + buf.readUInt16LE(local + 28);
        const data = buf.subarray(start, start + size);
        out.push((method === 8 ? inflateRawSync(data) : data).toString('utf8'));
        p += 46 + nameLen + buf.readUInt16LE(p + 30) + buf.readUInt16LE(p + 32);
    }
    return out.join('\n');
};

const editorFrame = (page: Page): Frame => {
    const f = page.frames().find((fr) => fr.url().includes('/assets/office/editor.html'));
    if (!f) {
        throw new Error('no editor frame');
    }
    return f;
};

/** The text of the spreadsheet as the editor in `page` has it now. */
const editorText = async (page: Page) => {
    const bytes = await editorFrame(page).evaluate(async () => {
        const out = await (window as any).vdOffice.exportFile();
        return Array.from(out as Uint8Array);
    });
    return unzipText(Buffer.from(bytes));
};

const signIn = async (page: Page) => {
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
};

const waitForEditor = async (page: Page) => {
    await expect(page).toHaveURL(/\/office\//, { timeout: 60_000 });
    await expect(page.getByTestId('office-status')).toHaveAttribute('data-status', /^(saved|ready|unsaved)$/, {
        timeout: 120_000,
    });
    await page.waitForTimeout(1500);
    await page.keyboard.press('Escape');
};

const relayURLs: string[] = [];
const relayFrames: string[] = [];

test.beforeAll(async ({ browser }) => {
    contextA = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    contextB = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    a = await contextA.newPage();
    b = await contextB.newPage();
    // Everything that goes over the relay, both ways, to check that none of it is readable.
    for (const page of [a, b]) {
        page.on('websocket', (ws) => {
            relayURLs.push(ws.url());
            ws.on('framesent', (f) => relayFrames.push(String(f.payload)));
            ws.on('framereceived', (f) => relayFrames.push(String(f.payload)));
        });
    }
    await handleOnboarding(a);
    await handleOnboarding(b);
});

test.afterAll(async () => {
    try {
        if (a && !a.isClosed()) {
            await a.goto('/');
            await expect(a.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
            const item = row(a, folderName);
            if (await item.isVisible({ timeout: 15_000 }).catch(() => false)) {
                await selectOnly(item);
                await a.getByTestId('toolbar-trash').click();
                await expect(item).toBeHidden();
                await a.getByRole('link', { name: 'Trash', exact: true }).click();
                await selectItem(a, folderName);
                await a.getByTestId('toolbar-delete').click();
                await a.getByRole('dialog').getByRole('button', { name: 'Delete permanently' }).click();
                await expect(row(a, folderName)).toBeHidden();
            }
        }
    } catch (error) {
        console.warn(`co-editing flow: could not delete ${folderName}: ${String(error)}`);
    }
    await contextA?.close();
    await contextB?.close();
});

test('co-editing: two editors open one spreadsheet', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await signIn(a);
    await a.getByTestId('toolbar-new-folder').click();
    await a.getByTestId('input-new-folder-name').fill(folderName);
    await a.getByRole('button', { name: 'Create', exact: true }).click();
    await openFolder(a, folderName);
    await a.getByRole('button', { name: 'New', exact: true }).first().click();
    await a.getByTestId('dropdown-office-new-spreadsheet').click();
    await waitForEditor(a);

    await signIn(b);
    await openFolder(b, folderName);
    await row(b, fileName).dblclick();
    await waitForEditor(b);

    // Each sees the other.
    await expect(a.getByTestId('office-members')).toContainText('You', { timeout: 30_000 });
    await expect(a.getByTestId('office-members').locator('span')).toHaveCount(2);
    await expect(b.getByTestId('office-members').locator('span')).toHaveCount(2);
});

test('co-editing: an edit in one editor shows in the other', async () => {
    await a.mouse.click(400, 300);
    await a.keyboard.type(textA, { delay: 20 });
    await a.keyboard.press('Enter');
    await expect.poll(() => editorText(b), { timeout: 30_000 }).toContain(textA);

    await b.mouse.click(400, 400);
    await b.keyboard.type(textB, { delay: 20 });
    await b.keyboard.press('Enter');
    await expect.poll(() => editorText(a), { timeout: 30_000 }).toContain(textB);
    await a.screenshot({ path: 'results/office-coedit-a.png' });
    await b.screenshot({ path: 'results/office-coedit-b.png' });
});

test('co-editing: the saved file has both edits', async () => {
    // One editor saves for both; then both close.
    await expect(a.getByTestId('office-status')).toHaveAttribute('data-status', 'saved', { timeout: 60_000 });
    await expect(b.getByTestId('office-status')).toHaveAttribute('data-status', 'saved', { timeout: 60_000 });
    await b.getByTestId('office-close').click();
    await a.getByTestId('office-close').click();
    await expect(row(a, fileName)).toBeVisible({ timeout: 30_000 });
    await selectItem(a, fileName);
    const { path } = await readDownload(a, () => a.getByTestId('toolbar-download').click());
    const text = unzipText(readFileSync(path!));
    expect(text).toContain(textA);
    expect(text).toContain(textB);
});

test('co-editing: the relay carried none of the text', async () => {
    // The editors used the relay, from the editor's origin (office.<domain>, or Drive's own).
    expect(relayURLs.length).toBeGreaterThan(0);
    for (const url of relayURLs) {
        expect(url).toContain('/api/drive/v2/office/ws');
    }
    expect(relayFrames.length).toBeGreaterThan(10);
    const decoded = relayFrames.flatMap((f) => {
        const out = [f];
        try {
            const msg = JSON.parse(f);
            const items = [msg, ...(Array.isArray(msg.log) ? msg.log : [])];
            for (const item of items) {
                if (typeof item.d === 'string') {
                    out.push(Buffer.from(item.d, 'base64').toString('latin1'));
                }
            }
        } catch {
            /* not JSON */
        }
        return out;
    });
    for (const t of [textA, textB]) {
        expect(decoded.filter((f) => f.includes(t)), `relay frames containing ${t}`).toEqual([]);
    }
});

test('co-editing: the server stored none of the text', async () => {
    const data = process.env.E2E_DATA;
    test.skip(!data, 'Set E2E_DATA to the server data directory to check what it stored.');
    const walk = (dir: string): string[] =>
        readdirSync(dir).flatMap((f) => {
            const p = join(dir, f);
            return statSync(p).isDirectory() ? walk(p) : [p];
        });
    // Its database, blocks and logs alike.
    for (const file of walk(data!)) {
        const bytes = readFileSync(file);
        for (const t of [textA, textB]) {
            expect(bytes.includes(Buffer.from(t)), `${file} contains ${t}`).toBe(false);
        }
    }
});
