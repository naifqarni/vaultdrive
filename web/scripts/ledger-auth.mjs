#!/usr/bin/env node
// Ledger (web/ledger/README.md) on the signed-out pages and in personal Settings, in the Account
// app. Runs after web/scripts/ledger.mjs, whose tokens and stylesheet it builds on.
//
// Signed-out pages (sign-in, two-step code, sign-up, forgot password, recovery, invitations):
//   - one footer on every page: "FSS · End-to-end encrypted", then Help (drive.<domain>/help) and
//     Source code (/source, the AGPL notice), instead of "FSS. Privacy by default.";
//   - under the card, the address check: "Before you type your password, check that the address in
//     your browser's address bar ends in <BRAND_DOMAIN>" (the domain is fixed at build time);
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
    /c\('Info'\)\s*\.t`Unless you sign out of your account or change your password, your session will remain active\. Sessions expire after 60 days of inactivity\.`/,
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
    "cells={[c('Title').t`App`, c('Title').t`Date`, c('Title').t`Action`]}",
    "cells={[c('vd:Ledger').t`Device`, c('vd:Ledger').t`Signed in`, '']}",
    'sessions table header'
);
patch(
    sessions,
    "labels={[c('Title').t`App`, c('Title').t`Date`, '']}",
    "labels={[c('vd:Ledger').t`Device`, c('vd:Ledger').t`Signed in`, '']}",
    'sessions table labels'
);
const sessionAction = 'packages/components/containers/sessions/SessionAction.tsx';
patch(
    sessionAction,
    "return <Badge type=\"origin\" className=\"mr-0\">{c('Badge for user sessions table').t`Current session`}</Badge>;",
    "return <span className=\"ledger-this-device\">{c('vd:Ledger').t`This device`}</span>;",
    'this device tag'
);
patch(sessionAction, "{c('Action for user session').t`Revoke`}", "{c('vd:Ledger').t`Sign out`}", 'sign out one');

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

// The recovery score's hints spoke of "your emails, files, and passwords": this server holds files,
// calendars and contacts (Arabic in web/locales/ar_SA.json, context vd:Ledger).
patch(
    'packages/account-recovery/recovery/RecoveryScoreBanner/recoveryScoreState.ts',
    /c\('Recovery score'\)(\s*\.t`[^`]*?)your emails, files, and passwords\.`/g,
    "c('vd:Ledger')$1your files, calendars and contacts.`",
    'recovery score wording'
);

console.log(`ledger-auth: ${applied} changes, ${skipped} skipped`);
