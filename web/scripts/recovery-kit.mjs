#!/usr/bin/env node
// The recovery kit (the PDF with the recovery phrase that users save at sign-up, in the
// first-use guide and under Recovery) gets this server's page instead of Proton's: the FSS mark,
// the Ledger look, English and Arabic side by side, and advice that fits a self-hosted server
// (web/recovery-kit/README.md). The app still fills the page in the browser with Proton's pdfme
// code; only the page, the fonts (IBM Plex) and where the fields go change.
//
// The filled-in fields hold only the account's address, an ISO date and the phrase's English
// words: pdfme draws text without Arabic shaping, so every Arabic word is on the page already.
//
// Usage: node web/scripts/recovery-kit.mjs <path-to-WebClients>
// Branded builds only (web/build.sh and e2e/scripts/build-client.sh, with BRAND_DOMAIN). Unlike
// the other patch scripts, a patch whose upstream code moved fails the build (see the end).
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: recovery-kit.mjs <path-to-WebClients>');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));
const kit = join(here, '../recovery-kit');
const pkg = join(root, 'packages/recovery-kit');

let applied = 0;
let warnings = 0;
const warn = (msg) => {
    console.warn(`recovery-kit: warning: ${msg}`);
    warnings++;
};

if (!existsSync(join(pkg, 'generatePDFKit.ts'))) {
    warn('packages/recovery-kit is not in this checkout, nothing done');
    process.exit(0);
}

if ((process.env.BRAND_NAME || 'FSS') !== 'FSS') {
    warn(`web/recovery-kit/template.pdf says FSS: run make-template.cjs ${process.env.BRAND_NAME} for this brand`);
}

// The page and the fonts, under names of their own (Inter and Proton's page stay unused).
copyFileSync(join(kit, 'template.pdf'), join(pkg, 'templates/vd_template.pdf'));
for (const font of ['IBMPlexSans-Regular.ttf', 'IBMPlexSans-SemiBold.ttf', 'IBMPlexMono-Medium.ttf', 'LICENSE.txt']) {
    copyFileSync(join(kit, 'fonts', font), join(pkg, 'fonts', font));
}
applied++;

// Where the fields go, in millimetres from the page's top left: template.html marks the same
// places. Ink and weak text colours are Ledger's.
const field = (name, x, y, width, height, fontName, fontSize, fontColor, extra = {}) => ({
    type: 'text',
    position: { x, y },
    width,
    height,
    alignment: 'left',
    fontSize,
    characterSpacing: 0,
    lineHeight: 1,
    fontName,
    fontColor,
    name,
    ...extra,
});
const template = {
    schemas: [
        [
            field('email title', 100, 15.5, 92, 6, 'interBold', 12, '#1c1b19', {
                alignment: 'right',
                // A long address gets smaller rather than wrapping onto the date.
                dynamicFontSize: { min: 7, max: 12, fit: 'horizontal' },
            }),
            field('date', 167, 23.8, 25, 5, 'interRegular', 8.5, '#67645f', { alignment: 'right' }),
            field('recovery phrase line 1', 26, 59.5, 158, 7, 'interSemiBold', 13, '#1c1b19', { characterSpacing: 0.3 }),
            field('recovery phrase line 2', 26, 69.5, 158, 7, 'interSemiBold', 13, '#1c1b19', { characterSpacing: 0.3 }),
        ],
    ],
    columns: ['email title', 'date', 'recovery phrase line 1', 'recovery phrase line 2'],
    sampledata: [
        {
            'email title': 'name@example.org',
            date: '2026-01-31',
            'recovery phrase line 1': 'auto pottery age relief turkey face',
            'recovery phrase line 2': 'tide useful near lottery alley wolf',
        },
    ],
};

const patch = (file, why, edits) => {
    const path = join(root, file);
    if (!existsSync(path)) {
        warn(`${file} is not in this checkout, ${why} not patched`);
        return;
    }
    let text = readFileSync(path, 'utf8');
    for (const [find, to] of edits) {
        const next = typeof find === 'string' ? text.split(find).join(to) : text.replace(find, to);
        if (next === text) {
            warn(`${file}: ${why}: ${String(find).slice(0, 80)} not found, skipped`);
            return;
        }
        text = next;
    }
    writeFileSync(path, text);
    applied++;
};

// The font keys (interRegular, interBold, interSemiBold) stay, so the rest of Proton's code is
// unchanged: Plex Sans Regular, Plex Sans SemiBold and Plex Mono Medium (the phrase) behind them.
patch('packages/recovery-kit/generatePDFKit.ts', 'the page, the fonts and the fields', [
    ["import interBold from './fonts/Inter-Bold.ttf';", "import interBold from './fonts/IBMPlexSans-SemiBold.ttf';"],
    ["import interRegular from './fonts/Inter-Regular.ttf';", "import interRegular from './fonts/IBMPlexSans-Regular.ttf';"],
    ["import interSemiBold from './fonts/Inter-SemiBold.ttf';", "import interSemiBold from './fonts/IBMPlexMono-Medium.ttf';"],
    ["import emptyTemplate from './templates/empty_template.pdf';", "import emptyTemplate from './templates/vd_template.pdf';"],
    [/const exportedTemplate = \{[\s\S]*?\n\};\n/, () => `const exportedTemplate = ${JSON.stringify(template, null, 4)};\n`],
]);

// The small picture of the page beside "Download PDF" (Proton's had its logo).
copyFileSync(join(kit, 'thumbnail.svg'), join(root, 'packages/account/recovery/recoveryKit/vd-recovery-kit-pdf.svg'));
patch('packages/account/recovery/recoveryKit/RecoveryKitAction.tsx', 'the picture of the page', [
    ["import recoveryKitPdf from '@proton/styles/assets/img/illustrations/recovery-kit-pdf.svg';", "import recoveryKitPdf from './vd-recovery-kit-pdf.svg';"],
]);

// The date in the corner: an ISO date, which needs no translation (the page says "Created" in
// both languages) and has no Arabic letters for pdfme to draw unshaped.
patch('packages/account/recovery/recoveryKit/generateRecoveryKitBlob.ts', 'ISO date', [
    ["date: `Created on ${format(new Date(), 'PPP', { locale: dateLocale })}`,", "date: format(new Date(), 'yyyy-MM-dd'),"],
    ["import { dateLocale } from '@proton/shared/lib/i18n';\n", ''],
]);

console.log(`recovery-kit: ${applied} patches applied, ${warnings} warnings`);
// The page and the two patches depend on each other (a localized date would not fit the page,
// and Arabic would come out unshaped): a build with any of them missing stops here.
if (warnings) {
    process.exit(1);
}
