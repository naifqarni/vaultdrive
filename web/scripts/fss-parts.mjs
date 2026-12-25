#!/usr/bin/env node
// The FSS parts (web/fss-parts/README.md): what takes the place of the Proton upsells, promotions
// and consumer wording that minimal.mjs hides, in Drive, Account (settings, sign-in, sign-up) and
// Calendar, in the Ledger look (web/ledger):
//
//   1. Account menu: the organization and your role instead of the plan name; "Help" (the help
//      site on the Drive host) and "Guided start" (when the first-run guide is there).
//   2. Storage full: administrators raise the quota under Organization > Users, members ask their
//      administrator (top banner, transfer manager). Organization > Users: "N of M seats in use",
//      and who to ask for more, instead of "Get more licenses"; the same in the "Couldn't create
//      accounts" dialog.
//   3. Sign-in and sign-up: FSS wording ("Sign in with your organization account", "Stay signed in",
//      no "New to Proton?", no "Proton. Privacy by default."), no plan selector on sign-up, the FSS
//      lockup, and "Stay signed in" unticked until someone ticks it.
//   4. Drive's abuse report becomes "Report to administrator", in words that say who gets it and
//      what it holds; Settings > Privacy > Data collection becomes a statement of what is true.
//   5. Computers and "Get the apps": an FSS card, without Proton's download links or the request
//      to proton.me for their versions.
//   6. The names: Proton's product constants become FSS's (BRAND_NAME "FSS", "FSS Drive", "FSS
//      Calendar", ...) unless brand.mjs already set a brand, and the organization pages are renamed
//      ("Organization profile", "Password rules").
//
// Copy only, plus the one sign-in default above and the report dialog's two fields that the server
// does not keep: no change to encryption, keys, sign-in flows or API calls.
//
// Usage: node web/scripts/fss-parts.mjs <path-to-WebClients>
//        node web/scripts/fss-parts.mjs <path-to-WebClients> --check   (fails when a patch was skipped)
// Run after ledger.mjs (it uses Ledger's components and tokens) and before add-arabic.mjs. Like the
// other patch scripts, a patch whose upstream code moved is skipped with a warning; patches are
// idempotent.
import { copyFileSync, existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const [root, ...flags] = process.argv.slice(2);
if (!root) {
    console.error('usage: fss-parts.mjs <path-to-WebClients> [--check]');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));
const parts = join(here, '../fss-parts');

let applied = 0;
let skipped = 0;
const has = (file) => existsSync(join(root, file));
const read = (file) => readFileSync(join(root, file), 'utf8');
const write = (file, text) => {
    mkdirSync(dirname(join(root, file)), { recursive: true });
    writeFileSync(join(root, file), text);
};
/** Replaces from (a string, or a RegExp) with to; skipped with a warning when from is not there. */
const patch = (file, from, to, what, { done } = {}) => {
    if (!has(file)) {
        console.warn(`fss-parts: ${file}: not found, ${what} not patched`);
        skipped++;
        return;
    }
    const text = read(file);
    if ((done ?? (typeof to === 'string' ? to : null)) && text.includes(done ?? to)) {
        return; // already applied
    }
    const found = from instanceof RegExp ? from.test(text) : text.includes(from);
    if (!found) {
        console.warn(`fss-parts: ${file}: ${what} not patched, the code changed`);
        skipped++;
        return;
    }
    write(file, text.replace(from, to));
    applied++;
};
/** Adds an import line after the file's ttag import (or first import). */
const addImport = (file, line) => {
    if (!has(file)) {
        return;
    }
    const text = read(file);
    if (text.includes(line)) {
        return;
    }
    const anchor = /^import \{ c(, msgid)? \} from 'ttag';\n/m.exec(text) || /^import [^\n]*\n/m.exec(text);
    if (!anchor) {
        console.warn(`fss-parts: ${file}: no import to add ${line} after`);
        skipped++;
        return;
    }
    const at = anchor.index + anchor[0].length;
    write(file, `${text.slice(0, at)}${line}\n${text.slice(at)}`);
};
/** Makes a component render `element` instead: a return as the first statement of its body. */
const renderInstead = (file, signature, element, what) => {
    const marker = `return ${element}; // fss-parts`;
    patch(file, signature, (m) => `${m}\n    ${marker}`, what, { done: marker });
};
const fssImport = (name, names) => `import { ${names} } from '@proton/components/components/fss/${name}';`;

// ---------------------------------------------------------------------------------------------
// 0. The components and the stylesheet.
mkdirSync(join(root, 'packages/components/components/fss'), { recursive: true });
const components = readdirSync(join(parts, 'components')).filter((f) => f.endsWith('.tsx'));
for (const name of components) {
    copyFileSync(join(parts, 'components', name), join(root, 'packages/components/components/fss', name));
}
{
    const anchor = '        "./components/logo/Logo": "./components/logo/Logo.tsx",\n';
    const entries = components.map((n) => `        "./components/fss/${n.replace(/\.tsx$/, '')}": "./components/fss/${n}",\n`).join('');
    patch('packages/components/package.json', anchor, anchor + entries, 'package exports', { done: entries });
}
copyFileSync(join(parts, 'fss-parts.scss'), join(root, 'packages/styles/scss/_fss-parts.scss'));
{
    const anchor = '        "./scss/proton-drive": "./scss/_proton-drive.scss",\n';
    const entry = '        "./scss/fss-parts": "./scss/_fss-parts.scss",\n';
    patch('packages/styles/package.json', anchor, anchor + entry, 'styles package export', { done: entry });
}
for (const app of ['drive', 'account', 'calendar']) {
    const file = `applications/${app}/src/app/app.scss`;
    if (!has(file)) {
        continue;
    }
    const ledgerUse = "@use '~@proton/styles/scss/ledger';";
    patch(file, ledgerUse, `${ledgerUse}\n@use '~@proton/styles/scss/fss-parts';`, `${app} stylesheet`, {
        done: "@use '~@proton/styles/scss/fss-parts';",
    });
}

// ---------------------------------------------------------------------------------------------
// 6 (first, the rest reads these). Product names. Without BRAND_DOMAIN, brand.mjs does not run and
// every "${BRAND_NAME}" and app name in Proton's copy reads "Proton": "Proton Drive", "Proton
// Account", "New to Proton?", "Share with Proton users". The message IDs keep the constant's name,
// so Proton's Arabic still applies. A brand set by brand.mjs (BRAND_NAME) is left alone.
{
    const file = 'packages/shared/lib/constants.ts';
    if (has(file) && read(file).includes("export const BRAND_NAME = 'Proton';")) {
        let text = read(file).replace("export const BRAND_NAME = 'Proton';", "export const BRAND_NAME = 'FSS';");
        text = text.replace(/= PROTON_APPS\.(\w+)\.name;/g, (_, app) => `= \`\${BRAND_NAME} \${PROTON_APPS.${app}.shortName}\`;`);
        text = text.replace("const VERIFY_APP_NAME = 'Proton Verify';", 'const VERIFY_APP_NAME = `${BRAND_NAME} Verify`;');
        write(file, text);
        applied++;
    }
}

// The page title, the installed app's name and the link preview come from each app's
// favicon.config.js ("Proton Drive", "Proton"), not from the constants.
for (const [app, name, description] of [
    ['drive', 'FSS Drive', 'End-to-end encrypted file storage and sharing for your organization.'],
    ['account', 'FSS', 'Sign in to FSS and manage your account.'],
    ['calendar', 'FSS Calendar', 'Your calendar on FSS.'],
    ['verify', 'FSS Verification', 'FSS verification.'],
]) {
    const file = `applications/${app}/favicon.config.js`;
    if (!has(file) || !/appName: 'Proton[^']*'/.test(read(file))) {
        continue; // not in this checkout, or branded already
    }
    const text = read(file)
        .replace(/appName: 'Proton[^']*'/, `appName: '${name}'`)
        .replace(/appDescription:\s*'[^']*'/, `appDescription: '${description}'`);
    write(file, text);
    applied++;
}

// ---------------------------------------------------------------------------------------------
// 1. Account menu.
{
    const file = 'packages/components/containers/heading/UserDropdownContent.tsx';
    addImport(file, "import { FssAccountMenuLinks, FssOrgIdentity } from '../../components/fss/FssAccountMenu';");
    // Both layouts (phone and desktop) show the organization's name alone; it becomes name and role.
    patch(
        file,
        /\{info\.organizationName \? \(\s*<span\s+className="text-ellipsis[^"]*"\s+title=\{info\.organizationName\}\s+data-testid="userdropdown:label:org-name"\s*>\s*\{info\.organizationName\}\s*<\/span>\s*\) : null\}/g,
        '<FssOrgIdentity organizationName={info.organizationName} />',
        'org name and role',
        { done: '<FssOrgIdentity organizationName={info.organizationName} />' }
    );
    // Proton's footer (Help and feedback, Refer a friend, Shop) is hidden by minimal.mjs.
    patch(
        file,
        '                <UserDropdownFooter />\n',
        '                <UserDropdownFooter />\n                <FssAccountMenuLinks onClose={closeUserDropdown} />\n',
        'Help and Guided start'
    );
}

// ---------------------------------------------------------------------------------------------
// 2. Storage full, seats.
{
    const file = 'packages/components/containers/topBanners/StorageTopBanner/StorageUpgradeCta.tsx';
    addImport(file, "import { FssStorageCta } from '../../../components/fss/FssStorage';");
    renderInstead(file, 'export const StorageUpgradeCta = () => {', '<FssStorageCta />', 'storage banner: raise the quota or ask');
    const helper = 'packages/components/containers/topBanners/StorageTopBanner/helperStorageBanner.tsx';
    patch(
        helper,
        /c\('storage_split: info'\)\s*\.jt`To continue using \$\{BRAND_NAME\} products, free up space or \$\{upgrade\}`/g,
        "c('vd:Parts').jt`To keep uploading and saving files, free up space or ${upgrade}`",
        'storage banner sentence'
    );
}
{
    const file = 'applications/drive/src/app/sections/transferManager/connectedComponents/TransferManagerBanner.tsx';
    addImport(file, fssImport('FssStorage', 'FssStorageFullBanner'));
    renderInstead(
        file,
        'export const TransferManagerBanner = ({ type, onAction, className, subscription }: TransferManagerBannerProps) => {',
        '<FssStorageFullBanner className={className} onAction={onAction} />',
        'transfer manager: out of storage'
    );
}
{
    const file = 'packages/settings/src/containers/members/UsersAndAddressesSection/UserAndAddressesSectionIntro.tsx';
    addImport(file, fssImport('FssSeats', 'FssSeatsIntro'));
    renderInstead(file, 'const UserAndAddressesSectionIntro = ({ onOpenNewDomainModal }: Props) => {', '<FssSeatsIntro />', 'seats card');
}
patch(
    'packages/settings/src/containers/members/multipleUserCreation/CreateUserAccountsModal/OrganizationCapacityErrorModal.tsx',
    /const upgradeLink = \(\s*<SettingsLink path=\{link\} key="upgrade-plan-key">\{c\('Link'\)\.t`Upgrade your plan`\}<\/SettingsLink>\s*\);/,
    // "Contact your FSS provider to add more users, or remove some user accounts to free up space."
    "const upgradeLink = c('vd:Parts').t`Contact your FSS provider`;\n    void link;\n    void SettingsLink;",
    'seat limit: contact your provider'
);

// ---------------------------------------------------------------------------------------------
// 3. Sign-in and sign-up.
const signIn = 'applications/account/src/app/public-app/sign-in';
patch(
    `${signIn}/steps/credentials/SignInFormHeader.tsx`,
    'const subTitle = useTestflightSubTitle() ?? (continueTo || c(\'Info\').t`Enter your ${BRAND_NAME} Account details.`);',
    "const subTitle = useTestflightSubTitle() ?? (void continueTo, void BRAND_NAME, c('vd:Parts').t`Use your organization account.`);",
    'sign-in subtitle'
);
patch(
    `${signIn}/steps/credentials/fields/SignUpPrompt.tsx`,
    'c(\'Go to sign up\').jt`New to ${BRAND_NAME}? ${signUp}`',
    "(void BRAND_NAME, c('vd:Parts').jt`Have an invitation? ${signUp}`)",
    'sign-up prompt'
);
patch(
    `${signIn}/steps/credentials/fields/StaySignedInCheckbox.tsx`,
    "{c('Label').t`Keep me signed in`}",
    "{c('vd:Parts').t`Stay signed in`}",
    'stay signed in label'
);
patch(
    `${signIn}/steps/credentials/fields/StaySignedInCheckbox.tsx`,
    "{c('Info').jt`Recommended on trusted devices. ${learnMoreLink}`}",
    "{(void learnMoreLink, c('vd:Parts').t`Only on a device that is yours. Leave it off on a shared computer.`)}",
    'stay signed in hint'
);
// SECURITY-RELEVANT DEFAULT (web/fss-parts/README.md): "Stay signed in" starts unticked where the
// box is shown (Ledger decision 14). Proton starts it ticked. Where the page hides the box (an app
// that asks for it hidden, or a short-lived sign-in) the value stays Proton's.
patch(
    `${signIn}/steps/credentials/screens/AutoScreen.tsx`,
    'const staySignedIn = useStaySignedIn(initialPersistentValue);',
    'const staySignedIn = useStaySignedIn(showRememberCheckbox ? false : initialPersistentValue);',
    'stay signed in unticked'
);
// "Proton. Privacy by default." under the sign-in, sign-up and other public pages.
for (const file of [
    'applications/account/src/app/public-app/layout/LayoutFooter.tsx',
    'applications/account/src/app/public-app/components/PublicFooter.tsx',
    'applications/account/src/app/public-app/single-signup-v2/Layout.tsx',
]) {
    patch(
        file,
        /c\('Footer'\)\.t`\$\{BRAND_NAME\}\. Privacy by default\.`/,
        "(void BRAND_NAME, c('vd:Parts').t`FSS · Files are encrypted on your device before they are uploaded.`)",
        'footer line'
    );
}
// Sign-up: no plan selector (the free plan's card, "CHF 0", the Swiss feature strip), the same
// patch brand.mjs makes for a branded build.
patch(
    'applications/account/src/app/public-app/single-signup-v2/Step1.tsx',
    'let hasPlanSelector =\n        !model.planParameters?.defined &&',
    'let hasPlanSelector =\n        false &&\n        !model.planParameters?.defined &&',
    'sign-up plan selector',
    { done: 'let hasPlanSelector =\n        false &&' }
);
patch(
    'applications/account/src/app/public-app/single-signup-v2/Step1.tsx',
    /c\('drive_signup_2023: Title'\)\s*\.t`Create a free \$\{DRIVE_APP_NAME\} account to securely access the file`/,
    "(void DRIVE_APP_NAME, c('vd:Parts').t`Create your FSS account to open the shared file`)",
    'sign-up title for a shared file'
);
{
    const file = 'applications/account/src/app/public-app/single-signup-v2/drive/configuration.tsx';
    patch(
        file,
        "const title = c('drive_signup_2024: Info').t`Secure cloud storage that gives you control of your data`;",
        "const title = c('vd:Parts').t`Join your organization on FSS`;",
        'sign-up headline'
    );
    // The FSS lockup and the host under it, like the sign-in page (ledger.mjs).
    patch(
        file,
        'const logo = <DriveLogo />;',
        `const logo = (
        <span className="ledger-signin-brand">
            <LedgerLockup />
            <span className="ledger-host ledger-v">{window.location.host}</span>
        </span>
    );
    void DriveLogo;`,
        'sign-up lockup'
    );
    addImport(file, "import { LedgerLockup } from '@proton/components/components/ledger/LedgerLockup';");
}

// ---------------------------------------------------------------------------------------------
// 4. Report to administrator; data collection.
{
    // The server writes a report to its log for the people who run it (internal/server/extras.go,
    // reportAbuse): the item, the reason, the share. It does not keep the reporter's email or
    // comment, so the dialog no longer asks for them.
    const file = 'applications/drive/src/app/modals/ReportAbuseModal/ReportAbuseModalView.tsx';
    patch(
        file,
        /const INFO_TEXT = c\('Info'\)\.t`Use this form to notify us of inappropriate, illegal,\s*or otherwise malicious shared files\. You are about to report:`;/,
        "const INFO_TEXT = c('vd:Parts').t`Tell the administrators who run this server about a file that should not be here. The report names this file and the reason you choose.`;",
        'report: who gets it'
    );
    patch(file, "<ModalTwoHeader title={c('Action').t`Submit report`} />", "<ModalTwoHeader title={c('vd:Parts').t`Report to administrator`} />", 'report: title');
    patch(file, "placeholder={c('Label').t`Select type of abuse`}", "placeholder={c('vd:Parts').t`Choose a reason`}", 'report: reason');
    patch(file, "label={c('Label').t`Category`}", "label={c('vd:Parts').t`Reason`}", 'report: reason label');
    patch(
        file,
        /(\n(\s*)<div className="mb-2">\s*<InputFieldTwo\s+data-testid="report-abuse-email"[\s\S]*?<\/div>\s*<div className="mb-2">\s*<InputFieldTwo\s+as=\{TextAreaTwo\}[\s\S]*?\n\2<\/div>)/,
        (m, block, indent) => `\n${indent}{/* fss-parts: not kept by the server */ false && (\n${indent}<>${block}\n${indent}</>)}`,
        'report: no email or comment',
        { done: 'fss-parts: not kept by the server' }
    );
    patch(
        file,
        'const requiresAdditionalValidation =\n        CATEGORIES_WITH_EMAIL_VERIFICATION',
        'const requiresAdditionalValidation =\n        false &&\n        CATEGORIES_WITH_EMAIL_VERIFICATION',
        'report: no email check',
        { done: 'const requiresAdditionalValidation =\n        false &&' }
    );
    for (const f of [
        'applications/drive/src/app/sections/commonButtons/ReportAbuseButton.tsx',
        'applications/drive/src/app/modals/RevisionsModal/revisions/ContextMenuButtons/RevisionReportAbuseButton.tsx',
    ]) {
        if (has(f) && read(f).includes("c('Action').t`Report abuse`")) {
            write(f, read(f).split("c('Action').t`Report abuse`").join("c('vd:Parts').t`Report to administrator`"));
            applied++;
        }
    }
    const pub = 'applications/drive/src/app/sections/publicPage/ReportAbuseButton.tsx';
    if (has(pub) && read(pub).includes("c('Action').t`Report an issue`")) {
        write(pub, read(pub).split("c('Action').t`Report an issue`").join("c('vd:Parts').t`Report this file`"));
        applied++;
    }
}
{
    const file = 'packages/components/containers/privacy/PrivacySection.tsx';
    addImport(file, "import { FssDataCollectionStatement } from '../../components/fss/FssDataCollection';");
    renderInstead(
        file,
        'const PrivacySection = () => {',
        '(\n        <SettingsSectionWide>\n            <FssDataCollectionStatement />\n        </SettingsSectionWide>\n    )',
        'data collection statement'
    );
}

// ---------------------------------------------------------------------------------------------
// 5. Computers and "Get the apps": no download links, no request to proton.me.
{
    const file = 'applications/drive/src/app/legacy/components/sections/Devices/EmptyDevices.tsx';
    addImport(file, fssImport('FssApps', 'FssComputersEmpty'));
    renderInstead(file, 'const EmptyDevices: FC<Props> = () => {', '<FssComputersEmpty />', 'empty Computers page');
}
{
    const file = 'applications/drive/src/app/modals/DownloadAppModal/useDownloadAppModal.tsx';
    addImport(file, fssImport('FssApps', 'FssAppsModal'));
    renderInstead(file, 'function DownloadAppModal({ ...modalProps }: ModalStateProps) {', '<FssAppsModal {...modalProps} />', 'Get the apps dialog');
}

// ---------------------------------------------------------------------------------------------
// 6a. Claims that the FSS name made ours. With BRAND_NAME "FSS", Proton's "Proton's end-to-end
//     encryption means only you can unlock your data" reads as an FSS claim, and it is not true of
//     an account the organization manages (its administrators hold a copy of the keys). The recovery
//     pages also promised "emails, files, and passwords" back: there is no mail or password manager.
{
    const file = 'packages/settings/src/containers/account/routes.ts';
    patch(
        file,
        /c\('Description'\)\s*\.t`\$\{BRAND_NAME\}'s end-to-end encryption means only you can unlock your data\. Set up recovery options now to ensure you never lose access\.`/,
        "c('vd:Parts').t`Your files are end-to-end encrypted, so a forgotten password can lock you out of them. Set up a way to recover them now.`",
        'Recovery page description'
    );
    const score = 'packages/account-recovery/recovery/RecoveryScoreBanner/recoveryScoreState.ts';
    for (const [from, to] of [
        [
            "c('Recovery score')\n                .t`Your account has no recovery options set up. If you lose your password, you'll permanently lose access to your emails, files, and passwords.`",
            "c('vd:Parts').t`Your account has no recovery options set up. If you lose your password, you'll permanently lose access to your files.`",
        ],
        [
            "c('Recovery score')\n                .t`Your recovery setup is barely there. If you lose your password, you could permanently lose access to your emails, files, and passwords.`",
            "c('vd:Parts').t`Your recovery setup is barely there. If you lose your password, you could permanently lose access to your files.`",
        ],
        [
            "c('Recovery score')\n                .t`You're still at high risk. If you forget your password, you could permanently lose your emails, files, and passwords.`",
            "c('vd:Parts').t`You're still at high risk. If you forget your password, you could permanently lose your files.`",
        ],
        [
            "c('Recovery score')\n                .t`Your recovery setup is incomplete. A forgotten password could still mean losing access to your emails, files, and passwords.`",
            "c('vd:Parts').t`Your recovery setup is incomplete. A forgotten password could still mean losing access to your files.`",
        ],
        [
            "c('Recovery score')\n                .t`Your account isn't fully protected. A forgotten password could still mean losing access to your emails, files, and passwords.`",
            "c('vd:Parts').t`Your account isn't fully protected. A forgotten password could still mean losing access to your files.`",
        ],
        [
            "c('Recovery score')\n                .t`You're partly there, but not safe yet. A forgotten password could still mean losing your emails, files, and passwords.`",
            "c('vd:Parts').t`You're partly there, but not safe yet. A forgotten password could still mean losing your files.`",
        ],
    ]) {
        patch(score, from, to, 'recovery score: files, not emails and passwords');
    }
    const sub = 'packages/settings/src/containers/account/recovery/recoverySubpages';
    patch(
        `${sub}/DeviceBasedRecoverySubpage.tsx`,
        "c('Info')\n                            .t`Enabling the data backup on this device will restore access to emails, contacts, files, passwords, and any other encrypted data on your account after a password reset, simply by signing in on this device.`",
        "c('vd:Parts').t`Enabling the data backup on this device will restore access to your files, contacts, calendars and any other encrypted data on your account after a password reset, simply by signing in on this device.`",
        'device backup: what it restores'
    );
    patch(
        `${sub}/RecoveryFileSubpage.tsx`,
        "c('Info')\n                            .t`Your recovery file will restore access to emails, contacts, files, passwords, and any other encrypted data on your account after a password reset.`",
        "c('vd:Parts').t`Your recovery file will restore access to your files, contacts, calendars and any other encrypted data on your account after a password reset.`",
        'recovery file: what it restores'
    );
}

// ---------------------------------------------------------------------------------------------
// 6. Organization pages: their names.
{
    const file = 'packages/settings/src/containers/organization/routes.ts';
    patch(file, ": c('Title').t`Multi-user support`;", ": c('vd:Parts').t`Organization profile`;", 'Organization profile');
    patch(
        file,
        "const subSectionTitle = isPartOfFamily ? '' : c('Title').t`Activate multi-user support`;",
        "const subSectionTitle = isPartOfFamily ? '' : c('vd:Parts').t`Organization profile`;",
        'Organization profile section'
    );
    patch(file, "text: c('Title').t`${BRAND_NAME} Account password rules`,", "text: c('vd:Parts').t`Password rules`,", 'Password rules');
}

console.log(`fss-parts: ${applied} changes, ${skipped} skipped`);
if (flags.includes('--check') && skipped) {
    process.exit(1);
}
