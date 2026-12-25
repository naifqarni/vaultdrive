#!/usr/bin/env node
// Adds "Move from Nextcloud" to the Drive web app (docs/nextcloud-migration.md): a question the
// first time someone opens Drive, a page that copies their Nextcloud files into Drive, encrypting
// each one on the device, and a sidebar entry back to it. All three only show when the server
// names a Nextcloud server (VAULTDRIVE_NEXTCLOUD_URL); see internal/server/nextcloud.go.
//
// The page and the prompt are in web/nextcloud/VdNextcloudMigration.tsx. This script copies
// it in and adds one route, the prompt and the sidebar entry. Nothing else in the app changes.
//
// Usage: node web/scripts/nextcloud-migration.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: nextcloud-migration.mjs <path-to-WebClients>');
    process.exit(2);
}
const app = join(root, 'applications/drive/src/app');
if (!existsSync(app)) {
    console.log('nextcloud-migration: no Drive app in this checkout');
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
        console.warn(`nextcloud-migration: ${file}: ${what} not patched, the code changed`);
        return;
    }
    writeFileSync(path, text.replace(from, to));
    applied++;
};

copyFileSync(
    join(here, '../nextcloud/VdNextcloudMigration.tsx'),
    join(app, 'containers/VdNextcloudMigration.tsx')
);

patch(
    'containers/MainContainer.tsx',
    "import TrashContainer from './TrashContainer';",
    "import TrashContainer from './TrashContainer';\nimport VdNextcloudMigration, { VdNextcloudMigrationPrompt } from './VdNextcloudMigration';",
    'import'
);
patch(
    'containers/MainContainer.tsx',
    '<Route path="trash/*" element={<TrashContainer />} />',
    '<Route path="trash/*" element={<TrashContainer />} />\n            <Route path="migrate-nextcloud/*" element={<VdNextcloudMigration />} />',
    'route'
);
patch(
    'containers/MainContainer.tsx',
    '            <FloatingElements>\n',
    '            <FloatingElements>\n                <VdNextcloudMigrationPrompt />\n',
    'prompt'
);
patch(
    'sections/sidebar/DriveSidebarList.tsx',
    "import { DriveSidebarListItem } from './DriveSidebarListItem';",
    "import { DriveSidebarListItem } from './DriveSidebarListItem';\nimport { VdNextcloudMigrationIcon, VdNextcloudMigrationSidebarItem } from '../../containers/VdNextcloudMigration';",
    'sidebar import'
);
// After Shared drives, above Activity and Trash: files-look.mjs, run before this, has set the
// sidebar order (Photos, Computers, Shared drives, Activity, Trash).
patch(
    'sections/sidebar/DriveSidebarList.tsx',
    '            <DriveSidebarListItem to="/activity"',
    `            <VdNextcloudMigrationSidebarItem
                render={(label) => (
                    <DriveSidebarListItem to="/migrate-nextcloud" icon={VdNextcloudMigrationIcon} collapsed={isCollapsed}>
                        <span className={clsx('text-ellipsis', isCollapsed && 'sr-only')} title={label}>
                            {label}
                        </span>
                    </DriveSidebarListItem>
                )}
            />

            <DriveSidebarListItem to="/activity"`,
    'sidebar entry'
);

console.log(`nextcloud-migration: page added, ${applied} patches applied`);
