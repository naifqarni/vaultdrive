/**
 * The diagram editor (web/diagrams), end to end: a new diagram from the "New" menu opens in
 * draw.io running in the browser, edited through draw.io's own menus, saved as a new revision
 * (encrypted by the Drive app) and read back by opening it again and by downloading it. Then two
 * browsers edit one diagram at once (co-editing through the office relay, end-to-end encrypted)
 * and each sees the other's shapes.
 *
 * It also checks the editor's isolation: its page has its policy, cannot reach another host,
 * ignores messages from other origins and leaves nothing in storage; and that the shapes' text
 * appears in no relay frame and, with E2E_DATA set to the server's data directory
 * (scripts/start-server.sh), nowhere in what the server stored.
 *
 * Independent of the other flows: it signs in by itself and deletes its folder at the end.
 */
import { readFileSync, readdirSync, statSync } from 'node:fs';
import { join } from 'node:path';

import { type BrowserContext, type Frame, type Page, expect, test } from '@playwright/test';

import { handleOnboarding, openFolder, readDownload, row, selectItem } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';

const run = Date.now().toString(36);
const folderName = `e2e-diagrams-${run}`;
const fileName = 'New diagram.drawio';
const label = `Shape${run}`;
const labelA = `Alpha${run}`;
const labelB = `Bravo${run}`;

// Drive on http://localhost:<port> frames the editor from http://office.localhost:<port>, as
// drive.<domain> frames office.<domain> in production (serve-client.mjs). With E2E_BASE_URL the
// client is served elsewhere, as it is.
const baseURL = process.env.E2E_BASE_URL ? undefined : `http://localhost:${process.env.PORT || 4173}`;

test.describe.configure({ mode: 'serial' });

let contextA: BrowserContext;
let contextB: BrowserContext;
let a: Page;
let b: Page;
const relayFrames: string[] = [];

const editorFrame = (page: Page): Frame => {
    const f = page.frames().find((fr) => fr.url().includes('/assets/office/drawio/editor.html'));
    if (!f) {
        throw new Error('no diagram editor frame');
    }
    return f;
};

const signIn = async (page: Page) => {
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
};

const status = (page: Page) => page.getByTestId('diagram-status');

const waitForEditor = async (page: Page) => {
    await expect(page).toHaveURL(/\/diagram\//, { timeout: 60_000 });
    await expect(status(page)).toHaveAttribute('data-status', /^(saved|ready)$/, { timeout: 120_000 });
    const editor = page.frameLocator('iframe[src*="/assets/office/drawio/editor.html"]');
    await expect(editor.locator('.geDiagramContainer').first()).toBeVisible({ timeout: 60_000 });
};

/** The labels of the shapes the editor in `page` shows now. */
const labels = async (page: Page) =>
    editorFrame(page).evaluate(() =>
        Array.from(document.querySelectorAll('.geDiagramContainer svg foreignObject, .geDiagramContainer svg text'))
            .map((e) => e.textContent || '')
            .filter(Boolean)
    );

/**
 * Adds a shape with the given text through draw.io's own UI: Extras > Edit Diagram shows the
 * diagram's XML, which takes one more cell.
 */
const editXml = async (page: Page, change: (xml: string) => string) => {
    const editor = page.frameLocator('iframe[src*="/assets/office/drawio/editor.html"]');
    await editor.locator('.geMenubar a', { hasText: 'Extras' }).click();
    await editor.locator('.mxPopupMenu td', { hasText: /^Edit Diagram/ }).first().click();
    const area = editor.locator('.geDialog textarea').first();
    await expect(area).toBeVisible();
    await area.fill(change(await area.inputValue()));
    await editor.locator('.geDialog button', { hasText: /^(OK|Apply)$/ }).click();
    await expect(editor.locator('.geDialog')).toBeHidden();
};

const addShape = (page: Page, text: string, x: number) =>
    editXml(page, (xml) =>
        xml.replace(
            '</root>',
            `<mxCell id="vd-${text}" value="${text}" style="rounded=1;whiteSpace=wrap;html=1;" vertex="1" parent="1"><mxGeometry x="${x}" y="80" width="140" height="60" as="geometry"/></mxCell></root>`
        )
    );

/** Gives the shape that was added with `text` another text. */
const renameShape = (page: Page, text: string, to: string) =>
    editXml(page, (xml) => xml.replace(`value="${text}"`, `value="${to}"`));

test.beforeAll(async ({ browser }) => {
    contextA = await browser.newContext({ baseURL, viewport: { width: 1280, height: 800 } });
    contextB = await browser.newContext({ baseURL, viewport: { width: 1280, height: 800 } });
    a = await contextA.newPage();
    b = await contextB.newPage();
    for (const page of [a, b]) {
        page.on('websocket', (ws) => {
            if (!ws.url().includes('/office/ws')) {
                return;
            }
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
                await item.click();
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
        console.warn(`diagrams flow: could not delete ${folderName}: ${String(error)}`);
    }
    await contextA?.close();
    await contextB?.close();
});

test('diagrams: set up', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await signIn(a);
    await a.getByTestId('toolbar-new-folder').click();
    await a.getByTestId('input-new-folder-name').fill(folderName);
    await a.getByRole('button', { name: 'Create', exact: true }).click();
    await openFolder(a, folderName);
});

test('diagrams: a new diagram from the New menu, edited and saved', async () => {
    await a.getByRole('button', { name: 'New', exact: true }).first().click();
    await a.getByTestId('dropdown-diagram-new').click();
    await waitForEditor(a);
    await addShape(a, label, 40);
    await expect(status(a)).toHaveAttribute('data-status', /^(unsaved|saving|saved)$/);
    await expect(status(a)).toHaveAttribute('data-status', 'saved', { timeout: 60_000 });
    await a.screenshot({ path: 'results/diagram-edit.png' });
    await a.getByTestId('diagram-close').click();
    await expect(a.getByTestId('diagram-editor')).toBeHidden({ timeout: 30_000 });
    await expect(row(a, fileName)).toBeVisible({ timeout: 30_000 });

    // Downloaded (decrypted by Drive), it is draw.io's XML with the shape.
    await selectItem(a, fileName);
    const { path } = await readDownload(a, () => a.getByTestId('toolbar-download').click());
    const xml = readFileSync(path!, 'utf8');
    expect(xml).toContain('<mxfile');
    expect(xml).toContain(label);
    // The finished download's panel would cover the editor's dialogs.
    await a.getByTestId('drive-transfers-manager:close').click();

    // Opened again, it shows the shape.
    await row(a, fileName).dblclick();
    await waitForEditor(a);
    await expect.poll(() => labels(a), { timeout: 30_000 }).toContain(label);
});

test('diagrams: the editor is isolated', async () => {
    const f = editorFrame(a);
    const origin = new URL(f.url()).origin;
    // Its own address, its policy, and the Drive page it answers.
    const csp = await f.evaluate(async () => (await fetch(location.pathname)).headers.get('content-security-policy') || '');
    expect(csp).toContain("connect-src 'self' blob: data:");
    expect(csp).toContain('frame-ancestors');
    expect(new URL(f.url()).searchParams.get('vdparent')).toBe(new URL(a.url()).origin);
    // Only the parameters guard.js lets through.
    expect(new URL(f.url()).searchParams.get('stealth')).toBe('1');
    expect(new URL(f.url()).searchParams.get('lockdown')).toBe('1');

    // Nothing reaches another host from inside the editor.
    const outside = await f.evaluate(async () => {
        const results: string[] = [];
        try {
            await fetch('https://example.com/');
            results.push('fetch');
        } catch {
            /* blocked */
        }
        await new Promise<void>((resolve) => {
            const img = new Image();
            img.onload = () => {
                results.push('img');
                resolve();
            };
            img.onerror = () => resolve();
            img.src = 'https://example.com/pixel.png';
        });
        return results;
    });
    expect(outside).toEqual([]);

    // Not even its own host's relay: a compromised editor cannot send a diagram away through a
    // room of its own (guard.js narrows connect-src to draw.io's files).
    const relay = await f.evaluate(async () => {
        const got: string[] = [];
        try {
            await fetch('/api/drive/v2/office/ws');
            got.push('fetch');
        } catch {
            /* blocked */
        }
        await new Promise<void>((resolve) => {
            try {
                const ws = new WebSocket(location.origin.replace(/^http/, 'ws') + '/api/drive/v2/office/ws?token=x');
                ws.onopen = () => {
                    got.push('ws');
                    resolve();
                };
                ws.onerror = () => resolve();
            } catch {
                resolve();
            }
        });
        return got;
    });
    expect(relay).toEqual([]);

    // Opened on its own instead of in Drive's frame (a link, or another site's window.open,
    // whose messages draw.io would take), it loads nothing.
    const probe = await contextA.newPage();
    await probe.goto(`${origin}/assets/office/drawio/editor.html?vdparent=${encodeURIComponent('https://evil.example')}#P{"dev":"1"}`, { waitUntil: 'commit' });
    await probe.waitForTimeout(2000);
    expect(await probe.locator('.geDiagramContainer').count()).toBe(0);
    expect(await probe.evaluate(() => typeof (window as any).App)).toBe('undefined');
    await probe.close();

    // draw.io keeps nothing in storage (local=1, and guard.js wipes it). On a host of its own
    // the origin's storage holds nothing at all; framed from Drive's origin, nothing of draw.io's.
    const kept = await f.evaluate(() => [...Object.keys(localStorage), ...Object.keys(sessionStorage)]);
    if (new URL(f.url()).hostname.startsWith('office.')) {
        expect(kept).toEqual([]);
    } else {
        expect(kept.filter((k) => k.startsWith('.') || /drawio|mxgraph|diagram/i.test(k))).toEqual([]);
    }
});

test('diagrams: two editors edit one diagram at once', async () => {
    // Opened in the first browser (still open from the last test) and in a second one.
    await signIn(b);
    await openFolder(b, folderName);
    await row(b, fileName).dblclick();
    await waitForEditor(b);
    await expect(a.getByTestId('diagram-members').locator('span')).toHaveCount(2, { timeout: 30_000 });
    await expect(b.getByTestId('diagram-members').locator('span')).toHaveCount(2, { timeout: 30_000 });

    // Each adds a shape; the other sees it.
    await addShape(a, labelA, 240);
    await expect.poll(() => labels(b), { timeout: 30_000 }).toContain(labelA);
    await addShape(b, labelB, 440);
    await expect.poll(() => labels(a), { timeout: 30_000 }).toContain(labelB);

    // At the same time: both end with the same diagram.
    await Promise.all([addShape(a, `${labelA}-2`, 640), addShape(b, `${labelB}-2`, 840)]);
    await expect
        .poll(async () => JSON.stringify((await labels(a)).sort()) === JSON.stringify((await labels(b)).sort()), {
            timeout: 30_000,
        })
        .toBe(true);
    // Both change the text of the same shape at the same time: the relay's order decides, and
    // both end with the same text.
    await Promise.all([renameShape(a, label, `${label}-A`), renameShape(b, label, `${label}-B`)]);
    await expect
        .poll(async () => JSON.stringify((await labels(a)).sort()) === JSON.stringify((await labels(b)).sort()), {
            timeout: 30_000,
        })
        .toBe(true);
    const renamed = (await labels(a)).filter((l) => l.startsWith(label));
    expect(renamed.length).toBe(1);
    expect([`${label}-A`, `${label}-B`]).toContain(renamed[0]);
    const both = await labels(a);
    expect(both).toEqual(expect.arrayContaining([renamed[0], labelA, labelB, `${labelA}-2`, `${labelB}-2`]));
    await a.screenshot({ path: 'results/diagram-coedit-a.png' });
    await b.screenshot({ path: 'results/diagram-coedit-b.png' });

    // One of them saves for both.
    await expect(status(a)).toHaveAttribute('data-status', 'saved', { timeout: 60_000 });
    await expect(status(b)).toHaveAttribute('data-status', 'saved', { timeout: 60_000 });
    await b.getByTestId('diagram-close').click();
    await a.getByTestId('diagram-close').click();
    await expect(row(a, fileName)).toBeVisible({ timeout: 30_000 });
    await selectItem(a, fileName);
    const { path } = await readDownload(a, () => a.getByTestId('toolbar-download').click());
    const xml = readFileSync(path!, 'utf8');
    for (const l of [renamed[0], labelA, labelB, `${labelA}-2`, `${labelB}-2`]) {
        expect(xml).toContain(l);
    }

    // The relay carried only ciphertext.
    expect(relayFrames.length).toBeGreaterThan(0);
    for (const frame of relayFrames) {
        for (const l of [labelA, labelB]) {
            expect(frame).not.toContain(l);
        }
    }
});

test('diagrams: not offered where the editor would share Drive\'s origin', async () => {
    // Drive on 127.0.0.1 has no office host: draw.io would run with Drive's own origin, so
    // diagrams are plain files there and "New diagram" is not offered.
    test.skip(!!process.env.E2E_BASE_URL, 'Needs the rig\'s own server.');
    const context = await a.context().browser()!.newContext({
        baseURL: `http://127.0.0.1:${process.env.PORT || 4173}`,
        viewport: { width: 1280, height: 800 },
    });
    const page = await context.newPage();
    await handleOnboarding(page);
    await signIn(page);
    await openFolder(page, folderName);
    await page.getByRole('button', { name: 'New', exact: true }).first().click();
    await expect(page.getByTestId('dropdown-office-new-spreadsheet')).toBeVisible();
    await expect(page.getByTestId('dropdown-diagram-new')).toHaveCount(0);
    await page.keyboard.press('Escape');
    await row(page, fileName).dblclick();
    await page.waitForTimeout(2000);
    await expect(page).not.toHaveURL(/\/diagram\//);
    await context.close();
});

test('diagrams: the server stored no diagram text', async () => {
    const data = process.env.E2E_DATA;
    test.skip(!data, 'Set E2E_DATA to the server data directory.');
    const hits: string[] = [];
    const walk = (dir: string) => {
        for (const name of readdirSync(dir)) {
            const p = join(dir, name);
            const st = statSync(p);
            if (st.isDirectory()) {
                walk(p);
            } else if (st.size < 512 * 1024 * 1024 && name !== 'vaultdrive') {
                const text = readFileSync(p).toString('latin1');
                for (const l of [label, labelA, labelB]) {
                    if (text.includes(l)) {
                        hits.push(`${p}: ${l}`);
                    }
                }
            }
        }
    };
    walk(data!);
    expect(hits).toEqual([]);
});
