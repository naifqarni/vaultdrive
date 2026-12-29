#!/usr/bin/env node
// The organization admin pages of the Account app in Ledger (web/admin-look):
//
//   - An ink band at the top of every organization admin page: "Organization admin · <name>",
//     one true line on what admins can and cannot open, and a link to the help page on identity
//     and access (web/admin-look/LedgerAdminBand.tsx).
//   - The organization pages' main area carries .ledger-admin: tables without a header fill, the
//     ink rule under the header and hairlines between compact rows; the overview's figures as one
//     strip between two ink rules; no green on a subscription that is merely in order
//     (web/admin-look/admin-look.scss).
//
// Presentation only: no data, permission, encryption or API logic changes. Runs after
// web/scripts/ledger.mjs (it builds on its tokens, its components folder and its package exports)
// and after the scripts that add our own organization pages, so the band covers them too.
//
// Usage: node web/scripts/admin-look.mjs <path-to-WebClients>
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: admin-look.mjs <path-to-WebClients>');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));
const src = join(here, '../admin-look');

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
        console.warn(`admin-look: ${file}: not found, ${what} not patched`);
        skipped++;
        return;
    }
    const text = read(file);
    if (text.includes(to)) {
        return; // already applied
    }
    const found = from instanceof RegExp ? from.test(text) : text.includes(from);
    if (!found) {
        console.warn(`admin-look: ${file}: ${what} not patched, the code changed`);
        skipped++;
        return;
    }
    write(file, text.replace(from, to));
    applied++;
};

// 1. The band component and the stylesheet.
mkdirSync(join(root, 'packages/components/components/ledger'), { recursive: true });
copyFileSync(join(src, 'LedgerAdminBand.tsx'), join(root, 'packages/components/components/ledger/LedgerAdminBand.tsx'));
copyFileSync(join(src, 'admin-look.scss'), join(root, 'packages/styles/scss/_ledger-admin.scss'));

patch(
    'packages/components/package.json',
    '        "./components/ledger/LedgerLockup": "./components/ledger/LedgerLockup.tsx",\n',
    '        "./components/ledger/LedgerLockup": "./components/ledger/LedgerLockup.tsx",\n        "./components/ledger/LedgerAdminBand": "./components/ledger/LedgerAdminBand.tsx",\n',
    'package export'
);
patch(
    'packages/styles/package.json',
    '        "./scss/ledger": "./scss/_ledger.scss",\n',
    '        "./scss/ledger": "./scss/_ledger.scss",\n        "./scss/ledger-admin": "./scss/_ledger-admin.scss",\n',
    'styles package export'
);
patch(
    'applications/account/src/app/app.scss',
    "@use '~@proton/styles/scss/ledger';",
    "@use '~@proton/styles/scss/ledger';\n@use '~@proton/styles/scss/ledger-admin';",
    'admin stylesheet'
);

// 2. The organization router says its pages are admin pages, with the organization's name.
const router = 'packages/settings/src/containers/organization/OrganizationSettingsRouter.tsx';
patch(
    router,
    "import { Redirect, Route, Switch } from 'react-router-dom';\n",
    "import { Redirect, Route, Switch } from 'react-router-dom';\n\nimport { LedgerAdminContext } from '@proton/components/components/ledger/LedgerAdminBand';\n",
    'admin context import'
);
if (!(has(router) && read(router).includes('<LedgerAdminContext.Provider'))) patch(
    router,
    /    return \(\n        <Switch>\n([\s\S]*)\n        <\/Switch>\n    \);\n\};\n/,
    (_, body) =>
        `    return (\n        <LedgerAdminContext.Provider value={{ admin: true, name: organization?.Name || '' }}>\n        <Switch>\n${body}\n        </Switch>\n        </LedgerAdminContext.Provider>\n    );\n};\n`,
    'admin context'
);

// 3. Every settings page draws the band when it is an admin page, and marks its main area.
const area = 'packages/components/containers/layout/PrivateMainSettingsArea.tsx';
patch(
    area,
    "import ErrorBoundary from '../app/ErrorBoundary';\n",
    "import ErrorBoundary from '../app/ErrorBoundary';\nimport { LedgerAdminBand, useLedgerAdmin } from '../../components/ledger/LedgerAdminBand';\n",
    'band import'
);
patch(
    area,
    '    const mainAreaRef = useRef<HTMLDivElement>(null);\n    const titleRef = useRef<HTMLHeadingElement>(null);\n',
    '    const mainAreaRef = useRef<HTMLDivElement>(null);\n    const titleRef = useRef<HTMLHeadingElement>(null);\n    const ledgerAdmin = useLedgerAdmin().admin;\n',
    'admin flag'
);
patch(
    area,
    "        <PrivateMainArea ref={mainAreaRef} className={clsx(variant === 'card' && settingsCardClass, mainAreaClass)}>\n",
    "        <PrivateMainArea\n            ref={mainAreaRef}\n            className={clsx(variant === 'card' && settingsCardClass, mainAreaClass, ledgerAdmin && 'ledger-admin')}\n        >\n            <LedgerAdminBand />\n",
    'band'
);

// 4. Users table: each member's storage in its own unit, "111 KB / 100 GB", not "0.00 GB / 100.00 GB"
// (Proton's humanSize with no fixed unit, whole numbers kept whole), on one line in every language.
const features = 'packages/settings/src/containers/members/MemberFeatures.tsx';
patch(
    features,
    `                    <span className="flex-1 pl-1" data-testid="users-and-addresses-table:storage">
                        {humanSize({ bytes: UsedSpace, unit: 'GB' })} / {humanSize({ bytes: MaxSpace, unit: 'GB' })}
                    </span>`,
    `                    <span className="flex-1 pl-1 text-nowrap" data-testid="users-and-addresses-table:storage">
                        {humanSize({ bytes: UsedSpace, fraction: 0, unitOptions: { max: 'TB' } })} /{' '}
                        {humanSize({ bytes: MaxSpace, fraction: 0, unitOptions: { max: 'TB' } })}
                    </span>`,
    'member storage size'
);

console.log(`admin-look: ${applied} changes, ${skipped} skipped`);
