#!/usr/bin/env node
// Conversations is its own app (deploy/chat, Matrix + Element on chat.<domain>), not part of Drive.
// This adds the little of it Drive keeps (web/chat):
//   - /chat-connect, an invisible connector chat frames to sign the person in with their account
//     and to read their chat recovery key (web/chat/ChatConnect.tsx);
//   - /chat, where chat used to be inside Drive, sends people on to the chat app;
//   - chatLink.ts, the chat address for the app bar's link (web/files-look/components/VdAppBar.tsx).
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
    const path = file.startsWith('/') ? join(root, file) : join(app, file);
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

copyFileSync(join(here, '../chat/ChatConnect.tsx'), join(app, 'containers/ChatConnect.tsx'));
copyFileSync(join(here, '../chat/chatOrigin.ts'), join(app, 'containers/chatOrigin.ts'));
copyFileSync(join(here, '../chat/chatLink.ts'), join(app, 'containers/chatLink.ts'));

// Drive items shared in Conversations before it became its own app were posted as one link for
// the whole room (/<volume>/<link>?invitation=chat), so each person's own pending invitation to
// that item is the one to accept, whatever its ID. Kept so those links still open.
patch(
    'containers/useRedirectOrAcceptInvitation.ts',
    'if (splitInvitationUid(invitation.uid).invitationId !== invitationId) {',
    'if (\n                            splitInvitationUid(invitation.uid).invitationId !== invitationId &&\n                            !(invitationId === \'chat\' && invitation.node.uid === nodeUid)\n                        ) {',
    'accept the invitation of a link shared in Conversations'
);

patch(
    'containers/MainContainer.tsx',
    "import TrashContainer from './TrashContainer';",
    "import TrashContainer from './TrashContainer';\nimport { ChatConnect, ChatMoved } from './ChatConnect';",
    'import'
);
patch(
    'containers/MainContainer.tsx',
    '<Route path="trash/*" element={<TrashContainer />} />',
    '<Route path="trash/*" element={<TrashContainer />} />\n            <Route path="chat-connect" element={<ChatConnect />} />\n            <Route path="chat/*" element={<ChatMoved />} />',
    'route'
);
console.log(`chat: connector added, ${applied} patches applied`);
