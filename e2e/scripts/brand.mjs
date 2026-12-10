#!/usr/bin/env node
// Rebrands a WebClients checkout before it is built for a real deployment: Proton's names,
// logos and favicons are replaced, and links to Proton's sites point at the deployment's own
// domain instead (the pages need not exist there).
//
//   node brand.mjs <WebClients checkout>
//
//   BRAND_NAME    product name shown in the apps            (default vaultdrive)
//   BRAND_DOMAIN  domain that replaces proton.me and co.    (required, e.g. example.com)
//
// It only edits tracked files, so `git checkout -- applications packages` undoes it; the build
// scripts do that before every build, which keeps an unbranded (e2e) build unbranded.
// node_modules is left alone.
import { execFileSync } from 'node:child_process';
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const src = process.argv[2];
const brand = process.env.BRAND_NAME || 'vaultdrive';
const domain = process.env.BRAND_DOMAIN;
if (!src || !domain || !/^[a-z0-9.-]+\.[a-z]{2,}$/.test(domain)) {
    console.error('usage: BRAND_DOMAIN=example.com [BRAND_NAME=vaultdrive] node brand.mjs <WebClients checkout>');
    process.exit(2);
}

const apps = ['drive', 'account', 'docs', 'docs-editor'].filter((app) => {
    try {
        execFileSync('git', ['-C', src, 'ls-files', '--error-unmatch', `applications/${app}/package.json`], {
            stdio: 'ignore',
        });
        return true;
    } catch {
        return false;
    }
});

const read = (file) => readFileSync(join(src, file), 'utf8');
const write = (file, text) => writeFileSync(join(src, file), text);
const warn = (message) => console.warn(`brand: warning: ${message}`);

// 1. Product names. App names come from @protontech/proton-apps ("Proton Drive"); the
//    constants every app reads are rebuilt from the brand instead. Drive is the product
//    itself, so it is just the brand.
const constants = 'packages/shared/lib/constants.ts';
{
    let text = read(constants);
    const before = text;
    text = text.replace(/export const BRAND_NAME = 'Proton';/, `export const BRAND_NAME = ${JSON.stringify(brand)};`);
    text = text.replace(/= PROTON_APPS\.(\w+)\.name;/g, (_, app) =>
        app === 'Drive' ? '= BRAND_NAME;' : `= \`\${BRAND_NAME} \${PROTON_APPS.${app}.shortName}\`;`
    );
    if (text === before) {
        warn(`${constants}: no brand constants found`);
    }
    write(constants, text);
}

// 2. Text and links in the sources the apps are built from.
const roots = ['packages', ...apps.map((app) => `applications/${app}`)];
const files = execFileSync('git', ['-C', src, 'ls-files', '-z', '--', ...roots], { maxBuffer: 1 << 28 })
    .toString()
    .split('\0')
    .filter(
        (file) =>
            /\.(tsx?|m?js|json|ejs|html|po)$/.test(file) &&
            !/(^|\/)(__mocks__|__tests__|tests?|e2e|fixtures?)\//.test(file) &&
            !/\.(test|spec|stories)\.[a-z]+$/.test(file)
    );

const names = [
    [/\bProton Drive\b/g, brand],
    [/\bProton Docs\b/g, `${brand} Docs`],
    [/\bProton Sheets\b/g, `${brand} Sheets`],
    [/\bProton Account\b/g, `${brand} Account`],
    [/\bProton AG\b/g, brand],
    // Proton's selling points that are not true of a self-hosted server.
    [/Protected by Swiss privacy laws?\b/g, 'Hosted on your own server'],
    [/\bSwiss based\b/g, 'Self-hosted'],
    [/\bSwiss-based\b/g, 'Self-hosted'],
    [/open-source code, and Swiss privacy laws\./g, 'open-source code, and a server you control.'],
    [/TLS encryption and Swiss privacy laws\./g, 'TLS encryption.'],
];
// proton.me, protonmail.com and friends, keeping any subdomain: account.proton.me becomes
// account.<domain>; support@proton.me becomes support@<domain>.
const hosts = /(?<![\w.-])((?:[a-z0-9-]+\.)*)(?:proton\.me|protonmail\.com|protonmail\.ch|protonvpn\.com|pm\.me)\b/g;

let changed = 0;
for (const file of files) {
    const text = read(file);
    if (!/Proton (Drive|Docs|Sheets|Account|AG)|Swiss|proton\.me|protonmail\.c|protonvpn\.com|pm\.me/.test(text)) {
        continue;
    }
    let next = text.replace(hosts, (_, sub) => `${sub}${domain}`);
    for (const [pattern, replacement] of names) {
        next = next.replace(pattern, replacement);
    }
    if (next !== text) {
        write(file, next);
        changed++;
    }
}

// Smaller source patches. Each is skipped with a warning when the upstream code moved.
const patch = (file, from, to, what) => {
    let text;
    try {
        text = read(file);
    } catch {
        return; // not in this checkout (Account is not in the Docs pin, and so on)
    }
    if (!text.includes(from)) {
        if (!text.includes(to)) {
            warn(`${file}: ${what} not patched, the code changed`);
        }
        return;
    }
    write(file, text.replace(from, to));
};
const signup = 'applications/account/src/app/public-app/single-signup-v2';
// Sign-up: there is nothing to buy, so no plan selector (it showed a free plan with a price).
patch(`${signup}/Step1.tsx`, 'let hasPlanSelector =\n        !model.planParameters?.defined &&', 'let hasPlanSelector =\n        false &&\n        !model.planParameters?.defined &&', 'plan selector');
// Sign-up's feature strip: a shield instead of the Swiss flag.
patch(`${signup}/configuration/helper.tsx`, '<img width="24" alt="" src={swissFlag} className="rounded-sm" />', '<IcShield size={6} className="color-primary" />', 'Swiss flag');

// Brand icons (the Docs and Sheets document headers, the app switcher): the brand's glyph.
const iconGlyph = `{title ? <title>{title}</title> : null}
                <defs>
                    <linearGradient id="vd-glyph" x1="0" y1="0" x2="36" y2="36" gradientUnits="userSpaceOnUse">
                        <stop stopColor="#14B8A6" />
                        <stop offset="1" stopColor="#4F46E5" />
                    </linearGradient>
                </defs>
                <g transform="scale(0.4444)">
                    <rect x="1" y="1" width="34" height="34" rx="9" fill="url(#vd-glyph)" />
                    <circle cx="18" cy="18" r="8.5" stroke="#fff" strokeWidth="2.5" fill="none" />
                    <circle cx="18" cy="18" r="2.75" fill="#fff" />
                    <path d="M18 6.5v3M18 26.5v3M6.5 18h3M26.5 18h3" stroke="#fff" strokeWidth="2.5" strokeLinecap="round" />
                </g>
            </svg>`;
for (const icon of ['IcBrandProton', 'IcBrandProtonDrive', 'IcBrandProtonDriveFilled', 'IcBrandProtonDocs', 'IcBrandProtonSheets', 'IcBrandProtonSheetsFilled']) {
    const file = `packages/icons/icons/${icon}.tsx`;
    let text;
    try {
        text = read(file);
    } catch {
        continue;
    }
    const next = text.replace(/\{title \? <title>\{title\}<\/title> : null\}[\s\S]*?<\/svg>/, iconGlyph);
    if (next === text) {
        warn(`${file}: icon not replaced`);
    }
    write(file, next);
}

// 3. Logos. Every product logo is drawn by LogoBase; it now draws the brand's glyph and, for
//    the wordmark variants, the logo's title as text.
const logoBase = 'packages/components/components/logo/LogoBase.tsx';
{
    let text = read(logoBase);
    const marker = '{title && <title id={`${uid}-title`}>{title}</title>}\n            {children}';
    if (!text.includes(marker)) {
        warn(`${logoBase}: layout changed, logos not replaced`);
    } else {
        text = text.replace(
            marker,
            `{title && <title id={\`\${uid}-title\`}>{title}</title>}
            {variant !== 'wordmark-only' && (
                <g transform={\`scale(\${logoHeight / 36})\`}>
                    <defs>
                        <linearGradient id={\`\${uid}-vd\`} x1="0" y1="0" x2="36" y2="36" gradientUnits="userSpaceOnUse">
                            <stop stopColor="#14B8A6" />
                            <stop offset="1" stopColor="#4F46E5" />
                        </linearGradient>
                    </defs>
                    <rect x="1" y="1" width="34" height="34" rx="9" fill={\`url(#\${uid}-vd)\`} />
                    <circle cx="18" cy="18" r="8.5" stroke="#fff" strokeWidth="2.5" />
                    <circle cx="18" cy="18" r="2.75" fill="#fff" />
                    <path d="M18 6.5v3M18 26.5v3M6.5 18h3M26.5 18h3" stroke="#fff" strokeWidth="2.5" strokeLinecap="round" />
                </g>
            )}
            {variant !== 'glyph-only' && (
                <text
                    x={variant === 'wordmark-only' ? 0 : logoHeight * 1.2}
                    y={logoHeight * 0.68}
                    fontFamily="system-ui, -apple-system, 'Segoe UI', sans-serif"
                    fontSize={logoHeight * 0.46}
                    fontWeight="600"
                    fill="currentColor"
                >
                    {title || ${JSON.stringify(brand)}}
                </text>
            )}`
        );
        write(logoBase, text);
    }
}

// 4. Favicons and install icons.
const glyph = (size, padding) => `<svg xmlns="http://www.w3.org/2000/svg" width="${size}" height="${size}" viewBox="${-padding} ${-padding} ${36 + 2 * padding} ${36 + 2 * padding}" fill="none">
    <defs>
        <linearGradient id="a" x1="0" y1="0" x2="36" y2="36" gradientUnits="userSpaceOnUse">
            <stop stop-color="#14B8A6" />
            <stop offset="1" stop-color="#4F46E5" />
        </linearGradient>
    </defs>
    <rect x="${padding ? -padding : 1}" y="${padding ? -padding : 1}" width="${padding ? 36 + 2 * padding : 34}" height="${padding ? 36 + 2 * padding : 34}" rx="${padding ? 0 : 9}" fill="url(#a)" />
    <circle cx="18" cy="18" r="8.5" stroke="#fff" stroke-width="2.5" />
    <circle cx="18" cy="18" r="2.75" fill="#fff" />
    <path d="M18 6.5v3M18 26.5v3M6.5 18h3M26.5 18h3" stroke="#fff" stroke-width="2.5" stroke-linecap="round" />
</svg>
`;
for (const app of apps) {
    for (const [file, svg] of [
        [`applications/${app}/src/favicon.svg`, glyph(16, 0)],
        [`applications/${app}/src/icon-maskable.svg`, glyph(512, 8)],
    ]) {
        try {
            read(file);
            write(file, svg);
        } catch {
            // Not every app has both.
        }
    }
}

console.log(`brand: ${brand} on ${domain}: ${changed} files rewritten, apps: ${apps.join(', ')}`);
