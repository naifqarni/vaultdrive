#!/usr/bin/env node
// Settings and Organization pages of the Account app in the Ledger look (web/ledger, the design
// review's FINAL.md decisions 5, 10, 11, 13 and 22), with FSS wording where Proton's spoke of
// Proton's products:
//
//   - web/settings-look/settings-look.scss in the Account app: one page width, section titles,
//     hairline cards, compact 34px rows in the organization tables, ink primary buttons, neutral
//     row actions, no red outside a confirm step (the recovery score's "critical" becomes the
//     warning tone, its button ink).
//   - The band on every Organization page (web/settings-look/components/VdAdminBand.tsx): the
//     person acts as an administrator, and what they do here is recorded in the organization's log
//     (true: internal/server/audit.go lists those routes, member.admin_sign_in included).
//   - Users: the recovery-gap banner with "Send a reminder" (VdRecoveryGap.tsx; the server's
//     overview count and reminder route), and the seat line without Proton's "Get more licenses".
//   - Sessions ("Where you are signed in"): Device and Signed in, "Sign out" as a neutral row
//     action, "Sign out of all other sessions" with the red only in its confirm step, and the
//     fact that signing a session out deletes the key that browser keeps to unlock the account
//     (internal/server/account_sessions.go, endSession deletes session_info with client_key).
//     Proton's "Sessions expire after 60 days of inactivity" was not true of this server (90 days
//     by default, shorter by the organization's session policy) and is gone.
//   - Proton's names in the page copy: "Proton users", "Proton password", "Proton services",
//     "Multi-user support", "Proton Account password rules", "Your organization's emails...",
//     "emails, files, and passwords" (recovery score), the "Proton Drive" nav header.
//   - The Settings nav shows no "Upgrade" badge (Proton's upsell diamond next to Activity monitor,
//     from the plan's isPassB2BWithoutActivityMonitor entitlement).
//   - Access control (which Proton apps members may use: Mail, VPN, Pass, Lumo, Wallet, Meet) is
//     not offered: none of those apps exist here.
//
// New text is in the context vd:Settings (web/locales/ar_SA.json), shown in the Account app.
// Presentation and copy only: no data, encryption or API logic changes; the two calls the banner
// makes are the ones the Overview page already makes.
//
// Usage: node web/scripts/settings-look.mjs <path-to-WebClients>
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const look = join(here, '../settings-look');

/** vaultdrive's message in the vd:Settings context, as source text. */
export const vd = (text) => ["c('vd:Settings')", '.t`', text, '`'].join('');

// ---------------------------------------------------------------------------------------------
// The text patches: [file, from, to, what]. Each is applied once; a moved upstream is reported.
const orgRoutes = 'packages/settings/src/containers/organization/routes.ts';
const accountRoutes = 'packages/settings/src/containers/account/routes.ts';
const sessions = 'packages/components/containers/sessions/SessionsSection.tsx';
const sessionAction = 'packages/components/containers/sessions/SessionAction.tsx';
const scoreState = 'packages/account-recovery/recovery/RecoveryScoreBanner/recoveryScoreState.ts';
const router = 'packages/settings/src/containers/organization/OrganizationSettingsRouter.tsx';
const users = 'packages/settings/src/containers/members/UsersAndAddressesSection/UsersAndAddressesSection.tsx';
const usersIntro = 'packages/settings/src/containers/members/UsersAndAddressesSection/UserAndAddressesSectionIntro.tsx';

export const patches = [
    // Account and password
    [
        'packages/settings/src/containers/account/UsernameSection.tsx',
        'subtitle={c(\'Info\').t`Your profile and changes to it will be visible to other ${BRAND_NAME} users.`}',
        `subtitle={${vd('Your name as the people you share with and your organization see it.')}}`,
        'user profile line',
    ],
    [
        'packages/components/containers/account/PasswordsSection.tsx',
        "subtitle={c('Info')\n                            .t`Choose a strong ${BRAND_NAME} password and don’t reuse it for other accounts.`}",
        `subtitle={${vd('Use a strong password you use nowhere else. It never leaves this device: the server only checks a proof of it.')}}`,
        'password line',
    ],
    [
        'packages/components/containers/account/passwordReminders/PasswordRemindersSettings.tsx',
        "{c('Info')\n                                .t`Periodically prompts you to verify your ${BRAND_NAME} password to ensure you don't forget it. You'll be asked less frequently over time.`}",
        `{${vd("Asks you now and then to type your password, so you don't forget it. You are asked less often over time.")}}`,
        'password check-in line',
    ],
    // Language and time, Appearance
    [
        'packages/components/containers/general/LanguageAndTimeSection.tsx',
        "{c('Info').t`Your default language and time for ${BRAND_NAME} services.`}",
        `{${vd('Your language and time format in every FSS app.')}}`,
        'language line',
    ],
    [
        'packages/components/containers/themes/ThemesSection.tsx',
        "subtitle={c('Info').t`Customize the look and feel of ${BRAND_NAME} applications.`}",
        `subtitle={${vd('How the FSS apps look on this account.')}}`,
        'theme line',
    ],
    [
        'packages/components/containers/account/AccessibilitySection.tsx',
        "subtitle={c('Info').t`Improve your ${BRAND_NAME} experience by adapting the application to your needs.`}",
        `subtitle={${vd('Adapt the apps to the way you read and work.')}}`,
        'accessibility line',
    ],
    // Recovery: Proton's page description promised that only the user can unlock the data; for
    // a member whose organization manages the keys, an administrator can too.
    [
        accountRoutes,
        "description: c('Description')\n            .t`${BRAND_NAME}'s end-to-end encryption means only you can unlock your data. Set up recovery options now to ensure you never lose access.`,",
        `description: ${vd("Your files are encrypted with keys that your password unlocks. A recovery phrase or a recovery file lets you unlock them again if you forget it.")},`,
        'recovery page description',
    ],
    [
        accountRoutes,
        "description: c('Description')\n                .t`This allows you to regain access to your ${BRAND_NAME} account but does not recover your encrypted data.`,",
        `description: ${vd('These let you back into your account. On their own they do not unlock your encrypted files.')},`,
        'password reset description',
    ],
    [
        'packages/settings/src/containers/account/recovery/recoverySubpages/shared/PasswordResetOptionRequiredWarning.tsx',
        "{c('Info').t`Data recovery requires a password reset option (email or SMS)`}",
        `{${vd('Data recovery needs a recovery email address first')}}`,
        'recovery warning without SMS',
    ],
    [
        'packages/settings/src/containers/account/recovery/recoverySubpages/shared/PasswordResetOptionRequiredWarning.tsx',
        "{c('Info').t`This data recovery method requires a password reset option (email or SMS)`}",
        `{${vd('This recovery method needs a recovery email address first')}}`,
        'recovery method warning without SMS',
    ],
    [accountRoutes, "text: c('Title').t`Session management`,", `text: ${vd('Where you are signed in')},`, 'sessions title'],
    [
        scoreState,
        "return c('Recovery score').t`Don’t get locked out of your ${BRAND_NAME} Account`;",
        `return ${vd("Don't get locked out of your files")};`,
        'recovery score title',
    ],
    [
        scoreState,
        "return c('Recovery score')\n                .t`Your account has no recovery options set up. If you lose your password, you'll permanently lose access to your emails, files, and passwords.`;",
        `return ${vd('Your account has no recovery method yet. If you forget your password, you could lose access to your files.')};`,
        'recovery score hint 0',
    ],
    [
        scoreState,
        "return c('Recovery score')\n                .t`Your recovery setup is barely there. If you lose your password, you could permanently lose access to your emails, files, and passwords.`;",
        `return ${vd('Your recovery setup has only just started. If you forget your password, you could lose access to your files.')};`,
        'recovery score hint 1',
    ],
    [
        scoreState,
        "return c('Recovery score')\n                .t`You're still at high risk. If you forget your password, you could permanently lose your emails, files, and passwords.`;",
        `return ${vd('Add a recovery phrase or a recovery file. If you forget your password, you could lose access to your files.')};`,
        'recovery score hint 2',
    ],
    [
        scoreState,
        "return c('Recovery score')\n                .t`Your recovery setup is incomplete. A forgotten password could still mean losing access to your emails, files, and passwords.`;",
        `return ${vd('Your recovery setup is incomplete. A forgotten password could still mean losing access to your files.')};`,
        'recovery score hint 3',
    ],
    [
        scoreState,
        "return c('Recovery score')\n                .t`Your account isn't fully protected. A forgotten password could still mean losing access to your emails, files, and passwords.`;",
        `return ${vd("Your account isn't fully covered yet. A forgotten password could still mean losing access to your files.")};`,
        'recovery score hint 4',
    ],
    [
        scoreState,
        "return c('Recovery score')\n                .t`You're partly there, but not safe yet. A forgotten password could still mean losing your emails, files, and passwords.`;",
        `return ${vd('You are partly covered. A forgotten password could still mean losing access to your files.')};`,
        'recovery score hint 5',
    ],
    [scoreState, "return { label: c('Recovery score').t`Critical`, tone: 'danger' };", `return { label: ${vd('Not set up')}, tone: 'warning' };`, 'recovery score label'],
    [scoreState, "return { label: c('Recovery score').t`Weak`, tone: 'danger' };", "return { label: c('Recovery score').t`Weak`, tone: 'warning' };", 'recovery score tone'],
    // Sessions (decision 13)
    [
        sessions,
        "<SettingsParagraph learnMoreUrl={getKnowledgeBaseUrl('/log-out-all-other-sessions')}>\n                    {c('Info')\n                        .t`Unless you sign out of your account or change your password, your session will remain active. Sessions expire after 60 days of inactivity.`}",
        `<SettingsParagraph>\n                    {${vd('Each browser and app signed in to your account. Signing out a session also deletes the key that browser keeps to unlock your account, so it has to sign in again with your password.')}}`,
        'sessions paragraph',
    ],
    [sessions, "title={c('Action').t`Revoke all other sessions`}", `title={${vd('Sign out of all other sessions')}}`, 'sign out all: title'],
    [
        sessions,
        "                        <Button\n                            color=\"norm\"\n                            onClick={() => {\n                                withLoadingRevokeAll(handleRevokeAllSessions()).catch(noop);\n                                confirmProps.onClose();\n                            }}\n                        >\n                            {c('Action').t`Revoke all other sessions`}\n                        </Button>,",
        `                        <Button\n                            color="danger"\n                            onClick={() => {\n                                withLoadingRevokeAll(handleRevokeAllSessions()).catch(noop);\n                                confirmProps.onClose();\n                            }}\n                        >\n                            {${vd('Sign out')}}\n                        </Button>,`,
        'sign out all: confirm button',
    ],
    [
        sessions,
        "{c('Info').t`Do you want to revoke all other sessions than the current one?`}",
        `{${vd('Every other browser and app signed in to your account is signed out and must sign in again. This one stays signed in.')}}`,
        'sign out all: confirm text',
    ],
    [
        sessions,
        "<Button shape=\"outline\" onClick={() => setConfirm(true)} loading={loadingRevokeAll}>\n                            {c('Action').t`Revoke all other sessions`}",
        `<Button shape="outline" onClick={() => setConfirm(true)} loading={loadingRevokeAll}>\n                            {${vd('Sign out of all other sessions')}}`,
        'sign out all: button',
    ],
    [
        sessions,
        "<TableHeader cells={[c('Title').t`App`, c('Title').t`Date`, c('Title').t`Action`]} />",
        `<TableHeader cells={[${vd('Device')}, ${vd('Signed in')}, '']} />`,
        'sessions table header',
    ],
    [sessions, "labels={[c('Title').t`App`, c('Title').t`Date`, '']}", `labels={[${vd('Device')}, ${vd('Signed in')}, '']}`, 'sessions table labels'],
    [sessions, 'createNotification({ text: c(\'Success\').t`Session revoked` });', `createNotification({ text: ${vd('Signed out')} });`, 'session signed out notice'],
    [sessions, 'createNotification({ text: c(\'Success\').t`Sessions revoked` });', `createNotification({ text: ${vd('Other sessions signed out')} });`, 'sessions signed out notice'],
    [sessions, '<Table hasActions responsive="cards">', '<Table hasActions responsive="cards" className="vd-sessions-table">', 'sessions table class'],
    [
        sessionAction,
        "return <Badge type=\"origin\" className=\"mr-0\">{c('Badge for user sessions table').t`Current session`}</Badge>;",
        `return <span className="vd-this-session">{${vd('This session')}}</span>;`,
        'this session tag',
    ],
    [sessionAction, "{c('Action for user session').t`Revoke`}", `{${vd('Sign out')}}`, 'session row action'],
    // Version history (Drive): Proton's names in the description; "Drive" as the nav header.
    [
        'packages/settings/src/containers/drive/routes.ts',
        "description: c('Info')\n                    .t`To ensure you don’t lose important data, ${DRIVE_APP_NAME} saves older versions of your files as you and your collaborators make changes. Select how long ${BRAND_NAME} should keep previous versions.`,",
        `description: ${vd('Drive keeps the older versions of a file as you and the people you share it with change it. Choose how long they are kept.')},`,
        'version history description',
    ],
    ['packages/settings/src/containers/drive/routes.ts', 'header: DRIVE_APP_NAME,', `header: ${vd('Drive')},`, 'Drive nav header'],
    // Organization
    [orgRoutes, ": c('Title').t`Multi-user support`;", `: ${vd('Organization profile')};`, 'organization profile name'],
    [orgRoutes, "text: c('Title').t`${BRAND_NAME} Account password rules`,", `text: ${vd('Password rules')},`, 'password rules title'],
    [orgRoutes, '            available: canShowAccessControl,', '            available: false && canShowAccessControl,', 'no access control page'],
    [
        'packages/organization/OrganizationPasswordSection.tsx',
        "{c('Info')\n                                .t`Your organization's emails are protected with end-to-end encryption using the organization key. This fingerprint can be used to verify that all administrators in your account have the same key.`}",
        `{${vd("The organization key protects the organization's copy of its managed members' keys. Compare this fingerprint with the other administrators to check that you all hold the same key.")}}`,
        'organization key line',
    ],
    [
        'packages/organization/OrganizationPasswordPoliciesSection.tsx',
        "{c('Info')\n                    .t`You can enforce the password rules members of your organization will use when they create or reset the password to their ${BRAND_NAME} Account.`}",
        `{${vd("The rules your organization's members must follow when they choose or reset their password.")}}`,
        'password rules line',
    ],
    [
        'packages/organization/OrganizationPasswordRemindersSection.tsx',
        "{c('Info')\n                    .t`Members are periodically prompted to verify their ${BRAND_NAME} password to ensure they don't forget it. Enforcing check-ins prevents members from turning them off.`}",
        `{${vd("Members are asked now and then to type their password, so they don't forget it. Requiring check-ins stops members from turning them off.")}}`,
        'password check-ins line (organization)',
    ],
    ['packages/organization/logs/B2BAuthLogsTable.tsx', "header: 'IP and ISP',", `header: ${vd('IP address')},`, 'activity monitor IP header'],
    // The event names the server sends in English, in the interface language (vdEventNames.ts).
    [
        'packages/organization/logs/EventCell.tsx',
        "<span className={clsx('flex-1', isB2B && 'color-norm')}>{description}</span>",
        "<span className={clsx('flex-1', isB2B && 'color-norm')}>{vdEventName(description)}</span>",
        'activity monitor event names',
    ],
    ['packages/organization/logs/EventCell.tsx', "import clsx from '@proton/utils/clsx';", "import clsx from '@proton/utils/clsx';\n\nimport { vdEventName } from './vdEventNames';", 'activity monitor event names import'],
    // The nav: no "Upgrade" badge on any entry.
    ['packages/components/components/sidebar/SettingsListItem.tsx', '    if (upgradeRequired) {\n        return (\n            <PromotionButton', '    if (upgradeRequired && false) {\n        return (\n            <PromotionButton', 'no upgrade badge in the nav'],
    // Users: the seat line without "Get more licenses", the recovery-gap banner.
    [
        usersIntro,
        '        const MoreLicenseButton = () => {\n',
        `        const MoreLicenseButton = () => {\n            if (Date.now() > 0) {\n                return <span className="color-weak">{${vd('To add seats, contact your provider.')}}</span>;\n            }\n`,
        'seat line without Get more licenses',
    ],
    [
        users,
        '            {organizationModals.info}\n',
        '            <VdRecoveryGap />\n            {organizationModals.info}\n',
        'recovery-gap banner',
    ],
    [
        users,
        "import UserAndAddressesSectionIntro from './UserAndAddressesSectionIntro';",
        "import UserAndAddressesSectionIntro from './UserAndAddressesSectionIntro';\nimport VdRecoveryGap from './VdRecoveryGap';",
        'recovery-gap banner import',
    ],
    // The band on every Organization page.
    [
        router,
        '    return (\n        <Switch>\n',
        `    return (\n        <div className="vd-admin-scope">\n        <VdAdminBand\n            name={organization?.Name}\n            activityHref={getIsSectionAvailable(activityMonitor) ? getSectionPath(path, activityMonitor) : undefined}\n        />\n        <Switch>\n`,
        'admin band',
    ],
    [router, '            {redirect}\n        </Switch>\n    );', '            {redirect}\n        </Switch>\n        </div>\n    );', 'admin band end'],
    [router, "import OutsideSharingPage from './OutsideSharingPage';", "import OutsideSharingPage from './OutsideSharingPage';\nimport VdAdminBand from './VdAdminBand';", 'admin band import'],
];

// Files copied into the checkout: [ours, theirs].
export const copies = [
    ['components/VdAdminBand.tsx', 'packages/settings/src/containers/organization/VdAdminBand.tsx'],
    ['components/VdRecoveryGap.tsx', 'packages/settings/src/containers/members/UsersAndAddressesSection/VdRecoveryGap.tsx'],
    ['components/vdEventNames.ts', 'packages/organization/logs/vdEventNames.ts'],
    ['settings-look.scss', 'applications/account/src/app/vd-settings-look.scss'],
];

/** The values a file imports (not its type-only imports). */
const importedNames = (text) => {
    const names = [];
    for (const m of text.matchAll(/^import\s+(?!type\s)([\s\S]+?)\s+from\s+['"][^'"]+['"];/gm)) {
        for (let part of m[1].split(/[,{}]/)) {
            part = part.trim();
            if (part && !part.startsWith('type ')) {
                names.push(part.includes(' as ') ? part.split(' as ')[1].trim() : part);
            }
        }
    }
    return names;
};
const uses = (text, name) => new RegExp(`\\b${name}\\b`).test(text.replace(/^import[^;]+;/gm, ''));

/**
 * Keeps a file's imports in use after its text changed: a name the old text used and the new one
 * no longer does gets a \`void\` statement, so the linters and the type check stay quiet.
 */
export const keepImports = (before, after) => {
    const gone = importedNames(after).filter((n) => uses(before, n) && !uses(after, n));
    if (!gone.length) {
        return after;
    }
    return `${after.trimEnd()}\n\n// vaultdrive (web/scripts/settings-look.mjs): no longer used by the text above\n${gone.map((n) => `void ${n};`).join('\n')}\n`;
};

/** Applies one patch to a text: the new text, the same text when already applied, or null when the code moved. */
export const apply = (text, from, to) => {
    if (text.includes(to)) {
        return text;
    }
    return text.includes(from) ? text.replace(from, to) : null;
};

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) {
    const root = process.argv[2];
    if (!root) {
        console.error('usage: settings-look.mjs <path-to-WebClients>');
        process.exit(2);
    }
    if (!existsSync(join(root, 'applications/account/src/app/app.scss'))) {
        process.exit(0); // a checkout without the Account app (the Docs pin)
    }
    let applied = 0;
    let skipped = 0;
    for (const [ours, theirs] of copies) {
        mkdirSync(dirname(join(root, theirs)), { recursive: true });
        copyFileSync(join(look, ours), join(root, theirs));
    }
    const originals = new Map();
    for (const [file, from, to, what] of patches) {
        const path = join(root, file);
        if (!existsSync(path)) {
            console.warn(`settings-look: ${file}: not found, ${what} not patched`);
            skipped++;
            continue;
        }
        const text = readFileSync(path, 'utf8');
        const out = apply(text, from, to);
        if (out === null) {
            console.warn(`settings-look: ${file}: ${what} not patched, the code changed`);
            skipped++;
            continue;
        }
        if (out !== text) {
            if (!originals.has(file)) {
                originals.set(file, text);
            }
            writeFileSync(path, out);
            applied++;
        }
    }
    for (const [file, before] of originals) {
        const path = join(root, file);
        writeFileSync(path, keepImports(before, readFileSync(path, 'utf8')));
    }
    // The stylesheet, after Ledger's.
    const scss = 'applications/account/src/app/app.scss';
    const text = readFileSync(join(root, scss), 'utf8');
    if (!text.includes("@use './vd-settings-look';")) {
        const uses = [...text.matchAll(/^@use [^\n]*;$/gm)];
        const at = uses.length ? uses[uses.length - 1].index + uses[uses.length - 1][0].length : 0;
        writeFileSync(join(root, scss), `${text.slice(0, at)}\n@use './vd-settings-look';${text.slice(at)}`);
        applied++;
    }
    console.log(`settings-look: ${applied} changes, ${skipped} skipped`);
    if (skipped) {
        process.exitCode = 0; // like the other look scripts: report, don't fail the build
    }
}
