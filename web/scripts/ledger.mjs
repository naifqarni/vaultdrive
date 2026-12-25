#!/usr/bin/env node
// Ledger, the FSS design (web/ledger/README.md), in Drive, Account (settings, sign-in, sign-up),
// Calendar and Verify:
//
//   - Themes: Proton's theme stylesheets are written anew from the four Ledger palettes in
//     web/ledger/ledger-themes.css (light, dark, high contrast, high contrast dark). Each sets the
//     Ledger tokens (--bg, --ink, --signal, ...) and Proton's own variables from them, the same
//     for the standard and the "prominent" palette, so no app has a navy frame. Ink for primary
//     buttons, the signal blue for links, focus, selection and the current place, seal green for
//     success.
//   - The theme picker offers the four, under FSS names, Light first and the default; following
//     the system's light or dark setting stays as Proton has it. Saved choices of Proton's other
//     themes land on the nearest Ledger palette.
//   - Fonts: IBM Plex Sans, Plex Sans Arabic and Plex Mono, bundled with each app (web/ledger/fonts,
//     SIL Open Font License); nothing loads from another host.
//   - web/ledger/ledger.scss in every app: type, space, radius, motion and density tokens, the page
//     title and its ink rule, the lockup and the host chip, and Proton's components in those shapes.
//   - The lockup (mark, FSS, the app's name) wherever Proton draws an app logo (sidebars, the
//     sign-in pages), and the host chip in every signed-in app's top bar (Drive's with its upload
//     state, web/files-look/components/VdHostChip.tsx).
//
// Presentation only: no data, encryption or API logic changes.
//
// Usage: node web/scripts/ledger.mjs <path-to-WebClients>
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: ledger.mjs <path-to-WebClients>');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));
const ledger = join(here, '../ledger');

let applied = 0;
let skipped = 0;
const has = (file) => existsSync(join(root, file));
const read = (file) => readFileSync(join(root, file), 'utf8');
const write = (file, text) => {
    mkdirSync(dirname(join(root, file)), { recursive: true });
    writeFileSync(join(root, file), text);
};
const patch = (file, from, to, what) => {
    if (!has(file)) {
        console.warn(`ledger: ${file}: not found, ${what} not patched`);
        skipped++;
        return;
    }
    const text = read(file);
    if (text.includes(to)) {
        return; // already applied
    }
    const found = from instanceof RegExp ? from.test(text) : text.includes(from);
    if (!found) {
        console.warn(`ledger: ${file}: ${what} not patched, the code changed`);
        skipped++;
        return;
    }
    write(file, text.replace(from, to));
    applied++;
};

// ---------------------------------------------------------------------------------------------
// 1. The palettes. ledger-themes.css is generated (OKLCH, with the sRGB hex in a comment after
//    each colour); the hex is used here, so every browser and Proton's own colour helpers read it.
const palettes = {};
{
    const css = readFileSync(join(ledger, 'ledger-themes.css'), 'utf8');
    const blocks = css.matchAll(/:root(?:,:root)?\[data-theme="([a-z-]+)"\]\{([^}]*)\}/g);
    for (const [, name, body] of blocks) {
        const p = {};
        for (const [, key, value, hex] of body.matchAll(/--([a-z0-9-]+):([^;]+);(?:\s*\/\*\s*(#[0-9a-f]{6})\s*\*\/)?/gi)) {
            p[key] = hex || value.trim();
        }
        palettes[name] = p;
    }
    for (const name of ['light', 'dark', 'hc', 'hc-dark']) {
        if (!palettes[name]?.bg) {
            console.error(`ledger: web/ledger/ledger-themes.css has no "${name}" palette`);
            process.exit(1);
        }
    }
}

const rgb = (hex) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16));
const hexOf = (c) => '#' + c.map((v) => Math.round(Math.min(255, Math.max(0, v))).toString(16).padStart(2, '0')).join('');
/** a mixed towards b by t (0..1), in sRGB. */
const mix = (a, b, t) => {
    const [x, y] = [rgb(a), rgb(b)];
    return hexOf(x.map((v, i) => v + (y[i] - v) * t));
};
const alpha = (hex, a) => `rgb(${rgb(hex).join(' ')} / ${a})`;

const themeCss = (name) => {
    const p = palettes[name];
    const dark = name.endsWith('dark');
    const hc = name.startsWith('hc');
    const toward = dark ? '#ffffff' : '#000000';
    const scale = (base, soft) => ({
        'minor-2': soft,
        'minor-1': mix(soft, base, 0.18),
        '': base,
        'major-1': mix(base, toward, 0.1),
        'major-2': mix(base, toward, 0.2),
        'major-3': mix(base, toward, 0.3),
        contrast: dark ? p.bg : '#ffffff',
    });
    const family = (prefix, s) =>
        Object.entries(s).map(([k, v]) => [k === '' ? prefix : `${prefix}-${k}`, v]);
    const shadowPop = hc
        ? `0 0 0 2px ${p.text}`
        : dark
          ? `0 0 0 1px ${p['line-strong']}, 0 12px 32px -6px rgb(0 0 0 / 0.6)`
          : '0 1px 2px rgb(20 20 19 / 0.06), 0 8px 24px -4px rgb(20 20 19 / 0.16)';
    const vars = [
        // The Ledger tokens themselves (web/ledger/README.md).
        ...Object.entries(p),
        ['shadow-pop', shadowPop],
        ['scrim', dark ? 'rgb(0 0 0 / 0.6)' : 'rgb(20 20 19 / 0.42)'],
        ['ledger-dark', dark ? '1' : '0'],
        // Proton's variables.
        ...family('primary', scale(p.signal, p['signal-soft'])),
        ...family('signal-danger', scale(p.danger, p['danger-soft'])),
        ...family('signal-warning', scale(p.warning, p['warning-soft'])),
        ...family('signal-success', scale(p.seal, p['seal-soft'])),
        ...family('signal-info', scale(p.signal, p['signal-soft'])),
        ['interaction-norm-minor-2', mix(p.bg, p.ink, 0.05)],
        ['interaction-norm-minor-1', mix(p.bg, p.ink, 0.1)],
        ['interaction-norm', p.ink],
        ['interaction-norm-major-1', p['ink-hover']],
        ['interaction-norm-major-2', p['ink-press']],
        ['interaction-norm-major-3', p['ink-press']],
        ['interaction-norm-contrast', p['text-on-ink']],
        // Secondary buttons: a step off the sheet, lighter than it in the dark themes.
        ['interaction-weak-minor-2', p.panel],
        ['interaction-weak-minor-1', dark ? p.raised : mix(p.panel, p.sunken, 0.5)],
        ['interaction-weak', dark ? p.line : p.sunken],
        ['interaction-weak-major-1', dark ? p['line-strong'] : p.line],
        ['interaction-weak-major-2', dark ? mix(p['line-strong'], p['line-control'], 0.4) : p['line-strong']],
        ['interaction-weak-major-3', mix(p['line-strong'], p['line-control'], dark ? 0.7 : 0.5)],
        ['interaction-weak-contrast', p.text],
        ['text-norm', p.text],
        ['text-weak', p['text-weak']],
        ['text-hint', p['text-hint']],
        ['text-disabled', mix(p.bg, p['text-hint'], 0.55)],
        ['text-invert', p.bg],
        ['field-norm', p['line-control']],
        ['field-hover', p['text-weak']],
        ['field-disabled', p.line],
        ['focus-outline', p.focus],
        ['focus-ring', alpha(p.focus, 0.25)],
        ['border-norm', p['line-strong']],
        ['border-weak', p.line],
        ['background-norm', p.bg],
        ['background-weak', p.panel],
        ['background-strong', p.sunken],
        ['background-invert', p.text],
        ['interaction-default', 'transparent'],
        ['interaction-default-hover', alpha(p.text, dark ? 0.07 : 0.05)],
        ['interaction-default-active', alpha(p.text, dark ? 0.12 : 0.09)],
        ['shadow-norm-opacity', dark ? '0.4' : '0.08'],
        ['shadow-raised-opacity', dark ? '0.45' : '0.1'],
        ['shadow-lifted-opacity', dark ? '0.5' : '0.16'],
        ['backdrop-norm', dark ? 'rgb(0 0 0 / 0.6)' : 'rgb(20 20 19 / 0.42)'],
        // Proton's optional variables (packages/styles/scss/base/custom-properties/_optionals.scss).
        ['optional-font-family', 'var(--font-sans)'],
        ['optional-border-radius', '4'],
        ['optional-link-norm', p['signal-text']],
        ['optional-link-hover', mix(p['signal-text'], toward, 0.15)],
        ['optional-link-active', mix(p['signal-text'], toward, 0.25)],
        ['optional-selection-background-color', p['signal-soft']],
        ['optional-selection-text-color', p.text],
        ['optional-header-background-color', p.panel],
        ['optional-sidebar-background-color', p.panel],
        ['optional-navigation-current-item-marker-color', p.signal],
        ['optional-navigation-current-item-background-color', p.raised],
        ['optional-navigation-current-item-text-color', p.text],
        ['optional-navigation-item-count-background-color', p.sunken],
        ['optional-navigation-item-count-text-color', p.text],
        ['optional-toolbar-background-color', p.bg],
        ['optional-toolbar-border-bottom-color', p.line],
        ['optional-toolbar-separator-color', p['line-strong']],
        ['optional-scrollbar-thumb-color', p['line-strong']],
        ['optional-background-elevated', p.pop],
        ['optional-background-lowered', p.panel],
        ['optional-field-background-color', p.bg],
        ['optional-field-placeholder-color', p['text-hint']],
        ['optional-modal-background-color', p.pop],
        ['optional-mini-calendar-today-color', p.signal],
        ['optional-logo-text-proton-color', p.text],
        ['optional-logo-text-product-color', p.text],
        ['optional-mark-background-color', p['warning-soft']],
        ['optional-mark-text-color', p.text],
        ['optional-highlight-background-norm', p['signal-soft']],
        ['optional-shadow-default-color', dark ? '0 0 0' : '20 20 19'],
        ['optional-shadow-primary-color', '0 0 0'],
        ['optional-promotion-text-color', p.text],
        ['optional-promotion-text-weak', p['text-weak']],
        ['optional-promotion-interaction-hover', alpha(p.text, 0.05)],
        ['optional-promotion-background-start', p.sunken],
        ['optional-promotion-background-end', p.panel],
        ['optional-promotion-secondary-color', p['text-weak']],
        ['optional-drawerappsection-background-color', p.panel],
    ];
    const decl = (list) => list.map(([k, v]) => `  --${k}: ${v};`).join('\n');
    const ngc = [
        ['optional-navigation-current-item-background-color', p.raised],
        ['optional-canvas-background', p.panel],
        ['optional-canvas-padding', '0'],
        ['optional-canvas-radius', '0'],
        ['optional-canvas-border', `1px solid ${p.line}`],
        ['optional-drawerappsection-background-color', p.panel],
    ];
    // High contrast is drawn as well as coloured: 2px controls and selection outlines, 3px focus.
    const structural = hc
        ? `
.button,
.input,
.select,
.checkbox-fakecheck,
.vd-host-chip {
  border-width: 2px;
}
:focus-visible {
  outline-width: 3px !important;
}
.navigation-link.active,
.navigation-link[aria-current='page'] {
  box-shadow: inset 0 0 0 2px ${p.text} !important;
}
`
        : '';
    return `/*
 * FSS Ledger theme "${name}", written by web/scripts/ledger.mjs from web/ledger/ledger-themes.css.
 * The same palette for the standard and the prominent parts of the page: no navy frame.
 */

:root,
.ui-standard,
.ui-prominent {
  color-scheme: ${dark ? 'dark' : 'light'};
${decl(vars)}
}
:root[data-ngc],
:root[data-ngc] .ui-standard,
:root[data-ngc] .ui-prominent {
${decl(ngc)}
}
${structural}`;
};

// Which of Proton's theme files carries which palette. Themes the apps can still have saved
// (Proton, Snow, Classic, Legacy, Monokai, Ivory, Ebony) all become Ledger; storefront is what the
// sign-up pages use.
const files = {
    duotone: 'light',
    snow: 'light',
    classic: 'light',
    legacy: 'light',
    storefront: 'light',
    carbon: 'dark',
    monokai: 'dark',
    'contrast-light': 'hc',
    'contrast-dark': 'hc-dark',
};
for (const [file, palette] of Object.entries(files)) {
    const path = `packages/colors/themes/dist/${file}.theme.css`;
    if (!has(path)) {
        console.warn(`ledger: ${path}: not found, that theme keeps Proton's colours`);
        skipped++;
        continue;
    }
    write(path, themeCss(palette));
    applied++;
}

// ---------------------------------------------------------------------------------------------
// 2. The theme picker: four themes, FSS names (translated when shown), Light the default.
//    packages/theme in newer checkouts (Drive's pin), packages/shared/lib/themes in older ones.
const themeList = ['packages/theme/themes.ts', 'packages/shared/lib/themes/themes.ts'].find(has);
if (!themeList) {
    console.warn('ledger: themes.ts not found, theme picker not changed');
    skipped++;
} else {
    const names = {
        Duotone: ['light', "c('vd:Ledger').t`Light`"],
        Snow: ['light', "c('vd:Ledger').t`Light`"],
        Classic: ['light', "c('vd:Ledger').t`Light`"],
        Legacy: ['light', "c('vd:Ledger').t`Light`"],
        Carbon: ['dark', "c('vd:Ledger').t`Dark`"],
        Monokai: ['dark', "c('vd:Ledger').t`Dark`"],
        ContrastLight: ['hc', "c('vd:Ledger').t`High contrast`"],
        ContrastDark: ['hc-dark', "c('vd:Ledger').t`High contrast dark`"],
    };
    const text = read(themeList);
    let changed = 0;
    const next = text
        .split(/(?=\n    \[ThemeTypes\.)/)
        .map((entry) => {
            const id = /^\n    \[ThemeTypes\.(\w+)\]/.exec(entry)?.[1];
            if (!id || !names[id]) {
                return entry;
            }
            const [palette, label] = names[id];
            const p = palettes[palette];
            const out = entry
                .replace(/label: '[^']*',|get label\(\) \{[^}]*\},/, `get label() {\n            return ${label};\n        },`)
                .replace(/themeColorMeta: '[^']*',/, `themeColorMeta: '${p.panel}',`)
                .replace(
                    /thumbColors: \{[^}]*\}/,
                    `thumbColors: {\n            prominent: '${p.panel}',\n            standard: '${p.bg}',\n            primary: '${p.ink}',\n            weak: '${p['line-strong']}',\n        }`
                );
            if (out !== entry) {
                changed++;
            }
            return out;
        })
        .join('')
        .replace(
            /(export const getThemes = \(\) => \{[\s\S]*?return \[)[^\]]*(\]\.map\(\(id\) => PROTON_THEMES_MAP\[id\]\);)/,
            '$1\n        ThemeTypes.Duotone,\n        ThemeTypes.Carbon,\n        ThemeTypes.ContrastLight,\n        ThemeTypes.ContrastDark,\n    $2'
        )
        .replace(
            'export const getProminentHeaderThemes = () => [ThemeTypes.Classic, ThemeTypes.Legacy];',
            'export const getProminentHeaderThemes = (): ThemeTypes[] => [];'
        );
    if (!next.includes('ThemeTypes.Duotone,\n        ThemeTypes.Carbon,\n        ThemeTypes.ContrastLight,')) {
        console.warn(`ledger: ${themeList}: theme picker list not changed, the code changed`);
        skipped++;
    }
    if (!next.includes("import { c } from 'ttag';")) {
        console.warn(`ledger: ${themeList}: no ttag import, theme names not translated`);
    }
    if (changed < Object.keys(names).length && !text.includes("c('vd:Ledger').t`Light`")) {
        console.warn(`ledger: ${themeList}: ${changed} of ${Object.keys(names).length} themes renamed`);
    }
    if (next !== text) {
        write(themeList, next);
        applied++;
    }
}

// ---------------------------------------------------------------------------------------------
// 3. Fonts, the stylesheet and the components.
const fontsDir = 'packages/styles/assets/fonts';
for (const name of readdirSync(join(ledger, 'fonts'))) {
    copyFileSync(join(ledger, 'fonts', name), join(root, fontsDir, name));
}
// The fonts' licence ships next to them in each app's output (public/ is copied as it is).
for (const app of ['drive', 'account', 'calendar', 'verify', 'docs', 'docs-editor']) {
    if (has(`applications/${app}/public`)) {
        mkdirSync(join(root, `applications/${app}/public/assets/fonts`), { recursive: true });
        copyFileSync(
            join(ledger, 'fonts/LICENSE-IBM-Plex-OFL.txt'),
            join(root, `applications/${app}/public/assets/fonts/LICENSE-IBM-Plex-OFL.txt`)
        );
    }
}
copyFileSync(join(ledger, 'ledger.scss'), join(root, 'packages/styles/scss/_ledger.scss'));
// Calendar's own part (ledger-calendar.scss), used by the Calendar app only.
copyFileSync(join(ledger, 'ledger-calendar.scss'), join(root, 'packages/styles/scss/_ledger-calendar.scss'));
mkdirSync(join(root, 'packages/components/components/ledger'), { recursive: true });
for (const name of readdirSync(join(ledger, 'components'))) {
    copyFileSync(join(ledger, 'components', name), join(root, 'packages/components/components/ledger', name));
}

// The package lists the files other packages and apps may import; Drive and Account import these.
patch(
    'packages/components/package.json',
    '        "./components/logo/Logo": "./components/logo/Logo.tsx",\n',
    '        "./components/logo/Logo": "./components/logo/Logo.tsx",\n        "./components/ledger/LedgerHostChip": "./components/ledger/LedgerHostChip.tsx",\n        "./components/ledger/LedgerLockup": "./components/ledger/LedgerLockup.tsx",\n',
    'package exports'
);

// The same for the stylesheet and the fonts in @proton/styles (url() and @use go through it too).
{
    const anchor = '        "./scss/proton-drive": "./scss/_proton-drive.scss",\n';
    const entries = [
        ['./scss/ledger', './scss/_ledger.scss'],
        ['./scss/ledger-calendar', './scss/_ledger-calendar.scss'],
        ...readdirSync(join(ledger, 'fonts')).map((name) => [`./assets/fonts/${name}`, `./assets/fonts/${name}`]),
    ];
    patch(
        'packages/styles/package.json',
        anchor,
        anchor + entries.map(([k, v]) => `        ${JSON.stringify(k)}: ${JSON.stringify(v)},\n`).join(''),
        'styles package exports'
    );
}

// Each app's stylesheet uses it, after Proton's.
for (const [app, first] of [
    ['drive', "@use '~@proton/styles/scss/proton-drive';"],
    ['account', "@use '~@proton/styles/scss/proton-account' as *;"],
    ['calendar', "@use '~@proton/styles/scss/proton-calendar';"],
    ['verify', null],
]) {
    const file = `applications/${app}/src/app/app.scss`;
    if (!has(file)) {
        continue; // not every checkout has every app (Docs' has none of these but Account's styles)
    }
    const text = read(file);
    if (text.includes("@use '~@proton/styles/scss/ledger'")) {
        continue;
    }
    // @use rules must come first: after the last one.
    const uses = [...text.matchAll(/^@use [^\n]*;$/gm)];
    if (!uses.length && first) {
        console.warn(`ledger: ${file}: no @use, stylesheet not added`);
        skipped++;
        continue;
    }
    const at = uses.length ? uses[uses.length - 1].index + uses[uses.length - 1][0].length : 0;
    const extra = app === 'calendar' ? "\n@use '~@proton/styles/scss/ledger-calendar';" : '';
    write(file, `${text.slice(0, at)}\n@use '~@proton/styles/scss/ledger';${extra}${text.slice(at)}`);
    applied++;
}

// Mono: Plex Mono first in Proton's monospace stack.
patch(
    'packages/styles/scss/lib/_config.scss',
    "$font-family-monospace:\n\tui-monospace,",
    "$font-family-monospace:\n\t'IBM Plex Mono', ui-monospace,",
    'monospace font'
);

// ---------------------------------------------------------------------------------------------
// 4. The lockup wherever Proton draws an app's logo (sidebars, the sign-in pages).
patch(
    'packages/components/components/logo/Logo.tsx',
    'const Logo = ({ appName, fallback = null, ...rest }: LogoProps) => {',
    `// vaultdrive: every app logo is the FSS lockup (web/ledger/components/LedgerLockup.tsx).
const Logo = ({ appName, variant, className }: LogoProps) => (
    <LedgerLockup app={appName} glyphOnly={variant === 'glyph-only'} className={className} />
);

export const ProtonAppLogo = ({ appName, fallback = null, ...rest }: LogoProps) => {`,
    'app logo'
);
patch(
    'packages/components/components/logo/Logo.tsx',
    "import AccountLogo from './AccountLogo';",
    "import { LedgerLockup } from '../ledger/LedgerLockup';\nimport AccountLogo from './AccountLogo';",
    'app logo import'
);

// The sign-in and sign-up pages: the bare FSS lockup. Not the page's own host: a copied phishing
// page would show its own host just as truthfully. The address check under the card names the
// deployment's real domain instead (web/ledger-auth, LedgerAuthFooter).
const layout = 'applications/account/src/app/public-app/layout/Layout.tsx';
patch(
    layout,
    `    const protonLogo = (
        <ProtonLogo color={theme.information.dark ? 'invert' : undefined} className={clsx(onBack && 'ml-4 md:ml-0')} />
    );`,
    `    const protonLogo = (
        <span className={clsx('ledger-signin-brand', onBack && 'ml-4 md:ml-0')}>
            <LedgerLockup />
        </span>
    );`,
    'sign-in lockup'
);
patch(
    layout,
    `        if (toApp) {
            return (
                <Logo`,
    `        if (toApp && false) {
            return (
                <Logo`,
    'sign-in lockup for every app'
);
patch(
    layout,
    "import Logo from '@proton/components/components/logo/Logo';",
    "import Logo from '@proton/components/components/logo/Logo';\nimport { LedgerLockup } from '@proton/components/components/ledger/LedgerLockup';",
    'sign-in lockup import'
);

// The browser's toolbar colour (installed app, mobile browsers): the paper, not Proton's navy.
patch('packages/pack/webpack/favicon.config.js', "theme_color: '#1b1340',", `theme_color: '${palettes.light.panel}',`, 'theme colour');

// The loading page: the FSS mark instead of Proton's animated logo.
const loaderPage = 'packages/components/containers/app/LoaderPage.tsx';
patch(
    loaderPage,
    '                        <ProtonLoader className={loaderClassName} />',
    '                        <span className={clsx(\'ledger-loader\', loaderClassName)}>\n                            <LedgerMark size={48} />\n                        </span>',
    'loading page mark'
);
patch(
    loaderPage,
    "import useDocumentTitle from '../../hooks/useDocumentTitle';",
    "import { LedgerMark } from '../../components/ledger/LedgerLockup';\nimport useDocumentTitle from '../../hooks/useDocumentTitle';\n\nvoid ProtonLoader;",
    'loading page import'
);

// ---------------------------------------------------------------------------------------------
// 5. The host chip in every signed-in app's top bar (Drive passes its own, with the upload state).
const privateHeader = 'packages/components/containers/heading/PrivateHeader.tsx';
patch(
    privateHeader,
    "import TopNavbarListItem from '../../components/topnavbar/TopNavbarListItem';",
    "import TopNavbarListItem from '../../components/topnavbar/TopNavbarListItem';\nimport { LedgerHostChip } from '../../components/ledger/LedgerHostChip';",
    'host chip import'
);
patch(
    privateHeader,
    '    isSmallViewport?: boolean;\n}',
    '    isSmallViewport?: boolean;\n    /** vaultdrive: the host chip, LedgerHostChip unless the app passes its own. */\n    vdHostChip?: ReactNode;\n}',
    'host chip prop'
);
patch(
    privateHeader,
    '    className,\n}: Props) => {',
    '    className,\n    vdHostChip,\n}: Props) => {',
    'host chip argument'
);
patch(
    privateHeader,
    '                    {upsellButton}\n',
    `                    {upsellButton}
                    {!isSmallViewport ? (
                        <TopNavbarListItem noShrink className="vd-host-chip-item hidden md:flex">
                            {vdHostChip ?? <LedgerHostChip />}
                        </TopNavbarListItem>
                    ) : null}
`,
    'host chip'
);
const driveHeader = 'applications/drive/src/app/legacy/components/layout/header/DriveHeaderPrivate.tsx';
if (has(driveHeader) && has('applications/drive/src/app/vaultdrive/VdHostChip.tsx')) {
    patch(
        driveHeader,
        "import PrivateHeader from '@proton/components/containers/heading/PrivateHeader';",
        "import PrivateHeader from '@proton/components/containers/heading/PrivateHeader';\nimport { VdHostChip } from '../../../../vaultdrive/VdHostChip';",
        'Drive host chip import'
    );
    patch(driveHeader, '            <PrivateHeader\n', '            <PrivateHeader\n                vdHostChip={<VdHostChip />}\n', 'Drive host chip');
}

// ---------------------------------------------------------------------------------------------
// 6. Page titles: 24/32, weight 600, and the one ink rule under the title block (settings pages).
patch(
    'packages/components/containers/account/SettingsPageTitle.tsx',
    "className={clsx([className, 'text-bold'])}",
    "className={clsx([className, 'text-bold ledger-page-title'])}",
    'settings page title'
);
patch(
    'packages/components/containers/layout/PrivateMainSettingsArea.tsx',
    '                {description && <SettingsParagraph className="mb-6">{description}</SettingsParagraph>}\n',
    '                {description && <SettingsParagraph className="mb-6">{description}</SettingsParagraph>}\n                {!noTitle && <div className="ledger-rule" aria-hidden="true" />}\n',
    'settings page rule'
);

// ---------------------------------------------------------------------------------------------
// 7. Calendar: 24-hour times when the person's setting says so (decision 20). The server's default
// is 24-hour (internal/server/account_settings.go); Calendar's grid and event times format with the
// locale's own pattern, which in English is still 12-hour, so the setting is applied here.
patch(
    'applications/calendar/src/app/helpers/date.ts',
    `        }
    }

    return timeString;
};`,
    `        }
    }

    // vaultdrive: the 24-hour setting wins over the locale's pattern (web/scripts/ledger.mjs).
    if (userSettings.TimeFormat === SETTINGS_TIME_FORMAT.H24) {
        return format(utcDate, 'HH:mm', { locale: dateLocale });
    }

    return timeString;
};`,
    'Calendar 24-hour times'
);
// The grid's time formatter is memoised on the date locale and the view only, so it keeps the user
// settings of the first render, before they are loaded; it follows them here.
patch(
    'applications/calendar/src/app/containers/calendar/InteractiveCalendarView.tsx',
    `            return formatShortTime(utcDate, userSettings);
        },
        // eslint-disable-next-line react-hooks/exhaustive-deps -- autofix-eslint-223356
        [dateLocale, view]`,
    `            return formatShortTime(utcDate, userSettings);
        },
        // eslint-disable-next-line react-hooks/exhaustive-deps -- autofix-eslint-223356
        [dateLocale, view, userSettings.TimeFormat]`,
    'Calendar time format follows the settings'
);

// ---------------------------------------------------------------------------------------------
// 8. Colours for calendars and contact groups (decision 24): Ledger's six restrained hues at equal
// lightness and chroma, each in a mid and a deep tone, replace Proton's twenty bright ones in the
// colour picker and for new calendars and groups. Colours already saved keep their value; the
// calendar stylesheet (ledger-calendar.scss) tints every event from its colour either way.
const ledgerColours = [
    ['slate', '#5385B0', 'slate'],
    ['teal', '#35908D', 'teal'],
    ['olive', '#7C874B', 'olive'],
    ['sand', '#9C7A42', 'sand'],
    ['clay', '#AC6E59', 'clay'],
    ['rose', '#AB6A79', 'rose'],
    ['deepslate', '#244B6B', 'deep slate'],
    ['deepteal', '#005351', 'deep teal'],
    ['deepolive', '#444D1D', 'deep olive'],
    ['deepsand', '#5C4215', 'deep sand'],
    ['deepclay', '#673A2A', 'deep clay'],
    ['deeprose', '#673743', 'deep rose'],
];
{
    const file = 'packages/shared/lib/colors.ts';
    if (has(file)) {
        const text = read(file);
        const next = text.replace(
            /export const ACCENT_COLORS_MAP = \{[\s\S]*?\n\};/,
            `// vaultdrive: the Ledger calendar palette (web/scripts/ledger.mjs, section 8).
export const ACCENT_COLORS_MAP = {
${ledgerColours.map(([key, hex, name]) => `    ${key}: { color: '${hex}', getName: () => c('color').t\`${name}\` },`).join('\n')}
    // Names other Proton code refers to.
    purple: { color: '${ledgerColours[0][1]}', getName: () => c('color').t\`slate\` },
    reef: { color: '${ledgerColours[1][1]}', getName: () => c('color').t\`teal\` },
    carrot: { color: '${ledgerColours[4][1]}', getName: () => c('color').t\`clay\` },
};`
        );
        if (next === text && !text.includes('the Ledger calendar palette')) {
            console.warn(`ledger: ${file}: accent colours not replaced, the code changed`);
            skipped++;
        } else if (next !== text) {
            // The aliases repeat colours; the picker lists each colour once.
            write(
                file,
                next.replace(
                    'export const ACCENT_COLORS = Object.values(ACCENT_COLORS_MAP).map(({ color }) => color);',
                    'export const ACCENT_COLORS = [...new Set(Object.values(ACCENT_COLORS_MAP).map(({ color }) => color))];'
                )
            );
            applied++;
        }
    }
}
const picker = 'packages/components/components/input/ColorPicker.tsx';
if (has(picker) && read(picker).includes('ACCENT_COLORS_MAP')) {
    const text = read(picker);
    if (/Object\.(values|entries|keys)\(ACCENT_COLORS_MAP\)/.test(text) && !text.includes('vdLedgerColours')) {
        write(
            picker,
            text.replace(
                /Object\.(values|entries|keys)\(ACCENT_COLORS_MAP\)/g,
                (m, how) => `Object.${how}(vdLedgerColours(ACCENT_COLORS_MAP))`
            ) +
                `
// vaultdrive: the picker leaves out the aliases kept for other code (web/scripts/ledger.mjs).
function vdLedgerColours<T extends object>(map: T): T {
    const { purple, reef, carrot, ...rest } = map as any;
    void purple;
    void reef;
    void carrot;
    return rest as T;
}
`
        );
        applied++;
    }
}

// ---------------------------------------------------------------------------------------------
// 9. The weekend (decision 24): Friday and Saturday columns are shaded in the week and month
// grids. Each column says its weekday (0 = Sunday); ledger-calendar.scss shades 5 and 6.
patch(
    'applications/calendar/src/app/components/calendar/TimeGrid.tsx',
    `                                        data-testid="calendar-week-day-view:weekday-column"
                                        className="flex-1 relative calendar-grid-gridcell h-full"`,
    `                                        data-testid="calendar-week-day-view:weekday-column"
                                        data-vd-weekday={day.getUTCDay()}
                                        className="flex-1 relative calendar-grid-gridcell h-full"`,
    'weekday on the week grid columns'
);
patch(
    'applications/calendar/src/app/components/calendar/DayGrid.tsx',
    `                                                    data-testid="calendar-month-view:day-cell"
                                                    className="flex-1 calendar-daygrid-column"`,
    `                                                    data-testid="calendar-month-view:day-cell"
                                                    data-vd-weekday={day.getUTCDay()}
                                                    className="flex-1 calendar-daygrid-column"`,
    'weekday on the month grid columns'
);

// ---------------------------------------------------------------------------------------------
// 10. The Hijri date (decision 24), optional, under each day of Calendar's week and day views, with
// its switch at the end of the sidebar (web/ledger/calendar/VdHijri.tsx).
if (has('applications/calendar/src/app')) {
    mkdirSync(join(root, 'applications/calendar/src/app/vaultdrive'), { recursive: true });
    copyFileSync(join(ledger, 'calendar/VdHijri.tsx'), join(root, 'applications/calendar/src/app/vaultdrive/VdHijri.tsx'));
}
patch(
    'applications/calendar/src/app/components/calendar/TimeGrid/DayButtons.tsx',
    `                    {day.getUTCDate()}
                </span>
            </button>`,
    `                    {day.getUTCDate()}
                </span>
                <VdHijriDay day={day} />
            </button>`,
    'Hijri date under the week days'
);
patch(
    'applications/calendar/src/app/components/calendar/TimeGrid/DayButtons.tsx',
    "import clsx from '@proton/utils/clsx';",
    "import clsx from '@proton/utils/clsx';\n\nimport { VdHijriDay } from '../../../vaultdrive/VdHijri';",
    'Hijri date import'
);
patch(
    'applications/calendar/src/app/containers/calendar/CalendarSidebar.tsx',
    `                        {displayContactsInHeader && <SidebarDrawerItems toggleHeaderDropdown={onToggleExpand} />}`,
    `                        {displayContactsInHeader && <SidebarDrawerItems toggleHeaderDropdown={onToggleExpand} />}
                        <VdHijriToggle />`,
    'Hijri switch in the sidebar'
);
patch(
    'applications/calendar/src/app/containers/calendar/CalendarSidebar.tsx',
    "import { MyCalendars } from './sidebar/MyCalendars';",
    "import { MyCalendars } from './sidebar/MyCalendars';\nimport { VdHijriToggle } from '../../vaultdrive/VdHijri';",
    'Hijri switch import'
);

// ---------------------------------------------------------------------------------------------
// 11. Arabic and the event form.
// In Arabic the days run right to left, so the day under a click or drag is counted from the right
// edge. Without this a click on Thursday opened, or created an event on, the day mirrored across
// the week (Sunday). Rows (the month grid's weeks) still count from the top.
const calApp = 'applications/calendar/src/app';
patch(
    `${calApp}/components/calendar/mouseHelpers/mathHelpers.ts`,
    'export const toPercent =',
    `/** vaultdrive: the day (column) under the pointer, counted from the right in a right-to-left page. */
export const getTargetIndexX = (pagePosition: number, elementPosition: number, elementSize: number, total: number) => {
    const index = getTargetIndex(pagePosition, elementPosition, elementSize, total);
    return document.documentElement.dir === 'rtl' ? total - 1 - index : index;
};

export const toPercent =`,
    'right-to-left days for clicks'
);
for (const [file, from, to] of [
    ['timeGridMouseHandler.ts', 'getRelativePosition, getTargetIndex }', 'getRelativePosition, getTargetIndexX }'],
    ['dayGridMouseHandler.ts', '{ getTargetIndex }', '{ getTargetIndex, getTargetIndexX }'],
]) {
    const path = `${calApp}/components/calendar/interactions/${file}`;
    patch(path, from, to, 'right-to-left days for clicks (import)');
    patch(path, /getTargetIndex\((e\.pageX|e\.x),/g, 'getTargetIndexX($1,', 'right-to-left days for clicks');
}
// Week headings with the whole Arabic day name ("الأحد"): date-fns' short Arabic names are cut.
patch(
    `${calApp}/containers/calendar/InteractiveCalendarView.tsx`,
    "        return ['ccc', 'ccccc'].map((format) => getFormattedWeekdays(format, { locale: dateLocale }));",
    "        return [dateLocale.code?.startsWith('ar') ? 'cccc' : 'ccc', 'ccccc'].map((format) => getFormattedWeekdays(format, { locale: dateLocale }));",
    'whole day names in Arabic'
);
// The event form says once what is encrypted (Proton's shared encrypted part: title, location,
// description) and what the server reads (time, repeat rule, guests: docs/calendar.md), in the
// wording of the security review (ui-security-claims.md).
patch(
    `${calApp}/components/eventModal/EventForm.tsx`,
    '            <RowDescription canEditSharedEventData={canEditSharedEventData} model={model} setModel={setModel} />\n',
    `            <RowDescription canEditSharedEventData={canEditSharedEventData} model={model} setModel={setModel} />
            {!isMinimal && canEditSharedEventData ? (
                <p className="vd-cal-event-note" data-testid="vd-calendar-event-note">
                    {c('vd:Ledger')
                        .t\`The title, location and description are encrypted on this device. The time, repeat and guests are not.\`}
                </p>
            ) : null}
`,
    "the event form's note on what is encrypted"
);

console.log(`ledger: ${applied} changes, ${skipped} skipped`);
