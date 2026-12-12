#!/usr/bin/env node
// Adds Chat to the Drive web app: a /chat route that shows vaultdrive Chat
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

copyFileSync(join(here, '../chat/ChatContainer.tsx'), join(app, 'containers/ChatContainer.tsx'));
copyFileSync(join(here, '../chat/chatOrigin.ts'), join(app, 'containers/chatOrigin.ts'));
copyFileSync(join(here, '../chat/ChatShareModal.tsx'), join(app, 'containers/ChatShareModal.tsx'));

// A Drive item shared in Conversations is posted as one link for the whole room
// (/<volume>/<link>?invitation=chat), so each person's own pending invitation to that item
// is the one to accept, whatever its ID.
patch(
    'containers/useRedirectOrAcceptInvitation.ts',
    'if (splitInvitationUid(invitation.uid).invitationId !== invitationId) {',
    'if (\n                            splitInvitationUid(invitation.uid).invitationId !== invitationId &&\n                            !(invitationId === \'chat\' && invitation.node.uid === nodeUid)\n                        ) {',
    'accept the invitation of a link shared in Conversations'
);

patch(
    'containers/MainContainer.tsx',
    "import TrashContainer from './TrashContainer';",
    "import TrashContainer from './TrashContainer';\nimport ChatContainer, { ChatHost } from './ChatContainer';",
    'import'
);
patch(
    'containers/MainContainer.tsx',
    '<Route path="trash/*" element={<TrashContainer />} />',
    '<Route path="trash/*" element={<TrashContainer />} />\n            <Route path="chat/*" element={<ChatContainer />} />',
    'route'
);
// One chat frame for the whole app (ChatHost): it keeps running while the person is
// elsewhere in Drive, for notifications and the unread badge.
patch(
    'containers/MainContainer.tsx',
    `            </DriveWindow>
        </ActiveShareProvider>`,
    `            </DriveWindow>
            <ChatHost />
        </ActiveShareProvider>`,
    'chat frame'
);

// Contacts: "Message" beside each address starts a conversation with that person in
// Conversations (ChatHost answers the event; web/chat/ChatContainer.tsx).
patch(
    '/packages/contacts/view/properties/ContactViewEmails.tsx',
    "import { IcUsers } from '@proton/icons/icons/IcUsers';",
    "import { IcUsers } from '@proton/icons/icons/IcUsers';\nimport { IcSpeechBubble } from '@proton/icons/icons/IcSpeechBubble';",
    'Message icon'
);
patch(
    '/packages/contacts/view/properties/ContactViewEmails.tsx',
    `                                {!isPreview && (
                                    <>
                                        <Copy`,
    `                                {!isPreview && (
                                    <>
                                        {!isOwnAddress && (window as any).vdChatHost && (
                                            <Tooltip title={c('vd:Chat').t\`Message in Conversations\`}>
                                                <Button
                                                    icon
                                                    color="weak"
                                                    shape="outline"
                                                    className="ml-2"
                                                    onClick={() =>
                                                        window.dispatchEvent(
                                                            new CustomEvent('vd-chat-message', { detail: email.value })
                                                        )
                                                    }
                                                    data-testid={\`\${email.value}:message\`}
                                                >
                                                    <IcSpeechBubble alt={c('vd:Chat').t\`Message in Conversations\`} />
                                                </Button>
                                            </Tooltip>
                                        )}
                                        <Copy`,
    'Message button'
);

// The way in is Chat in the app bar across the top (web/files-look/components/VdAppBar.tsx).

console.log(`chat: page added, ${applied} patches applied`);
