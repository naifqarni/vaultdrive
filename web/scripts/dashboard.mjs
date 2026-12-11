#!/usr/bin/env node
// Adds the Dashboard to the Drive web app: the first screen after sign-in, with upcoming
// Calendar events, Conversations, recent files and recent activity
// (web/dashboard/DashboardContainer.tsx). Its entry is first in the app bar
// (web/files-look/components/VdAppBar.tsx). Run after activity.mjs and calendar-page.mjs:
// the page uses their files.
//
// Opening Drive at its root shows the Dashboard. localStorage "vd-landing" = "files" lands on
// My files instead, as before (the end-to-end tests set it; e2e/tests/helpers.ts).
//
// Usage: node web/scripts/dashboard.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: dashboard.mjs <path-to-WebClients>');
    process.exit(2);
}
const app = join(root, 'applications/drive/src/app');
if (!existsSync(app)) {
    console.log('dashboard: no Drive app in this checkout');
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
        console.warn(`dashboard: ${file}: ${what} not patched, the code changed`);
        return;
    }
    writeFileSync(path, text.replace(from, to));
    applied++;
};

copyFileSync(join(here, '../dashboard/DashboardContainer.tsx'), join(app, 'containers/DashboardContainer.tsx'));

patch(
    'containers/MainContainer.tsx',
    "import TrashContainer from './TrashContainer';",
    "import TrashContainer from './TrashContainer';\nimport DashboardContainer from './DashboardContainer';",
    'import'
);
patch(
    'containers/MainContainer.tsx',
    '<Route path="trash/*" element={<TrashContainer />} />',
    '<Route path="trash/*" element={<TrashContainer />} />\n            <Route path="dashboard/*" element={<DashboardContainer />} />',
    'route'
);

// The root opens the Dashboard; every other unknown path still goes to My files.
patch(
    'containers/MainContainer.tsx',
    `            <Route
                path="*"
                element={`,
    `            <Route
                index
                element={
                    localStorage.getItem('vd-landing') === 'files' ? (
                        <Navigate to={\`\${defaultShareRoot?.shareId}/folder/\${defaultShareRoot?.linkId}\`} replace={true} />
                    ) : (
                        <Navigate to="dashboard" replace={true} />
                    )
                }
            />
            <Route
                path="*"
                element={`,
    'landing'
);

console.log(`dashboard: page added, ${applied} patches applied`);
