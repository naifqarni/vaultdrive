#!/usr/bin/env node
// Replaces the Docs apps' dependencies on Proton's private @proton-docs/* packages with empty
// local stubs, so the Docs client and its editor install without pkg.protontech.ch.
//
// At the WebClients commit in docs-webclients.lock none of them is needed at run time:
//   - @proton-docs/docs-editor: the packaged editor, used only when the DocsEditorPackageEnabled
//     feature flag is on. With it off (our server never turns it on) the editor in
//     applications/docs-editor/src is used, which is why build-docs.sh pins that commit.
//   - @proton-docs/sheets-editor: Proton Sheets only. Sheets will not open with the stub.
//   - @proton-docs/realtime-sdk: the v1 "doc2" engine, behind DocsRealtimeSdkEnabled, also off.
// Every stub throws if something does call into it, so a wrong flag shows up at once.
//
// Like stub-unpublished-deps.mjs it edits the importer's package.json and its pnpm-lock.yaml
// entry (so --frozen-lockfile holds) and copies the stub into .e2e-stubs/ in the checkout.
//
// Usage: node stub-docs-deps.mjs <path-to-WebClients>
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const root = process.argv[2];
if (!root) {
    console.error('usage: stub-docs-deps.mjs <path-to-WebClients>');
    process.exit(2);
}

const fail = (name) =>
    `() => { throw new Error('${name} is a stub in the vaultdrive e2e build (pkg.protontech.ch is not reachable)'); }`;

const stubs = [
    {
        name: '@proton-docs/docs-editor',
        importer: 'applications/docs-editor',
        js: `export const StandaloneDocsEditor = ${fail('@proton-docs/docs-editor')};\n`,
        files: { 'style.css': '' },
    },
    {
        name: '@proton-docs/sheets-editor',
        importer: 'applications/docs-editor',
        js:
            `export const StandaloneSheetsEditor = ${fail('@proton-docs/sheets-editor')};\n` +
            `export const SheetsDependenciesProvider = ({ children }) => children;\n` +
            `export const defaultSheetsMessages = {};\n`,
        files: { 'style.css': '' },
    },
    {
        name: '@proton-docs/realtime-sdk',
        importer: 'applications/docs',
        js: `export const createClient = ${fail('@proton-docs/realtime-sdk')};\nexport const version = '0.0.0-e2e-stub';\n`,
    },
];

const lockPath = join(root, 'pnpm-lock.yaml');
const lock = readFileSync(lockPath, 'utf8').split('\n');

for (const stub of stubs) {
    const dir = stub.name.replace('/', '__');
    const link = `link:../../.e2e-stubs/${dir}`;
    const out = join(root, '.e2e-stubs', dir);
    mkdirSync(out, { recursive: true });
    const exportsMap = { '.': './index.js', './package.json': './package.json' };
    for (const [file, content] of Object.entries(stub.files || {})) {
        writeFileSync(join(out, file), content);
        exportsMap[`./${file}`] = `./${file}`;
    }
    writeFileSync(join(out, 'index.js'), stub.js);
    writeFileSync(
        join(out, 'package.json'),
        JSON.stringify({ name: stub.name, version: '0.0.0-e2e-stub', type: 'module', main: './index.js', exports: exportsMap }, null, 4) + '\n'
    );

    const pkgPath = join(root, stub.importer, 'package.json');
    const pkg = JSON.parse(readFileSync(pkgPath, 'utf8'));
    const section = ['dependencies', 'devDependencies'].find((key) => pkg[key]?.[stub.name]);
    if (!section) {
        console.error(`stub-docs-deps: ${stub.importer} no longer depends on ${stub.name}; remove the stub.`);
        process.exit(1);
    }
    pkg[section][stub.name] = link;
    writeFileSync(pkgPath, JSON.stringify(pkg, null, 4) + '\n');

    let inImporter = false;
    let done = false;
    for (let i = 0; i < lock.length && !done; i++) {
        if (/^ {2}\S/.test(lock[i])) {
            inImporter = lock[i] === `  ${stub.importer}:`;
            continue;
        }
        if (inImporter && lock[i].trim() === `'${stub.name}':`) {
            lock[i + 1] = lock[i + 1].replace(/specifier: .*/, `specifier: ${link}`);
            lock[i + 2] = lock[i + 2].replace(/version: .*/, `version: ${link}`);
            done = true;
        }
    }
    if (!done) {
        console.error(`stub-docs-deps: ${stub.name} not found in the ${stub.importer} importer of pnpm-lock.yaml`);
        process.exit(1);
    }
    console.log(`stub-docs-deps: ${stub.importer} now uses the e2e stub for ${stub.name}`);
}
writeFileSync(lockPath, lock.join('\n'));
