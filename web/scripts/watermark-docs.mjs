#!/usr/bin/env node
// Adds watermarks (docs/watermark.md, "Proton Docs") to the Docs app: an overlay over the
// document viewer, the owner sample, and a reported view (web/watermark/docs/useDocsWatermark.ts).
// Docs is built from its own WebClients checkout (e2e/docs-webclients.lock), so this is a script
// of its own; it copies the SDK in the same way web/scripts/watermark.mjs does for Drive.
//
// Usage: node web/scripts/watermark-docs.mjs <path-to-docs-WebClients>
import { copyFileSync, existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: watermark-docs.mjs <path-to-docs-WebClients>');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));
const repo = join(here, '../..');
const viewer = join(root, 'applications/docs/src/app/components/document/DocumentViewer/DocumentViewer.tsx');
if (!existsSync(viewer)) {
    console.warn('watermark-docs: no Docs viewer in this checkout, not patched');
    process.exit(process.env.WATERMARK_STRICT === '1' ? 1 : 0);
}

const sdk = join(root, 'packages/components/containers/vdWatermark/sdk');
mkdirSync(sdk, { recursive: true });
for (const f of readdirSync(join(repo, 'sdk/watermark/src'))) {
    if (f.endsWith('.ts')) {
        copyFileSync(join(repo, 'sdk/watermark/src', f), join(sdk, f));
    }
}
const pkgPath = join(root, 'packages/components/package.json');
const pkg = JSON.parse(readFileSync(pkgPath, 'utf8'));
if (pkg.exports && typeof pkg.exports === 'object') {
    pkg.exports['./containers/vdWatermark/sdk'] = './containers/vdWatermark/sdk/index.ts';
    writeFileSync(pkgPath, JSON.stringify(pkg, null, 4) + '\n');
}
const glue = join(root, 'applications/docs/src/app/vaultdrive');
mkdirSync(glue, { recursive: true });
copyFileSync(join(repo, 'web/watermark/docs/useDocsWatermark.ts'), join(glue, 'useDocsWatermark.ts'));

let applied = 0;
let skipped = 0;
let text = readFileSync(viewer, 'utf8');
const patch = (from, to, what) => {
    if (text.includes(to)) {
        return;
    }
    if (!text.includes(from)) {
        console.warn(`watermark-docs: DocumentViewer.tsx: ${what} not patched, the code changed`);
        skipped++;
        return;
    }
    text = text.replace(from, to);
    applied++;
};
patch(
    "import { EditorFrame } from '../EditorFrame'",
    "import { EditorFrame } from '../EditorFrame'\nimport { useDocsWatermark } from '../../../vaultdrive/useDocsWatermark'",
    'import'
);
patch(
    '  const nodeUid = isPrivateNode ? generateNodeUid(nodeMeta.volumeId, nodeMeta.linkId) : null\n',
    '  const nodeUid = isPrivateNode ? generateNodeUid(nodeMeta.volumeId, nodeMeta.linkId) : null\n  const vdWatermarkRef = useDocsWatermark(nodeMeta)\n',
    'hook'
);
patch(
    '    <div className="relative flex h-full w-full flex-col">\n      {ready && isDebugMode',
    '    <div className="relative flex h-full w-full flex-col" ref={vdWatermarkRef}>\n      {ready && isDebugMode',
    'host'
);
writeFileSync(viewer, text);
console.log(`watermark-docs: ${applied} patches applied${skipped ? `, ${skipped} skipped` : ''}`);
if (skipped && process.env.WATERMARK_STRICT === '1') {
    process.exit(1);
}
