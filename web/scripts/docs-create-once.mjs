#!/usr/bin/env node
// Docs could make two new documents for one click on "New document", type into one and put the
// other in the address bar, so a reload opened an empty document. The /doc page creates the
// document in an effect that only a state flag guards, and the effect runs again before that flag
// is set (its dependencies change while the first creation is under way), so it sends the create
// request two or three times at once. Each request names the document "Untitled document" and
// the time to the second, so normally all but one fail because the name is taken. When the
// requests straddle a second, two names differ and two documents are made: the editor opens one
// and the address bar gets the other. Proton's newer doc2 page creates the document once per
// mount (useEffectOnce); this does the same for the /doc page with a ref.
// e2e/tests/docs-flows.spec.ts "text is still there after a reload" hit this about once in 40 runs.
//
// Usage: node docs-create-once.mjs <path-to-WebClients>
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const root = process.argv[2];
if (!root) {
    console.error('usage: docs-create-once.mjs <path-to-WebClients>');
    process.exit(2);
}

const file = 'applications/docs/src/app/routes/(user)/(document)/doc/page.tsx';
const marker = 'vaultdrive (web/scripts/docs-create-once.mjs)';
const edits = [
    [
        "import { useCallback, useEffect, useMemo, useState } from 'react'",
        "import { useCallback, useEffect, useMemo, useRef, useState } from 'react'",
    ],
    [
        '  const [didCreateNewDocument, setDidCreateNewDocument] = useState<boolean>(false)\n',
        '  const [didCreateNewDocument, setDidCreateNewDocument] = useState<boolean>(false)\n' +
            `  // ${marker}: create the new document once, even when the effect\n` +
            '  // below runs again before isCreatingNewDocument is set.\n' +
            '  const createStarted = useRef(false)\n',
    ],
    [
        '    if (shouldCreateNewRootDoc) {\n      setIsCreatingNewDocument(true)\n',
        '    if (shouldCreateNewRootDoc && !createStarted.current) {\n      createStarted.current = true\n      setIsCreatingNewDocument(true)\n',
    ],
];

const path = join(root, file);
let text = readFileSync(path, 'utf8');
if (text.includes(marker)) {
    console.log('docs-create-once: already applied');
    process.exit(0);
}
for (const [from, to] of edits) {
    if (!text.includes(from)) {
        console.warn(`docs-create-once: ${file}: the code moved, not patched`);
        process.exit(0);
    }
    text = text.replace(from, to);
}
writeFileSync(path, text);
console.log('docs-create-once: applied');
