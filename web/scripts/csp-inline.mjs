#!/usr/bin/env node
// Checks a build of the web apps against the scripts the apps' Content-Security-Policy allows
// (app_headers in web/Caddyfile, docs/security/web-headers.md): every inline script that runs
// (a <script> without src whose type is JavaScript) must be listed there by its sha256 hash,
// and no page may carry an inline event handler (onload="...") or a javascript: URL, which no
// hash can allow. A build that fails would show a page whose script the browser refuses.
//
//   node web/scripts/csp-inline.mjs web/Caddyfile <dist directory>...
//
// The web image (web/Dockerfile, stage csp) and deploy/proxy/package.sh run it on the builds
// they ship, and e2e/scripts/serve-client.mjs on the builds the browser tests serve. The apps'
// own pages have no inline script left (web/scripts/csp-fixes.mjs moves them into files): the
// one hash the policy lists is the API's challenge frame, which no build step changes.
import { createHash } from 'node:crypto';
import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

// The script hashes the apps' policy allows ('sha256-...'), from a Caddyfile's app_headers.
export const allowedHashes = (caddyfile) => {
    const text = readFileSync(caddyfile, 'utf8');
    const start = text.indexOf('(app_headers) {');
    if (start < 0) {
        throw new Error(`${caddyfile}: no (app_headers) snippet`);
    }
    const block = text.slice(start, text.indexOf('\n}', start));
    const scriptSrc = block.match(/script-src ([^;"]*)/);
    if (!scriptSrc) {
        throw new Error(`${caddyfile}: (app_headers) has no script-src`);
    }
    return new Set([...scriptSrc[1].matchAll(/'(sha256-[A-Za-z0-9+/=]+)'/g)].map((m) => m[1]));
};

// The MIME types a browser runs a classic script for (the HTML standard's "JavaScript MIME type
// essence match"), and "module".
export const jsTypes =
    /^(?:module|(?:application|text)\/(?:javascript|ecmascript|x-javascript|x-ecmascript)|text\/(?:javascript1\.[0-5]|jscript|livescript))$/i;

// The value of an attribute of a tag's attribute text (not a word inside another attribute's
// name, such as data-src), or undefined. A quoted value may end without its quote: a template
// tag's ">" in it (src="/x.js?v=<%= v %>") ends the tag text there.
export const attr = (attrs, name) => {
    const m = attrs.match(new RegExp(`(?:^|\\s)${name}\\s*=\\s*(?:"([^"]*)"?|'([^']*)'?|([^\\s"'>]+))`, 'i'));
    return m ? (m[1] ?? m[2] ?? m[3]) : undefined;
};

const runs = (attrs) => {
    if (attr(attrs, 'src') !== undefined) {
        return false;
    }
    const type = attr(attrs, 'type')?.trim();
    return !type || jsTypes.test(type);
};

// The problems of one page: inline scripts not in `allowed`, inline handlers, javascript: URLs.
export const checkPage = (html, allowed) => {
    const problems = [];
    for (const [, attrs, body] of html.matchAll(/<script\b([^>]*)>([\s\S]*?)<\/script>/gi)) {
        if (!runs(attrs) || body.trim() === '') {
            continue;
        }
        // The browser hashes the script's text as parsed, with every CR LF or lone CR read as LF.
        const text = body.replace(/\r\n?/g, '\n');
        const hash = `sha256-${createHash('sha256').update(text, 'utf8').digest('base64')}`;
        if (!allowed.has(hash)) {
            problems.push(`an inline script the policy does not allow: '${hash}' (${JSON.stringify(body.trim().slice(0, 60))}...)`);
        }
    }
    // Tags only, outside scripts: an attribute that starts with "on", or a javascript: URL.
    const markup = html.replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi, '').replace(/<style\b[^>]*>[\s\S]*?<\/style>/gi, '');
    for (const [tag] of markup.matchAll(/<[a-z][^>]*>/gi)) {
        const handler = tag.match(/\s(on[a-z]+)\s*=/i);
        if (handler) {
            problems.push(`an inline event handler (${handler[1]}): ${tag.slice(0, 80)}`);
        }
        if (/\s(?:href|src|action|formaction)\s*=\s*["']?\s*javascript:/i.test(tag)) {
            problems.push(`a javascript: URL: ${tag.slice(0, 80)}`);
        }
    }
    return problems;
};

const pages = (dir) => {
    const out = [];
    for (const name of readdirSync(dir)) {
        const path = join(dir, name);
        if (statSync(path).isDirectory()) {
            // The office editor's pages have their own policy (office_headers).
            if (name !== 'office' && name !== 'node_modules') {
                out.push(...pages(path));
            }
        } else if (name.endsWith('.html')) {
            out.push(path);
        }
    }
    return out;
};

// The problems of every page under the given builds, as "file: problem".
export const checkBuilds = (caddyfile, dirs) => {
    const allowed = allowedHashes(caddyfile);
    const problems = [];
    for (const dir of dirs) {
        for (const page of pages(dir)) {
            for (const p of checkPage(readFileSync(page, 'utf8'), allowed)) {
                problems.push(`${page}: ${p}`);
            }
        }
    }
    return problems;
};

if (process.argv[1] === fileURLToPath(import.meta.url)) {
    const [caddyfile, ...dirs] = process.argv.slice(2);
    if (!caddyfile || dirs.length === 0) {
        console.error('usage: csp-inline.mjs <Caddyfile> <dist directory>...');
        process.exit(2);
    }
    const problems = checkBuilds(caddyfile, dirs);
    for (const p of problems) {
        console.error(`csp-inline: ${p}`);
    }
    if (problems.length) {
        console.error(
            "csp-inline: move the script to a file (web/scripts/csp-fixes.mjs does that for the apps' page templates); " +
                "a hash in (app_headers) holds only for text no build step changes, such as the API's challenge frame"
        );
        process.exit(1);
    }
    console.log(`csp-inline: ${dirs.length} builds, every inline script allowed by the apps' policy`);
}
