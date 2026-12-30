#!/usr/bin/env node
// Makes the web apps minimal: a vaultdrive server offers Drive, Calendar, Docs and account settings and
// nothing else, so everything that points at Proton's other products, plans, support or mobile
// apps is taken out of a WebClients checkout before it is built.
//
//   node web/scripts/minimal.mjs <WebClients checkout> [app...]
//
// With app names (drive, account, calendar, docs, docs-editor), files under other applications/ are left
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

// 1. Other Proton products: the app switcher (Drive, Calendar and Docs stay; 7e hides Docs), the footer row of
//    product logos, the drawer apps other than Contacts (Calendar, Lumo, referral) and the "explore apps" page after sign-in.
//    Contacts stays: it lists the organization's members and manages contact groups and teams
//    (internal/server/contact_groups.go), but without Easy Switch's import from other providers.
patch('packages/account/availableApps/apps.ts', 'app switcher lists Drive, Calendar and Docs only', [
    [
        ['({ id }) => getAppForProduct(id) ?? []', "({ id }) => (id === 'Drive' || id === 'Docs' || id === 'Calendar' ? (getAppForProduct(id) ?? []) : [])"],
        // The Docs pin lists them by hand.
        [/(export const unauthenticatedApps: AvailableAppName\[\] = \[)[^\]]*\]/, '$1APPS.PROTONDRIVE, APPS.PROTONCALENDAR, APPS.PROTONDOCS]'],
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

// Sign-in and sign-up pages. Their logo, Terms and Privacy policy links went to Proton's website,
// which brand.mjs points at BRAND_DOMAIN itself, where no such pages exist. The logo goes to the
// app the page signs in to. The legal links go to BRAND_TERMS_URL and BRAND_PRIVACY_URL when the
// build sets them, and are left out otherwise, with the "By continuing, you agree to our terms and
// privacy policy" line on sign-up (a link with an empty address renders nothing, see above).
const termsURL = process.env.BRAND_TERMS_URL || '';
const privacyURL = process.env.BRAND_PRIVACY_URL || '';
patch('applications/account/src/app/public-app/layout/Layout.tsx', 'logo goes to the app, not the website', [
    ["return getStaticURL('/drive');", "return getAppHref('/', APPS.PROTONDRIVE);"],
    ["return getStaticURL('/calendar');", "return getAppHref('/', APPS.PROTONCALENDAR);"],
    ["return getStaticURL('');", "return getAppHref('/', APPS.PROTONDRIVE);"],
]);
patch('packages/shared/lib/helpers/url.ts', 'terms and privacy policy links', [
    [/(export const getPrivacyPolicyURL = \([^)]*\) => \{)[\s\S]*?\n\};/, `$1\n    return ${JSON.stringify(privacyURL)};\n};`],
    [/(export const getTermsURL = \([^)]*\) => \{)[\s\S]*?\n\};/, `$1\n    return ${JSON.stringify(termsURL)};\n};`],
]);
patch('applications/account/src/app/public-app/single-signup-v2/Step1.tsx', 'agree to terms line without legal pages', [
    ['const terms = (', 'const terms = !getLocaleTermsURL(app) || !getPrivacyPolicyURL(app) ? null : ('],
]);
// The join page an invitation links to (an organization's admin or member choosing a password)
// had the same line, cut off after "you agree to our" with no link: left out too until the build
// has a terms page.
patch('applications/account/src/app/public-app/joinMagicLink/JoinMagicLinkContainer.tsx', 'agree to terms line on the join page without legal pages', [
    ['const getTerms = (app: APP_NAMES) => {\n', 'const getTerms = (app: APP_NAMES) => {\n    if (!getLocaleTermsURL(app)) {\n        return null;\n    }\n'],
]);
// The footer's "Terms | Privacy policy | Version 5.999.999": the links that exist, and no build
// number (the vaultdrive build has none of its own).
patch('applications/account/src/app/public-app/layout/LayoutFooter.tsx', 'footer links and version', [
    [
        /<div className="text-center m-0 pt-4 pb-0 sm:pb-4 shrink-0">[\s\S]*?Version \$\{version\}`\}<\/span>\s*<\/div>/,
        `<div className="text-center m-0 pt-4 pb-0 sm:pb-4 shrink-0">
                {[
                    getLocaleTermsURL(app) && (
                        <Href key="terms" className="signup-link link-focus" href={getLocaleTermsURL(app)}>
                            {c('Link').t\`Terms\`}
                        </Href>
                    ),
                    getPrivacyPolicyURL(app) && (
                        <Href key="privacy" className="signup-link link-focus old-link" href={getPrivacyPolicyURL(app)}>
                            {c('Link').t\`Privacy policy\`}
                        </Href>
                    ),
                ]
                    .filter(Boolean)
                    .map((link, i) => (
                        <span key={i} className="block sm:inline">
                            {i > 0 && (
                                <span className="color-border px-2 hidden sm:inline" aria-hidden="true">
                                    |
                                </span>
                            )}
                            {link}
                        </span>
                    ))}
            </div>`,
    ],
]);

// A shared link's page, seen by people without an account: "Sign up" went to Proton's pricing page
// and "Back to Homepage" (link not found) to Proton's Drive page, both on BRAND_DOMAIN's website.
// They go to sign-up and to Drive instead.
patch('applications/drive/src/app/utils/driveUrls.ts', "shared link page's sign-up and homepage buttons", [
    ["export const DRIVE_LANDING_PAGE = getStaticURL('/drive');", "export const DRIVE_LANDING_PAGE = getAppHref('/', APPS.PROTONDRIVE);"],
    [
        "export const DRIVE_PRICING_PAGE = getStaticURL('/drive/pricing?product=drive');",
        "export const DRIVE_PRICING_PAGE = getAppHref('/drive/signup', APPS.PROTONACCOUNT);",
    ],
]);

// "Sign in with QR code" needs a signed-in Proton Mail mobile app to scan the code, and no such
// app works with this server: the entries under "Trouble signing in?" and "Forgot password" and
// the account setting that allows scanning go. The dropdown already skips an empty path.
patch('applications/account/src/app/public-app/helper.ts', 'sign in with QR code', [
    ['signinAnotherDevice: `${prefix}${ACCOUNT_PATHS.SIGN_IN_WITH_ANOTHER_DEVICE}`,', "signinAnotherDevice: '',"],
]);
patch('applications/account/src/app/public-app/sign-in/SigninHelpContainer.tsx', 'sign in with QR code', [
    [/(<Link\s+className="[^"]*"\s+to=\{paths\.signinAnotherDevice\}\s*>[\s\S]*?<\/Link>)/, '{paths.signinAnotherDevice && ($1)}'],
]);
hide('packages/account-recovery/recovery/SignInWithAnotherDeviceSettings.tsx', 'QR code sign-in setting', 'const SignInWithAnotherDeviceSettings = () => {');

// "Forgot username?": the server mails usernames to a recovery email address
// (internal/server/account_forgot_username.go) and sends no text messages, so the Phone tab goes.
patch('applications/account/src/app/public-app/forgotUsername/ForgotUsernameContainer.tsx', 'Phone tab', [
    [/,\s*\{\s*title: c\('Title'\)\.t`Phone`,[\s\S]*?\n\s*\},\n(\s*)\]\}/, '\n$1]}'],
]);

hide('applications/account/src/app/public-app/signup/SignupSupportDropdown.tsx', 'need help on sign-up', 'const SignupSupportDropdown = ({ isDarkBg }: Props) => {');
patch('applications/account/src/app/public-app/sign-in/steps/credentials/fields/TroubleSigningInDropdown.tsx', 'Lumo and help center under trouble signing in', [
    [/\s*<button type="button" onClick=\{\(\) => openTroubleshootWithLumo\(\)\}[\s\S]*?<\/button>\s*<hr className="m-0" \/>/, ''],
    // Signing in with a QR code needs Proton's mobile apps.
    ['paths.signinAnotherDevice && (', 'false && paths.signinAnotherDevice && ('],
]);

// Recovery phone: the server sends text messages only where the operator configured a provider,
// and uses the recovery phone for password reset by text message only (internal/server/
// account_reset_sms.go), never to contact anyone. The server says per account whether that reset
// is offered, in UserSettings.Phone.VDResetAvailable (as for email, below): the "SMS verification"
// item of the recovery settings, and its page's "Allow recovery by phone" switch, show only then.
// The phone field for accounts an organization manages and the "add a recovery phone" item of the
// recovery score go.
patch('packages/account-recovery/recovery/navItems/RecoveryPhone.tsx', 'SMS verification recovery item', [
    [
        '    const { phoneRecovery } = useSelector(selectAccountRecovery);\n\n    return (\n        <SettingsNavItem',
        '    const { phoneRecovery } = useSelector(selectAccountRecovery);\n    // vaultdrive: only where this server can reset this account by text message (web/scripts/minimal.mjs).\n    const [vdUserSettings] = useUserSettings();\n    if (!(vdUserSettings as any)?.Phone?.VDResetAvailable) {\n        return null;\n    }\n\n    return (\n        <SettingsNavItem',
    ],
    ["import { useSelector } from '@proton/redux-shared-store/sharedProvider';\n", "import { useSelector } from '@proton/redux-shared-store/sharedProvider';\nimport { useUserSettings } from '@proton/account/userSettings/hooks';\n"],
]);
patch('packages/settings/src/containers/account/recovery/recoverySubpages/RecoveryPhoneSubpage.tsx', 'allow recovery by phone switch', [
    [
        '                        {!!phoneRecovery.value && (\n                            <div className="fade-in">\n                                <DashboardCardDivider />\n                                <SettingsToggleRow\n                                    id="passwordPhoneResetToggle"',
        '                        {!!phoneRecovery.value && vdResetAvailable && (\n                            <div className="fade-in">\n                                <DashboardCardDivider />\n                                <SettingsToggleRow\n                                    id="passwordPhoneResetToggle"',
    ],
    [
        '    const accountRecovery = useUpdateAccountRecovery();\n',
        '    const accountRecovery = useUpdateAccountRecovery();\n    // vaultdrive: whether this server can reset this account by text message (web/scripts/minimal.mjs).\n    const [vdUserSettings] = useUserSettings();\n    const vdResetAvailable = !!(vdUserSettings as any)?.Phone?.VDResetAvailable;\n',
    ],
    ["import { useHasSentinelRecoveryRules } from '@proton/account/recovery/sentinelHooks';\n", "import { useHasSentinelRecoveryRules } from '@proton/account/recovery/sentinelHooks';\nimport { useUserSettings } from '@proton/account/userSettings/hooks';\n"],
    [
        /\{c\('Info'\)\s*\.t`We can use your recovery phone to send you a verification code to reset your password, and to contact you if we notice suspicious activity\.`\}/,
        "{c('vd:Ledger').t`If you turn on recovery by phone, a code sent by text message to this number can reset your password. The number is used for nothing else.`}",
    ],
    [
        /c\('Info'\)\s*\.t`If disabled, \$\{BRAND_NAME\} will still use your recovery phone to send security notifications\.`/,
        "c('vd:Ledger').t`A reset by text message gets you back into your account, but not your files from before: they stay locked, and can't be opened for now. Your recovery phrase gets you back in and keeps your files.`",
    ],
]);
patch('packages/account-recovery/recovery/NonPrivateRecoveySection.tsx', 'notification phone number', [
    [/\s*<DashboardCardDivider \/>\s*<RecoveryPhone[\s\S]*?\n {12}\/>\n/, '\n'],
]);
patch('packages/account/safetyReview/recoveryState/recoveryState.ts', 'recovery phone in the recovery score', [
    [/(id: 'recoveryPhone',\s*)isAvailable: accountRecoveryData\.isAccountRecoveryAvailable,/, '$1isAvailable: false,'],
]);

// 3. Plans, upgrades and offers.
// The last step of the first-run tour, "Discover all Proton services: Mail, VPN, Calendar, Drive
// and Pass", which Drive and Calendar show.
patch('packages/components/containers/onboarding/useGenericSteps.tsx', 'discover all Proton services step', [
    ['        if (hideDiscoverApps) {', '        if (true || hideDiscoverApps) {'],
]);
// Calendar's own welcome dialog ("Welcome to Proton Calendar", Proton's artwork and generic
// steps): the account's one welcome is Drive's guided first use (web/first-use). Calendar shows no
// dialog and leaves the welcome flag unset, so the first visit to Drive still opens the tour.
patch('applications/calendar/src/app/containers/calendar/MainContainer.tsx', 'Proton Calendar welcome dialog', [
    ['    if (!isDone) {\n        if (!isElectronMail && !drawerView) {', '    if (false && !isDone) {\n        if (!isElectronMail && !drawerView) {'],
]);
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
// Sign-up starts from Proton's paid default (Proton Unlimited for Drive), priced from plans
// cached in the app, until the server's empty plan list arrives: the page first shows a
// checkout in CHF with card and PayPal fields, then drops it. Starting from the free plan
// shows only the account form from the first paint.
patch('applications/account/src/app/public-app/single-signup-v2/SingleSignupContainerV2.tsx', 'paid plan checkout while sign-up loads', [
    [
        '            defaults: signupConfiguration.defaults,\n            plansMap,',
        '            defaults: { ...signupConfiguration.defaults, plan: PLANS.FREE },\n            plansMap,',
    ],
]);
// With no plan cards and no benefits box, the account form sat in the left half of a 57rem
// box next to an invisible right column. Without that column the box is the form's width,
// so the form is centred under the heading.
patch('applications/account/src/app/public-app/single-signup-v2/Step1.tsx', 'sign-up form off centre', [
    [
        "    const boxWidth = { '--max-w-custom': planCards[audience].length === 4 && hasPlanSelector ? '74rem' : '57rem' };",
        "    const boxWidth = {\n        '--max-w-custom':\n            planCards[audience].length === 4 && hasPlanSelector\n                ? '74rem'\n                : hasPlanSelector || showCheckoutStep || selectedPlan.Name === PLANS.PASS_LIFETIME\n                  ? '57rem'\n                  : '33rem',\n    };",
    ],
    [
        "                                return (\n                                    <RightSummary",
        "                                if (!hasBenefits) {\n                                    return null;\n                                }\n\n                                return (\n                                    <RightSummary",
    ],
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
    // '/activity-monitor' stays: it is where organization admins read their audit log
    // (internal/server/org_events.go, docs/admin.md).
];
// Parts of a page, by subsection id.
const hiddenSubsections = [
    'sentinel', // Proton Sentinel, a paid Proton service
    'breaches', // dark web monitoring, a Proton service
    // 'logs' (Session and security logs) stays: the server keeps each user's own sign-in and
    // security log (internal/server/account_logs.go; e2e/tests/org-admin.spec.ts, j2).
    'third-party', // video conferencing integrations (Proton Meet, Zoom)
    'pmme', // Identity and addresses: the short-domain address, a paid Proton Mail address
    'alias-promotion', // Identity and addresses: "Try Proton Pass" for email aliases
    'sign-in-protection', // restricting sign-in to some addresses: PUT core/v4/settings/loginidentifierpolicy is refused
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

// "Allow recovery by email": a server offers password reset by email only when it sends mail and
// the operator left it on, and never to accounts that sign in through single sign-on or that an
// organization manages (internal/server/account_reset_email.go). The server says so per account in
// UserSettings.Email.VDResetAvailable: the switch shows only then, and the page says what the
// address does either way. A reset by email gets the person back in, but not their old files.
patch('packages/settings/src/containers/account/recovery/recoverySubpages/RecoveryEmailSubpage.tsx', 'allow recovery by email switch', [
    [
        '                        {!!emailRecovery.value && (\n                            <div className="fade-in">\n                                <DashboardCardDivider />\n                                <SettingsToggleRow\n                                    id="passwordEmailResetToggle"',
        '                        {!!emailRecovery.value && vdResetAvailable && (\n                            <div className="fade-in">\n                                <DashboardCardDivider />\n                                <SettingsToggleRow\n                                    id="passwordEmailResetToggle"',
    ],
    [
        '    const accountRecovery = useUpdateAccountRecovery();\n',
        '    const accountRecovery = useUpdateAccountRecovery();\n    // vaultdrive: whether this server can reset this account by email (web/scripts/minimal.mjs).\n    const [vdUserSettings] = useUserSettings();\n    const vdResetAvailable = !!(vdUserSettings as any)?.Email?.VDResetAvailable;\n',
    ],
    ["import { useHasSentinelRecoveryRules } from '@proton/account/recovery/sentinelHooks';\n", "import { useHasSentinelRecoveryRules } from '@proton/account/recovery/sentinelHooks';\nimport { useUserSettings } from '@proton/account/userSettings/hooks';\n"],
    [
        /\{c\('Info'\)\s*\.t`We can use your recovery email to send you a verification code to reset your password, and to contact you if we notice suspicious activity\.`\}/,
        "{vdResetAvailable\n                            ? c('vd:Ledger')\n                                  .t`We use your recovery email to contact you about your account. If you turn on recovery by email, it can also get a code to reset your password.`\n                            : c('vd:Ledger')\n                                  .t`We use your recovery email to contact you about your account, for example if we notice suspicious activity. On this account it can't reset your password: keep your recovery phrase for that.`}",
    ],
    [
        // vd:Ledger, where its Arabic is (web/locales/ar_SA.json).
        /c\('Info'\)\s*\.t`If disabled, \$\{BRAND_NAME\} will still use your recovery email to send security notifications\.`/,
        "c('vd:Ledger').t`A reset by email gets you back into your account, but not your files from before: they stay locked, and can't be opened for now. Your recovery phrase gets you back in and keeps your files.`",
    ],
]);
patch('packages/account/safetyReview/recoveryState/recoveryState.ts', 'email recovery in the recovery score', [
    ['isEnabled: accountRecoveryData.emailRecovery.perfect,', 'isEnabled: !!accountRecoveryData.emailRecovery.value && accountRecoveryData.emailRecovery.isVerified,'],
    // The safety review's "Enable email recovery" card isn't offered: where the server can't
    // reset by email it would ask for nothing, and where it can, the Recovery page has the switch.
    [/(id: 'enableRecoveryEmail',\s*recoveryItem: \{\s*\.\.\.recoveryItem,\s*)isAvailable: recoveryItem\.isAvailable && recoveryItem\.data\.hasValue,/, '$1isAvailable: false,'],
]);
patch('packages/account-recovery/recovery/RecoveryScoreBanner/recoveryScoreCopy.ts', 'enable email recovery score item', [
    [/(\.t`Verify recovery email`;\s*\})\s*if \(!item\.data\.hasReset\) \{\s*return c\('Recovery score item'\)\.t`Enable email recovery`;\s*\}/, '$1'],
    ["c('Recovery score item').t`Email recovery enabled`", "c('Recovery score item').t`Recovery email verified`"],
]);
// Delegated access (account/v1/access/*): data recovery contacts are served
// (internal/server/recovery_contacts.go), so Proton's own availability rules apply to them
// (delegatedAccess/available.ts is left as it is). Emergency access, which lets a contact sign in
// as the owner after a wait, is refused by the server: its Recovery subpage and section are hidden
// (8a), and so are its safety review items.
// The safety review's "Verify recovery email" card sends a code through POST core/v4/verify/email
// and Proton's ownership check, which the server doesn't have. A recovery email is verified from
// Recovery > Email instead (the link sent by POST core/v4/verify/send), so the card goes.
// A contact who approves a request for help re-encrypts the owner's token to the owner without
// checking it: a server could hand them any message encrypted to them, and get it back encrypted
// to a key of its choosing. The contact's client checks first that the owner's address key
// signed it, with the context the owner's client signs it with, against the owner's public keys
// it already fetched and verified (key transparency); otherwise it refuses.
patch('packages/account/delegatedAccess/crypto.ts', 'recovery contact checks the owner signed the token', [
    [
        `export const getReEncryptedRecoveryToken = async ({
    armoredMessage,
    decryptionKeys,
    encryptionKeys,
}: {
    armoredMessage: string;
    decryptionKeys: PrivateKeyReference[];
    encryptionKeys: PublicKeyReference[];
}) => {
    const { data, signatures } = await CryptoProxy.decryptMessage({ armoredMessage, decryptionKeys });
`,
        `export const getReEncryptedRecoveryToken = async ({
    armoredMessage,
    decryptionKeys,
    encryptionKeys,
    verificationKeys,
}: {
    armoredMessage: string;
    decryptionKeys: PrivateKeyReference[];
    encryptionKeys: PublicKeyReference[];
    verificationKeys: PublicKeyReference[];
}) => {
    const { data, signatures, verificationStatus } = await CryptoProxy.decryptMessage({
        armoredMessage,
        decryptionKeys,
        verificationKeys,
        signatureContext: { value: DELEGATED_ACCESS_SIGNATURE_CONTEXT.KEY_TOKEN_SIGNATURE_CONTEXT, required: true },
    });
    if (!verificationKeys.length || verificationStatus !== VERIFICATION_STATUS.SIGNED_AND_VALID) {
        const error = new Error(c('Error').t\`Signature verification failed\`);
        error.name = 'SignatureError';
        throw error;
    }
`,
    ],
]);
patch('packages/account/delegatedAccess/incomingActions.ts', 'recovery contact checks the owner signed the token', [
    [
        `            decryptionKeys: addressKeys.map(({ privateKey }) => privateKey),
            encryptionKeys: [primaryAddressKey],
`,
        `            decryptionKeys: addressKeys.map(({ privateKey }) => privateKey),
            encryptionKeys: [primaryAddressKey],
            verificationKeys: encryptionKeys,
`,
    ],
]);
patch('packages/account/safetyReview/recoveryState/recoveryState.ts', 'verify recovery email card in the safety review', [
    [/(id: 'verifyRecoveryEmail',\s*recoveryItem: \{\s*\.\.\.recoveryItem,\s*)isAvailable: recoveryItem\.isAvailable && recoveryItem\.data\.hasValue,/, '$1isAvailable: false,'],
]);
// 4a. Encryption and keys: a user key that can't be decrypted (after a password reset) is kept,
//    so it can be reactivated later with a recovery phrase or file; the server has no route to
//    delete one, so the key table doesn't offer it.
patch('packages/settings/src/containers/keys/shared/getPermissions.ts', 'no Delete on user keys', [
    ['            if (isUserKey) {\n                return !isDecrypted;\n            }', '            if (isUserKey) {\n                return false;\n            }'],
]);
// 4b. Identity and addresses > My addresses: no "Get more addresses" upsell (it opens a Mail plan
//    offer), a description that fits this server, and no Edit on an address: renaming one needs a
//    route the server lacks, and the display name is edited just above, under Display name and
//    signature.
patch('packages/settings/src/containers/addresses/MyAddresses.tsx', 'Get more addresses upsell', [
    ['        !user.hasPaidMail && !showClaimProtonAddressButton && (', '        false && !user.hasPaidMail && !showClaimProtonAddressButton && ('],
]);
patch('packages/settings/src/containers/addresses/AddressesSection.tsx', 'Mail description and help link', [
    [
        "{c('Info')\n                        .t`Use multiple email addresses with ${MAIL_APP_NAME}. Add a new ${BRAND_NAME} address or connect another email account to manage everything from one inbox.`}{' '}\n                    <Href href={getKnowledgeBaseUrl('/addresses-and-aliases')}>{c('Link').t`Learn more`}</Href>",
        "{c('Info').t`The addresses on your account. People share files, folders and calendars with you at these addresses.`}",
    ],
    ["import { Href } from '@proton/atoms/Href/Href';\nimport { BRAND_NAME, MAIL_APP_NAME } from '@proton/shared/lib/constants';\nimport { getKnowledgeBaseUrl } from '@proton/shared/lib/helpers/url';\n", ''],
]);
patch('packages/mail-settings/addresses/helper.ts', 'no Edit on an address', [
    ['    const canEditInternalAddress = Type !== ADDRESS_TYPE.TYPE_EXTERNAL;', '    const canEditInternalAddress = false;'],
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

// 5a. Delete account. The server deletes an account whose organization is its own and refuses one
//     that shares an organization, naming who can remove it (account_delete.go). The check runs
//     when the button is pressed, so a member reads that answer before typing a reason and a
//     password. The server keeps no reason or feedback and has no support team, so the feedback
//     box, the "too expensive" reason and the support ticket link go.
patch('packages/components/containers/account/DeleteSection.tsx', 'delete account pre-check', [
    [
        "import { useConfig } from '@proton/app-context/useConfig';",
        "import { useApi } from '@proton/app-context/useApi';\nimport { useConfig } from '@proton/app-context/useConfig';\nimport { canDelete } from '@proton/shared/lib/api/user';",
    ],
    ['    const { APP_NAME } = useConfig();', '    const { APP_NAME } = useConfig();\n    const api = useApi();'],
    [
        /(setVisionaryLossModal\(true\);\s*return;\s*\}\s*)setDeleteAccountModalOpen\(true\);(\s*\}\}\s*>)/,
        '$1api(canDelete())\n                                .then(() => setDeleteAccountModalOpen(true))\n                                .catch(() => {});$2',
    ],
]);
patch('packages/components/containers/account/DeleteAccountModal.tsx', 'deletion feedback and support link', [
    [/\n\s*isAdmin && <Option title=\{c\('Option'\)\.t`It's too expensive`\} value=\{TOO_EXPENSIVE\} key=\{TOO_EXPENSIVE\} \/>,/, ''],
    [
        'const includeFeedback = !reasonsWhichIgnoreFeedback.includes(model.reason as ACCOUNT_DELETION_REASONS);',
        'const includeFeedback = false && !reasonsWhichIgnoreFeedback.includes(model.reason as ACCOUNT_DELETION_REASONS);',
    ],
    [/\n\s*<p className="text-sm color-weak mt-0">\s*\{\s*\/\/ translator: Full sentence: "This message won't reach the support team[\s\S]*?<\/p>/, ''],
]);

// 6. Calendar: the Calendar app (applications/calendar) and the calendar parts of the settings
//    (packages/calendar-settings, packages/settings/src/containers/calendar, which the Account app
//    renders). Proton's other products, plans, offers, app promotions, Zoom, Proton Meet and the
//    booking pages are taken out; features that only Proton's plans gate (more than 3 calendars,
//    event colors, sharing a calendar) are turned on, since the server has no plans.
//
//    What the server must do for the features left on, and switches for the ones it may not have:
//    - more calendars: the client now allows MAX_CALENDARS_PAID (25) for everyone; the server's
//      own limit (plan.go MaxCalendars = 100) must not be lower.
//    - event colors: the server must store and return the Color of an event (and accept it on
//      import) instead of dropping it for accounts without "paid Mail".
//    - sharing with members (calendarFeatures.sharing): /calendar/v1/{id}/members and
//      /invitations, and the share invitation flow. The settings subpage of a calendar loads both
//      lists for every owned calendar, so they must at least answer with empty lists.
//    - share links (calendarFeatures.shareLinks): /calendar/v1/{id}/urls and a public ICS feed.
//    - public holidays (calendarFeatures.holidays): /calendar/v1/directory?Type=2 and joining
//      a country's holidays calendar (the server computes the holidays).
//    - calendars from a URL (calendarFeatures.subscriptions): the server fetches and syncs an
//      outside ICS feed.
const calendarFeatures = { sharing: true, shareLinks: true, holidays: true, subscriptions: true };

// 6a. Offers, plans and promotions around the app, the referral drawer app and Easy Switch.
patch('applications/calendar/src/app/containers/calendar/CalendarContainerView.tsx', 'offers, app banner, referral and Easy Switch', [
    ['<SmartBanner app={APPS.PROTONCALENDAR} />', '{/* minimal: no app store banner */}'],
    ['<OfferTopBanner />', '{/* minimal: no offers */}'],
    ['upsellButton={offerNavbarItem ?? (!isBookingActive && <TopNavbarUpsell app={APPS.PROTONCALENDAR} />)}', 'upsellButton={null}'],
    ['<ReferralAppButton aria-expanded={isAppInView(DRAWER_NATIVE_APPS.REFERRAL, appInView)} />,', '/* minimal: no referral drawer app */'],
    ['importDropdown={<ContactsTabImportDropdown />}', 'importDropdown={null}'],
]);
// Trial ended, cancellation reminder, light labelling, NPS survey and offers. An empty list still
// tells the app that no startup modal is open (it waits for that before its own prompts).
patch('applications/calendar/src/app/containers/calendar/CalendarStartupModals.tsx', 'startup modals: offers, trials and NPS survey', [
    ['return [trialEndedModal, reminderModal, lightLabellingFeatureModal, netPromoterScoreModal, offerModal];', 'return [];'],
]);
patch('applications/calendar/src/app/components/drawer/CalendarQuickSettings.tsx', 'download the apps in quick settings', [
    ['<DrawerDownloadApps />', '{/* minimal: no app downloads */}'],
]);
patch('packages/settings/src/containers/calendar/routes.ts', 'Get the apps and Zoom integration settings', [
    ['available: !isElectronMail,', 'available: false,'],
    ['(isZoomIntegrationEnabled || isProtonMeetIntegrationEnabled) && canDisableIntegrations,', 'false,'],
]);
patch('packages/settings/src/containers/calendar/CalendarImportSection.tsx', 'import from Google (Easy Switch)', [
    ['{!isImporterInMaintenance && (', '{false && !isImporterInMaintenance && ('],
]);

// 6b. Video conferencing: Zoom needs Proton's OAuth app and Proton Meet is Proton's service. The
//     whole row of the event form goes (its hooks fetch the Zoom token and Meet links); a meeting
//     link already in an event is still shown in the event's details.
patch('applications/calendar/src/app/components/eventModal/EventForm.tsx', 'Zoom and Meet row in the event form', [
    [/\{canEditSharedEventData && \((\s*)<RowVideoConference/, '{false && canEditSharedEventData && ($1<RowVideoConference'],
]);
patch('packages/calendar-video-conferencing/zoomIntegration/VideoConferenceToggle.tsx', 'Zoom setting', [
    ['const isZoomEnabled = !isZoomIntegrationDisabled;', 'const isZoomEnabled = false && !isZoomIntegrationDisabled;'],
]);
patch('packages/calendar-video-conferencing/protonMeetIntegration/useProtonMeetIntegration.ts', 'Proton Meet links in events', [
    ["const isMeetVideoConferenceEnabled = useFlag('NewScheduleOption');", "const isMeetVideoConferenceEnabled = useFlag('NewScheduleOption') && false;"],
]);
patch('packages/calendar-settings/settings/useIsMeetVideoConferenceEnabled.ts', 'auto-add Meet links setting', [
    ['return isNewScheduleOptionEnabled && hasMeetProductAccess;', 'return false && isNewScheduleOptionEnabled && hasMeetProductAccess;'],
]);
patch('applications/calendar/src/app/hooks/useProtonMeetSpotlight.tsx', 'try Proton Meet spotlight', [
    ['const spotlightEnabled = showProtonMeetSpotlight && meetSpotlightType;', 'const spotlightEnabled = false && showProtonMeetSpotlight && meetSpotlightType;'],
]);
// The Account app's settings router: the calendar "Integrations" and the organization's video
// conferencing pages follow these two.
patch('applications/account/src/app/private-app/MainContainer.tsx', 'Zoom and Meet integration settings', [
    ["const isZoomIntegrationDisabled = useFlag('ZoomIntegrationDisabled');", "const isZoomIntegrationDisabled = useFlag('ZoomIntegrationDisabled') || true;"],
    ["const isProtonMeetIntegrationEnabled = useFlag('NewScheduleOption');", "const isProtonMeetIntegrationEnabled = useFlag('NewScheduleOption') && false;"],
]);

// 6c. Booking pages: a paid Proton feature (Mail or Meet plans) with public pages served by
//     Proton. Every unleash toggle is off on this server, so the "Disabled" kill switches are
//     off too and the feature would show without this.
patch('applications/calendar/src/app/containers/bookings/useBookingsAvailability.tsx', 'booking pages', [
    ['return !calendarBookingsDisabled;', 'return false && !calendarBookingsDisabled;'],
]);
patch('packages/calendar/bookings/store/internalBookingSlice.ts', 'no booking pages request', [
    ["if (extraArgument.unleashClient?.isEnabled('CalendarBookingsDisabled')) {", "if (true || extraArgument.unleashClient?.isEnabled('CalendarBookingsDisabled')) {"],
]);
patch('packages/calendar/bookings/store/internalBookingActions.ts', 'no booking page creation', [
    ["if (thunkExtra.extra.unleashClient.isEnabled('CalendarBookingsDisabled')) {", "if (true || thunkExtra.extra.unleashClient.isEnabled('CalendarBookingsDisabled')) {"],
]);
patch('applications/calendar/src/app/bookings/components/BookingPage/BookingPage.tsx', 'public booking pages', [
    ['if (calendarExternalBookingsDisabled) {', 'if (true || calendarExternalBookingsDisabled) {'],
]);

// 6d. Paid-plan gates turned on. Free Proton accounts get 3 calendars and the upgrade prompts
//     ("upgrade to a Mail paid plan"); here everyone gets the paid limit, and the prompts that
//     remain when it's reached say "remove an existing one" and link to the calendar settings.
patch('packages/calendar/calendarLimits.ts', 'calendar limit without plans', [
    ['const maxPersonalCalendars = isFreeUser ? MAX_CALENDARS_FREE : MAX_CALENDARS_PAID;', 'const maxPersonalCalendars = MAX_CALENDARS_PAID;'],
    ['const maxCalendars = isFreeUser ? MAX_CALENDARS_FREE : MAX_CALENDARS_PAID;', 'const maxCalendars = MAX_CALENDARS_PAID;'],
    ['const addNewCalendarText = isFreeUser', 'const addNewCalendarText = false && isFreeUser'],
]);
patch('packages/calendar-settings/CalendarLimitReachedModal.tsx', 'upgrade button when the limit is reached', [
    ['const submitButtonPath = isFreeUser ? upgradeLink', 'const submitButtonPath = false && isFreeUser ? upgradeLink'],
    ['const submitButtonText = isFreeUser ?', 'const submitButtonText = false && isFreeUser ?'],
]);
patch('packages/calendar-settings/settings/MyCalendarsSection.tsx', 'upgrade card when the limit is reached', [
    ['const isCalendarsLimitReachedNode = isFreeUser ? (', 'const isCalendarsLimitReachedNode = false && isFreeUser ? ('],
]);
patch('packages/calendar-settings/settings/OtherCalendarsSection.tsx', 'upgrade card when the limit is reached', [
    ['const isCalendarsLimitReachedNode = isFreeUser ? (', 'const isCalendarsLimitReachedNode = false && isFreeUser ? ('],
]);

// Event colors: free accounts see the calendar's color and an upsell when they pick one.
patch('applications/calendar/src/app/components/eventModal/inputs/EventColorSelect.tsx', 'event colors without plans', [
    ['const eventColorToShow = user.hasPaidMail ? model.color : undefined;', 'const eventColorToShow = true || user.hasPaidMail ? model.color : undefined;'],
    ['if (user.hasPaidMail) {', 'if (true || user.hasPaidMail) {'],
]);
patch('applications/calendar/src/app/components/events/getEventInformation.ts', 'event colors without plans', [
    ['const eventColor = hasPaidMail ? tmpData', 'const eventColor = true || hasPaidMail ? tmpData'],
]);
patch('applications/calendar/src/app/containers/calendar/search/CalendarSearchViewDayEvents.tsx', 'event colors without plans', [
    ['return hasPaidMail && eventColor ? eventColor', 'return (true || hasPaidMail) && eventColor ? eventColor'],
]);
patch('applications/calendar/src/app/containers/calendar/InteractiveCalendarView.tsx', 'event colors kept on duplicate', [
    ['shouldDropColor: isDuplication && !hasPaidMail,', 'shouldDropColor: false && isDuplication && !hasPaidMail,'],
]);
patch('packages/calendar-settings/importModal/ImportModal.tsx', 'event colors kept on import', [
    ['canImportEventColor: hasPaidMail,', 'canImportEventColor: true || hasPaidMail,'],
]);

// Sharing a calendar with other users of the server (and the "Upgrade to share" card).
if (calendarFeatures.sharing) {
    patch('applications/calendar/src/app/containers/calendar/CalendarSidebarListItem.tsx', 'share a calendar without plans', [
        ['{isPersonalCalendar && isOwnedCalendar && user.hasPaidMail && (', '{isPersonalCalendar && isOwnedCalendar && (true || user.hasPaidMail) && ('],
    ]);
    patch('packages/calendar-settings/settings/CalendarShareSection.tsx', 'share a calendar without plans', [
        ['const { hasPaidMail } = user;', 'const hasPaidMail = true;'],
    ]);
} else {
    patch('packages/calendar-settings/settings/CalendarSubpage.tsx', 'calendar sharing', [
        ['{isOwner && isPersonalCalendar && addresses && (', '{false && isOwner && isPersonalCalendar && addresses && ('],
    ]);
}
if (calendarFeatures.shareLinks) {
    // The feed is served by this server (calendar_links.go), under the /api of whichever app
    // shows the link (Calendar, or the Account app's calendar settings), not calendar.proton.me.
    patch('packages/calendar/sharing/shareUrl/shareUrl.ts', 'share links point at this server', [
        [
            'const baseURL = `https://calendar.proton.me/api/calendar/v1/url/${urlID}/calendar.ics`;',
            'const baseURL = `${window.location.origin}/api/calendar/v1/url/${urlID}/calendar.ics`;',
        ],
    ]);
} else {
    patch('packages/calendar-settings/settings/CalendarShareSection.tsx', 'share links', [
        ['<CalendarShareUrlSection calendar={calendar} />', '{/* minimal: no share links */}'],
    ]);
}

// 6e. Calendars from outside the server.
if (!calendarFeatures.holidays) {
    patch('applications/calendar/src/app/containers/calendar/sidebar/MyCalendars.tsx', 'public holidays', [
        [/<DropdownMenuButton\s+className="text-left"\s+onClick=\{handleAddHolidaysCalendar\}\s*>[\s\S]*?<\/DropdownMenuButton>/, ''],
    ]);
    patch('packages/calendar-settings/settings/OtherCalendarsSection.tsx', 'public holidays', [
        [/<Button\s+color="norm"\s+data-testid="calendar-setting-page:add-holidays-calendar"[\s\S]*?<\/Button>/, ''],
    ]);
    patch('applications/calendar/src/app/containers/setup/CalendarSetupContainer.tsx', 'no holidays calendar on first start', [
        ['if (hasHolidaysCalendarToGenerate) {', 'if (false && hasHolidaysCalendarToGenerate) {'],
    ]);
}
if (!calendarFeatures.subscriptions) {
    patch('applications/calendar/src/app/containers/calendar/sidebar/MyCalendars.tsx', 'calendars from a URL', [
        [/<DropdownMenuButton\s+className="text-left"\s+onClick=\{handleCreateSubscribedCalendar\}\s*>[\s\S]*?<\/DropdownMenuButton>/, ''],
    ]);
    patch('packages/calendar-settings/settings/OtherCalendarsSection.tsx', 'calendars from a URL', [
        [/<Button\s+color="norm"\s+data-testid="calendar-setting-page:add-calendar"[\s\S]*?<\/Button>/, ''],
    ]);
}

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
// 7. Coherence: pages and links Proton built for its other products, or for proton.me, that lead
//    nowhere on a vaultdrive server.
// 7a. Sign-up: the Mail, Calendar and Docs sign-ups sell "vaultdrive Mail" and ask for a
//    username@<domain> address; every sign-up is Drive's. Drive's keeps signing up with a username
//    (no mailbox comes with it), under a plainer label.
patch('applications/account/src/app/public-app/PublicAppMainRoutes.tsx', 'every sign-up is Drive\'s', [
    [
        /(\n(\s*)<Route\s+path=\{\[\s*ACCOUNT_PATHS\.SIGNUP,)/,
        (m, all, indent) =>
            // A full page load: the app picks the sign-up's product from the first address it opens.
            `\n${indent}<Route\n${indent}    exact\n${indent}    path={[ACCOUNT_PATHS.SIGNUP, ACCOUNT_PATHS.MAIL_SIGNUP, ACCOUNT_PATHS.MAIL_SIGNUP_B2B, ACCOUNT_PATHS.CALENDAR_SIGNUP, ACCOUNT_PATHS.CALENDAR_SIGNUP_B2B, ACCOUNT_PATHS.DOCS_SIGNUP]}\n${indent}    render={() => {\n${indent}        window.location.replace(window.location.pathname.replace(/(\\/(mail|calendar|docs))?\\/signup(\\/business)?\\/?$/, '/drive/signup') + window.location.search + window.location.hash);\n${indent}        return null;\n${indent}    }}\n${indent}/>${all}`,
    ],
]);
patch('applications/account/src/app/public-app/helper.ts', 'sign-up links go to Drive\'s sign-up', [
    ['return { path: ACCOUNT_PATHS.MAIL_SIGNUP, params };', 'return { path: ACCOUNT_PATHS.DRIVE_SIGNUP, params };'],
    ['return { path: ACCOUNT_PATHS.CALENDAR_SIGNUP, params };', 'return { path: ACCOUNT_PATHS.DRIVE_SIGNUP, params };'],
    ['return { path: ACCOUNT_PATHS.DOCS_SIGNUP, params };', 'return { path: ACCOUNT_PATHS.DRIVE_SIGNUP, params };'],
]);
patch('applications/account/src/app/public-app/single-signup-v2/AccountStepDetails.tsx', 'username sign-up is not a "new encrypted email address"', [
    ["c('Action').t`Get a new encrypted email address`", "c('vd:Signup').t`Sign up with a username instead`"],
    // Its hint promised Mail and "all services" with an address.
    [/\s*<Info\s+buttonTabIndex=\{-1\}\s+className="ml-2"[\s\S]*?\/>/, ''],
]);
// 7b. Sign in with QR code needs Proton's mobile apps ("open the vaultdrive Mail app"). Its links
//    are gone already (the "sign in with QR code" patches above); its page goes to sign-in.
patch('applications/account/src/app/public-app/PublicAppMainRoutes.tsx', 'QR sign-in page goes to sign-in', [
    ['<SignInWithAnotherDeviceContainer />', '<Redirect to={ACCOUNT_PATHS.LOGIN} />'],
]);
// 7c. Footers: "Version 5.999.999" is the build tool's placeholder, and Terms and Privacy policy
//    point at <domain>/legal/..., pages a vaultdrive server doesn't have.
patch('applications/account/src/app/public-app/layout/LayoutFooter.tsx', 'no Terms, Privacy or version in the footer', [
    [/\n(\s*)<div className="text-center m-0 pt-4 pb-0 sm:pb-4 shrink-0">[\s\S]*?\n\1<\/div>/, ''],
]);
patch('applications/account/src/app/public-app/layout/Layout.tsx', 'no version on phones', [
    [/<p\s+data-testid="layout-footer:version-text"[\s\S]*?<\/p>/, ''],
]);
hide('packages/components/components/version/AppVersion.tsx', 'no version in the sidebars', /const AppVersion = \([^)]*\) => \{/);
// 7d. The logo on the sign-in pages linked to <domain>/<app>, Proton's product pages; it is a plain logo.
patch('applications/account/src/app/public-app/layout/Layout.tsx', 'logo is not a link', [
    [/\{hasDecoration \? \(\s*<Href/, (m) => m.replace('hasDecoration', 'false')],
]);
// 7e. Proton's app switcher does not list Docs. (vaultdrive's own switcher, which replaces it in
//    every app, does: web/scripts/app-switcher.mjs.)
patch('packages/components/containers/app/AppsDropdown.tsx', 'Docs not in the app switcher', [
    [
        ['        const isNgc = useIsNgc();\n', '        const isNgc = useIsNgc();\n        availableApps = availableApps.filter((name) => name !== APPS.PROTONDOCS);\n'],
        // The Docs pin has no useIsNgc.
        ['        const { APP_NAME } = useConfig();\n\n        if (availableApps.length <= 1) {', '        const { APP_NAME } = useConfig();\n        availableApps = availableApps.filter((name) => name !== APPS.PROTONDOCS);\n\n        if (availableApps.length <= 1) {'],
    ],
]);

// 7f. The email code at sign-up goes to the address typed on the form: the verification step shows
//    that address, read-only, instead of asking for one again. (The server checks it too: a code
//    only verifies the address it was sent to, internal/server/email_verify.go.)
patch('applications/account/src/app/public-app/signup/signupActions/handleCreateUser.ts', 'remember the address being signed up', [
    ['                            Email: signupType !== SignupType.BringYourOwnEmail ? email : undefined,', '                            Email: signupType !== SignupType.BringYourOwnEmail ? ((globalThis as any).vdSignupEmail = email) : undefined,'],
]);
patch('packages/components/containers/api/humanVerification/EmailMethodForm.tsx', 'sign-up code goes to the address on the form', [
    ['    const [email, setEmail] = useState(defaultEmail);', '    const signupEmail: string = (globalThis as any).vdSignupEmail || \'\';\n    const [email, setEmail] = useState(signupEmail || defaultEmail);'],
    ['                disableChange={loading}\n                autoFocus', '                disableChange={loading}\n                readOnly={!!signupEmail}\n                autoFocus={!signupEmail}'],
]);

// 8. Business-only: what is left of Proton's consumer products, plans and add-ons, for an
//    organization's own server (companies and governments). Everything here is either a page or
//    control for a product the server doesn't serve, a purchase, or Proton-consumer wording.
//    New wording has its Arabic in web/locales/ar_SA.json.
// 8a. Settings pages. Access control switches Mail, VPN, Pass, Lumo, Wallet and Meet on and off for
//    members: the server serves none of those but Calendar, and stores the switches without
//    enforcing them (internal/server/org_organizations.go), so the page would promise a control
//    that does nothing. Mail's own pages (apps, composing, privacy, folders, filters, auto-reply,
//    IMAP, export) go too; its Encryption and keys and Identity and addresses pages stay
//    (web/scripts/account-settings.mjs). Mail's Domain names page is left to its own rule: it shares
//    its path with the organization's.
//    Parts of pages: the data-collection switches (the server keeps no telemetry, so they do
//    nothing), the catch-all address (a Mail feature).
//    Recovery pages: emergency access (the server refuses that type of delegated access,
//    internal/server/recovery_contacts.go; data recovery contacts stay), and QR code sign-in
//    (section 2: no app can scan the code).
// Since Proton's Dec 2026 Security page (packages/settings/src/containers/account/routes.ts),
// Proton Sentinel, Dark Web Monitoring and Restrict sign-in are subpages ("subroutes") of its
// cards, not subsections, so section 4's ids no longer reach them: hide them here by subroute id.
// With both of its subpages gone, the "Threat protection" card goes too (getIsSubrouteGroupAvailable).
// e2e/tests/account-settings.spec.ts fails if they show again.
const hiddenSecuritySubroutes = [
    'sentinel', // Proton Sentinel, a paid Proton service
    'breaches', // Dark Web Monitoring, a Proton service
    'sign-in-restriction', // PUT core/v4/settings/loginidentifierpolicy is refused
];
patch('packages/components/containers/layout/helper.ts', 'business-only settings pages', [
    [
        'const minimalHiddenSections = new Set(',
        `const minimalHiddenSections = new Set(${JSON.stringify(['/access-control', '/get-the-apps', '/general', '/email-privacy', '/folders-labels', '/filters', '/auto-reply', '/imap-smtp', '/backup-export'])}.concat(`,
    ],
    [/(const minimalHiddenSections = new Set\(\[[^\]]*\]\.concat\(\[[^\]]*\])\)/, '$1))'],
    [
        'const minimalHiddenSubsections = new Set(',
        `const minimalHiddenSubsections = new Set(${JSON.stringify(['data-collection', 'catch-all', 'emergency-access', 'pgp-settings'])}.concat(`,
    ],
    [/(const minimalHiddenSubsections = new Set\(\[[^\]]*\]\.concat\(\[[^\]]*\])\)/, '$1))'],
    [
        'export const getIsSubrouteAvailable = (subroute: SubrouteConfig) => {',
        `const minimalHiddenSubroutes = new Set(${JSON.stringify(['emergency-contacts', 'qr-code', ...hiddenSecuritySubroutes])});\n\nexport const getIsSubrouteAvailable = (subroute: SubrouteConfig) => {\n    if (minimalHiddenSubroutes.has(subroute.id)) {\n        return false;\n    }`,
    ],
]);
// 8b. Mail's two kept pages live under the Mail app's settings: their sidebar said "Mail" with an
//    "Inbox" button. They read "Addresses and keys", and the button and logo go back to Drive. The
//    Mail-only signature editor and "Sent with Proton Mail" footer leave Identity and addresses;
//    the display name stays (it is what shared items show as the sender).
patch('packages/settings/src/containers/mail/routes.tsx', 'Mail settings group title', [
    ['header: MAIL_APP_NAME,', "header: c('Title').t`Addresses and keys`,"],
]);
patch('packages/settings/src/AccountSidebar.tsx', 'back button from Mail settings goes to Drive', [
    ["[APPS.PROTONMAIL]: c('Navigation').t`Inbox`,", "[APPS.PROTONMAIL]: c('Navigation').t`Drive`,"],
    ["[APPS.PROTONMAIL]: c('Navigation').t`Back to inbox`,", "[APPS.PROTONMAIL]: c('Navigation').t`Back to files`,"],
    ['                                toApp={app}\n', '                                toApp={app === APPS.PROTONMAIL ? APPS.PROTONDRIVE : app}\n'],
]);
patch('applications/account/src/app/private-app/MainContainer.tsx', 'settings logo from Mail settings is Drive\'s', [
    ['const toApp = isLocal ? APPS.PROTONACCOUNT : app;', 'const toApp = isLocal ? APPS.PROTONACCOUNT : app === APPS.PROTONMAIL ? APPS.PROTONDRIVE : app;'],
    ['return <Logo appName={app} />;', 'return <Logo appName={app === APPS.PROTONMAIL ? APPS.PROTONDRIVE : app} />;'],
]);
patch('packages/mail-settings/addresses/IdentitySection.tsx', 'Proton Mail footer', [
    ['{showPMSignatureSection && <PMSignatureSection />}', '{/* minimal: no Mail footer */}'],
]);
patch('packages/mail-settings/addresses/EditAddressesSection.tsx', 'Mail signature editor', [
    ['            <DashboardCardDivider />\n\n            <div className="flex flex-column flex-nowrap gap-3">\n                <div className="flex flex-column gap-1">', '            <div className="flex flex-column flex-nowrap gap-3 mt-4">\n                <div className="hidden">'],
    ['<div ref={editorWrapperRef} tabIndex={-1}>', '<div ref={editorWrapperRef} tabIndex={-1} className="hidden">'],
]);
// 8c. Organization admin. Proton's B2B add-ons (the writing assistant and Lumo seats) leave the
//    add, invite and edit user dialogs; "Get more licenses" opened Proton's checkout (seats come from
//    the server's operator); the upgrade diamond in the settings sidebar (on Activity monitor) goes.
//    Proton's consumer names for the organization pages give way to plain ones.
for (const file of ['SubUserCreateModal.tsx', 'SubUserEditModal.tsx', 'UserInviteOrEditModal.tsx']) {
    patch(`packages/settings/src/containers/members/${file}`, 'writing assistant and Lumo seats', [
        ['{allowAIAssistantConfiguration && (', '{false && allowAIAssistantConfiguration && ('],
        ['{allowLumoConfiguration && (', '{false && allowLumoConfiguration && ('],
    ]);
}
hide('packages/settings/src/containers/members/UsersAndAddressesSection/UserAndAddressesSectionIntro.tsx', 'Get more licenses', 'const MoreLicenseButton = () => {');
patch('packages/settings/src/containers/SidebarListWrapper.tsx', 'upgrade badges in the settings sidebar', [
    ['upgradeRequired={section.upgradeRequired}', 'upgradeRequired={false}'],
]);
patch('packages/settings/src/containers/organization/routes.ts', 'organization page names', [
    [": c('Title').t`Multi-user support`;", ": c('Title').t`Organization profile`;"],
    ["c('Title').t`Activate multi-user support`", "c('Title').t`Set up your organization`"],
    ['c(\'Title\').t`${BRAND_NAME} Account password rules`', "c('Title').t`Password rules`"],
]);
patch('packages/organization/OrganizationPasswordSection.tsx', 'organization key is not about email', [
    [
        "c('Info')\n                                .t`Your organization's emails are protected with end-to-end encryption using the organization key. This fingerprint can be used to verify that all administrators in your account have the same key.`",
        "c('Info')\n                                .t`The organization key lets administrators manage the keys of the users whose accounts the organization manages. This fingerprint can be used to verify that all administrators in your organization have the same key.`",
    ],
    ["c('Info').t`Multi-user support not enabled.`", "c('Info').t`The organization is not set up yet.`"],
]);
// 8d. Recovery. The recovery files were named after Proton (proton-recovery-phrase.pdf,
//    proton_recovery.asc), and the recovery copy promised to keep "emails" and "passwords" (Mail and
//    Pass) where this server keeps files, contacts and calendars.
patch('packages/shared/lib/constants.ts', 'recovery file names', [
    ["export const RECOVERY_KIT_FILE_NAME = 'proton-recovery-phrase.pdf';", "export const RECOVERY_KIT_FILE_NAME = 'recovery-phrase.pdf';"],
    ['export const RECOVERY_FILE_FILE_NAME = `proton_recovery${KEY_FILE_EXTENSION}`;', 'export const RECOVERY_FILE_FILE_NAME = `recovery-file${KEY_FILE_EXTENSION}`;'],
]);
for (const file of [
    'packages/safety-review/components/actions/recoveryFile/DownloadRecoveryFile.tsx',
    'packages/safety-review/components/actions/deviceRecovery/EnableDeviceRecovery.tsx',
    'packages/settings/src/containers/account/recovery/recoverySubpages/RecoveryFileSubpage.tsx',
    'packages/settings/src/containers/account/recovery/recoverySubpages/DeviceBasedRecoverySubpage.tsx',
]) {
    patch(file, 'recovery copy without emails and passwords', [
        ['emails, contacts, files, passwords, and any other encrypted data', 'files, contacts, calendars, and any other encrypted data'],
    ]);
}
patch('packages/account-recovery/recovery/RecoveryScoreBanner/recoveryScoreState.ts', 'recovery score copy without emails and passwords', [
    ['your emails, files, and passwords', 'your files, contacts, and calendars'],
]);
// 8e. Drive: the top bar's Upgrade button and Proton's business-plan pill; startup dialogs other
//    than the welcome (trial ended, cancellation reminder, custom logo upsell, satisfaction survey,
//    offers); the upgrade links when storage is full; and the Computers page's download buttons,
//    which fetched Proton's desktop apps from proton.me (they cannot sign in to this server).
patch('applications/drive/src/app/legacy/components/layout/header/DriveHeaderPrivate.tsx', 'Upgrade and business plan buttons', [
    ['upsellButton={offerNavbarItem ?? suggestBusinessButton ?? <TopNavbarUpsell app={APPS.PROTONDRIVE} />}', 'upsellButton={null}'],
]);
patch('applications/drive/src/app/legacy/components/modals/DriveStartupModals.tsx', 'startup dialogs other than the welcome', [
    [/return \[\s*trialEndedModal,\s*welcomeModal,[^\]]*\];/, 'return [welcomeModal];'],
]);
patch('packages/components/containers/topBanners/StorageTopBanner/StorageUpgradeCta.tsx', 'upgrade link when storage is full', [
    ['return canUpdateBilling ? (', 'return false && canUpdateBilling ? ('],
]);
patch('applications/drive/src/app/sections/transferManager/connectedComponents/TransferManagerBanner.tsx', 'add storage when storage is full', [
    ["description: c('Info').t`Upgrade to get more storage space`,", "description: c('Info').t`Free up space, or ask your administrator for more.`,"],
    [/button: \(\s*<Button\s+className="flex-shrink-0"[\s\S]*?\{c\('Action'\)\.t`Add storage`\}\s*<\/Button>\s*\),/, 'button: null,'],
]);
patch('applications/drive/src/app/legacy/components/sections/Devices/EmptyDevices.tsx', 'desktop app downloads', [
    ['const { isLoading, downloads } = useDesktopDownloads();', "const { isLoading, downloads }: Pick<ReturnType<typeof useDesktopDownloads>, 'isLoading' | 'downloads'> = { isLoading: true, downloads: [] };"],
    ["c('Info').t`Want to sync files faster?`", "c('Info').t`No computers yet`"],
    ["c('Info').t`Get the desktop app to sync files from your computer.`", "c('Info').t`Computers that sync their folders appear here.`"],
]);
// 8f. Shared-link pages: no "Sign up" (or "Get secure storage for $X") for visitors, and no
//    "Free 5GB encrypted storage" promise in the sign-in dialog behind "Save for later".
hide('applications/drive/src/app/sections/publicPage/CreateAccountButton.tsx', 'sign up on shared-link pages', 'export const CreateAccountButton = ({ isMobile = false }: CreateAccountButtonProps) => {');
patch('applications/drive/src/app/legacy/components/modals/SignupFlowModal/SignupFlowModal.tsx', 'free storage promise', [
    [/<span className="flex items-center gap-1">\s*<IcGift className="color-primary" \/>\s*\{c\('Info'\)\.t`Free 5GB encrypted storage to get started`\}\s*<\/span>/, ''],
]);

// 8g. Second sweep.
//    Shared links: "Scan & Download" ran Proton's malware scan, which the server answers "safe"
//    without scanning; the plain Download stays.
patch('applications/drive/src/app/sections/publicPage/actions/actionsItemsChecker.ts', 'scan and download (no scanner)', [
    ['canScanMalware: !scanDisabled,', 'canScanMalware: false,'],
]);
patch('applications/drive/src/app/sections/publicPage/DownloadDropdown.tsx', 'scan and download (no scanner)', [
    ['<div className="relative">\n                        <DropdownMenuButton\n                            className="flex items-center gap-2 pr-11"', '<div className="relative hidden">\n                        <DropdownMenuButton\n                            className="flex items-center gap-2 pr-11"'],
]);
//    The recovery overview's "QR code sign-in" row (QR sign-in is hidden above: no app can scan it).
hide('packages/account-recovery/recovery/navItems/RecoveryQrCode.tsx', 'QR code sign-in row', 'const RecoveryQrCode = ({ to }: Props) => {');
//    Calendar: email reminders need Proton's mail servers; the server sends none.
for (const file of [
    'packages/calendar-settings/notifications/inputs/NotificationInput.tsx',
    'packages/calendar-settings/notifications/inputs/NotificationInputInDrawer.tsx',
]) {
    patch(file, 'email reminders (never sent)', [[/\n\s*\{ text: emailTypeText, value: EMAIL \},/, '']]);
}
//    Safety review and recovery: no emergency contacts and no QR sign-in (8a); recovery contacts
//    stay.
patch('packages/account/safetyReview/recoveryState/recoveryState.ts', 'emergency access and QR sign-in in the safety review', [
    ['const isEmergencyAccessAvailable = outgoingDelegatedAccess.isAvailable;', 'const isEmergencyAccessAvailable = false;'],
    [/id: 'qrCodeSignIn',\s*isAvailable: true,/, "id: 'qrCodeSignIn',\n                isAvailable: false,"],
]);
//    Admin roles: the roles tab stays (it lists a member's roles), without its upgrade text.
patch('packages/account/organizationKey/actions.ts', 'admin roles upgrade text', [
    ['return getUpgradeForAdminRolesText();', 'return undefined;'],
]);
patch('packages/settings/src/containers/members/UserRemoveModal.tsx', 'no Proton Free plan', [
    ["c('familyOffer_2023:Info')\n        .t`After leaving your plan, this user will be moved to a ${BRAND_NAME} Free plan.`", "c('Info').t`They keep their own account but lose access to the organization and its shared files.`"],
]);
for (const file of ['packages/settings/src/containers/keys/AddressKeysSection.tsx', 'packages/settings/src/containers/mail/routes.tsx']) {
    patch(file, 'address keys are not only for email', [["c('Title').t`Email encryption keys`", "c('Title').t`Address encryption keys`"]]);
}
//    Drive and quick settings.
patch('applications/drive/src/app/photos/PhotosWithAlbums/EmptyPhotos.tsx', 'phone app promotion', [
    ["c('Info').t`Get the app to backup photos from your phone or upload them here.`", "c('Info').t`Upload photos and videos here.`"],
]);
hide('packages/components/components/drawer/views/quickSettings/QuickSettingsStorageLimitBanner.tsx', 'storage upgrade banner', 'const QuickSettingsStorageLimitBanner = () => {');
//    Sign-in help: there is no Proton support team; the administrator resets accounts.
patch('applications/account/src/app/public-app/sign-in/steps/password-account/screens/lost-two-factor/screens/NoMethodsScreen.tsx', 'no Proton support', [
    ["c('Info')\n                        .t`Contact our Customer Support team to disable two-factor authentication for your account, or recover your account another way.`", "c('Info').t`Ask your server administrator to turn off two-factor authentication for your account, or recover your account another way.`"],
    [/<ButtonLike\s+size="large"\s+fullWidth\s+color="norm"\s+as=\{Href\}\s+href=\{getSupportContactURL\([^)]*\)\}[\s\S]*?<\/ButtonLike>/, ''],
]);
patch('applications/account/src/app/public-app/unauthed-forgot-password/steps/authenticated-recovery/AccountLost.tsx', 'administrator resets the password', [
    ['.t`Unfortunately there is no recovery method available for this account.`', ".t`Unfortunately there is no recovery method available for this account. If your organization manages your account, ask its administrator to reset your password.`"],
]);
patch('packages/settings/src/containers/account/UsernameSection.tsx', 'profile seen by the organization', [
    ["c('Info').t`Your profile and changes to it will be visible to other ${BRAND_NAME} users.`", "c('Info').t`Your profile and changes to it will be visible to other people in your organization.`"],
]);
//    Account settings: Upgrade button, offer banner, startup offers and onboarding.
patch('applications/account/src/app/private-app/MainContainer.tsx', 'upgrade button and offers', [
    ['upsellButton={offerNavbarItem ?? <TopNavbarUpsell offerProps={{ ignoreOnboarding: true }} app={app} />}', 'upsellButton={null}'],
    ['            <OfferTopBanner />\n', ''],
]);
patch('applications/account/src/app/private-app/AccountStartupModals.tsx', 'startup offers and Proton onboarding', [
    ['return [trialEndedModal, b2bOnboardingModal, lightLabellingFeatureModal, scimGroupsOnboardingModal, offerModal];', 'return [];'],
]);
//    The organization set-up card: no "multi-user support" or "custom domain" email wording.
patch('packages/organization/SetupOrganizationSection.tsx', 'plain set-up wording', [
    ["buttonCTA: c('Action').t`Enable multi-user support`,", "buttonCTA: c('Action').t`Set up organization`,"],
    ['.t`Create and manage sub-accounts and assign them email addresses on your custom domain.`', '.t`Add the people of your organization, give them storage, and manage their accounts.`'],
]);
patch('packages/settings/src/containers/organization/routes.ts', 'search keyword for set-up', [
    ["c('Action').t`Enable multi-user support`", "c('Action').t`Set up organization`"],
]);

// 8h. Third sweep: Proton wording a live walk and a search of the sources still found.
//    The new-device check offered "Get help from Lumo" (Proton's chatbot) and then Proton's
//    abuse-report page as support; the administrator is who helps here.
patch('packages/account-security/sessionVerification/SessionNotificationMethod.tsx', 'Lumo and Proton support on the device check', [
    [/\{onGetHelpFromLumo && !lumoOffered \? \([\s\S]*?\{c\('Info'\)\.jt`Having problems\? \$\{contactSupport\}`\}<\/Text>\s*\)\}/, "<Text className=\"text-center\">{c('Info').t`Having problems? Ask your administrator.`}</Text>"],
]);
//    Drive's Lumo assistant (drawer tab and "Ask Lumo" in the preview) stays off even if a flag says on.
patch('packages/drive/modules/flags/internal/useFlagsDriveLumo.ts', 'Lumo in Drive', [
    ["const isDriveLumoEnabled = useFlag('DriveWebLumo');", "const isDriveLumoEnabled = useFlag('DriveWebLumo') && false;"],
]);
patch('packages/components/components/drawer/DrawerApp.tsx', 'Lumo drawer tab', [
    ["const isLumoInDriveEnabled = useFlag('DriveWebLumo') && APP_NAME === APPS.PROTONDRIVE;", "const isLumoInDriveEnabled = false && useFlag('DriveWebLumo') && APP_NAME === APPS.PROTONDRIVE;"],
]);
//    Downloaded file names.
patch('packages/shared/lib/constants.ts', 'two-factor recovery codes file name', [
    ['export const TWO_FA_RECOVERY_CODES_FILE_NAME = `proton_2FA_recovery_codes.txt`;', 'export const TWO_FA_RECOVERY_CODES_FILE_NAME = `${BRAND_NAME}_2FA_recovery_codes.txt`;'],
]);
patch('packages/settings/src/containers/members/multipleUserCreation/csv.ts', 'bulk user upload example file name', [
    ["downloadFile(blob, 'example_proton_bulk_user_upload.csv');", "downloadFile(blob, 'example_bulk_user_upload.csv');"],
]);
//    The signed-out pages' titles and link-preview descriptions (Account's src/pages, built into
//    every language's index.html): no Mail, no "Free", no privacy-campaign line.
{
    const signIn = "c('Metadata title')\n        .t`Sign in to ${BRAND_NAME} to reach your organization's encrypted files, calendar and contacts.`";
    const signUpTitle = "c('Metadata title').t`Create your ${BRAND_NAME} account`";
    const signUp = "c('Metadata title').t`Create your ${BRAND_NAME} account with an invitation from your organization.`";
    const pages = 'applications/account/src/pages';
    patch(`${pages}/login.ts`, 'sign-in page description', [
        [/c\('Metadata title'\)\s*\.t`Sign in to your \$\{BRAND_NAME\} Account to access all encrypted[^`]*`/, signIn],
    ]);
    patch(`${pages}/reset-password.ts`, 'reset page description', [
        [/c\('Metadata title'\)\s*\.t`Forgot your \$\{BRAND_NAME\} Account password\?[^`]*`/, "c('Metadata title').t`Forgot your ${BRAND_NAME} password? Reset it here.`"],
    ]);
    patch(`${pages}/forgot-username.ts`, 'username page description', [
        [/c\('Metadata title'\)\s*\.t`Forgot your \$\{BRAND_NAME\} Account username\?[^`]*`/, "c('Metadata title').t`Forgot your ${BRAND_NAME} username? Find it here.`"],
    ]);
    for (const page of ['start', 'greenland', 'signup']) {
        patch(`${pages}/${page}.ts`, 'sign-up page title and description', [
            ["c('Metadata title').t`Create a ${BRAND_NAME} Account | Take back your privacy`", signUpTitle],
            [/c\('Metadata title'\)\s*\.t`Create a \$\{BRAND_NAME\} Account to use all encrypted[^`]*`/, signUp],
        ]);
    }
    patch(`${pages}/refer-a-friend.ts`, 'referral page title and description', [
        // The page spells the brand out instead of importing it.
        ["const BRAND_NAME = 'Proton';", `const BRAND_NAME = ${JSON.stringify(process.env.BRAND_NAME || 'FSS')};`],
        ["c('Metadata title').t`Join ${BRAND_NAME} and get ${refereeRewardAmount} in credits`", signUpTitle],
        [/c\('Metadata title'\)\s*\.t`Experience true online privacy[^`]*`/, signUp],
        // Its preview picture is Proton's referral offer; the default one (the brand glyph) is used.
        [/\n\s*ogImage: `\$\{url\}assets\/refer-a-friend-og-image\.jpg`,/, ''],
    ]);
    for (const page of ['born-private.activate', 'born-private.recovery']) {
        patch(`${pages}/${page}.ts`, "child-account page title and description", [
            [/c\('Metadata title'\)\.t`(Activate|Recover) your child's \$\{BRAND_NAME\} account \| \$\{BRAND_NAME\}`/, "c('Metadata title').t`${BRAND_NAME} Account`"],
            [/c\('Metadata title'\)\s*\.t`(Activate|Recover)[^`]*reserved for your child[^`]*`/, signIn],
        ]);
    }
}

// 8i. Sign-up addresses of Proton's other products. Each still opened its own sign-up, reachable
//     by typing its address: /start lists Mail, VPN, Pass and Lumo with store ratings, /meet/signup
//     and /meet/signup/plan are Proton Meet's (with a plan and billing picker), and Pass, Wallet,
//     Lumo, VPN, Spaces, Porkbun and the business and referral sign-ups carry their product's name
//     or an error. Like 7a, they all go to the one sign-up, Drive's.
patch('applications/account/src/app/public-app/PublicAppMainRoutes.tsx', 'other products\' sign-ups go to Drive\'s', [
    [
        /(\n(\s*)<Route\n\s*exact\n\s*path=\{\[ACCOUNT_PATHS\.SIGNUP, ACCOUNT_PATHS\.MAIL_SIGNUP,)/,
        (m, all, indent) =>
            `\n${indent}<Route\n${indent}    exact\n${indent}    path={[ACCOUNT_PATHS.START, ACCOUNT_PATHS.BUSINESS_SIGNUP, ACCOUNT_PATHS.BUSINESS_SIGNUP_GENERIC, ACCOUNT_PATHS.BUSINESS_REFERRAL, ACCOUNT_PATHS.BUSINESS_REFERRAL_SIGNUP, ACCOUNT_PATHS.PASS_SIGNUP, ACCOUNT_PATHS.PASS_SIGNUP_B2B, ACCOUNT_PATHS.WALLET_SIGNUP, ACCOUNT_PATHS.LUMO_SIGNUP, ACCOUNT_PATHS.LUMO_SIGNUP_B2B, ACCOUNT_PATHS.MEET_SIGNUP, ACCOUNT_PATHS.MEET_SIGNUP_B2C, ACCOUNT_PATHS.MEET_SIGNUP_B2B, ACCOUNT_PATHS.SPACES_SIGNUP, ACCOUNT_PATHS.PORKBUN_SIGNUP, ACCOUNT_PATHS.VPN_SIGNUP, ACCOUNT_PATHS.VPN_PRICING, ACCOUNT_PATHS.VPN_BUSINESS]}\n${indent}    render={() => {\n${indent}        window.location.replace(window.location.pathname.replace(/\\/(start|business\\/signup|signup\\/business|business-referral(\\/signup)?|pass\\/signup(\\/business)?|wallet\\/signup|lumo\\/signup(\\/business)?|meet\\/signup(\\/plan|\\/business)?|spaces\\/signup|partner\\/porkbun\\/signup|vpn\\/signup(\\/business)?|vpn\\/pricing)\\/?$/, '/drive/signup') + window.location.search + window.location.hash);\n${indent}        return null;\n${indent}    }}\n${indent}/>${all}`,
    ],
]);

//    Link previews: no "@ProtonMail" Twitter account, and the picture's alt text is plain.
for (const file of ['account/src/public.ejs', 'account/src/private.ejs', 'drive/src/app.ejs', 'drive/src/urls.ejs', 'calendar/src/app.ejs']) {
    patch(`applications/${file}`, 'link preview Twitter account and alt text', [
        [/\n[ \t]*<meta name="twitter:site" content="@ProtonMail">/g, ''],
        [/content="The shiny /g, 'content="'],
    ]);
}

console.log(`minimal: ${applied} patches applied, ${warnings} warnings`);
