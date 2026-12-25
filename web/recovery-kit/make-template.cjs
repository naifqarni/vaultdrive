#!/usr/bin/env node
// Prints template.html to template.pdf, the recovery kit's page (README.md). Run it after
// changing template.html, and commit both:
//   node web/recovery-kit/make-template.cjs [BRAND_NAME]
// Needs Playwright with Chromium (the e2e rig's, e2e/node_modules) and the Plex web fonts in
// fonts-web/ (copied from the design's fonts; OFL, fonts/LICENSE-IBM-Plex-OFL.txt).
const { readFileSync, writeFileSync, rmSync } = require('node:fs');
const { join } = require('node:path');

const here = __dirname;
const brand = process.argv[2] || process.env.BRAND_NAME || 'FSS';
let chromium;
try {
    ({ chromium } = require(join(here, '../../e2e/node_modules/playwright')));
} catch {
    ({ chromium } = require('playwright'));
}

(async () => {
    const html = readFileSync(join(here, 'template.html'), 'utf8').replaceAll('{{BRAND}}', brand);
    const tmp = join(here, '.template.render.html');
    writeFileSync(tmp, html);
    const browser = await chromium.launch(process.env.CHROMIUM ? { executablePath: process.env.CHROMIUM } : {});
    try {
        const page = await browser.newPage();
        await page.goto('file://' + tmp);
        await page.evaluate(() => document.fonts.ready);
        const pdf = await page.pdf({ format: 'A4', printBackground: true, preferCSSPageSize: true });
        writeFileSync(join(here, 'template.pdf'), pdf);
        console.log(`make-template: template.pdf (${pdf.length} bytes, brand ${brand})`);
    } finally {
        await browser.close();
        rmSync(tmp, { force: true });
    }
})().catch((e) => {
    console.error(e);
    process.exit(1);
});
