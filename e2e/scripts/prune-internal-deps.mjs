#!/usr/bin/env node
// Removes Proton-internal test packages (@tpe/*) from a WebClients checkout.
//
// They are hosted on Proton's private GitLab (gitlab.protontech.ch) and are only used by
// workspaces that are not part of the public mirror (tests, applications/account-docs).
// pnpm verifies every lockfile entry against the repo's supply-chain policy before installing,
// so with these entries present the install fails for anyone outside Proton's network.
// After pruning, the policy check still runs, and covers everything that gets installed.
//
// Usage: node prune-internal-deps.mjs <path-to-WebClients>
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const root = process.argv[2];
if (!root) {
    console.error('usage: prune-internal-deps.mjs <path-to-WebClients>');
    process.exit(2);
}

const SCOPE = /^(\s*)'?@tpe\/[^':]+(@[^':]*)?(\([^:]*\))?'?:/;

const prune = (file) => {
    const path = join(root, file);
    const lines = readFileSync(path, 'utf8').split('\n');
    const out = [];
    let removed = 0;
    for (let i = 0; i < lines.length; i++) {
        const match = SCOPE.exec(lines[i]);
        if (!match) {
            out.push(lines[i]);
            continue;
        }
        removed++;
        const indent = match[1].length;
        // Drop the nested block that belongs to this key.
        while (i + 1 < lines.length) {
            const next = lines[i + 1];
            const nextIndent = next.length - next.trimStart().length;
            if (next.trim() === '') {
                // A blank line ends a block in the lockfile; swallow it with the block.
                if (i + 2 < lines.length && lines[i + 2].trim() !== '') {
                    const afterIndent = lines[i + 2].length - lines[i + 2].trimStart().length;
                    if (afterIndent > indent) {
                        i++;
                        continue;
                    }
                }
                i++;
                break;
            }
            if (nextIndent <= indent) {
                break;
            }
            i++;
        }
    }
    writeFileSync(path, out.join('\n'));
    console.log(`${file}: removed ${removed} @tpe entries`);
};

prune('pnpm-lock.yaml');
prune('pnpm-workspace.yaml');
