#!/usr/bin/env node
// Changes that keep the Proton web apps within their Content-Security-Policy (app_headers in
// web/Caddyfile, docs/security/web-headers.md) without a violation report on every page.
// Each patch is skipped with a warning when the upstream code moved, so a newer WebClients pin
// still builds; the browser tests then fail on the violation it was there to avoid
// (e2e/scripts/csp-check.ts).
//
// Usage: node csp-fixes.mjs <path-to-WebClients>
import { createHash } from 'node:crypto';
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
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

// No inline scripts in the apps' pages. Drive's index.html and urls.html carry Proton's "Oops,
// something went wrong" script inline (shown when the main bundle fails to load). A policy can
// allow an inline script only by the hash of its exact text, and that text is not the same in
// every build: a production build minifies it (html-webpack-plugin's minifyJS, through terser),
// a development build keeps it as written, and any other tool or version on the build machine
// can change it again. So each inline script of an app's page templates moves to a file of its
// own under the app's public/ folder (copied into the build as it is, never minified), named by
// its content's hash so that a new version is never served from a cache, and the page loads it
// with <script src>, which 'self' allows. It stays where it was in the page, so it still runs
// after the deferred bundle tags it looks for and before they run.
// web/scripts/csp-inline.mjs then fails any build with an inline script left.
const scriptAttr = (attrs, name) => {
    const m = attrs.match(new RegExp(`(?:^|\\s)${name}\\s*=\\s*(?:"([^"]*)"?|'([^']*)'?|([^\\s"'>]+))`, 'i'));
    return m ? (m[1] ?? m[2] ?? m[3]) : undefined;
};
// A classic script (a module stays inline, and csp-inline.mjs then fails the build).
const isJs = (attrs) => {
    const type = scriptAttr(attrs, 'type')?.trim();
    return (
        !type ||
        /^(?:(?:application|text)\/(?:javascript|ecmascript|x-javascript|x-ecmascript)|text\/(?:javascript1\.[0-5]|jscript|livescript))$/i.test(type)
    );
};
for (const app of readdirSync(join(root, 'applications'))) {
    const srcDir = join(root, 'applications', app, 'src');
    if (!existsSync(srcDir)) {
        continue;
    }
    for (const name of readdirSync(srcDir).filter((n) => n.endsWith('.ejs'))) {
        const file = join(srcDir, name);
        const text = readFileSync(file, 'utf8');
        const next = text.replace(/<script\b([^>]*)>([\s\S]*?)<\/script>/gi, (all, attrs, body) => {
            if (scriptAttr(attrs, 'src') !== undefined || !isJs(attrs) || body.trim() === '') {
                return all;
            }
            // Template tags: <%= %> and the {{= }} delimiters some of the templates use.
            if (body.includes('<%') || body.includes('{{')) {
                // A script filled in by the template differs per build: it cannot be a fixed file.
                console.warn(`csp-fixes: applications/${app}/src/${name}: an inline script with template tags stays inline`);
                return all;
            }
            const js = `// vaultdrive (web/scripts/csp-fixes.mjs): an inline script of the page, moved out for the apps' CSP.\n${body.trim()}\n`;
            const id = createHash('sha256').update(js).digest('hex').slice(0, 16);
            const out = join(root, 'applications', app, 'public', 'assets', 'csp');
            mkdirSync(out, { recursive: true });
            writeFileSync(join(out, `inline-${id}.js`), js);
            applied++;
            return `<script src="/assets/csp/inline-${id}.js"></script>`;
        });
        if (next !== text) {
            writeFileSync(file, next);
        }
    }
}

console.log(`csp-fixes: ${applied} patches applied`);
