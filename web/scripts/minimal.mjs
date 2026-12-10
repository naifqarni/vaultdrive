#!/usr/bin/env node
// Makes the web apps minimal: a vaultdrive server offers Drive, Docs and account settings and
// nothing else, so everything that points at Proton's other products, plans, support or mobile
// apps is taken out of a WebClients checkout before it is built.
//
//   node web/scripts/minimal.mjs <WebClients checkout> [app...]
//
// With app names (drive, account, docs, docs-editor), files under other applications/ are left
// alone, so a checkout that is built for Docs only does not warn about Drive's files.
//
// Run after e2e/scripts/brand.mjs and before web/scripts/add-arabic.mjs (web/build.sh does).
// Like brand.mjs it edits tracked files only, so `git checkout -- .` undoes it. Every patch is
// a plain text replacement that warns and is skipped when the upstream code has moved, so a bump
// of the pinned commits never breaks the build; the warnings say what to update. The Drive and
// Docs parts build from different commits, and a file that a commit doesn't have is skipped
// quietly.
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { deflateSync } from 'node:zlib';

const [src, ...onlyApps] = process.argv.slice(2);
if (!src || !existsSync(join(src, 'packages'))) {
    console.error('usage: node web/scripts/minimal.mjs <WebClients checkout> [app...]');
    process.exit(2);
}
// The patches are not idempotent; the build scripts reset the checkout before running this.
if (readFileSync(join(src, 'packages/components/containers/layout/helper.ts'), 'utf8').includes('minimalHidden')) {
    console.log('minimal: already applied to this checkout');
    process.exit(0);
}

let applied = 0;
let warnings = 0;

/** Replaces find (a string: every occurrence; or a RegExp) in text; returns text unchanged if absent. */
function replace(text, find, to) {
    if (typeof find === 'string') {
        return text.split(find).join(typeof to === 'function' ? to(find) : to);
    }
    return text.replace(find, to);
}

/**
 * Applies edits to one file. An edit is [find, replace], or an array of such pairs where the
 * first that matches is used (the Drive and Docs pins differ). Returns quietly when the file
 * doesn't exist in this checkout.
 */
function patch(file, why, edits) {
    const path = join(src, file);
    const app = /^applications\/([^/]+)\//.exec(file)?.[1];
    if ((app && onlyApps.length && !onlyApps.includes(app)) || !existsSync(path)) {
        return;
    }
    let text = readFileSync(path, 'utf8');
    for (const edit of edits) {
        const options = Array.isArray(edit[0]) ? edit : [edit];
        let done = false;
        for (const [find, to] of options) {
            const next = replace(text, find, to);
            if (next !== text) {
                text = next;
                applied++;
                done = true;
                break;
            }
            // Already applied (the script ran on this checkout before).
            if (typeof to === 'string' && to && text.includes(to)) {
                done = true;
                break;
            }
        }
        if (!done) {
            console.warn(`minimal: warning: ${file}: ${why}: ${String(options[0][0]).slice(0, 80)} not found, skipped`);
            warnings++;
        }
    }
    writeFileSync(path, text);
}

/** Makes a React component render nothing: `return null;` as the first statement of its body. */
function hide(file, why, signature) {
    patch(file, why, [[signature, (m) => `${m}\n    return null;`]]);
}

// 1. Other Proton products: the app switcher, the footer row of product logos, the drawer apps
//    other than Contacts (Calendar, Lumo, referral) and the "explore apps" page after sign-in.
//    Contacts stays: it lists the organization's members and manages contact groups and teams
//    (internal/server/contact_groups.go), but without Easy Switch's import from other providers.
patch('packages/account/availableApps/apps.ts', 'app switcher lists Drive and Docs only', [
    [
        ['({ id }) => getAppForProduct(id) ?? []', "({ id }) => (id === 'Drive' || id === 'Docs' ? (getAppForProduct(id) ?? []) : [])"],
        // The Docs pin lists them by hand.
        [/(export const unauthenticatedApps: AvailableAppName\[\] = \[)[^\]]*\]/, '$1APPS.PROTONDRIVE, APPS.PROTONDOCS]'],
    ],
]);
hide(
    'applications/account/src/app/public-app/layout/LayoutLogosV2.tsx',
    'footer row of Proton apps',
    /const LayoutLogos = \([^)]*\)(: [\w.]+)? => \{/
);
hide(
    'applications/account/src/app/public-app/layout/LayoutLogos.tsx',
    'footer row of Proton apps',
    /const LayoutLogos = \([^)]*\)(: [\w.]+)? => \{/
);
patch('applications/account/src/app/public-app/actions/getLoginResult.ts', 'sign-in goes to Drive, not the app list', [
    ['const maybeToApp = appIntent?.app || maybePreAppIntent;', 'const maybeToApp = appIntent?.app || maybePreAppIntent || APPS.PROTONDRIVE;'],
]);
patch('applications/drive/src/app/legacy/components/layout/DriveWindow.tsx', 'drawer apps and offers', [
    [/(const drawerSidebarButtons = \[[\s\S]*?\]\.filter\(isTruthy\))/, '$1.filter((button) => button.type === ContactDrawerAppButton)'],
    ['importDropdown={<ContactsTabImportDropdown />}', 'importDropdown={null}'],
    ['<OfferTopBanner />', '{/* minimal: no offers */}'],
]);

// 2. Help, support, feedback, shop and referral links.
hide('packages/components/containers/heading/UserDropdownFooter.tsx', 'help, chat, referral and shop', 'export const UserDropdownFooter = () => {');
hide('applications/account/src/app/public-app/sign-in/TroubleshootWithLumo.tsx', 'Lumo help button', 'const TroubleshootWithLumo = () => {');
hide('packages/components/containers/general/LanguageSection.tsx', 'help translate link', 'export const LanguageTranslationHelp = () => {');

patch('packages/components/components/drawer/views/quickSettings/DefaultQuickSettings.tsx', 'Proton beta program toggle', [
    [/(<DrawerAppSection>\s*<QuickSettingsSectionRow\s*labelProps=\{\{ htmlFor: betaToggleId \}\}[\s\S]*?<\/DrawerAppSection>)/, '{false && ($1)}'],
]);

hide('packages/components/containers/credentialLeak/CredentialLeakSection.tsx', 'dark web monitoring', 'const CredentialLeakSection = () => {');

// "Learn more" and blog links: Proton's help center and blog are not part of this server. The
// two URL helpers return '' and a link with an empty address renders nothing.
patch('packages/shared/lib/helpers/url.ts', 'help center and blog links', [
    ['return getStaticURL(`/support${path}`);', "return '';"],
    ['return getStaticURL(`/blog${path}`);', "return '';"],
]);
patch(`packages/atoms/${existsSync(join(src, 'packages/atoms/Href/Href.tsx')) ? '' : 'src/'}Href/Href.tsx`, 'links without an address', [
    [
        /(\{ href = '#',[^}]*\}: HrefProps,\s*ref: Ref<HTMLAnchorElement>\s*\) => )\(\s*(<a [\s\S]*?<\/a>)\s*\);/,
        "$1(href === '' ? null : (\n    $2\n));",
    ],
]);

hide('applications/account/src/app/public-app/signup/SignupSupportDropdown.tsx', 'need help on sign-up', 'const SignupSupportDropdown = ({ isDarkBg }: Props) => {');
patch('applications/account/src/app/public-app/sign-in/steps/credentials/fields/TroubleSigningInDropdown.tsx', 'Lumo and help center under trouble signing in', [
    [/\s*<button type="button" onClick=\{\(\) => openTroubleshootWithLumo\(\)\}[\s\S]*?<\/button>\s*<hr className="m-0" \/>/, ''],
    // Signing in with a QR code needs Proton's mobile apps.
    ['paths.signinAnotherDevice && (', 'false && paths.signinAnotherDevice && ('],
]);

patch('applications/account/src/app/public-app/sign-in/SigninHelpContainer.tsx', 'QR code sign-in on the forgot password page', [
    [/(<Link\s+className="[^"]*"\s+to=\{paths\.signinAnotherDevice\}\s*>[\s\S]*?<\/Link>)/, '{false && ($1)}'],
]);

// 3. Plans, upgrades and offers.
patch('packages/components/containers/heading/useUserDropdownInfo.ts', 'plan name and Upgrade in the account menu', [
    [/planNames: [^\n]*(?:\n[^\n]*){0,3}getSubscriptionPlanTitles[\s\S]*?,\n(\s+)name: nameToDisplay,/, 'planNames: [] as string[],\n$1name: nameToDisplay,'],
    ['display: displayUpgradeButton,', 'display: false,'],
]);
hide(
    'applications/drive/src/app/legacy/components/layout/sidebar/SidebarStorageUpsell.tsx',
    'get more storage button',
    /const SidebarStorageUpsell = \([^)]*\)(: [\w.]+)? => \{/
);
patch('packages/components/components/sidebar/Sidebar.tsx', 'storage meter links to plans', [
    ['const canAddStorage = getCanAddStorage({ user, subscription });', 'const canAddStorage = false;'],
]);
patch('applications/account/src/app/public-app/components/PublicFooter.tsx', 'Swiss privacy and 100 million users blurb', [
    ['{includeDescription && (', '{false && includeDescription && ('],
]);

patch('packages/payments-ui/ui/components/ChargebeeIframe.tsx', 'no error toast from the payment form', [
    ['api<GetChargebeeConfigurationResponse>(getChargebeeConfiguration())', 'api<GetChargebeeConfigurationResponse>({ ...getChargebeeConfiguration(), silence: true })'],
]);
patch('applications/account/src/app/public-app/single-signup-v2/Audience.tsx', 'For individuals / For businesses tabs', [
    ['if (audiences === undefined || audience === undefined) {', 'if (true || audiences === undefined || audience === undefined) {'],
]);

// 4. Settings pages for things this server doesn't have. Hidden sections drop out of the
//    sidebar, the search and the router, which then redirects to the first page left.
const hiddenSections = [
    '/dashboard', // plans and storage upsells
    '/dashboardV2',
    '/subscription',
    '/upgrade',
    '/referral',
    '/referral/business',
    '/easy-switch', // importing from Gmail and others: a Mail feature
    '/notifications', // Proton's newsletters
    '/user-groups', // paid Proton feature
    '/gateways', // VPN
    '/activity-monitor', // paid Proton feature
];
// Parts of a page, by subsection id.
const hiddenSubsections = [
    'sentinel', // Proton Sentinel, a paid Proton service
    'breaches', // dark web monitoring, a Proton service
    'logs', // the account monitor: this server keeps no sign-in log
    'third-party', // video conferencing integrations (Proton Meet, Zoom)
];
patch('packages/components/containers/layout/helper.ts', 'settings pages the server lacks', [
    [
        'export const getIsSubsectionAvailable = (section: SubSectionConfig) => {',
        `const minimalHiddenSubsections = new Set(${JSON.stringify(hiddenSubsections)});\n\nexport const getIsSubsectionAvailable = (section: SubSectionConfig) => {\n    if (minimalHiddenSubsections.has(section.id)) {\n        return false;\n    }`,
    ],
    [
        'export const getIsSectionAvailable = (section: SectionConfig) => {',
        `const minimalHiddenSections = new Set(${JSON.stringify(hiddenSections)});\n\nexport const getIsSectionAvailable = (section: SectionConfig) => {\n    if (minimalHiddenSections.has(section.to)) {\n        return false;\n    }`,
    ],
]);

// 5. Mobile and desktop app promotions, and Proton's selling points on sign-up ("Email,
//    calendar, password manager, and VPN included", "Join over 100 million people").
patch('applications/account/src/app/public-app/single-signup-v2/Step1.tsx', 'benefits box on sign-up', [
    ['const hasBenefits = !hasUserStep;', 'const hasBenefits = false;'],
]);
hide(
    'packages/components/containers/account/authenticatorPromotion/AuthenticatorPromotionBanner.tsx',
    'Proton Authenticator promotion',
    /const AuthenticatorPromotionBanner = \(\{[\s\S]*?\}\) => \{/
);
patch('applications/drive/src/app/legacy/components/layout/header/DriveHeaderPrivate.tsx', 'get the apps button', [
    ['downloadAppButton={<DownloadAppButton />}', 'downloadAppButton={null}'],
]);
patch('applications/drive/src/app/modals/DriveOnboardingModal/useDriveOnboardingModalState.ts', 'app steps in onboarding', [
    ['showDesktopAppStep && [', 'false && ['],
    ['[MobileAppStep, MobileAppStepButtons],', '/* minimal: no mobile app step */'],
]);

patch('applications/drive/src/app/photos/PhotosWithAlbums/EmptyPhotos.tsx', 'app store badges', [
    [/"mt-10 mb-4 flex items-center justify-center gap-5"(\s*data-testid="photos-empty-page:mobile-apps")/, '"hidden"$1'],
]);

// 6. Pictures with Proton's names drawn into them.
//    - Docs' start page illustration shows "Proton Docs ... Proton Drive" in its mock document:
//      the start page uses Docs' plain document picture instead, at its own size.
patch('applications/docs/src/app/homepage/HomepageContent/HomepageContent.tsx', 'Docs start page illustration', [
    ["variant === 'recents' ? 'w-[38.3125rem] scale-110 xsmall:scale-100' : 'w-[8.125rem]'", "'w-[8.125rem]'"],
    ["src={variant === 'recents' ? emptyStateRecentsImage : emptyStateImage}", 'src={emptyStateImage}'],
]);
//    - Drive's "suggestions in Docs" announcement shows a Proton Drive document.
hide(
    'applications/drive/src/app/legacy/components/modals/DocsSuggestionsOnboardingModal.tsx',
    'Docs suggestions announcement',
    /export const DocsSuggestionsOnboardingModal = \([^)]*\)(: [\w.]+)? => \{/
);
//    - The tour of Proton's products after sign-up (Proton Drive, Pass, VPN, ...).
hide('packages/components/components/featureTour/FeatureTour.tsx', 'tour of Proton products', 'const FeatureTour = () => {');
//    - Proton's "P" mark: in the middle of the sign-in QR code, and on the browser extension's
//      sign-in page. Both draw the brand glyph instead.
const glyphSvg = `<svg xmlns="http://www.w3.org/2000/svg" width="36" height="36" viewBox="0 0 36 36" fill="none">
    <defs>
        <linearGradient id="vd-g" x1="0" y1="0" x2="36" y2="36" gradientUnits="userSpaceOnUse">
            <stop stop-color="#14B8A6" />
            <stop offset="1" stop-color="#4F46E5" />
        </linearGradient>
    </defs>
    <rect x="1" y="1" width="34" height="34" rx="9" fill="url(#vd-g)" />
    <circle cx="18" cy="18" r="8.5" stroke="#fff" stroke-width="2.5" />
    <circle cx="18" cy="18" r="2.75" fill="#fff" />
    <path d="M18 6.5v3M18 26.5v3M6.5 18h3M26.5 18h3" stroke="#fff" stroke-width="2.5" stroke-linecap="round" />
</svg>
`;
for (const file of ['packages/account-security/signInWithAnotherDevice/proton-qr-logo.svg', 'packages/styles/assets/img/onboarding/proton-welcome.svg']) {
    if (existsSync(join(src, file))) {
        writeFileSync(join(src, file), glyphSvg);
        applied++;
    }
}
//    - The link preview picture (og:image) of every app is Proton's wordmark. It is drawn again as
//      the brand's glyph on a plain background, so shared links don't show Proton's name.
for (const app of ['drive', 'account', 'docs', 'docs-editor']) {
    const file = `applications/${app}/public/assets/proton-og-image.png`;
    if ((!onlyApps.length || onlyApps.includes(app)) && existsSync(join(src, file))) {
        writeFileSync(join(src, file), ogImage());
        applied++;
    }
}

/**
 * A 1200x630 PNG: the brand glyph (the gradient tile with a ring, a dot and four ticks that
 * e2e/scripts/brand.mjs draws, in its 36-unit square) centred on a light background.
 */
function ogImage() {
    const W = 1200;
    const H = 630;
    const size = 300;
    const x0 = (W - size) / 2;
    const y0 = (H - size) / 2;
    const bg = [245, 243, 255];
    const from = [0x14, 0xb8, 0xa6];
    const to = [0x4f, 0x46, 0xe5];
    const ticks = [
        [18, 6.5, 18, 9.5],
        [18, 26.5, 18, 29.5],
        [6.5, 18, 9.5, 18],
        [26.5, 18, 29.5, 18],
    ];
    const segment = (u, v, [ax, ay, bx, by]) => {
        const t = Math.max(0, Math.min(1, ((u - ax) * (bx - ax) + (v - ay) * (by - ay)) / ((bx - ax) ** 2 + (by - ay) ** 2)));
        return Math.hypot(u - ax - t * (bx - ax), v - ay - t * (by - ay));
    };
    const tile = (u, v) => {
        const dx = Math.max(10 - u, 0, u - 26);
        const dy = Math.max(10 - v, 0, v - 26);
        return u >= 1 && u <= 35 && v >= 1 && v <= 35 && Math.hypot(dx, dy) <= 9;
    };
    const colour = (u, v) => {
        if (!tile(u, v)) {
            return bg;
        }
        const d = Math.hypot(u - 18, v - 18);
        if (Math.abs(d - 8.5) <= 1.25 || d <= 2.75 || ticks.some((s) => segment(u, v, s) <= 1.25)) {
            return [255, 255, 255];
        }
        const t = (u + v) / 72;
        return from.map((c, i) => c + (to[i] - c) * t);
    };
    const raw = Buffer.alloc((W * 3 + 1) * H);
    const n = 4; // samples per side, for smooth edges
    for (let y = 0; y < H; y++) {
        const row = y * (W * 3 + 1);
        for (let x = 0; x < W; x++) {
            let rgb = bg;
            if (x >= x0 && x < x0 + size && y >= y0 && y < y0 + size) {
                const sum = [0, 0, 0];
                for (let i = 0; i < n; i++) {
                    for (let j = 0; j < n; j++) {
                        const c = colour(((x - x0 + (i + 0.5) / n) / size) * 36, ((y - y0 + (j + 0.5) / n) / size) * 36);
                        sum[0] += c[0];
                        sum[1] += c[1];
                        sum[2] += c[2];
                    }
                }
                rgb = sum.map((c) => c / (n * n));
            }
            raw[row + 1 + x * 3] = Math.round(rgb[0]);
            raw[row + 2 + x * 3] = Math.round(rgb[1]);
            raw[row + 3 + x * 3] = Math.round(rgb[2]);
        }
    }
    const crcTable = Array.from({ length: 256 }, (_, k) => {
        let c = k;
        for (let i = 0; i < 8; i++) {
            c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
        }
        return c >>> 0;
    });
    const crc = (buf) => {
        let c = 0xffffffff;
        for (const b of buf) {
            c = crcTable[(c ^ b) & 0xff] ^ (c >>> 8);
        }
        return (c ^ 0xffffffff) >>> 0;
    };
    const chunk = (type, data) => {
        const body = Buffer.concat([Buffer.from(type), data]);
        const out = Buffer.alloc(body.length + 8);
        out.writeUInt32BE(data.length, 0);
        body.copy(out, 4);
        out.writeUInt32BE(crc(body), body.length + 4);
        return out;
    };
    const header = Buffer.alloc(13);
    header.writeUInt32BE(W, 0);
    header.writeUInt32BE(H, 4);
    header[8] = 8; // bit depth
    header[9] = 2; // RGB
    return Buffer.concat([
        Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
        chunk('IHDR', header),
        chunk('IDAT', deflateSync(raw)),
        chunk('IEND', Buffer.alloc(0)),
    ]);
}

console.log(`minimal: ${applied} patches applied, ${warnings} warnings`);
