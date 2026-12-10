#!/usr/bin/env node
// Adds the Shared drives page to the Drive web app: the drives that belong to the organization
// (GET and POST /drive/organization/volumes, see internal/server/org_volumes.go). Proton's app
// at the pinned commit has no screen for them. Like the Activity page this is a separate page
// (web/shared-drives/SharedDrivesContainer.tsx), one route and one sidebar entry; opening a
// drive is Drive's own folder view. Run it after activity.mjs: the sidebar entry goes above
// the Activity one.
//
// Usage: node web/scripts/shared-drives.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: shared-drives.mjs <path-to-WebClients>');
    process.exit(2);
}
const app = join(root, 'applications/drive/src/app');
if (!existsSync(app)) {
    console.log('shared-drives: no Drive app in this checkout');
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
        console.warn(`shared-drives: ${file}: ${what} not patched, the code changed`);
        return;
    }
    writeFileSync(path, text.replace(from, to));
    applied++;
};

copyFileSync(join(here, '../shared-drives/SharedDrivesContainer.tsx'), join(app, 'containers/SharedDrivesContainer.tsx'));

patch(
    'containers/MainContainer.tsx',
    "import TrashContainer from './TrashContainer';",
    "import TrashContainer from './TrashContainer';\nimport SharedDrivesContainer from './SharedDrivesContainer';",
    'import'
);
patch(
    'containers/MainContainer.tsx',
    '<Route path="trash/*" element={<TrashContainer />} />',
    '<Route path="trash/*" element={<TrashContainer />} />\n            <Route path="shared-drives/*" element={<SharedDrivesContainer />} />',
    'route'
);
patch(
    'sections/sidebar/DriveSidebarList.tsx',
    "import { IcTrash } from '@proton/icons/icons/IcTrash';",
    "import { IcTrash } from '@proton/icons/icons/IcTrash';\nimport { IcFolders } from '@proton/icons/icons/IcFolders';",
    'sidebar icon'
);
patch(
    'sections/sidebar/DriveSidebarList.tsx',
    '            <EasySwitchSidebarSection collapsed={isCollapsed} />',
    `            <DriveSidebarListItem to="/shared-drives" icon={IcFolders} collapsed={isCollapsed}>
                <span className={clsx('text-ellipsis', isCollapsed && 'sr-only')} title={c('vd:SharedDrives').t\`Shared drives\`}>
                    {c('vd:SharedDrives').t\`Shared drives\`}
                </span>
            </DriveSidebarListItem>

            <EasySwitchSidebarSection collapsed={isCollapsed} />`,
    'sidebar entry'
);

console.log(`shared-drives: page added, ${applied} patches applied`);
