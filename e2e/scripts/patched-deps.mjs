#!/usr/bin/env node
// Moves a few transitive dependencies of the pinned WebClients commit to releases that fix a
// security advisory, by editing pnpm-lock.yaml so that --frozen-lockfile still holds. Only
// versions inside the range the depending package asks for are used, so nothing else changes.
// Each entry names the advisory; drop it once e2e/webclients.lock moves to a commit that already
// resolves the fixed version.
//
// web/build.sh, e2e/scripts/build-client.sh and web/audit/run.sh run it right after
// prune-internal-deps.mjs, on a checkout whose lockfile they have just reset, so the audit checks
// exactly what is built.
//
// Usage: node patched-deps.mjs <path-to-WebClients>
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const PATCHED = [
    {
        // GHSA-mc5p-3gj7-h877: es-toolkit/compat template() compiles attacker-controlled options.
        // Reached through mermaid (^1.45.1), in Calendar via @proton/meet > @excalidraw.
        name: 'es-toolkit',
        from: '1.46.1',
        to: '1.53.1',
        integrity: 'sha512-VhMc6IXmexu8iYFfL2aaAww6IvJTdHlqBLruLoEUs33YD4IcP5DdZcLOybMsMmmLsiy1c8PsiLsrM0DdIuuRUA==',
    },
];

const root = process.argv[2];
if (!root) {
    console.error('usage: patched-deps.mjs <path-to-WebClients>');
    process.exit(2);
}
const lockPath = join(root, 'pnpm-lock.yaml');
let lock = readFileSync(lockPath, 'utf8');
for (const { name, from, to, integrity } of PATCHED) {
    const key = `\n  ${name}@${from}:`;
    if (!lock.includes(key)) {
        // Another commit (the Docs pin) or an already fixed lockfile: nothing to move.
        console.log(`patched-deps: ${name}@${from} not in the lockfile, left alone`);
        continue;
    }
    // The packages entry: its version and integrity.
    lock = lock.replace(
        new RegExp(`\\n  ${name.replace(/[/@.]/g, '\\$&')}@${from.replace(/\./g, '\\.')}:\\n    resolution: \\{integrity: [^}]+\\}`),
        `\n  ${name}@${to}:\n    resolution: {integrity: ${integrity}}`
    );
    // The snapshots entry and every dependent's reference to it.
    lock = lock.split(`\n  ${name}@${from}:`).join(`\n  ${name}@${to}:`);
    lock = lock.split(`\n      ${name}: ${from}\n`).join(`\n      ${name}: ${to}\n`);
    if (lock.includes(`${name}@${from}`) || lock.includes(`${name}: ${from}\n`)) {
        console.error(`patched-deps: ${name}@${from} is still referenced; the lockfile format changed`);
        process.exit(1);
    }
    console.log(`patched-deps: ${name} ${from} -> ${to}`);
}
writeFileSync(lockPath, lock);
