// node --test web/scripts/csp-inline.test.mjs
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdirSync, mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

import { allowedHashes, checkBuilds, checkPage } from './csp-inline.mjs';

const hash = (s) => `sha256-${createHash('sha256').update(s).digest('base64')}`;
const web = new URL('../Caddyfile', import.meta.url).pathname;

test("the apps' policy lists the hashes it allows", () => {
    const hashes = allowedHashes(web);
    assert.ok(hashes.size >= 2, `${hashes.size} hashes`);
    for (const h of hashes) assert.match(h, /^sha256-[A-Za-z0-9+/]{43}=$/);
});

test('an inline script runs only if its hash is listed', () => {
    const body = '\n  console.log(1);\n';
    const page = `<html><head><script>${body}</script></head></html>`;
    assert.equal(checkPage(page, new Set([hash(body)])).length, 0);
    const problems = checkPage(page, new Set());
    assert.equal(problems.length, 1);
    assert.match(problems[0], new RegExp(hash(body).replace(/[+/]/g, '\\$&')));
});

test('scripts that do not run, and files, need no hash', () => {
    const page =
        '<script src="/a.js"></script><script defer="defer" src="/b.js"></script>' +
        '<script type="application/json" id="configData">{"a":1}</script><script></script>';
    assert.deepEqual(checkPage(page, new Set()), []);
});

test('a module script needs a hash too', () => {
    assert.equal(checkPage('<script type="module">import "/x.js"</script>', new Set()).length, 1);
});

test('inline handlers and javascript: URLs are refused', () => {
    assert.equal(checkPage('<body onload="go()"></body>', new Set()).length, 1);
    assert.equal(checkPage('<a href="javascript:go()">x</a>', new Set()).length, 1);
    assert.equal(checkPage('<a href="/online">x</a><div data-onload="x"></div>', new Set()).length, 0);
});

test('a build is checked page by page, the office editor aside', () => {
    const dir = mkdtempSync(join(tmpdir(), 'csp-inline-'));
    mkdirSync(join(dir, 'assets/office'), { recursive: true });
    writeFileSync(join(dir, 'index.html'), '<script src="/a.js"></script>');
    writeFileSync(join(dir, 'assets/office/editor.html'), '<script>anything()</script>');
    assert.deepEqual(checkBuilds(web, [dir]), []);
    writeFileSync(join(dir, 'assets/x.html'), '<script>bad()</script>');
    assert.equal(checkBuilds(web, [dir]).length, 1);
});
