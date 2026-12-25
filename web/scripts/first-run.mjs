#!/usr/bin/env node
// The guided start (web/first-run): FSS's first-use walkthrough in place of Proton's welcome
// dialogs. Five screens: whose server this is, how files are protected, the person's way back in,
// sharing, and bringing files in. It opens once per person, on their first sign-in in Drive or
// Calendar (the account's welcome flag on the server, which Proton's dialogs used too), and again
// from openGuidedStart() (the account menu's "Take the tour") or a ?tour=start link.
//
// Changes:
//   - the guide and its host are copied to packages/components/containers/vdFirstRun and exported;
//   - Drive: Proton's "Welcome to Proton Drive" onboarding modal no longer opens, and
//     MainContainer mounts the guide's host instead;
//   - Calendar: the welcome dialog shown before the calendar opens is the guide; the host is
//     mounted too, so the guide can be opened again there;
//   - Account: the host is mounted (opened on request only), so the account menu works there too.
//
// Runs after org-setup.mjs: the guide waits while an administrator still has to create the
// organization's key, and Drive's host goes next to that notice.
//
// Usage: node web/scripts/first-run.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: first-run.mjs <path-to-WebClients>');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));
const src = join(here, '../first-run');

let applied = 0;
let skipped = 0;
const patch = (file, from, to, what) => {
    const path = join(root, file);
    if (!existsSync(path)) {
        console.warn(`first-run: ${file} is not in this checkout, ${what} not patched`);
        skipped++;
        return;
    }
    const text = readFileSync(path, 'utf8');
    if (text.includes(to)) {
        return;
    }
    if (!text.includes(from)) {
        console.warn(`first-run: ${file}: ${what} not patched, the code changed`);
        skipped++;
        return;
    }
    writeFileSync(path, text.replace(from, () => to));
    applied++;
};

// The guide, in @proton/components.
const dest = join(root, 'packages/components/containers/vdFirstRun');
mkdirSync(dest, { recursive: true });
for (const name of ['VdGuidedStart.tsx', 'VdGuidedStart.scss', 'VdGuidedStartHost.tsx', 'guidedStart.ts']) {
    copyFileSync(join(src, name), join(dest, name));
}
{
    const path = join(root, 'packages/components/package.json');
    const pkg = JSON.parse(readFileSync(path, 'utf8'));
    if (pkg.exports && typeof pkg.exports === 'object') {
        Object.assign(pkg.exports, {
            './containers/vdFirstRun/VdGuidedStart': './containers/vdFirstRun/VdGuidedStart.tsx',
            './containers/vdFirstRun/VdGuidedStartHost': './containers/vdFirstRun/VdGuidedStartHost.tsx',
            './containers/vdFirstRun/guidedStart': './containers/vdFirstRun/guidedStart.ts',
        });
        writeFileSync(path, JSON.stringify(pkg, null, 4) + '\n');
    }
}

// Drive: Proton's onboarding modal (welcome, theme, invite steps) stays shut; the host replaces it.
patch(
    'applications/drive/src/app/legacy/components/modals/DriveStartupModals.tsx',
    '        showModal: !welcomeFlags.isDone,\n        activateModal: () => setModal(true),\n        component: renderModal ? <DriveOnboardingModal',
    '        // vaultdrive (web/scripts/first-run.mjs): the guided start (VdGuidedStartHost) welcomes people.\n        showModal: false && !welcomeFlags.isDone,\n        activateModal: () => setModal(true),\n        component: renderModal ? <DriveOnboardingModal',
    "Drive's welcome modal"
);
patch(
    'applications/drive/src/app/containers/MainContainer.tsx',
    "import TrashContainer from './TrashContainer';",
    "import TrashContainer from './TrashContainer';\nimport VdGuidedStartHost from '@proton/components/containers/vdFirstRun/VdGuidedStartHost';",
    'Drive host import'
);
patch(
    'applications/drive/src/app/containers/MainContainer.tsx',
    '            <ModalsChildren />\n            <VdOrgSetupNotice />\n',
    '            <ModalsChildren />\n            <VdOrgSetupNotice />\n            <VdGuidedStartHost app="drive" />\n',
    'Drive host'
);

// Calendar: the guide is the welcome shown before the calendar opens.
patch(
    'applications/calendar/src/app/containers/setup/CalendarOnboardingContainer.tsx',
    "import CalendarOnboardingModal from '../../components/onboarding/CalendarOnboardingModal';",
    "import VdGuidedStart from '@proton/components/containers/vdFirstRun/VdGuidedStart';",
    'Calendar guide import'
);
patch(
    'applications/calendar/src/app/containers/setup/CalendarOnboardingContainer.tsx',
    '            <CalendarOnboardingModal open onDone={onDone} />',
    '            <VdGuidedStart open app="calendar" onDone={onDone} />',
    'Calendar welcome'
);
patch(
    'applications/calendar/src/app/containers/calendar/MainContainerSetup.tsx',
    "import CalendarStartupModals from './CalendarStartupModals';",
    "import CalendarStartupModals from './CalendarStartupModals';\nimport VdGuidedStartHost from '@proton/components/containers/vdFirstRun/VdGuidedStartHost';",
    'Calendar host import'
);
patch(
    'applications/calendar/src/app/containers/calendar/MainContainerSetup.tsx',
    '                <CalendarStartupModals setModalOpen={(state) => setStartupModalOpen(state)} />\n',
    '                <CalendarStartupModals setModalOpen={(state) => setStartupModalOpen(state)} />\n                <VdGuidedStartHost app="calendar" auto={false} />\n',
    'Calendar host'
);

// Account: opened on request only (the account menu, a ?tour=start link).
patch(
    'applications/account/src/app/private-app/MainContainer.tsx',
    "import AccountStartupModals from './AccountStartupModals';",
    "import AccountStartupModals from './AccountStartupModals';\nimport VdGuidedStartHost from '@proton/components/containers/vdFirstRun/VdGuidedStartHost';",
    'Account host import'
);
patch(
    'applications/account/src/app/private-app/MainContainer.tsx',
    '                <AccountStartupModals />\n',
    '                <AccountStartupModals />\n                <VdGuidedStartHost app="account" auto={false} />\n',
    'Account host'
);

console.log(`first-run: ${applied} patches applied${skipped ? `, ${skipped} skipped` : ''}`);
