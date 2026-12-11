import { type Browser, type BrowserContext, type Page, expect, test } from '@playwright/test';

import { ApiRecorder, deleteForever, handleOnboarding } from './helpers';

// Proton Docs, opened from Drive. Needs the Docs build (npm run build:docs) and is skipped
// without E2E_DOCS=1.
//
// Drive opens a document at docs.<its host>; serve-client.mjs serves Docs and its editor by host
// name and redirects docs.localhost to docs.vaultdrive.localhost (README, "Proton Docs"). The
// flows start where a person would, at http://localhost:<port>.

const username = process.env.E2E_USERNAME;
const password = process.env.E2E_PASSWORD;
const port = Number(process.env.PORT || 4173);
const driveURL = process.env.E2E_DOCS_DRIVE_URL || `http://localhost:${port}`;

const text = `Hello from vaultdrive ${Date.now()}`;

test.describe.configure({ mode: 'serial' });
test.skip(process.env.E2E_DOCS !== '1' || !username || !password, 'set E2E_DOCS=1 and E2E_USERNAME/E2E_PASSWORD');

let context: BrowserContext;
let drive: Page;
let doc: Page;
let docURL = '';
const created: string[] = [];
const api = new ApiRecorder();

const signIn = async (page: Page, url: string) => {
    await page.goto(url);
    await page.locator('#username').fill(username!);
    await page.locator('#password').fill(password!);
    await page.getByRole('button', { name: 'Sign in' }).click();
};

const editor = (page: Page) => page.frameLocator('iframe').locator('[contenteditable="true"]').first();

const editorText = (page: Page) => editor(page).innerText();

const newDocument = async () => {
    await drive.bringToFront();
    const [page] = await Promise.all([
        context.waitForEvent('page'),
        (async () => {
            // The toolbar's button (the first "New..." button can be New folder, and the menu's
            // text also matches the toolbar icon's hidden label).
            await drive.getByTestId('toolbar-new-document').click();
        })(),
    ]);
    api.watch(page);
    return page;
};

const docsSession = async (browser: Browser) => {
    const ctx = await browser.newContext();
    const page = await ctx.newPage();
    api.watch(page);
    await signIn(page, docURL.replace(/\/doc\?.*/, '/login'));
    // Signed in once Docs shows its home page; opening the document earlier loses the session.
    await page.waitForURL(/\/recents/, { timeout: 60_000 });
    // The document URL Docs shows has no session index; a new tab needs it (/u/<localID>/).
    await page.goto(docURL.replace(/\/doc\?/, '/u/0/doc?'));
    return { ctx, page };
};

test.beforeAll(async ({ browser }) => {
    context = await browser.newContext();
    drive = await context.newPage();
    api.watch(drive);
    await handleOnboarding(drive);
});

test.afterAll(async () => {
    // Leave the account as it was: delete this run's documents for good (E2E_KEEP=1 keeps them).
    if (created.length && process.env.E2E_KEEP !== '1') {
        await drive.bringToFront();
        await drive.reload();
        await deleteForever(drive, created).catch((error) => console.warn(`docs: cleanup failed: ${error}`));
    }
    await context?.close();
});

test.afterEach(async ({}, testInfo) => {
    await api.attach(testInfo);
    api.reset();
});

test('docs: sign in to Drive', async () => {
    await signIn(drive, `${driveURL}/login`);
    await expect(drive.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
});

test('docs: new document opens Docs', async () => {
    // Docs keeps its own session, on its own host: the first document asks to sign in there.
    const first = await newDocument();
    await first.waitForURL(/\/login|mode=open/, { timeout: 60_000 });
    if (new URL(first.url()).pathname.startsWith('/login')) {
        await first.locator('#username').fill(username!);
        await first.locator('#password').fill(password!);
        await first.getByRole('button', { name: 'Sign in' }).click();
        await first.waitForURL((url) => !url.pathname.startsWith('/login'), { timeout: 60_000 });
        await first.close();
        doc = await newDocument();
    } else {
        doc = first;
    }
    await doc.waitForURL(/mode=open.*linkId=/, { timeout: 60_000 });
    docURL = doc.url();
    await expect(editor(doc)).toBeVisible({ timeout: 60_000 });
    // The tab title is the document's name.
    await expect.poll(() => doc.title()).toMatch(/Untitled document/);
    created.push((await doc.title()).replace(/ [-|] Proton Docs$/, ''));
});

test('docs: type and save', async () => {
    await editor(doc).click();
    await editor(doc).pressSequentially(text, { delay: 20 });
    // The status chip reads Offline or Saving until the server has the change.
    await expect(doc.getByRole('button', { name: 'End-to-end encrypted' })).toBeVisible({ timeout: 30_000 });
    await expect.poll(() => editorText(doc)).toContain(text);
});

test('docs: live edit reaches a second browser', async ({ browser }) => {
    const other = await docsSession(browser);
    try {
        await expect.poll(() => editorText(other.page), { timeout: 60_000 }).toContain(text);
        await editor(doc).pressSequentially(' LIVE', { delay: 20 });
        await expect.poll(() => editorText(other.page), { timeout: 30_000 }).toContain(`${text} LIVE`);
    } finally {
        await other.ctx.close();
    }
});

test('docs: text is still there after a reload', async () => {
    // Give the client a moment to commit the last update before reloading.
    await doc.waitForTimeout(3_000);
    // Probe (branch ci/docs-reload-probe): what the page and its frames hold around the reload.
    const lines: string[] = [];
    const t0 = Date.now();
    const log = (m: string) => lines.push(`+${Date.now() - t0}ms ${m}`);
    const storage = async () => {
        for (const f of doc.frames()) {
            const keys = await f
                .evaluate(() => ({
                    local: Object.keys(localStorage).sort().join(','),
                    session: Object.keys(sessionStorage).sort().join(','),
                }))
                .catch((e) => ({ local: `error ${e}`, session: '' }));
            log(`frame ${f.url().replace(/[?#].*/, '')} local=[${keys.local}] session=[${keys.session}]`);
        }
    };
    doc.on('console', (m) => log(`console ${m.type()} ${m.text().slice(0, 300)}`));
    doc.on('framenavigated', (f) => log(`navigated ${f === doc.mainFrame() ? 'main' : 'frame'} ${f.url().replace(/[?#].*/, '')}`));
    doc.on('response', (r) => {
        if (r.status() >= 300) log(`response ${r.status()} ${r.request().method()} ${r.url().replace(/[?#].*/, '')}`);
    });
    log(`before reload ${doc.url().replace(/[?#].*/, '')}`);
    await storage();
    await doc.reload();
    try {
        await expect.poll(() => editorText(doc), { timeout: 60_000 }).toContain(`${text} LIVE`);
    } catch (error) {
        log(`after reload ${doc.url().replace(/[?#].*/, '')}`);
        await storage();
        console.log(`----- docs reload probe\n${lines.join('\n')}\n-----`);
        throw error;
    }
});
