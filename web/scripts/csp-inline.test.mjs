// node --test web/scripts/csp-inline.test.mjs
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdirSync, mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

import { execFileSync } from 'node:child_process';
import { existsSync, readFileSync } from 'node:fs';

import { allowedHashes, checkBuilds, checkPage } from './csp-inline.mjs';

const hash = (s) => `sha256-${createHash('sha256').update(s).digest('base64')}`;
const web = new URL('../Caddyfile', import.meta.url).pathname;

// One hash: the API's challenge frame (internal/server/challenge.go), whose text no build step
// changes. The apps' own pages have no inline script (csp-fixes.mjs moves them into files): a
// hash of one would hold for the build it came from only.
test("the apps' policy lists the challenge frame's hash alone", () => {
    const hashes = allowedHashes(web);
    assert.equal(hashes.size, 1, `${[...hashes].join(' ')}`);
    for (const h of hashes) assert.match(h, /^sha256-[A-Za-z0-9+/]{43}=$/);
});

test('a script is hashed as the browser reads it, CR LF as LF', () => {
    const page = '<script>\r\n  go();\r\n</script>';
    assert.deepEqual(checkPage(page, new Set([hash('\n  go();\n')])), []);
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

// csp-fixes.mjs moves the inline scripts of the apps' page templates into files of their own
// under the app's public/ folder (copied into the build as is), and is idempotent.
test("csp-fixes.mjs leaves the apps' page templates without an inline script", () => {
    const root = mkdtempSync(join(tmpdir(), 'csp-fixes-'));
    mkdirSync(join(root, 'applications/drive/src'), { recursive: true });
    const script = "\n    const showError = () => {};\n    document.querySelector('script[src*=\"/index\"]');\n";
    writeFileSync(
        join(root, 'applications/drive/src/app.ejs'),
        `<html><head><script id="configData" type="application/json">\n<%= defineWebpackConfig %>\n</script></head>` +
            `<body><div class="app-root"></div><script>${script}</script></body></html>`
    );
    const run = () => execFileSync('node', [new URL('./csp-fixes.mjs', import.meta.url).pathname, root], { stdio: 'pipe' });
    run();
    const page = readFileSync(join(root, 'applications/drive/src/app.ejs'), 'utf8');
    const src = page.match(/<script src="(\/assets\/csp\/inline-[0-9a-f]{16}\.js)"><\/script><\/body>/);
    assert.ok(src, page);
    assert.ok(page.includes('<%= defineWebpackConfig %>'), 'the JSON config block stays');
    const file = join(root, 'applications/drive/public', src[1]);
    assert.ok(existsSync(file));
    assert.ok(readFileSync(file, 'utf8').includes(script.trim()));
    assert.deepEqual(checkPage(page, new Set()), []);
    run();
    assert.equal(readFileSync(join(root, 'applications/drive/src/app.ejs'), 'utf8'), page);
});
