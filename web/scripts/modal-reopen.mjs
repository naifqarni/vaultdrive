#!/usr/bin/env node
// A dialog that is opened again while it is still closing can vanish. useModalState stops
// rendering a dialog when its closing animation ends. When the next "open" comes from a promise
// (Drive's upload asks "Duplicate found" for a folder, then for a file in it a moment later), the
// animation can end after that open was asked for but before React has rendered it, and the
// stale end removes the dialog that was just opened. Nothing shows, the upload waits on an answer
// forever, and the transfer list says "Waiting". This keeps track of the open that was last asked
// for and ignores a closing end that comes after the dialog was asked to open again.
// e2e/tests/files-deep.spec.ts "upload a folder over an existing one (merge)" hits this.
//
// Usage: node modal-reopen.mjs <path-to-WebClients>
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const root = process.argv[2];
if (!root) {
    console.error('usage: modal-reopen.mjs <path-to-WebClients>');
    process.exit(2);
}

const file = 'packages/components/components/modalTwo/useModalState.ts';
const marker = 'vaultdrive (web/scripts/modal-reopen.mjs)';
const edits = [
    [
        "import { useCallback, useMemo, useState } from 'react';",
        "import { useCallback, useMemo, useRef, useState } from 'react';",
    ],
    [
        '    const [render, setRender] = useState(!!open);\n',
        '    const [render, setRender] = useState(!!open);\n' +
            `    // ${marker}: the open that was last asked for, so that a closing\n` +
            '    // animation that ends after the dialog was opened again does not remove it.\n' +
            '    const openRequested = useRef(!!open);\n' +
            '    if (controlledOpen !== undefined) {\n' +
            '        openRequested.current = controlledOpen;\n' +
            '    }\n',
    ],
    [
        '    const handleSetOpen = useCallback((newValue: boolean) => {\n        if (newValue) {',
        '    const handleSetOpen = useCallback((newValue: boolean) => {\n        openRequested.current = newValue;\n        if (newValue) {',
    ],
    [
        '    const handleExit = useCallback(() => {\n        setRender(false);',
        '    const handleExit = useCallback(() => {\n        if (openRequested.current) {\n            return;\n        }\n        setRender(false);',
    ],
];

const path = join(root, file);
let text = readFileSync(path, 'utf8');
if (text.includes(marker)) {
    console.log('modal-reopen: already applied');
    process.exit(0);
}
for (const [from, to] of edits) {
    if (!text.includes(from)) {
        console.warn(`modal-reopen: ${file}: the code moved, not patched`);
        process.exit(0);
    }
    text = text.replace(from, to);
}
writeFileSync(path, text);
console.log('modal-reopen: applied');
