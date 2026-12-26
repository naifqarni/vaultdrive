#!/usr/bin/env node
// Changes that keep the Proton web apps within their Content-Security-Policy (app_headers in
// web/Caddyfile, docs/security/web-headers.md) without a violation report on every page.
// Each patch is skipped with a warning when the upstream code moved, so a newer WebClients pin
// still builds; the browser tests then fail on the violation it was there to avoid
// (e2e/scripts/csp-check.ts).
//
// Usage: node csp-fixes.mjs <path-to-WebClients>
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const root = process.argv[2];
if (!root) {
    console.error('usage: csp-fixes.mjs <path-to-WebClients>');
    process.exit(2);
}

let applied = 0;
const append = (file, anchor, text, what) => {
    let body;
    try {
        body = readFileSync(join(root, file), 'utf8');
    } catch {
        return; // not in this checkout (the Docs pin has no Account app, and so on)
    }
    if (body.includes(text)) {
        return; // already applied
    }
    if (!body.includes(anchor)) {
        console.warn(`csp-fixes: ${file}: ${what} not patched, the code changed`);
        return;
    }
    writeFileSync(join(root, file), body.replace(anchor, anchor + text));
    applied++;
};

// zod (Account's settings, the recovery kit's pdfme) compiles schemas with `new Function` when
// the page allows it, and finds out by trying one: the policy has no 'unsafe-eval', so the try
// fails, zod falls back to its interpreter, and the browser reports the refused eval. "jitless"
// skips the try. zod keeps its settings on globalThis.__zod_globalConfig, one object for every
// copy of zod in the page, so setting it here, in the script every Account and Calendar page runs
// before the app's own (Proton's pre.ts, its own <script>), covers them all. Drive has no pre
// script, and no zod object schema of its own.
append(
    'packages/shared/lib/supported/pre.ts',
    "import { SupportedBrowserValue } from './interface';\n",
    '\n// vaultdrive (web/scripts/csp-fixes.mjs): no `new Function` probe from zod under the apps\' CSP.\n' +
        'const zodConfig = ((globalThis as any).__zod_globalConfig ??= {});\nzodConfig.jitless = true;\n',
    'zod jitless'
);

console.log(`csp-fixes: ${applied} patches applied`);
