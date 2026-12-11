#!/usr/bin/env node
// Adds Calendar to the Drive web app: a /cal route that shows Proton Calendar
// (calendar.<domain>) in a frame inside Drive's shell (web/calendar/CalendarPageContainer.tsx).
// The way in is Calendar in the app bar, after Conversations (web/files-look/components/VdAppBar.tsx).
//
// Usage: node web/scripts/calendar-page.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: calendar-page.mjs <path-to-WebClients>');
    process.exit(2);
}
const app = join(root, 'applications/drive/src/app');
if (!existsSync(app)) {
    console.log('calendar-page: no Drive app in this checkout');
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
        console.warn(`calendar-page: ${file}: ${what} not patched, the code changed`);
        return;
    }
    writeFileSync(path, text.replace(from, to));
    applied++;
};

copyFileSync(join(here, '../calendar/CalendarPageContainer.tsx'), join(app, 'containers/CalendarPageContainer.tsx'));

patch(
    'containers/MainContainer.tsx',
    "import TrashContainer from './TrashContainer';",
    "import TrashContainer from './TrashContainer';\nimport CalendarPageContainer from './CalendarPageContainer';",
    'import'
);
patch(
    'containers/MainContainer.tsx',
    '<Route path="trash/*" element={<TrashContainer />} />',
    '<Route path="trash/*" element={<TrashContainer />} />\n            <Route path="cal/*" element={<CalendarPageContainer />} />',
    'route'
);

console.log(`calendar-page: page added, ${applied} patches applied`);
