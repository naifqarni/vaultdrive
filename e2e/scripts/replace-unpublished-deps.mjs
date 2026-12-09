#!/usr/bin/env node
// Replaces Drive's dependency on @proton/proton-foundation-search with the drop-in in
// e2e/packages/. That package (Drive's in-browser search engine) is published only on
// pkg.protontech.ch, not on npmjs, so on a network that cannot reach Proton's registry the install
// cannot fetch it. The drop-in implements the part of its API Drive uses; see its README.md.
//
// It edits three files in the WebClients checkout, which build-client.sh resets first:
//   - applications/drive/package.json: the dependency becomes link:../../.e2e-packages/<name>
//   - pnpm-lock.yaml: the Drive importer entry is changed to match, so --frozen-lockfile holds
//   - the package is copied to .e2e-packages/ inside the checkout
//
// Usage: node replace-unpublished-deps.mjs <path-to-WebClients>
import { cpSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: replace-unpublished-deps.mjs <path-to-WebClients>');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));

const name = '@proton/proton-foundation-search';
const dir = 'proton-foundation-search';
const link = `link:../../.e2e-packages/${dir}`;

cpSync(join(here, '..', 'packages', dir), join(root, '.e2e-packages', dir), {
    recursive: true,
    filter: (src) => !src.includes(`${dir}/test`),
});

const pkgPath = join(root, 'applications/drive/package.json');
const pkg = JSON.parse(readFileSync(pkgPath, 'utf8'));
if (!pkg.dependencies?.[name]) {
    console.error(`replace-unpublished-deps: Drive no longer depends on ${name}; remove the drop-in.`);
    process.exit(1);
}
pkg.dependencies[name] = link;
writeFileSync(pkgPath, JSON.stringify(pkg, null, 4) + '\n');

// In the importers section, find the applications/drive block and rewrite its entry.
const lockPath = join(root, 'pnpm-lock.yaml');
const lines = readFileSync(lockPath, 'utf8').split('\n');
let inDrive = false;
let done = false;
for (let i = 0; i < lines.length && !done; i++) {
    if (/^ {2}\S/.test(lines[i])) {
        inDrive = lines[i] === '  applications/drive:';
        continue;
    }
    if (inDrive && lines[i].trim() === `'${name}':`) {
        lines[i + 1] = lines[i + 1].replace(/specifier: .*/, `specifier: ${link}`);
        lines[i + 2] = lines[i + 2].replace(/version: .*/, `version: ${link}`);
        done = true;
    }
}
if (!done) {
    console.error(`replace-unpublished-deps: ${name} not found in the Drive importer of pnpm-lock.yaml`);
    process.exit(1);
}
writeFileSync(lockPath, lines.join('\n'));
console.log(`replace-unpublished-deps: Drive now uses the drop-in for ${name}`);
