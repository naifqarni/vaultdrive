#!/usr/bin/env node
// Ledger (web/ledger/README.md) on the signed-out pages and in personal Settings, in the Account
// app. Runs after web/scripts/ledger.mjs, whose tokens and stylesheet it builds on.
//
// Signed-out pages (sign-in, two-step code, sign-up, forgot password, recovery, invitations):
//   - one footer on every page: "FSS · End-to-end encrypted", then Help (drive.<domain>/help) and
//     Source code (/source, the AGPL notice), instead of "FSS. Privacy by default.";
//   - under the card, lined up with its form, the address check: "Check that the site in your
//     browser's address bar ends in .<BRAND_DOMAIN>" (no full stop; the domain is fixed at build time);
//   - neutral grey hairlines and scrollbar, not the theme's slightly green ones;
//   - sign-up in the same white card as sign-in, without Proton's marketing headline;
//   - 44px fields, square-cornered (4px) buttons, a quiet back button, usernames and addresses left
//     to right in Arabic too, and on phones the card is the page.
// Settings:
//   - hairline cards, no shadows, one rhythm between sections, the ink rule under table headers;
//   - sessions in plain words ("Where you are signed in", "Sign out", "This device"), and the
//     session lifetime said the way this server applies it (90 days unused and 180 days at most by
//     default, or less if the organization sets it; internal/server/session_tokens.go, core.go,
//     org_sessions.go), not Proton's "60 days";
//   - the recovery score's action as the ink button; the Light theme named "Light", not "FSS".
//   - Recovery: only what works here (section 4).
//     (The score's hints about "files, contacts, and calendars" are minimal.mjs's.)
//
// Presentation and wording only: no sign-in, session, recovery or key logic changes.
//
// Usage: node web/scripts/ledger-auth.mjs <path-to-WebClients>
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: ledger-auth.mjs <path-to-WebClients>');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));
const src = join(here, '../ledger-auth');

let applied = 0;
let skipped = 0;
const has = (file) => existsSync(join(root, file));
const read = (file) => readFileSync(join(root, file), 'utf8');
const patch = (file, from, to, what) => {
    if (!has(file)) {
        console.warn(`ledger-auth: ${file}: not found, ${what} not patched`);
        skipped++;
        return;
    }
    const text = read(file);
    if (typeof to === 'string' && text.includes(to)) {
        return; // already applied
    }
    const found = from instanceof RegExp ? from.test(text) : text.includes(from);
    if (!found) {
        console.warn(`ledger-auth: ${file}: ${what} not patched, the code changed`);
        skipped++;
        return;
    }
    writeFileSync(join(root, file), text.replace(from, to));
    applied++;
};

// ---------------------------------------------------------------------------------------------
// 1. The stylesheet and the footer component.
const account = 'applications/account/src/app';
copyFileSync(join(src, 'ledger-auth.scss'), join(root, 'packages/styles/scss/_ledger-auth.scss'));
// The address check names the deployment's domain, fixed at build time (BRAND_DOMAIN), so a copy
// of the page on another host still names the real one. It must be a plain host name.
const domain = (process.env.BRAND_DOMAIN || '').trim().toLowerCase();
if (domain && !/^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$/.test(domain)) {
    console.error(`ledger-auth: BRAND_DOMAIN ${JSON.stringify(domain)} is not a host name`);
    process.exit(1);
}
writeFileSync(
    join(root, account, 'public-app/layout/LedgerAuthFooter.tsx'),
    readFileSync(join(src, 'LedgerAuthFooter.tsx'), 'utf8').replace('__VD_LEDGER_DOMAIN__', domain || '__VD_LEDGER_DOMAIN__')
);
// @proton/styles lists the stylesheets apps may use (ledger.mjs added its own the same way).
patch(
    'packages/styles/package.json',
    '        "./scss/ledger": "./scss/_ledger.scss",\n',
    '        "./scss/ledger": "./scss/_ledger.scss",\n        "./scss/ledger-auth": "./scss/_ledger-auth.scss",\n',
    'styles package export'
);
patch(
    `${account}/app.scss`,
    "@use '~@proton/styles/scss/ledger';",
    "@use '~@proton/styles/scss/ledger';\n@use '~@proton/styles/scss/ledger-auth';",
    'stylesheet'
);

// ---------------------------------------------------------------------------------------------
// 2. Signed-out pages: the footer and the address check.
const layout = `${account}/public-app/layout/Layout.tsx`;
patch(
    `${account}/public-app/layout/LayoutFooter.tsx`,
    /return \(\s*<footer className=\{className\}>[\s\S]*?<\/footer>\s*\);/,
    'return <LedgerAuthFooter className={className} />; // vaultdrive: Ledger footer',
    'footer'
);
patch(
    `${account}/public-app/layout/LayoutFooter.tsx`,
    "import { c } from 'ttag';",
    "import { c } from 'ttag';\n\nimport { LedgerAuthFooter } from './LedgerAuthFooter';",
    'footer import'
);
patch(layout, /\n(\s*)\{children\}\n(\s*\{hasDecoration && hasAppLogos)/, '\n$1{children}\n$1{hasDecoration && <LedgerHostCheck />}\n$2', 'address check');
patch(layout, "import LayoutFooter from './LayoutFooter';", "import LayoutFooter from './LayoutFooter';\nimport { LedgerHostCheck } from './LedgerAuthFooter';", 'address check import');

// Sign-up (single-signup-v2) draws its own footer: the address check and the same footer.
const signupLayout = `${account}/public-app/single-signup-v2/Layout.tsx`;
patch(
    signupLayout,
    /\{hasDecoration && \(\s*<div className="flex items-center flex-column">\s*<Box style=\{footerWidth\}>[\s\S]*?\{footer\}[\s\S]*?\{bottomRight\}[\s\S]*?<\/Box>\s*<\/div>\s*\)\}/,
    `{hasDecoration && (
                    <>
                        {/* vaultdrive: the Ledger address check and footer (web/scripts/ledger-auth.mjs) */}
                        <LedgerHostCheck />
                        {footer}
                        {bottomRight}
                        <div className="mt-auto">
                            <LedgerAuthFooter />
                        </div>
                    </>
                )}`,
    'sign-up footer'
);
patch(
    signupLayout,
    "import LayoutHeader from './LayoutHeader';",
    "import LayoutHeader from './LayoutHeader';\nimport { LedgerAuthFooter, LedgerHostCheck } from '../layout/LedgerAuthFooter';",
    'sign-up footer import'
);

// Sign-up's button says what it does ("Create account"), not "Start using FSS now".
patch(
    `${account}/public-app/single-signup-v2/Step1.tsx`,
    '        return getStartUsingAppNameText(appName);\n    })();',
    "        return c('vd:Ledger').t`Create account`;\n    })();",
    'sign-up button'
);

// ---------------------------------------------------------------------------------------------
// 3. Settings: sessions in plain words, and the lifetime this server applies.
const sessions = 'packages/components/containers/sessions/SessionsSection.tsx';
patch(
    sessions,
    /c\('Info'\)\.t`Your session stays active until you sign out or change your password\.`\}\s*<br \/>\s*\{c\('Info'\)\.t`Sessions expire after 60 days of inactivity\.`/,
    "c('vd:Ledger').t`A device stays signed in until you sign out there or change your password on another device. It is also signed out after 90 days without use, and after 180 days at most, or sooner if your organization sets shorter limits. Sign out any device you don't recognize, then change your password.`",
    'session lifetime'
);
patch(sessions, /c\('Action'\)\.t`Revoke all other sessions`/g, "c('vd:Ledger').t`Sign out of all other sessions`", 'sign out others');
patch(
    sessions,
    "c('Info').t`Do you want to revoke all other sessions than the current one?`",
    "c('vd:Ledger').t`Every other browser and app signed in to your account is signed out. This one stays signed in.`",
    'sign out others prompt'
);
patch(sessions, "c('Success').t`Sessions revoked`", "c('vd:Ledger').t`Signed out of all other sessions`", 'sign out others notice');
patch(
    sessions,
    "<TableHeaderCell className=\"w-2/5\">{c('Title').t`App`}</TableHeaderCell>",
    "<TableHeaderCell className=\"w-2/5\">{c('vd:Ledger').t`Device`}</TableHeaderCell>",
    'sessions table header'
);
patch(
    sessions,
    "<TableHeaderCell className=\"w-1/5\">{c('Title').t`Started at`}</TableHeaderCell>",
    "<TableHeaderCell className=\"w-1/5\">{c('vd:Ledger').t`Signed in`}</TableHeaderCell>",
    'sessions table labels'
);
patch(
    sessions,
    /<Badge type="info" className="m-0 text-nowrap">\s*\{c\('Badge for user sessions table'\)\.t`Current session`\}\s*<\/Badge>/,
    "<span className=\"ledger-this-device\">{c('vd:Ledger').t`This device`}</span>",
    'this device tag'
);
const sessionAction = 'packages/components/containers/sessions/SessionAction.tsx';
patch(sessionAction, "{c('Action for user session').t`Revoke`}", "{c('vd:Ledger').t`Sign out`}", 'sign out one');
patch(
    sessionAction,
    "const label = c('Action for user session').t`Revoke session of ${appName}`;",
    "const label = c('vd:Ledger').t`Sign out of ${appName}`;",
    'sign out one: its name'
);

// The settings page title for the sessions section.
patch(
    'packages/settings/src/containers/account/routes.ts',
    "text: c('Title').t`Session management`,",
    "text: c('vd:Ledger').t`Where you are signed in`,",
    'sessions section title'
);

// The Light theme: brand.mjs turns Proton's "Proton" label into the product name before ledger.mjs
// can name it; it is the Light theme.
patch(
    'packages/theme/themes.ts',
    /(\[ThemeTypes\.Duotone\]: \{\s*)label: ["']FSS["'],/,
    "$1get label() {\n            return c('vd:Ledger').t`Light`;\n        },",
    'Light theme name'
);

// ---------------------------------------------------------------------------------------------
// 4. The Recovery page says only what works on this server (internal/server/account_recovery.go):
//    a forgotten password is reset with the recovery phrase, or by email where the server can send
//    mail and the account is its own (internal/server/account_reset_email.go). No reset by SMS.
//    Wording only: what each control does is unchanged.
const recoveryRoutes = 'packages/settings/src/containers/account/routes.ts';
// The intro: Proton's "only you can unlock your data" is untrue for an account an organization
// manages, whose administrators can open it (a logged step that emails the member).
patch(
    recoveryRoutes,
    '    recoveryNotification,\n}: {\n    accountRecoveryRouterFlags: AccountRecoveryRouterFlags;\n    recoveryNotification?: SettingsNotification;\n}) => {',
    '    recoveryNotification,\n    vdPrivate,\n}: {\n    accountRecoveryRouterFlags: AccountRecoveryRouterFlags;\n    recoveryNotification?: SettingsNotification;\n    vdPrivate?: boolean;\n}) => {',
    'recovery intro: private or managed'
);
patch(
    recoveryRoutes,
    '    const recoverySettings = getRecoverySettings({\n        recoveryNotification,\n',
    '    const recoverySettings = getRecoverySettings({\n        recoveryNotification,\n        vdPrivate: !!user.isPrivate,\n',
    'recovery intro: pass private'
);
patch(
    recoveryRoutes,
    /description: isNonPrivateMemberRecoveryAvailable\s*\?\s*c\('Description'\)\s*\.t`\$\{BRAND_NAME\}'s end-to-end encryption means only your administrator can unlock your data if you lose your password\.`\s*:\s*c\('Description'\)\s*\.t`\$\{BRAND_NAME\}'s end-to-end encryption means only you can unlock your data\. Set up recovery options now to ensure you never lose access\.`,/,
    `description: vdPrivate
            ? c('vd:Ledger')
                  .t\`Your files are end-to-end encrypted and only you hold the keys, so no one else can reset your password for you. Set up your recovery phrase now: it's how you get back in if you forget your password.\`
            : c('vd:Ledger')
                  .t\`Your files are end-to-end encrypted. Your organization manages your account and keeps a copy of your keys: its owner can sign in to your account, and administrators who manage users can restore your access if you forget your password. Each time is recorded in the organization's audit log, and you are emailed at any outside address on your account.\`,`,
    'recovery intro'
);
// "Password reset options" held only the email address, which can't reset a password here.
patch(
    recoveryRoutes,
    /title: c\('Title'\)\.t`Password reset options`,\s*description: isNonPrivateMemberRecoveryAvailable\s*\?\s*c\('Description'\)\.t`This allows you to regain access to your \$\{BRAND_NAME\} account\.`\s*:\s*c\('Description'\)\s*\.t`This allows you to regain access to your \$\{BRAND_NAME\} account but does not recover your encrypted data\.`,/,
    "title: c('vd:Ledger').t`Recovery email`,\n            description: c('vd:Ledger').t`An address for messages about your account. Where your server allows it, it can also reset a forgotten password, but your files from before then stay locked. Your recovery phrase resets your password and keeps your files.`,",
    'contact email group'
);
patch(recoveryRoutes, "text: c('Title').t`Email verification`,", "text: c('vd:Ledger').t`Email address`,", 'contact email row');
patch(
    'packages/account-recovery/recovery/navItems/RecoveryEmail.tsx',
    "title={c('Title').t`Email verification`}",
    "title={c('vd:Ledger').t`Email address`}",
    'contact email row title'
);
// "Data recovery requires a password reset option (email or SMS)" asks for a reset this server
// doesn't offer: not shown.
const resetWarning = 'packages/settings/src/containers/account/recovery/recoverySubpages/shared/PasswordResetOptionRequiredWarning.tsx';
patch(
    resetWarning,
    '    if (hasAccountRecoveryMethod || loadingHasSentinelRecoveryRules || hasSentinelRecoveryRules) {',
    '    // vaultdrive: no reset by email or SMS on this server (web/scripts/ledger-auth.mjs).\n    if (true || hasAccountRecoveryMethod || loadingHasSentinelRecoveryRules || hasSentinelRecoveryRules) {',
    'reset option banner'
);
patch(
    resetWarning,
    '    if (hasAccountRecoveryMethod || (!hasAccountRecoveryMethod && hasSentinelRecoveryRules)) {',
    '    // vaultdrive: no reset by email or SMS on this server (web/scripts/ledger-auth.mjs).\n    if (true || hasAccountRecoveryMethod || (!hasAccountRecoveryMethod && hasSentinelRecoveryRules)) {',
    'reset option notice'
);

// Password reset by email (internal/server/account_reset_email.go). The server shows no masked
// address (any made-up one for unknown names could be told apart), so the code page names none,
// and doesn't claim the code was sent. The second sign-in step stays on after the reset, unlike
// Proton's, where it is turned off.
patch(
    'applications/account/src/app/public-app/unauthed-forgot-password/steps/email-recovery/VerifyEmailRecoveryCode.tsx',
    '<p>{getEmailVerificationCodeText(RedactedEmail)}</p>',
    "<p>{c('vd:Ledger').t`If this account can be reset by email, a code is on its way to its recovery email. If it doesn't arrive in a few minutes, check your spam folder.`}</p>",
    'reset code sent text'
);
// The "new code" dialog names no address or number either (the server shows none).
patch(
    'applications/account/src/app/public-app/unauthed-forgot-password/components/RequestNewCodeModal.tsx',
    `{method === 'email'
                ? c('Info')
                      .jt\`Before sending a new verification code, check your spam folder for \${EmailOrPhoneNumber}.\`
                : getResendSMSVerificationCodeText(EmailOrPhoneNumber)}`,
    `{method === 'email'
                ? c('vd:Ledger').t\`Before asking for a new code, check the spam folder of this account's recovery email.\`
                : c('vd:Ledger').t\`Ask for a new code if the text message hasn't reached this account's recovery phone within a few minutes.\`}`,
    'new code dialog text'
);
// Password reset by text message (internal/server/account_reset_sms.go): likewise no masked
// number. The code is only sent once the person asks for it, as upstream.
patch(
    'applications/account/src/app/public-app/unauthed-forgot-password/steps/sms-recovery/ConfirmPhoneVerification.tsx',
    '<p>{getResendSMSVerificationCodeText(RedactedPhoneNumber)}</p>',
    "<p>{c('vd:Ledger').t`If this account can be reset by text message, we'll send a code to its recovery phone.`}</p>",
    'send SMS code text'
);
patch(
    'applications/account/src/app/public-app/unauthed-forgot-password/steps/sms-recovery/VerifySMSRecoveryCode.tsx',
    '<p>{getSMSVerificationCodeText(RedactedPhoneNumber)}</p>',
    "<p>{c('vd:Ledger').t`If this account can be reset by text message, a code is on its way to its recovery phone. It can take a few minutes to arrive.`}</p>",
    'SMS code sent text'
);
patch(
    'applications/account/src/app/public-app/unauthed-forgot-password/steps/reset-password/ResetPasswordWithDataLoss.tsx',
    "{has2FA && getBoldFormattedText(c('Info').t`**This will disable 2-factor authentication.**`)}",
    "{has2FA && c('vd:Ledger').t`You'll still need your second sign-in step to sign in afterwards.`}",
    'reset keeps 2FA'
);
// Nothing unlocks the old data after a reset yet (no key reactivation on this server).
patch(
    'applications/account/src/app/public-app/unauthed-forgot-password/steps/reset-password/ResetPasswordWithDataLoss.tsx',
    /\{c\('Info'\)\s*\.jt`Due to end-to-end encryption, you can reset your password, but \$\{DataLockedText\} until you use a \$\{DataRecoveryOptionsLink\}:`\}/,
    "{c('vd:Ledger').jt`Due to end-to-end encryption, you can reset your password, but ${DataLockedText}: your files, calendars and contacts from before are kept, but can't be opened for now. If you have your recovery phrase, go back and use it instead: it keeps them.`}",
    'reset data loss text'
);


// ---------------------------------------------------------------------------------------------
// 6. The journey's side panel (ledger-auth.scss "Journey"): every signed-out page and every
// sign-up step gets the same panel on wide screens. Presentation only: the forms, their
// handlers and their test ids are untouched.
patch(
    layout,
    "import { LedgerHostCheck } from './LedgerAuthFooter';",
    "import { LedgerAuthAside, LedgerHostCheck } from './LedgerAuthFooter';",
    'journey panel import'
);
patch(
    layout,
    "'flex *:min-size-auto flex-nowrap flex-column h-full overflow-auto relative ui-standard sign-layout-bg',",
    "'flex *:min-size-auto flex-nowrap flex-column h-full overflow-auto relative ui-standard sign-layout-bg ledger-auth-split',",
    'journey layout class'
);
patch(
    layout,
    /(\n\s*)<PublicTopBanners \/>\n(\s*)<header/,
    '$1<PublicTopBanners />$1<LedgerAuthAside lockup={<LedgerLockup />} />\n$2<header',
    'journey panel'
);
patch(
    signupLayout,
    "import { LedgerAuthFooter, LedgerHostCheck } from '../layout/LedgerAuthFooter';",
    "import { LedgerAuthAside, LedgerAuthFooter, LedgerHostCheck } from '../layout/LedgerAuthFooter';\nimport { LedgerLockup } from '@proton/components/components/ledger/LedgerLockup';",
    'sign-up journey panel import'
);
patch(
    signupLayout,
    "'flex *:min-size-auto flex-nowrap flex-column h-full overflow-auto relative signup-v2-wrapper',",
    "'flex *:min-size-auto flex-nowrap flex-column h-full overflow-auto relative signup-v2-wrapper ledger-auth-split',",
    'sign-up journey layout class'
);
patch(
    signupLayout,
    /(\n\s*)<PublicTopBanners \/>\n(\s*)<LayoutHeader/,
    '$1<PublicTopBanners />$1<LedgerAuthAside lockup={<LedgerLockup />} />\n$2<LayoutHeader',
    'sign-up journey panel'
);


// ---------------------------------------------------------------------------------------------
// 7. Sign-up follows the person's light or dark choice, like sign-in. Proton pins sign-up (and
// some other public paths) to its fixed "Storefront" theme, which our palettes don't cover, and
// its sign-up header has no light/dark switch. Here no path pins a theme, so every signed-out
// page uses the saved choice (light until one is made), and sign-up gets the same switch as sign-in.
patch(
    `${account}/public-app/theme/getThemeFromLocation.ts`,
    `): Partial<ThemeSetting> | null => {
    const pathname = stripTrailingSlash`,
    `): Partial<ThemeSetting> | null => {
    // vaultdrive: no public page pins a theme (web/scripts/ledger-auth.mjs §7).
    if (true as boolean) {
        return null;
    }
    const pathname = stripTrailingSlash`,
    'sign-up follows light/dark'
);
// Someone who has not chosen yet (no ?theme=, no saved switch choice, no theme cookie from the
// apps) gets Light, even on a device set to dark. Proton falls back to the device's mode here.
// A saved choice still wins, "Auto" (sync with system) included.
patch(
    `${account}/public-app/theme/getPublicAppThemeSetting.ts`,
    `    // 5. System preference
    return { ...defaultThemeSetting, ...getThemeSettingFromMode(ThemeModeSetting.Auto) };`,
    `    // 5. vaultdrive: light until the person chooses (web/scripts/ledger-auth.mjs §7).
    return { ...defaultThemeSetting, ...getThemeSettingFromMode(ThemeModeSetting.Light) };`,
    'signed-out pages light by default'
);
const signupHeader = `${account}/public-app/single-signup-v2/LayoutHeader.tsx`;
patch(
    signupHeader,
    "import LanguageSelect from '../layout/LanguageSelect';",
    "import LanguageSelect from '../layout/LanguageSelect';\nimport { ThemeToggleDropdown } from '../theme/ThemeToggleDropdown';",
    'sign-up theme switch import'
);
patch(
    signupHeader,
    `                {hasDecoration && languageSelect && (
                    <LanguageSelect
                        className={clsx('max-w-full ml-4 shrink-0', isDarkBg && 'opacity-70')}
                        globe
                        locales={locales}
                        color={isDarkBg ? 'weak' : 'norm'}
                    />
                )}`,
    `                {hasDecoration && (
                    <div className="flex items-center gap-1 flex-nowrap shrink-0 ml-4">
                        {languageSelect && (
                            <LanguageSelect
                                className={clsx('max-w-full shrink-0', isDarkBg && 'opacity-70')}
                                globe
                                locales={locales}
                                color={isDarkBg ? 'weak' : 'norm'}
                            />
                        )}
                        <ThemeToggleDropdown />
                    </div>
                )}`,
    'sign-up theme switch'
);

// ---------------------------------------------------------------------------
// 5. Radio groups get a name for screen readers.
// RadioGroup returned bare radios with no group, so a screen reader did not
// hear the question ("Numbers: Optional, Required") and aria-labelledby passed
// by callers was dropped. Now every RadioGroup is wrapped in role="radiogroup"
// with that label. The wrapper is display: contents, so the look and layout
// do not change; the inputs and their change handlers are the same as before.
{
    const file = 'packages/atoms/src/RadioGroup/RadioGroup.tsx';
    patch(
        file,
        `    disableChange?: boolean;
}`,
        `    disableChange?: boolean;
    'aria-labelledby'?: string;
}`,
        'RadioGroup: aria-labelledby prop'
    );
    patch(
        file,
        `    disableChange,
}: RadioGroupProps<T>) => {`,
        `    disableChange,
    'aria-labelledby': ariaLabelledBy,
}: RadioGroupProps<T>) => {
`,
        'RadioGroup: label prop'
    );
    patch(
        file,
        `    return options.map((option, i) => (`,
        `    return (
        <div
            role="radiogroup"
            aria-labelledby={ariaLabelledBy}
            style={{ display: 'contents' }}
            data-testid="radio-group"
        >
            {options.map((option, i) => (`,
        'RadioGroup: group wrapper'
    );
    patch(
        file,
        `            {option.label}
        </Radio>
    ));
};`,
        `            {option.label}
        </Radio>
            ))}
        </div>
    );
};`,
        'RadioGroup: close wrapper'
    );
}

console.log(`ledger-auth: ${applied} changes, ${skipped} skipped`);

// ---------------------------------------------------------------------------------------------
// Sign-up's "Set up a recovery method" step (single-signup-v2 RecoveryStep) offers only what this
// server has on. Proton's says the address or number resets the account; here a recovery email
// is where a forgotten username and recovery notices go, it resets a password only where the
// server and the organization allow it and the person turns that on later, and a phone number is
// asked for only where text-message reset is on (internal/server/account_reset_sms.go). The step
// reads the new account's settings (VDResetAvailable) through the sign-up session.
{
    const step = `${account}/public-app/single-signup-v2/defaultCustomStep/RecoveryStep.tsx`;
    const custom = `${account}/public-app/single-signup-v2/defaultCustomStep/CustomStep.tsx`;
    patch(
        custom,
        `                <RecoveryStep
                    defaultCountry={defaultCountry}`,
        `                <RecoveryStep
                    vdApi={cache?.type === 'signup' ? cache.setupData?.api : undefined}
                    defaultCountry={defaultCountry}`,
        'sign-up recovery step session'
    );
    patch(step, "import { useRef, useState } from 'react';", "import { useEffect, useRef, useState } from 'react';", 'sign-up recovery imports');
    patch(
        step,
        'const RecoveryStep = ({ defaultPhone, defaultEmail, defaultCountry, onSubmit, onBack }: Props) => {\n    const api = useApi();',
        `const RecoveryStep = ({ defaultPhone, defaultEmail, defaultCountry, onSubmit, onBack, vdApi }: Props & { vdApi?: any }) => {
    const api = useApi();
    // What this server and the organization have on (VDResetAvailable in GET core/v4/settings).
    const [vdReset, setVdReset] = useState({ email: false, phone: false });
    useEffect(() => {
        if (!vdApi) {
            return;
        }
        vdApi({ url: 'core/v4/settings', method: 'get' })
            .then(({ UserSettings }: any) =>
                setVdReset({
                    email: UserSettings?.Email?.VDResetAvailable === true,
                    phone: UserSettings?.Phone?.VDResetAvailable === true,
                })
            )
            .catch(noop);
    }, [vdApi]);`,
        'sign-up recovery reads what is on'
    );
    patch(
        step,
        "<Header title={c('Title').t`Set up a recovery method`} onBack={onBack} />",
        "<Header title={vdReset.phone ? c('vd:Ledger').t`Set up a recovery method` : c('vd:Ledger').t`Add a recovery email`} onBack={onBack} />",
        'sign-up recovery title'
    );
    patch(
        step,
        `                    {c('new_plans: signup')
                        .t\`Save your email address or phone number to use for verification if you need to reset your account.\`}`,
        `                    {c('vd:Ledger')
                        .t\`Add an email address outside this server. It's where your username goes if you forget it, and messages about your account's recovery.\`}
                    {vdReset.email &&
                        ' ' +
                            c('vd:Ledger')
                                .t\`Once it's verified, you can also let it reset a forgotten password, in Settings under Recovery.\`}
                    {vdReset.phone &&
                        ' ' +
                            c('vd:Ledger')
                                .t\`You can also add a phone number. Once it's verified, it can be allowed to reset a forgotten password the same way.\`}
                    {' ' +
                        c('vd:Ledger')
                            .t\`Your recovery phrase, which you make after sign-up, is the way back that also keeps your files.\`}`,
        'sign-up recovery text'
    );
    patch(
        step,
        `                    <div className="flex mb-2">
                        <div className="flex-1 pl-2 mt-0.5">
                            <InputField
                                as={PhoneInput}`,
        `                    {vdReset.phone && <div className="flex mb-2">
                        <div className="flex-1 pl-2 mt-0.5">
                            <InputField
                                as={PhoneInput}`,
        'sign-up recovery phone only where text reset is on'
    );
    patch(
        step,
        `                                ref={inputRecoveryPhoneRef}
                            />
                        </div>
                    </div>`,
        `                                ref={inputRecoveryPhoneRef}
                            />
                        </div>
                    </div>}`,
        'sign-up recovery phone only where text reset is on (end)'
    );
    patch(
        step,
        `            {c('Info')
                .t\`You did not set a recovery method so account recovery is impossible if you forget your password. Proceed without recovery method?\`}`,
        `            {c('vd:Ledger')
                .t\`Without a recovery email, a forgotten username or a change to your account's recovery reaches no one outside this server. Continue without one?\`}`,
        'sign-up recovery skip warning'
    );
    patch(
        step,
        `        if (recoveryPhone) {
            await api(validatePhone(recoveryPhone));
        }

        return onSubmit({
            recoveryPhone: recoveryPhone ?? undefined,`,
        `        if (vdReset.phone && recoveryPhone) {
            await api(validatePhone(recoveryPhone));
        }

        return onSubmit({
            recoveryPhone: vdReset.phone && recoveryPhone ? recoveryPhone : undefined,`,
        'sign-up recovery phone only saved where shown'
    );
}
