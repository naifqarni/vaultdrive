#!/usr/bin/env node
// Rebrands a WebClients checkout before it is built for a real deployment: Proton's names,
// logos and favicons are replaced, and links to Proton's sites point at the deployment's own
// domain instead (the pages need not exist there).
//
//   node brand.mjs <WebClients checkout>
//
//   BRAND_NAME    product name shown in the apps            (default FSS)
//   BRAND_DOMAIN  domain that replaces proton.me and co.    (required, e.g. example.com)
//
// It only edits tracked files, so `git checkout -- applications packages` undoes it; the build
// scripts do that before every build, which keeps an unbranded (e2e) build unbranded.
// node_modules is left alone.
import { execFileSync } from 'node:child_process';
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const src = process.argv[2];
const brand = process.env.BRAND_NAME || 'FSS';
const domain = process.env.BRAND_DOMAIN;
if (!src || !domain || !/^[a-z0-9.-]+\.[a-z]{2,}$/.test(domain)) {
    console.error('usage: BRAND_DOMAIN=example.com [BRAND_NAME=FSS] node brand.mjs <WebClients checkout>');
    process.exit(2);
}

const apps = ['drive', 'account', 'calendar', 'docs', 'docs-editor', 'verify'].filter((app) => {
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
    [/\bProton Calendar\b/g, `${brand} Calendar`],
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
    if (!/Proton (Drive|Docs|Calendar|Sheets|Account|AG)|Swiss|proton\.me|protonmail\.c|protonvpn\.com|pm\.me/.test(text)) {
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

// 3. Logos. Every product logo is drawn by LogoBase; it now draws the brand's own glyph (one
//    per app: Drive, Docs, Sheets, Calendar, Account) and, for the wordmark variants, the logo's title as
//    text. The SVG is sized to its text and always laid out left to right, so the wordmark
//    neither overflows nor runs back over the glyph on a right-to-left page.
//    The look ("FSS"): flat, one ink tile and one accent. Drive's glyph is a white sheet whose folded
//    corner is the accent; the other apps (Docs, Sheets, Calendar, Account) put a page, a grid or a
//    person on the same tile. No gradients. The wordmark is Manrope, outlined into paths
//    (brand-wordmark.json) so it does not depend on the fonts the browser has.
const accent = '#2F64D6'; // the interface's accent (buttons, links, focus) and the folded corner
const tile = '#121417'; // the tile: near-black ink
const glyphs = {
    drive: {
        from: tile,
        to: tile,
        body: `<path d="M12.1 7H20.5L26 12.5V27.4a1.6 1.6 0 0 1-1.6 1.6H12.1a1.6 1.6 0 0 1-1.6-1.6V8.6a1.6 1.6 0 0 1 1.6-1.6z" fill="#fff" /><path d="M20.5 7V11.3a1.2 1.2 0 0 0 1.2 1.2H26z" fill="${accent}" />`,
    },
    docs: {
        from: tile,
        to: tile,
        body: `<path d="M11 7.5h9.5l5.5 5.5v15.5H11z" fill="#fff" /><path d="M20.5 7.5V13H26" fill="#DCE6FB" /><path d="M14 17.5h8M14 21h8M14 24.5h5" stroke="${accent}" strokeWidth="1.8" strokeLinecap="round" />`,
    },
    sheets: {
        from: tile,
        to: tile,
        body: `<rect x="9.5" y="9.5" width="17" height="17" rx="2" fill="#fff" /><path d="M9.5 15.5h17M9.5 21h17M15.5 9.5v17" stroke="${accent}" strokeWidth="1.8" />`,
    },
    calendar: {
        from: tile,
        to: tile,
        body: `<rect x="9.5" y="11" width="17" height="16" rx="2.5" fill="#fff" /><path d="M9.5 16.5h17" stroke="${accent}" strokeWidth="1.8" /><path d="M14 8.5v4.5M22 8.5v4.5" stroke="#fff" strokeWidth="2.2" strokeLinecap="round" /><rect x="19.5" y="20" width="4" height="4" rx="1" fill="${accent}" />`,
    },
    account: {
        from: tile,
        to: tile,
        body: `<circle cx="18" cy="14" r="5" fill="#fff" /><path d="M9.5 27c.8-4.6 4.3-7 8.5-7s7.7 2.4 8.5 7" fill="#fff" />`,
    },
};
const wordmark = JSON.parse(readFileSync(new URL('./brand-wordmark.json', import.meta.url), 'utf8'));
// Outlined labels the logos can show: the name alone and with each app's suffix. Any other
// label (another BRAND_NAME) falls back to text.
const wordmarks =
    wordmark.brand === brand
        ? Object.fromEntries([
              [brand, { width: wordmark.name.width, paths: [{ x: 0, d: wordmark.name.d }] }],
              ...Object.entries(wordmark.suffixes).map(([suffix, s]) => [
                  brand + suffix,
                  {
                      width: +(wordmark.name.width + s.width).toFixed(2),
                      paths: [
                          { x: 0, d: wordmark.name.d },
                          { x: wordmark.name.width, d: s.d },
                      ],
                  },
              ]),
          ])
        : {};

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

// Sign-in and sign-up pages: flat backgrounds. Proton's are gradients and a glow; the brand's look
// has none. Appended last, so these win over the rules above them in each file.
for (const file of [
    'applications/account/src/app/public-app/layout/Layout.scss',
    'applications/account/src/app/public-app/single-signup-v2/Layout.scss',
]) {
    let text;
    try {
        text = read(file);
    } catch {
        continue; // not in this checkout
    }
    write(
        file,
        text +
            `
// FSS (e2e/scripts/brand.mjs): flat backgrounds.
.sign-layout-bg,
.sign-layout-bg--dark,
.signup-v2-bg,
.signup-v2-account-gradient,
.signup-v2-account-gradient.ui-prominent {
	background: var(--background-weak) !important;
}
.sign-layout-bg--dark::after {
	content: none !important;
}
`
    );
}

// Brand icons (the Docs and Sheets document headers, the app switcher, Calendar): each app's own glyph.
const iconGlyph = (g) => `{title ? <title>{title}</title> : null}
                <defs>
                    <linearGradient id="vd-glyph-${g.from.slice(1)}" x1="0" y1="0" x2="36" y2="36" gradientUnits="userSpaceOnUse">
                        <stop stopColor="${g.from}" />
                        <stop offset="1" stopColor="${g.to}" />
                    </linearGradient>
                </defs>
                <g transform="scale(0.4444)" fill="none">
                    <rect x="1" y="1" width="34" height="34" rx="9" fill="url(#vd-glyph-${g.from.slice(1)})" />
                    ${g.body}
                </g>
            </svg>`;
for (const icon of ['IcBrandProton', 'IcBrandProtonDrive', 'IcBrandProtonDriveFilled', 'IcBrandProtonDocs', 'IcBrandProtonSheets', 'IcBrandProtonSheetsFilled', 'IcBrandProtonCalendar', 'IcBrandProtonCalendarFilled']) {
    const file = `packages/icons/icons/${icon}.tsx`;
    let text;
    try {
        text = read(file);
    } catch {
        continue;
    }
    const g = /Docs/.test(icon) ? glyphs.docs : /Sheets/.test(icon) ? glyphs.sheets : /Calendar/.test(icon) ? glyphs.calendar : glyphs.drive;
    const next = text.replace(/\{title \? <title>\{title\}<\/title> : null\}[\s\S]*?<\/svg>/, iconGlyph(g));
    if (next === text) {
        warn(`${file}: icon not replaced`);
    }
    write(file, next);
}

const logoBase = 'packages/components/components/logo/LogoBase.tsx';
{
    let text = read(logoBase);
    const start = text.indexOf('const LogoBase = (');
    const end = text.indexOf('export default LogoBase;');
    if (start < 0 || end < 0 || !text.includes('logoWidth: number;')) {
        warn(`${logoBase}: layout changed, logos not replaced`);
    } else {
        const glyphCases = Object.entries(glyphs)
            .map(
                ([name, g]) => `        ${JSON.stringify(name)}: (
            <>
                <defs>
                    <linearGradient id={\`\${uid}-vd\`} x1="0" y1="0" x2="36" y2="36" gradientUnits="userSpaceOnUse">
                        <stop stopColor="${g.from}" />
                        <stop offset="1" stopColor="${g.to}" />
                    </linearGradient>
                </defs>
                <rect x="1" y="1" width="34" height="34" rx="9" fill={\`url(#\${uid}-vd)\`} />
                ${g.body}
            </>
        ),`
            )
            .join('\n');
        text =
            text.slice(0, start) +
            `// Drawn by the vaultdrive build (e2e/scripts/brand.mjs), not Proton's artwork.
const brandGlyph = (uid: string, title?: string) => {
    const app = /docs/i.test(title || '')
        ? 'docs'
        : /sheets/i.test(title || '')
          ? 'sheets'
          : /account/i.test(title || '')
            ? 'account'
            : /calendar/i.test(title || '')
              ? 'calendar'
              : 'drive';
    const glyphs = {
${glyphCases}
    };
    return glyphs[app];
};

// The wordmark, outlined (brand-wordmark.json), in 36-unit logo space.
const brandWordmarks: Record<string, { width: number; paths: { x: number; d: string }[] }> = ${JSON.stringify(wordmarks)};

const LogoBase = ({
    title,
    logoWidth: _protonWidth,
    logoHeight,
    className,
    variant,
    size,
    uid,
    children: _protonArtwork,
    scale = 1,
    ...rest
}: Props) => {
    const label = title || ${JSON.stringify(brand)};
    const outlined = brandWordmarks[label];
    const unit = logoHeight / 36;
    const fontSize = logoHeight * 0.46;
    const textX = variant === 'wordmark-only' ? 0 : logoHeight * 1.28;
    // Outlined: its own width. Text: about 0.6 em per character for the system UI font at
    // weight 600. Plus a little air either way.
    const textWidth = outlined ? outlined.width * unit : label.length * fontSize * 0.6;
    const logoWidth = variant === 'glyph-only' ? logoHeight : Math.ceil(textX + textWidth + fontSize * 0.3);
    const logoWidthScaled = Math.ceil(logoWidth * scale);
    const logoHeightScaled = Math.ceil(logoHeight * scale);

    const hasIconSize = size && variant === 'glyph-only';
    const logoWidthStyles =
        !hasIconSize && variant === 'with-wordmark' ? getLogoWidthStyles(logoWidthScaled) : undefined;

    return (
        // eslint-disable-next-line jsx-a11y/prefer-tag-over-role
        <svg
            xmlns="http://www.w3.org/2000/svg"
            viewBox={\`0 0 \${logoWidth} \${logoHeight}\`}
            width={logoWidthScaled}
            height={logoHeightScaled}
            fill="none"
            role="img"
            direction="ltr"
            className={clsx('logo', hasIconSize && \`icon-size-\${size}\`, variant, className)}
            aria-labelledby={\`\${uid}-title\`}
            {...rest}
            style={{ direction: 'ltr', ...logoWidthStyles, ...rest?.style }}
        >
            {title && <title id={\`\${uid}-title\`}>{title}</title>}
            {variant !== 'wordmark-only' && (
                <g transform={\`scale(\${logoHeight / 36})\`}>{brandGlyph(uid, title)}</g>
            )}
            {variant !== 'glyph-only' && outlined && (
                <g transform={\`translate(\${textX} 0) scale(\${unit})\`} fill="currentColor">
                    {outlined.paths.map((p) => (
                        <path key={p.x} transform={\`translate(\${p.x} 0)\`} d={p.d} />
                    ))}
                </g>
            )}
            {variant !== 'glyph-only' && !outlined && (
                <text
                    x={textX}
                    y={logoHeight * 0.66}
                    direction="ltr"
                    textAnchor="start"
                    fontFamily="system-ui, -apple-system, 'Segoe UI', Roboto, sans-serif"
                    fontSize={fontSize}
                    fontWeight="600"
                    fill="currentColor"
                >
                    {label}
                </text>
            )}
        </svg>
    );
};

` +
            text.slice(end);
        write(logoBase, text);
    }
}

// File-type icons for Docs documents and spreadsheets (Drive's file list and its "New document"
// and "New spreadsheet" buttons): the brand's Docs and Sheets glyphs instead of Proton's.
for (const [icon, app] of [
    ['MimeProtonDoc', 'docs'],
    ['MimeProtonSheet', 'sheets'],
]) {
    const file = `packages/file-icons/icons/${icon}.tsx`;
    let text;
    try {
        text = read(file);
    } catch {
        continue;
    }
    const next = text.replace(
        /\{title \? <title>\{title\}<\/title> : null\}[\s\S]*?<\/svg>/,
        `{title ? <title>{title}</title> : null}
                <g transform={\`scale(\${asset === 'sm' ? 16 / 36 : asset === 'md' ? 24 / 36 : 48 / 36})\`} fill="none">
                    <rect x="1" y="1" width="34" height="34" rx="9" fill="${accent}" />
                    ${glyphs[app].body}
                </g>
            </svg>`
    );
    if (next === text) {
        warn(`${file}: icon not replaced`);
    }
    write(file, next);
}

// Docs: its accent is the brand's accent, not Docs' blue, and the start page's picture (Proton's,
// with "Proton Docs" and "Proton Drive" set in it) is replaced by a plain one in the brand's look.
patch('applications/docs/src/app/app.scss', '--docs-blue-color: #4695f3;', `--docs-blue-color: ${accent};`, 'Docs accent');
patch('applications/docs/src/app/app.scss', '--primary-rgb: 109 74 255;', '--primary-rgb: 11 125 94;', 'Docs primary');
patch('applications/docs/src/app/app.scss', '--logo-text-proton-color: #1b1340;', '--logo-text-proton-color: #101614;', 'Docs logo text');
patch('applications/docs/src/app/app.scss', '--logo-text-product-color: #1b1340;', '--logo-text-product-color: #101614;', 'Docs logo text');
{
    const dir = 'applications/docs/src/app/homepage/HomepageContent';
    // Light and dark versions: [file, backdrop, card, card border, accent line, plain line].
    for (const [name, back, paper, edge, tint, plain] of [
        ['empty-state-recents.svg', '#F1F7F4', '#fff', '#E2E6E4', '#E3F2EC', '#F1F4F3'],
        ['emptyStateRecentsDark.svg', '#1A211E', '#242B28', '#343C39', '#21423A', '#2E3532'],
    ]) {
        const file = `${dir}/${name}`;
        try {
            read(file);
        } catch {
            continue; // not in this checkout
        }
        const card = (x, y, app, lines) => `<g transform="translate(${x} ${y})">
    <rect width="150" height="190" rx="14" fill="${paper}" stroke="${edge}" />
    <g transform="translate(16 16) scale(0.9)"><rect x="1" y="1" width="34" height="34" rx="9" fill="${accent}" />${glyphs[app].body.replace(/([a-z])([A-Z])(\w*)=/g, (_, a, b, c) => `${a}-${b.toLowerCase()}${c}=`)}</g>
    ${lines}
</g>`;
        const docLines = [70, 90, 110, 130, 150].map((y, i) => `<rect x="16" y="${y}" width="${i === 4 ? 70 : 118}" height="8" rx="4" fill="${tint}" />`).join('');
        const sheetLines = [70, 98, 126, 154]
            .map((y) => `<rect x="16" y="${y}" width="36" height="20" rx="3" fill="${tint}" /><rect x="57" y="${y}" width="36" height="20" rx="3" fill="${plain}" /><rect x="98" y="${y}" width="36" height="20" rx="3" fill="${plain}" />`)
            .join('');
        write(
            file,
            `<svg xmlns="http://www.w3.org/2000/svg" width="360" height="240" viewBox="0 0 360 240" fill="none">
<rect x="20" y="30" width="320" height="200" rx="28" fill="${back}" />
${card(24, 18, 'docs', docLines)}
${card(186, 32, 'sheets', sheetLines)}
</svg>
`
        );
    }
}

// The loading screen's animated logo (ProtonLoader): the brand's Drive glyph with the same light
// sweeping across it, instead of Proton's "P". It is the same on light and dark ("negative") screens.
{
    const file = 'packages/atoms/src/ProtonLoader/ProtonLoader.tsx';
    let text;
    try {
        text = read(file);
    } catch {
        text = null;
    }
    if (!text || !text.includes('export const ProtonLoader = (') || !text.includes('export enum ProtonLoaderType')) {
        warn(`${file}: loader not replaced, the code changed`);
    } else {
        write(
            file,
            `import type { ComponentPropsWithoutRef } from 'react';

import clsx from '@proton/utils/clsx';

import './ProtonLoader.scss';

// Drawn by the vaultdrive build (e2e/scripts/brand.mjs), not Proton's artwork.
export enum ProtonLoaderType {
    Default = 'default',
    Negative = 'negative',
}

export interface ProtonLoaderProps extends ComponentPropsWithoutRef<'svg'> {
    type?: ProtonLoaderType;
}

export const ProtonLoader = ({ className, type = ProtonLoaderType.Default, ...rest }: ProtonLoaderProps) => {
    const tileId = \`vd-loader-tile-\${type}\`;
    const lightGradientId = \`vd-loader-light-gradient-\${type}\`;
    const lightMaskId = \`vd-loader-light-mask-\${type}\`;
    const tileGradientId = \`vd-loader-tile-gradient-\${type}\`;
    return (
        <svg
            xmlns="http://www.w3.org/2000/svg"
            width="56"
            height="56"
            fill="none"
            viewBox="0 0 56 56"
            aria-hidden="true"
            data-proton-loader
            className={clsx(['w-custom', className])}
            style={{ '--w-custom': '5em' }}
            {...rest}
        >
            <rect id={tileId} x="1.5" y="1.5" width="53" height="53" rx="14" fill={\`url(#\${tileGradientId})\`} />
            <g transform="scale(1.5556)">${glyphs.drive.body}</g>
            <mask id={lightMaskId} style={{ maskType: 'alpha' }}>
                <use href={\`#\${tileId}\`} />
            </mask>
            <g mask={\`url(#\${lightMaskId})\`}>
                <circle className="proton-loader-light" cx="40" cy="-52" r="50" fill={\`url(#\${lightGradientId})\`} />
            </g>
            <defs>
                <linearGradient id={tileGradientId} x1="0" y1="0" x2="56" y2="56" gradientUnits="userSpaceOnUse">
                    <stop stopColor="${tile}" />
                    <stop offset="1" stopColor="${tile}" />
                </linearGradient>
                <radialGradient id={lightGradientId}>
                    <stop stopColor="#fff" stopOpacity=".35" />
                    <stop stopColor="#fff" stopOpacity="0" offset="1" />
                </radialGradient>
            </defs>
        </svg>
    );
};
`
        );
    }
}

// 4. Favicons and install icons.
const glyph = (size, padding, app = 'drive') => {
    const g = glyphs[app === 'docs' || app === 'docs-editor' ? 'docs' : app in glyphs ? app : 'drive'];
    const body = g.body.replace(/([a-z])([A-Z])(\w*)=/g, (_, a, b, c) => `${a}-${b.toLowerCase()}${c}=`);
    const box = padding ? `x="${-padding}" y="${-padding}" width="${36 + 2 * padding}" height="${36 + 2 * padding}" rx="0"` : 'x="1" y="1" width="34" height="34" rx="9"';
    return `<svg xmlns="http://www.w3.org/2000/svg" width="${size}" height="${size}" viewBox="${-padding} ${-padding} ${36 + 2 * padding} ${36 + 2 * padding}" fill="none">
    <defs>
        <linearGradient id="a" x1="0" y1="0" x2="36" y2="36" gradientUnits="userSpaceOnUse">
            <stop stop-color="${g.from}" />
            <stop offset="1" stop-color="${g.to}" />
        </linearGradient>
    </defs>
    <rect ${box} fill="url(#a)" />
    ${body}
</svg>
`;
};
for (const app of apps) {
    for (const [file, svg] of [
        [`applications/${app}/src/favicon.svg`, glyph(16, 0, app)],
        [`applications/${app}/src/icon-maskable.svg`, glyph(512, 8, app)],
        // Docs shows this one in the tab while a spreadsheet is open.
        [`applications/${app}/src/app/hooks/sheets-favicon.svg`, glyph(16, 0, 'sheets')],
    ]) {
        try {
            read(file);
            write(file, svg);
        } catch {
            // Not every app has both.
        }
    }
}

// 5. Accent colour. Proton's violet becomes the brand's accent everywhere the themes use it:
//    every colour in the theme stylesheets (and the few other places that hard-code the violet)
//    whose hue is violet is moved to the brand blue's hue in OKLCH, keeping its lightness and scaling its
//    chroma, so tints, shades, the dark sidebar and focus rings keep their roles and contrast.
//    Proton's violet itself lands on accent exactly; other hues (red, amber, green, Proton's own blues) are untouched.
{
    const lin = (c) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4);
    const gam = (c) => (c <= 0.0031308 ? 12.92 * c : 1.055 * c ** (1 / 2.4) - 0.055);
    const toLch = ([r, g, b]) => {
        [r, g, b] = [r, g, b].map((v) => lin(v / 255));
        const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b);
        const m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b);
        const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b);
        const L = 0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s;
        const A = 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s;
        const B = 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s;
        return [L, Math.hypot(A, B), ((Math.atan2(B, A) * 180) / Math.PI + 360) % 360];
    };
    const fromLch = ([L, C, h]) => {
        const A = C * Math.cos((h * Math.PI) / 180);
        const B = C * Math.sin((h * Math.PI) / 180);
        const l = (L + 0.3963377774 * A + 0.2158037573 * B) ** 3;
        const m = (L - 0.1055613458 * A - 0.0638541728 * B) ** 3;
        const s = (L - 0.0894841775 * A - 1.291485548 * B) ** 3;
        return [
            4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s,
            -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
            -0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s,
        ].map(gam);
    };
    const hex = (h) => [1, 3, 5].map((i) => parseInt(h.slice(i, i + 2), 16));
    const [L0, C0] = toLch(hex('#6d4aff'));
    const [Lj, Cj, hj] = toLch(hex(accent));
    const recolor = (rgb) => {
        const [L, C, h] = toLch(rgb);
        if (C < 0.012 || h < 270 || h > 325) {
            return null;
        }
        const weight = Math.min(1, C / C0);
        let lch = [Math.min(1, Math.max(0, L + (Lj - L0) * weight)), (C * Cj) / C0, hj];
        // Into the sRGB gamut by lowering chroma.
        let out = fromLch(lch);
        while (out.some((v) => v < -0.0005 || v > 1.0005) && lch[1] > 0.001) {
            lch = [lch[0], lch[1] * 0.95, lch[2]];
            out = fromLch(lch);
        }
        return out.map((v) => Math.round(Math.min(1, Math.max(0, v)) * 255));
    };
    const toHex = (rgb) => '#' + rgb.map((v) => v.toString(16).padStart(2, '0')).join('');
    const recolorText = (text) =>
        text
            .replace(/#([0-9a-fA-F]{6})([0-9a-fA-F]{2})?\b/g, (all, h, alpha) => {
                const out = recolor(hex('#' + h));
                return out ? toHex(out) + (alpha || '') : all;
            })
            .replace(/#([0-9a-fA-F]{3})\b/g, (all, h) => {
                const out = recolor([...h].map((c) => parseInt(c + c, 16)));
                return out ? toHex(out) : all;
            })
            .replace(/rgba?\(\s*(\d+)[\s,]+(\d+)[\s,]+(\d+)(\s*[,/][^)]*)?\)/g, (all, r, g, b, rest) => {
                const out = recolor([+r, +g, +b]);
                return out ? `rgb(${out.join(' ')}${(rest || '').replace(/^\s*,/, ' /')})` : all;
            })
            // Coloured shadows in SVG filters: feColorMatrix values="0 0 0 0 r 0 0 0 0 g 0 0 0 0 b 0 0 0 a 0".
            .replace(/values="0 0 0 0 ([\d.]+) 0 0 0 0 ([\d.]+) 0 0 0 0 ([\d.]+) 0 0 0 ([\d.]+) 0"/g, (all, r, g, b, a) => {
                const out = recolor([r, g, b].map((v) => Math.round(+v * 255)));
                return out
                    ? `values="0 0 0 0 ${(out[0] / 255).toFixed(4)} 0 0 0 0 ${(out[1] / 255).toFixed(4)} 0 0 0 0 ${(out[2] / 255).toFixed(4)} 0 0 0 ${a} 0"`
                    : all;
            })
            // Bare channel triplets, as in --optional-shadow-primary-color: 109 74 255;
            .replace(/(-color:\s*)(\d+) (\d+) (\d+);/g, (all, prop, r, g, b) => {
                const out = recolor([+r, +g, +b]);
                return out ? `${prop}${out.join(' ')};` : all;
            });
    // Proton's own violet themes: Proton (duotone), Carbon, Snow and Ivory (contrast-light), and
    // storefront, which the sign-up pages use. The others (Classic, Legacy, Ebony, Monokai) have
    // colours of their own and keep them.
    const violetThemes = ['Proton', 'Carbon', 'Snow', 'Ivory'];
    const themes = ['duotone', 'carbon', 'snow', 'contrast-light', 'storefront'].map(
        (name) => `packages/colors/themes/dist/${name}.theme.css`
    );
    // The theme picker's thumbnails, and the default theme carries the brand's name, not Proton's.
    // packages/theme in newer checkouts (Drive's pin), packages/shared/lib/themes in older ones (Docs').
    const themeList = ['packages/theme/themes.ts', 'packages/shared/lib/themes/themes.ts'].find((file) => {
        try {
            read(file);
            return true;
        } catch {
            return false;
        }
    });
    try {
        const text = read(themeList);
        const next = text
            .split(/(?=\n    \[ThemeTypes\.)/)
            .map((entry) => {
                const label = /label: '([^']+)'/.exec(entry)?.[1];
                return violetThemes.includes(label) ? recolorText(entry) : entry;
            })
            .join('')
            .replace("label: 'Proton',", `label: ${JSON.stringify(brand)},`);
        if (next === text) {
            warn(`${themeList}: theme thumbnails not recoloured, the code changed`);
        }
        write(themeList, next);
    } catch {
        warn('packages/theme/themes.ts: not found, theme thumbnails not recoloured');
    }
    for (const file of [
        ...themes,
        'applications/account/src/app/public-app/layout/Layout.scss',
        'packages/pack/webpack/favicon.config.js',
        // Illustrations (empty folders, trash, sharing, onboarding, ...) and the stylesheets that
        // still hard-code Proton's violet. Only violet hues move, so other colours stay.
        ...execFileSync('git', ['-C', src, 'ls-files', '-z', '--', ...roots], { maxBuffer: 1 << 28 })
            .toString()
            .split('\0')
            .filter((file) => /\.(svg|scss)$/.test(file) && !/(^|\/)(__tests__|tests?)\//.test(file))
            .filter((file) => file.endsWith('.svg') || /#6d4aff|#8a6eff|rgb\(109 74 255/i.test(read(file))),
    ]) {
        let text;
        try {
            text = read(file);
        } catch {
            warn(`${file}: not found, accent colour not changed there`);
            continue;
        }
        write(file, recolorText(text));
    }
}

console.log(`brand: ${brand} on ${domain}: ${changed} files rewritten, apps: ${apps.join(', ')}`);
