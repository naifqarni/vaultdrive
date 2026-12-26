#!/usr/bin/env node
// The guided first use of Drive (web/first-use): a walkthrough of what protects a person's files,
// in place of Proton's onboarding dialog (theme picker and app downloads). It opens by itself on
// the first sign-in (while UserSettings.WelcomeFlag is 0, internal/server/account_settings.go) and
// again from "Take the tour again" in Drive's account menu, or any Drive address with ?tour.
//
//   - web/first-use/VdFirstUse.tsx, vdFirstUseSteps.ts and VdFirstUse.scss go next to Drive's
//     containers, and MainContainer renders the walkthrough inside the active-share context, so
//     it is there on every Drive page and its first upload goes into the open folder.
//   - Proton's own onboarding dialog no longer opens (DriveStartupModals).
//   - The account menu gets "Take the tour again" in Drive only.
//
// Usage: node web/scripts/first-use.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: first-use.mjs <path-to-WebClients>');
    process.exit(2);
}
const app = join(root, 'applications/drive/src/app');
if (!existsSync(app)) {
    console.log('first-use: no Drive app in this checkout');
    process.exit(0);
}
const here = dirname(fileURLToPath(import.meta.url));
const src = join(here, '../first-use');

let applied = 0;
let skipped = 0;
const patch = (file, from, to, what) => {
    const path = join(root, file);
    if (!existsSync(path)) {
        console.warn(`first-use: ${file} is not in this checkout, ${what} not patched`);
        skipped++;
        return;
    }
    const text = readFileSync(path, 'utf8');
    if (text.includes(to)) {
        return; // already applied
    }
    if (!text.includes(from)) {
        console.warn(`first-use: ${file}: ${what} not patched, the code changed`);
        skipped++;
        return;
    }
    writeFileSync(path, text.replace(from, () => to));
    applied++;
};

for (const name of ['VdFirstUse.tsx', 'vdFirstUseSteps.ts', 'VdFirstUse.scss']) {
    copyFileSync(join(src, name), join(app, 'containers', name));
}

const drive = 'applications/drive/src/app';
patch(
    `${drive}/containers/MainContainer.tsx`,
    "import ModalsChildren from '@proton/components/containers/modals/Children';",
    "import ModalsChildren from '@proton/components/containers/modals/Children';\nimport VdFirstUse from './VdFirstUse';",
    'import'
);
patch(
    `${drive}/containers/MainContainer.tsx`,
    '        <ActiveShareProvider defaultShareRoot={rootShare}>\n            <ModalsChildren />\n',
    '        <ActiveShareProvider defaultShareRoot={rootShare}>\n            <ModalsChildren />\n            <VdFirstUse />\n',
    'walkthrough'
);
patch(
    `${drive}/legacy/components/modals/DriveStartupModals.tsx`,
    '        showModal: !welcomeFlags.isDone,\n        activateModal: () => setModal(true),\n        component: renderModal ? <DriveOnboardingModal {...modal} /> : null,',
    '        // vaultdrive: the guided first use (VdFirstUse) replaces this dialog.\n        showModal: false && !welcomeFlags.isDone,\n        activateModal: () => setModal(true),\n        component: renderModal ? <DriveOnboardingModal {...modal} /> : null,',
    "Proton's onboarding dialog"
);
patch(
    'packages/components/containers/heading/UserDropdownContent.tsx',
    `                    <Button
                        shape="outline"
                        color={
                            (showSwitchAccountButton && !accountSessions.hasList) || showSettingsButton`,
    `                    {APP_NAME === APPS.PROTONDRIVE ? (
                        <Button
                            shape="outline"
                            color="weak"
                            fullWidth
                            onClick={() => {
                                closeUserDropdown();
                                window.dispatchEvent(new CustomEvent('vd:first-use'));
                            }}
                            data-testid="userdropdown:button:tour"
                        >
                            {c('vd:FirstUse').t\`Take the tour again\`}
                        </Button>
                    ) : null}

                    <Button
                        shape="outline"
                        color={
                            (showSwitchAccountButton && !accountSessions.hasList) || showSettingsButton`,
    'Take the tour again'
);

console.log(`first-use: ${applied} patches applied${skipped ? `, ${skipped} skipped` : ''}`);
