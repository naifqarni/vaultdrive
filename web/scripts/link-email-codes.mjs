#!/usr/bin/env node
// Email codes on public links (internal/server/public_email.go).
//
//   node web/scripts/link-email-codes.mjs <WebClients checkout>
//
// A vaultdrive public link can be restricted to some email addresses: a visitor has to enter one
// of them and a code the server mails to it before the link opens. It is access control on top
// of the end-to-end encryption; the link's key still never reaches the server. Two small
// additions to Proton's Drive app, and nothing else changes:
//   - the sharing dialog gets a "Require an email code" switch with the list of addresses, under
//     the public link (web/link-email-codes/EmailRestriction.tsx);
//   - the public link page asks for the email and the code first, when the link needs them
//     (web/link-email-codes/EmailCodeGate.tsx). The server then sets a cookie, so the page's own
//     requests need no change.
//
// Like the other scripts in this folder, a patch whose upstream code moved is skipped with a
// warning, and it edits tracked files only, so `git checkout -- .` undoes it.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root || !existsSync(join(root, 'packages'))) {
    console.error('usage: node web/scripts/link-email-codes.mjs <WebClients checkout>');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));
const publicPage = 'applications/drive/src/app/sections/publicPage';
const publicSharing = 'packages/drive/modals/sharingModal/internal/PublicSharing';
if (!existsSync(join(root, publicPage)) || !existsSync(join(root, publicSharing))) {
    console.log('link-email-codes: no Drive app in this checkout');
    process.exit(0);
}

let applied = 0;
const patch = (file, from, to, what) => {
    const path = join(root, file);
    const text = readFileSync(path, 'utf8');
    if (text.includes(to)) {
        return; // already applied
    }
    if (!text.includes(from)) {
        console.warn(`link-email-codes: ${file}: ${what} not patched, the code changed`);
        return;
    }
    writeFileSync(path, text.replace(from, to));
    applied++;
};

copyFileSync(join(here, '../link-email-codes/EmailCodeGate.tsx'), join(root, publicPage, 'EmailCodeGate.tsx'));
copyFileSync(join(here, '../link-email-codes/EmailRestriction.tsx'), join(root, publicSharing, 'EmailRestriction.tsx'));

patch(
    `${publicPage}/PublicPage.tsx`,
    "import { PublicPageError } from './PublicPageError';",
    "import { EmailCodeGate } from './EmailCodeGate';\nimport { PublicPageError } from './PublicPageError';",
    'public page import'
);
patch(
    `${publicPage}/PublicPage.tsx`,
    '            <PublicPageContent />\n',
    '            <EmailCodeGate>\n                <PublicPageContent />\n            </EmailCodeGate>\n',
    'public page gate'
);
patch(
    `${publicSharing}/PublicSharing.tsx`,
    "import { CopyPublicLink } from './CopyPublicLink';",
    "import { CopyPublicLink } from './CopyPublicLink';\nimport { EmailRestriction } from './EmailRestriction';",
    'sharing dialog import'
);
patch(
    `${publicSharing}/PublicSharing.tsx`,
    '                )}\n            </div>\n\n            {driveUpsellModal}',
    '                )}\n                {url && !viewOnly && <EmailRestriction url={url} disabled={isLoading} />}\n            </div>\n\n            {driveUpsellModal}',
    'sharing dialog switch'
);
console.log(`link-email-codes: ${applied} patches applied`);
