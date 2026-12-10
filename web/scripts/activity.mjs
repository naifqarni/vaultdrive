#!/usr/bin/env node
// Adds the Activity page to the Drive web app: who did what to which file or folder, and when,
// with Nextcloud-style filters and stream and email settings (GET /drive/v2/activity, see
// internal/server/activity.go). Proton's app has no such view, so this is the one place
// vaultdrive adds UI of its own to Drive: a separate page (web/activity/ActivityContainer.tsx),
// one route and one sidebar entry. Nothing else in the app changes.
//
// Usage: node web/scripts/activity.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: activity.mjs <path-to-WebClients>');
    process.exit(2);
}
const app = join(root, 'applications/drive/src/app');
if (!existsSync(app)) {
    console.log('activity: no Drive app in this checkout');
    process.exit(0);
}
const here = dirname(fileURLToPath(import.meta.url));

let applied = 0;
const patch = (file, from, to, what) => {
    const path = join(app, file);
    const text = readFileSync(path, 'utf8');
    if (text.includes(to)) {
        return; // already applied
    }
    if (!text.includes(from)) {
        console.warn(`activity: ${file}: ${what} not patched, the code changed`);
        return;
    }
    writeFileSync(path, text.replace(from, to));
    applied++;
};

copyFileSync(join(here, '../activity/ActivityContainer.tsx'), join(app, 'containers/ActivityContainer.tsx'));
copyFileSync(join(here, '../activity/activityNodes.ts'), join(app, 'containers/activityNodes.ts'));

patch(
    'containers/MainContainer.tsx',
    "import TrashContainer from './TrashContainer';",
    "import TrashContainer from './TrashContainer';\nimport ActivityContainer from './ActivityContainer';",
    'import'
);
patch(
    'containers/MainContainer.tsx',
    '<Route path="trash/*" element={<TrashContainer />} />',
    '<Route path="trash/*" element={<TrashContainer />} />\n            <Route path="activity/*" element={<ActivityContainer />} />',
    'route'
);
patch(
    'sections/sidebar/DriveSidebarList.tsx',
    "import { IcTrash } from '@proton/icons/icons/IcTrash';",
    "import { IcTrash } from '@proton/icons/icons/IcTrash';\nimport { IcClockRotateLeft } from '@proton/icons/icons/IcClockRotateLeft';",
    'sidebar icon'
);
patch(
    'sections/sidebar/DriveSidebarList.tsx',
    '            <EasySwitchSidebarSection collapsed={isCollapsed} />',
    `            <DriveSidebarListItem to="/activity" icon={IcClockRotateLeft} collapsed={isCollapsed}>
                <span className={clsx('text-ellipsis', isCollapsed && 'sr-only')} title={c('vd:Activity').t\`Activity\`}>
                    {c('vd:Activity').t\`Activity\`}
                </span>
            </DriveSidebarListItem>

            <EasySwitchSidebarSection collapsed={isCollapsed} />`,
    'sidebar entry'
);

console.log(`activity: page added, ${applied} patches applied`);
