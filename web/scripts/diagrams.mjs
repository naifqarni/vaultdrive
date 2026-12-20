#!/usr/bin/env node
// Adds the diagram editor to the Drive web app: .drawio files open in draw.io running in the
// browser (web/diagrams), and "New diagram" creates one. Edits are encrypted by the Drive app like
// any upload, and co-editing goes through the office relay, end-to-end encrypted.
//
//   - one page and route, /diagram/:volumeId/:linkId (web/diagrams/drive/DiagramContainer.tsx);
//   - opening a .drawio file from a folder, Shared with me, Shared by me or search goes there
//     instead of the previewer;
//   - the sidebar's "New" menu and a folder's right-click menu get "New diagram".
//
// Runs after web/scripts/office.mjs: it uses its utils/officeFiles.ts and the same anchors.
// draw.io's own files are installed next to the built app by web/diagrams/install.sh.
//
// Usage: node web/scripts/diagrams.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { createHash } from 'node:crypto';
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: diagrams.mjs <path-to-WebClients>');
    process.exit(2);
}
const app = join(root, 'applications/drive/src/app');
if (!existsSync(app)) {
    console.log('diagrams: no Drive app in this checkout');
    process.exit(0);
}
if (!existsSync(join(app, 'utils/officeFiles.ts'))) {
    console.error('diagrams: run web/scripts/office.mjs first');
    process.exit(1);
}
const here = dirname(fileURLToPath(import.meta.url));
const src = join(here, '../diagrams/drive');

let applied = 0;
let missed = 0;
const patch = (file, from, to, what) => {
    const path = join(app, file);
    const text = readFileSync(path, 'utf8');
    if (text.includes(to)) {
        return; // already applied
    }
    if (!text.includes(from)) {
        console.warn(`diagrams: ${file}: ${what} not patched, the code changed`);
        missed++;
        return;
    }
    writeFileSync(path, text.replace(from, to));
    applied++;
};
const addImport = (file, line) => {
    const path = join(app, file);
    const text = readFileSync(path, 'utf8');
    if (!text.includes(line)) {
        writeFileSync(path, `${line}\n${text}`);
    }
};

copyFileSync(join(src, 'DiagramContainer.tsx'), join(app, 'containers/DiagramContainer.tsx'));
copyFileSync(join(src, 'DiagramNewButtons.tsx'), join(app, 'containers/DiagramNewButtons.tsx'));
copyFileSync(join(src, 'diagramRelay.ts'), join(app, 'utils/diagramRelay.ts'));
// The editor page's address carries a hash of our files around draw.io and of install.sh, which
// pins draw.io's version, so a new build is a new address.
const editorHash = createHash('sha256');
for (const f of ['editor.html', 'guard.js', 'PreConfig.js', 'PostConfig.js', 'install.sh']) {
    editorHash.update(readFileSync(join(here, '../diagrams', f)));
}
writeFileSync(
    join(app, 'utils/diagramFiles.ts'),
    readFileSync(join(src, 'diagramFiles.ts'), 'utf8').replace('@DIAGRAM_EDITOR_VERSION@', editorHash.digest('hex').slice(0, 12))
);

// The page.
addImport('containers/MainContainer.tsx', "import DiagramContainer from './DiagramContainer';");
patch(
    'containers/MainContainer.tsx',
    '<Route path="trash/*" element={<TrashContainer />} />',
    '<Route path="trash/*" element={<TrashContainer />} />\n            <Route path="diagram/:volumeId/:linkId" element={<DiagramContainer />} />',
    'route'
);

// Opening a file: next to office.mjs's check, before the previewer or Docs.
const open = (file, anchor, uidExpr, mimeExpr, nameExpr, indent) => {
    addImport(file, "import { isDiagramFile, openInDiagram } from '" + '../'.repeat(file.split('/').length - 1) + "utils/diagramFiles';");
    patch(
        file,
        anchor,
        `if (${mimeExpr} && isDiagramFile(${mimeExpr}, ${nameExpr})) {\n${indent}    return openInDiagram(${uidExpr});\n${indent}}\n${indent}${anchor}`,
        `opening diagrams (${file})`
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

// "New diagram".
addImport('sections/sidebar/ActionMenu/ActionMenuButton.tsx', "import { DiagramNewDropdownItem } from '../../../containers/DiagramNewButtons';");
patch(
    'sections/sidebar/ActionMenu/ActionMenuButton.tsx',
    '                    <OfficeNewDropdownItems />\n',
    '                    <OfficeNewDropdownItems />\n                    <DiagramNewDropdownItem />\n',
    'sidebar "New diagram"'
);
addImport('sections/folders/menus/FolderContextMenu.tsx', "import { DiagramNewContextItem } from '../../../containers/DiagramNewButtons';");
patch(
    'sections/folders/menus/FolderContextMenu.tsx',
    '            {permissions.canCreateNode && <OfficeNewContextItems close={close} />}',
    '            {permissions.canCreateNode && <OfficeNewContextItems close={close} />}\n            {permissions.canCreateNode && <DiagramNewContextItem close={close} />}',
    'context menu "New diagram"'
);

console.log(`diagrams: editor page added, ${applied} patches applied${missed ? `, ${missed} skipped` : ''}`);
