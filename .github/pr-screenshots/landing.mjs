// Screenshots of the landing page (web/landing) in English and Arabic, on a desktop and a
// phone screen, for .github/workflows/pr-screenshots.yml.
//   node landing.mjs <base URL> <output dir>
import { mkdirSync } from 'node:fs';
import { join } from 'node:path';
import { chromium } from 'playwright';

const [base, out] = process.argv.slice(2);
if (!base || !out) {
    console.error('usage: landing.mjs <base URL> <output dir>');
    process.exit(2);
}
mkdirSync(out, { recursive: true });

const screens = [
    { name: 'desktop', viewport: { width: 1440, height: 900 }, isMobile: false },
    { name: 'phone', viewport: { width: 390, height: 844 }, isMobile: true },
];

const browser = await chromium.launch();
try {
    for (const screen of screens) {
        for (const lang of ['en', 'ar']) {
            const context = await browser.newContext({
                viewport: screen.viewport,
                isMobile: screen.isMobile,
                deviceScaleFactor: screen.isMobile ? 2 : 1,
                colorScheme: 'light',
            });
            const page = await context.newPage();
            const errors = [];
            page.on('pageerror', (e) => errors.push(String(e)));
            await page.goto(`${base}/?lang=${lang}`, { waitUntil: 'networkidle' });
            const dir = await page.locator('html').getAttribute('dir');
            if (lang === 'ar' && dir !== 'rtl') {
                throw new Error(`?lang=ar: <html dir> is ${dir}, not rtl`);
            }
            if (errors.length) {
                throw new Error(`page errors: ${errors.join('; ')}`);
            }
            const file = join(out, `landing-${screen.name}-${lang}.png`);
            await page.screenshot({ path: file, fullPage: true });
            console.log(`landing: ${file}`);
            await context.close();
        }
    }
} finally {
    await browser.close();
}
