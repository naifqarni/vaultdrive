#!/usr/bin/env node
// Adds the office editor to the Drive web app: .xlsx, .docx and .pptx files open in an editor
// that runs in the browser (web/office), and "New spreadsheet", "New document" and "New
// presentation" create such files. Edits are encrypted by the Drive app like any upload.
//
//   - one page and route, /office/:volumeId/:linkId (web/office/drive/OfficeContainer.tsx);
//   - opening an office file from a folder, Shared with me, Shared by me or search goes there
//     instead of the previewer;
//   - the sidebar's "New" menu and a folder's right-click menu get the three "New" entries;
//   - the Docs page, /docs (web/office/drive/VdDocsApp.tsx): new files, uploads and every office
//     file the person has, reached from the app switcher (its route: web/scripts/app-switcher.mjs).
//
// The editor's own files are installed next to the built app by web/office/install.sh.
//
// Usage: node web/scripts/office.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { createHash } from 'node:crypto';
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: office.mjs <path-to-WebClients>');
    process.exit(2);
}
const app = join(root, 'applications/drive/src/app');
if (!existsSync(app)) {
    console.log('office: no Drive app in this checkout');
    process.exit(0);
}
const here = dirname(fileURLToPath(import.meta.url));
const src = join(here, '../office/drive');

let applied = 0;
let missed = 0;
const patch = (file, from, to, what) => {
    const path = join(app, file);
    const text = readFileSync(path, 'utf8');
    if (text.includes(to)) {
        return; // already applied
    }
    if (!text.includes(from)) {
        console.warn(`office: ${file}: ${what} not patched, the code changed`);
        missed++;
        return;
    }
    writeFileSync(path, text.replace(from, to));
    applied++;
};
// Imports go first in the file: ES imports are hoisted, so their place does not matter.
const addImport = (file, line) => {
    const path = join(app, file);
    const text = readFileSync(path, 'utf8');
    if (!text.includes(line)) {
        writeFileSync(path, `${line}\n${text}`);
    }
};

copyFileSync(join(src, 'OfficeContainer.tsx'), join(app, 'containers/OfficeContainer.tsx'));
// The editor page's address carries a hash of the files it is built from (editor.html, editor.js,
// the x2t worker and install.sh, which pins the ONLYOFFICE build), so a new build is a new address.
const editorHash = createHash('sha256');
for (const f of ['editor.html', 'editor.js', 'x2t-worker.js', 'install.sh']) {
    editorHash.update(readFileSync(join(here, '../office', f)));
}
const editorVersion = editorHash.digest('hex').slice(0, 12);
writeFileSync(
    join(app, 'utils/officeFiles.ts'),
    readFileSync(join(src, 'officeFiles.ts'), 'utf8').replace('@OFFICE_EDITOR_VERSION@', editorVersion)
);
copyFileSync(join(src, 'OfficeNewButtons.tsx'), join(app, 'containers/OfficeNewButtons.tsx'));
// The Docs page (/docs), the office suite's home; web/scripts/app-switcher.mjs adds its route.
mkdirSync(join(app, 'vaultdrive'), { recursive: true });
for (const name of ['VdDocsApp.tsx', 'VdDocsApp.scss']) {
    copyFileSync(join(src, name), join(app, 'vaultdrive', name));
}

// The page.
addImport('containers/MainContainer.tsx', "import OfficeContainer from './OfficeContainer';");
patch(
    'containers/MainContainer.tsx',
    '<Route path="trash/*" element={<TrashContainer />} />',
    '<Route path="trash/*" element={<TrashContainer />} />\n            <Route path="office/:volumeId/:linkId" element={<OfficeContainer />} />',
    'route'
);

// Opening a file.
const open = (file, anchor, uidExpr, mimeExpr, nameExpr, indent) => {
    addImport(file, "import { isOfficeFile, openInOffice } from '" + '../'.repeat(file.split('/').length - 1) + "utils/officeFiles';");
    patch(
        file,
        anchor,
        `if (${mimeExpr} && isOfficeFile(${mimeExpr}, ${nameExpr})) {\n${indent}    return openInOffice(${uidExpr});\n${indent}}\n${indent}${anchor}`,
        `opening office files (${file})`
    );
};
open(
    'sections/folders/FolderView/FolderBrowser.tsx',
    'const openInDocsInfo = getOpenInDocsInfo(item.mimeType);',
    'item.uid',
    'item.isFile && item.mimeType',
    'item.name',
    '            '
);
open(
    'sections/sharedWith/hooks/useSharedWithMeItems.ts',
    'if (item.mediaType && isNativeProtonDocsAppFile(item.mediaType)) {',
    'item.nodeUid',
    'item.mediaType',
    "('name' in item ? String(item.name) : '')",
    '            '
);
open(
    'sections/sharedby/SharedByMe.tsx',
    'if (storeItem.mediaType && isNativeProtonDocsAppFile(storeItem.mediaType)) {',
    'storeItem.nodeUid',
    'storeItem.mediaType',
    "('name' in storeItem ? String(storeItem.name) : '')",
    '        '
);
open(
    'sections/search/searchView/hooks/useSearchResultItems.ts',
    'if (item.mediaType) {\n                const openInDocInfo',
    'node.uid',
    'item.mediaType',
    "('name' in item ? String(item.name) : '')",
    '            '
);

// No "Open in Docs" for .docx, .md, .odt and the like: that converts the file into a Proton
// document. Such files open in the office editor instead; Proton documents that already exist
// still open as before.
patch(
    'utils/docs/openInDocs.ts',
    '    if (\n        !openInDocsType ||',
    '    if (\n        !openInDocsType ||\n        // vaultdrive: no converting into Proton Docs (web/scripts/office.mjs).\n        !openInDocsType.isNative ||',
    'no "Open in Docs" conversion'
);

// Proton documents made before Docs became the office suite: the app that opens them is no longer
// shipped, so opening one goes to the Docs page, which says so (VdDocsApp.tsx, ?old-doc=1).
patch(
    'utils/docs/openInDocs.ts',
    '    if (isNative) {\n        await openDocument({ uid, type, openBehavior });',
    "    if (isNative) {\n        // vaultdrive: Proton Docs is no longer shipped (web/scripts/office.mjs).\n        const prefix = window.location.pathname.match(/^\\/u\\/\\d+/)?.[0] ?? '';\n        window.location.assign(`${prefix}/docs?old-doc=1`);\n        void openDocument;\n        return;",
    'old Proton documents'
);

// "New" entries.
addImport('sections/sidebar/ActionMenu/ActionMenuButton.tsx', "import { OfficeNewDropdownItems } from '../../../containers/OfficeNewButtons';");
patch(
    'sections/sidebar/ActionMenu/ActionMenuButton.tsx',
    '                </DropdownMenu>',
    '                    <OfficeNewDropdownItems />\n                </DropdownMenu>',
    'sidebar "New" entries'
);
addImport('sections/folders/menus/FolderContextMenu.tsx', "import { OfficeNewContextItems } from '../../../containers/OfficeNewButtons';");
patch(
    'sections/folders/menus/FolderContextMenu.tsx',
    `            {permissions.canCreateSheets && (
                <CreateNewSheetButton type="context" close={close} onClick={createNewSheet} />
            )}`,
    `            {permissions.canCreateSheets && (
                <CreateNewSheetButton type="context" close={close} onClick={createNewSheet} />
            )}
            {permissions.canCreateNode && <OfficeNewContextItems close={close} />}`,
    'context menu "New" entries'
);

console.log(`office: editor page added, ${applied} patches applied${missed ? `, ${missed} skipped` : ''}`);
