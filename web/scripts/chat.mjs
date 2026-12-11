#!/usr/bin/env node
// Adds Chat to the Drive web app: a sidebar entry and a /chat route that shows vaultdrive Chat
// (deploy/chat, Matrix + Element on chat.<domain>) inside Drive's shell
// (web/chat/ChatContainer.tsx). Nothing else in the app changes.
//
// Usage: node web/scripts/chat.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: chat.mjs <path-to-WebClients>');
    process.exit(2);
}
const app = join(root, 'applications/drive/src/app');
if (!existsSync(app)) {
    console.log('chat: no Drive app in this checkout');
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
        console.warn(`chat: ${file}: ${what} not patched, the code changed`);
        return;
    }
    writeFileSync(path, text.replace(from, to));
    applied++;
};

copyFileSync(join(here, '../chat/ChatContainer.tsx'), join(app, 'containers/ChatContainer.tsx'));
copyFileSync(join(here, '../chat/chatOrigin.ts'), join(app, 'containers/chatOrigin.ts'));

patch(
    'containers/MainContainer.tsx',
    "import TrashContainer from './TrashContainer';",
    "import TrashContainer from './TrashContainer';\nimport ChatContainer from './ChatContainer';",
    'import'
);
patch(
    'containers/MainContainer.tsx',
    '<Route path="trash/*" element={<TrashContainer />} />',
    '<Route path="trash/*" element={<TrashContainer />} />\n            <Route path="chat/*" element={<ChatContainer />} />',
    'route'
);
patch(
    'sections/sidebar/DriveSidebarList.tsx',
    "import { IcTrash } from '@proton/icons/icons/IcTrash';",
    "import { IcTrash } from '@proton/icons/icons/IcTrash';\nimport { IcSpeechBubble } from '@proton/icons/icons/IcSpeechBubble';",
    'sidebar icon'
);
patch(
    'sections/sidebar/DriveSidebarList.tsx',
    '            <EasySwitchSidebarSection collapsed={isCollapsed} />',
    `            <DriveSidebarListItem to="/chat" icon={IcSpeechBubble} collapsed={isCollapsed}>
                <span className={clsx('text-ellipsis', isCollapsed && 'sr-only')} title={c('vd:Chat').t\`Chat\`}>
                    {c('vd:Chat').t\`Chat\`}
                </span>
            </DriveSidebarListItem>

            <EasySwitchSidebarSection collapsed={isCollapsed} />`,
    'sidebar entry'
);

console.log(`chat: page added, ${applied} patches applied`);
