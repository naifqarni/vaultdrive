/**
 * The help pages (web/help), as Drive's host serves them at /help/ (serve-client.mjs builds them
 * and sends web/Caddyfile's help_headers): every guide in English and Arabic opens, loads nothing
 * from another origin, logs no error (a style or font the policy blocked would be one), and
 * Arabic pages run right to left. A phone-sized window scrolls only up and down.
 *
 * Needs no account: the guides are public pages.
 */
import { type Page, expect, test } from '@playwright/test';

type Sitemap = { languages: Record<string, { dir: string; path: string }>; pages: { lang: string; path: string; title: string }[] };

const watch = (page: Page, base: string) => {
    const origin = new URL(base).origin;
    const problems: string[] = [];
    page.on('console', (m) => {
        if (m.type() === 'error') problems.push(`console: ${m.text()}`);
    });
    page.on('pageerror', (e) => problems.push(`page error: ${e.message}`));
    page.on('request', (r) => {
        if (new URL(r.url()).origin !== origin) problems.push(`left the origin: ${r.url()}`);
    });
    page.on('requestfailed', (r) => problems.push(`failed: ${r.url()} ${r.failure()?.errorText}`));
    return problems;
};

let sitemap: Sitemap;

test.beforeAll(async ({ request }) => {
    const res = await request.get('/help/pages.json');
    expect(res.ok(), 'no help build at /help/ (web/help/build.mjs)').toBeTruthy();
    sitemap = await res.json();
});

test('/help without a slash goes to /help/, and the help is not the Drive app', async ({ page, request }) => {
    const res = await request.get('/help', { maxRedirects: 0 });
    expect(res.status()).toBe(308);
    expect(res.headers()['location']).toBe('/help/');
    const missing = await request.get('/help/no-such-guide/', { maxRedirects: 0 });
    expect(missing.status()).toBe(404);
    const home = await page.goto('/help/');
    expect(home?.headers()['content-security-policy']).toContain("default-src 'none'");
    expect(home?.headers()['x-content-type-options']).toBe('nosniff');
    expect(home?.headers()['referrer-policy']).toBe('no-referrer');
});

test('every guide opens in both languages, on this origin alone and with no errors', async ({ page, baseURL }) => {
    const problems = watch(page, baseURL!);
    expect(sitemap.pages.length).toBeGreaterThan(1);
    for (const entry of sitemap.pages) {
        const before = problems.length;
        const res = await page.goto(`/help/${entry.path}`);
        expect(res?.status(), entry.path).toBe(200);
        const html = page.locator('html');
        await expect(html).toHaveAttribute('lang', entry.lang);
        await expect(html).toHaveAttribute('dir', sitemap.languages[entry.lang].dir);
        await expect(page.locator('h1')).toHaveText(entry.title);
        await expect(page.locator('main#main')).toBeVisible();
        // The stylesheet applied (its fonts and tokens): the body is not the browser's default.
        expect(await page.evaluate(() => getComputedStyle(document.body).fontFamily)).toContain('IBM Plex Sans');
        expect(problems.slice(before), entry.path).toEqual([]);
    }
});

test('Arabic runs right to left, and the language switch keeps the page', async ({ page, baseURL }) => {
    const problems = watch(page, baseURL!);
    await page.goto('/help/ar/');
    await expect(page.locator('html')).toHaveAttribute('dir', 'rtl');
    await expect(page.locator('html')).toHaveAttribute('lang', 'ar');
    // The sidebar sits on the right in a right-to-left page.
    const box = await page.locator('#nav').boundingBox();
    const width = page.viewportSize()?.width || 0;
    expect(box && box.x + box.width / 2).toBeGreaterThan(width / 2);
    await page.locator('a[hreflang="en"]').first().click();
    await expect(page).toHaveURL(/\/help\/$/);
    await expect(page.locator('html')).toHaveAttribute('dir', 'ltr');
    expect(problems).toEqual([]);
});

test('a phone-sized window has no sideways scrolling', async ({ browser }) => {
    const context = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });
    const page = await context.newPage();
    for (const entry of sitemap.pages) {
        await page.goto(`/help/${entry.path}`);
        const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
        expect(overflow, entry.path).toBeLessThanOrEqual(0);
    }
    await context.close();
});
