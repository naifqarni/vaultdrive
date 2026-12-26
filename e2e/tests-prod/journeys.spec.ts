/**
 * Signed-in journeys on a production web build (web/build.sh) served with the headers of
 * deploy/proxy/Caddyfile, behind TLS, as a deployment serves them. Watches every page and frame
 * for Content-Security-Policy violations and other refused loads; the run fails on any.
 *
 * scripts/prod-run.sh sets it all up (a production build, Caddy with deploy/proxy/Caddyfile, a
 * TLS front on 443, the server, an account, the files) and runs this spec. It drives the same
 * journeys as the rig's specs, through the Account app's sign-in as the shipped apps do:
 * previews (image, PDF, video), a public link, the office editor, /docs, Calendar and the
 * signed-out sign-up page with its challenge frame.
 */
import { type BrowserContext, type ConsoleMessage, type Page, expect, test } from '@playwright/test';
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

import { handleOnboarding, row, selectItem } from '../tests/helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const domain = process.env.PROD_DOMAIN || 'vaultdrive.localhost';
const files = process.env.PROD_FILES || 'results/prod-files';
const url = (app: string, path = '/') => `https://${app}.${domain}${path}`;
const run = Date.now().toString(36);

test.describe.configure({ mode: 'serial' });

const problems: string[] = [];
const seen: string[] = [];
let context: BrowserContext;
let page: Page;

// Every frame reports its CSP violations to the console, where they are collected.
const watch = (ctx: BrowserContext, who: string) => {
    ctx.addInitScript(() => {
        document.addEventListener('securitypolicyviolation', (e) => {
            console.error(`CSP-VIOLATION ${e.effectiveDirective} blocked=${e.blockedURI} on ${location.origin}${location.pathname} sample=${e.sample}`);
        });
    });
    const onConsole = (p: Page) => (m: ConsoleMessage) => {
        const text = m.text();
        if (/CSP-VIOLATION|Content Security Policy|Refused to|blocked by CORS|Cross-Origin|ERR_BLOCKED/i.test(text)) {
            problems.push(`[${who}] ${p.url().slice(0, 80)}: ${text.slice(0, 300)}`);
        } else if (m.type() === 'error') {
            seen.push(`[${who}] ${text.slice(0, 200)}`);
        }
    };
    ctx.on('page', (p) => {
        p.on('console', onConsole(p));
        p.on('requestfailed', (r) => {
            const f = r.failure()?.errorText || '';
            if (/BLOCKED|csp|CORS/i.test(f)) problems.push(`[${who}] request ${r.url().slice(0, 120)}: ${f}`);
        });
        p.on('response', (r) => {
            if (r.status() >= 500) seen.push(`[${who}] ${r.status()} ${r.request().method()} ${r.url().slice(0, 120)}`);
        });
    });
};

const signIn = async (p: Page, app: string) => {
    await p.goto(url(app));
    await p.waitForURL((u) => u.host === `account.${domain}`, { timeout: 60_000 });
    await p.locator('#username').fill(username);
    if (!(await p.locator('#password').isVisible())) {
        await p.getByRole('button', { name: 'Continue', exact: true }).click();
    }
    await p.locator('#password').fill(password);
    await p.getByRole('button', { name: /^(Sign in|Continue)$/ }).click();
    await p.waitForURL((u) => u.host === `${app}.${domain}`, { timeout: 90_000 });
};

const upload = async (name: string, file: string, mimeType: string) => {
    const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.getByTestId('toolbar-upload-file').click()]);
    await chooser.setFiles({ name, mimeType, buffer: readFileSync(join(files, file)) });
    await expect(row(page, name)).toBeVisible({ timeout: 60_000 });
};

const closePreview = async () => {
    await page.keyboard.press('Escape');
    await page.waitForTimeout(500);
};

test.beforeAll(async ({ browser }) => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    context = await browser.newContext({ viewport: { width: 1280, height: 800 }, ignoreHTTPSErrors: true });
    watch(context, 'owner');
    page = await context.newPage();
    await handleOnboarding(page);
});

test.afterAll(async () => {
    console.log(`\n== other console errors and 5xx (${seen.length}):\n${[...new Set(seen)].slice(0, 60).join('\n')}`);
    console.log(`\n== CSP / blocked (${problems.length}):\n${[...new Set(problems)].join('\n')}`);
    await context?.close();
});

test('the shipped pages carry the policy and no inline script', async () => {
    const res = await page.request.get(url('drive'));
    const csp = res.headers()['content-security-policy'] || '';
    expect(csp).toContain("script-src 'self' 'wasm-unsafe-eval'");
    expect(csp).not.toContain("'unsafe-inline' 'unsafe-eval'");
    const html = await res.text();
    expect(html).toMatch(/<script src="\/assets\/csp\/inline-[0-9a-f]{16}\.js"><\/script>/);
});

test('the error fallback shows when the main bundle fails to load', async ({ browser }) => {
    const ctx = await browser.newContext({ ignoreHTTPSErrors: true });
    watch(ctx, 'fallback');
    const p = await ctx.newPage();
    await p.route(/\/assets\/static\/index\.[0-9a-f]+\.js$/, (r) => r.abort());
    await p.goto(url('drive'));
    await expect(p.getByRole('heading', { name: 'Oops, something went wrong' })).toBeVisible({ timeout: 30_000 });
    await ctx.close();
});

test('sign in through the Account app (Drive)', async () => {
    await signIn(page, 'drive');
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 90_000 });
});

test('upload and open an image, a photo, a PDF and a video', async () => {
    await upload(`pic-${run}.png`, 'pic.png', 'image/png');
    await upload(`photo-${run}.jpg`, '../../tests/fixtures/photo-aug.jpg', 'image/jpeg');
    await upload(`doc-${run}.pdf`, 'doc.pdf', 'application/pdf');
    const hasVideo = existsSync(join(files, 'clip.webm'));
    if (hasVideo) {
        await upload(`clip-${run}.webm`, 'clip.webm', 'video/webm');
    }

    await row(page, `pic-${run}.png`).dblclick();
    await expect(page.locator('img[src^="blob:"]').first()).toBeVisible({ timeout: 60_000 });
    await page.screenshot({ path: 'results/prod-image.png' });
    await closePreview();

    await row(page, `doc-${run}.pdf`).dblclick();
    await expect(page.locator('object[data^="blob:"], iframe[src^="blob:"], embed[src^="blob:"], canvas').first()).toBeVisible({ timeout: 60_000 });
    await page.waitForTimeout(3000);
    await page.screenshot({ path: 'results/prod-pdf.png' });
    await closePreview();

    if (hasVideo) {
        await row(page, `clip-${run}.webm`).dblclick();
        const video = page.locator('video').first();
        await expect(video).toBeVisible({ timeout: 60_000 });
        await expect.poll(async () => video.evaluate((v: HTMLVideoElement) => v.readyState), { timeout: 30_000 }).toBeGreaterThan(0);
        await page.screenshot({ path: 'results/prod-video.png' });
        await closePreview();
    }

    await row(page, `photo-${run}.jpg`).dblclick();
    await expect(page.locator('img[src^="blob:"]').first()).toBeVisible({ timeout: 60_000 });
    await closePreview();
});

let publicUrl = '';
test('public link', async ({ browser }) => {
    await selectItem(page, `pic-${run}.png`);
    await page.getByTestId('toolbar-share-link').click();
    const section = page.getByTestId('share-modal-shareWithAnyoneSection');
    await expect(section).toBeVisible();
    await section.locator('label:has(input[type="checkbox"])').first().click();
    await expect(section.getByRole('checkbox').first()).toBeChecked({ timeout: 60_000 });
    publicUrl = await page.getByTestId('share-anyone-url').inputValue();
    await page.keyboard.press('Escape');
    const { pathname, hash } = new URL(publicUrl);
    const ctx = await browser.newContext({ ignoreHTTPSErrors: true });
    watch(ctx, 'guest');
    const guest = await ctx.newPage();
    await guest.goto(url('drive', `${pathname}${hash}`));
    await expect(guest.getByText(`pic-${run}.png`).first()).toBeVisible({ timeout: 60_000 });
    await expect(guest.locator('img[src^="blob:"]').first()).toBeVisible({ timeout: 60_000 });
    await guest.screenshot({ path: 'results/prod-public.png' });
    await ctx.close();
});

test('office editor: new document, typed and saved', async () => {
    await page.goto(url('drive'));
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    await page.getByRole('button', { name: 'New', exact: true }).first().click();
    await page.getByTestId('dropdown-office-new-document').click();
    await expect(page).toHaveURL(/\/office\//, { timeout: 60_000 });
    const status = page.getByTestId('office-status');
    await expect(status).toHaveAttribute('data-status', /^(saved|ready)$/, { timeout: 120_000 });
    const editor = page.frameLocator('iframe[src*="/assets/office/editor.html"]').frameLocator('iframe[name="frameEditor"]');
    await expect(editor.locator('#editor_sdk').first()).toBeVisible({ timeout: 60_000 });
    await page.waitForTimeout(1500);
    await page.keyboard.press('Escape');
    await page.mouse.click(640, 300);
    await page.keyboard.type(`csp journey ${run}`, { delay: 20 });
    await expect(status).toHaveAttribute('data-status', /^(unsaved|saving)$/, { timeout: 30_000 });
    await page.getByTestId('office-save').click();
    await expect(status).toHaveAttribute('data-status', 'saved', { timeout: 60_000 });
    await page.screenshot({ path: 'results/prod-office.png' });
    await page.getByTestId('office-close').click();
});

test('Docs page (/docs)', async () => {
    await page.goto(url('drive', '/docs'));
    await expect(page.getByTestId('vd-docs-new').first()).toBeVisible({ timeout: 60_000 });
    await page.screenshot({ path: 'results/prod-docs.png' });
});

test('Calendar: open and create an event', async () => {
    await page.goto(url('calendar'));
    await page.waitForURL((u) => u.host === `calendar.${domain}` || u.host === `account.${domain}`, { timeout: 60_000 });
    if (new URL(page.url()).host === `account.${domain}`) {
        await page.locator('#username').fill(username);
        if (!(await page.locator('#password').isVisible())) await page.getByRole('button', { name: 'Continue', exact: true }).click();
        await page.locator('#password').fill(password);
        await page.getByRole('button', { name: /^(Sign in|Continue)$/ }).click();
        await page.waitForURL((u) => u.host === `calendar.${domain}`, { timeout: 90_000 });
    }
    const add = page.getByTestId('calendar-view:new-event-button');
    await expect(add).toBeVisible({ timeout: 90_000 });
    const dismiss = async () => {
        for (let i = 0; i < 5; i++) {
            const close = page.getByRole('dialog').getByRole('button', { name: /^(Close|Got it|Skip|Cancel|Continue|Get started|Next|Done|Keep current time zone|No|Not now)$/ });
            if (!(await close.first().isVisible().catch(() => false))) break;
            await close.first().click().catch(() => {});
            await page.waitForTimeout(500);
        }
    };
    await dismiss();
    await expect(async () => {
        await add.click();
        await expect(page.getByPlaceholder('Add title')).toBeVisible({ timeout: 5_000 });
    }).toPass({ timeout: 60_000 });
    await page.getByPlaceholder('Add title').fill(`csp event ${run}`);
    await page.getByTestId('create-event-modal:save').click();
    await expect(page.getByText(`csp event ${run}`, { exact: true }).first()).toBeVisible({ timeout: 30_000 });
    await page.screenshot({ path: 'results/prod-calendar.png' });
});

test('Account settings', async () => {
    await page.goto(url('account', '/drive'));
    await page.waitForTimeout(8000);
    await page.screenshot({ path: 'results/prod-account.png' });
});

test('signed-out sign-up page (challenge frame fonts)', async ({ browser }) => {
    const ctx = await browser.newContext({ ignoreHTTPSErrors: true });
    watch(ctx, 'signup');
    const p = await ctx.newPage();
    await p.goto(url('account', '/drive/signup'));
    await p.waitForTimeout(10_000);
    await p.screenshot({ path: 'results/prod-signup.png' });
    await ctx.close();
});

test('no CSP violation or blocked load on any page', async () => {
    expect([...new Set(problems)]).toEqual([]);
});
