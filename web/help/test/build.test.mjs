// The help pages' build (web/help/build.mjs): the page checks and what it writes.
//
//   node --test web/help/test/*.test.mjs
import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync, existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { after, describe, test } from 'node:test';
import { fileURLToPath } from 'node:url';

import http from 'node:http';

import { build, checkFragment, helpHeaders, parseHref, parseMeta, serveHelp } from '../build.mjs';

const here = dirname(fileURLToPath(import.meta.url));
const temp = mkdtempSync(join(tmpdir(), 'help-test-'));
after(() => rmSync(temp, { recursive: true, force: true }));

const meta = (title, order = 10) => `<!-- title: ${title} | summary: About ${title}. | order: ${order} -->\n`;

// A small site in both languages: the home, two staff guides and a security guide.
const site = {
    'en/index.html': `<!-- title: FSS Help | summary: Guides for this server. -->\n<p>Start with <a href="staff/share">sharing</a>.</p>\n`,
    'ar/index.html': `<!-- title: مساعدة FSS | summary: أدلة هذا الخادم. -->\n<p>ابدأ من <a href="staff/share">المشاركة</a>.</p>\n`,
    'en/staff/share.html':
        meta('Share a file', 20) +
        `<p>Lead.</p>\n<h2 id="with-people">With people</h2>\n<ol class="steps"><li>Click <strong>Share</strong>.</li><li>Press <kbd>Enter</kbd>.</li></ol>\n<aside class="secure"><p>The key travels in the link.</p></aside>\n<h2 id="links">Links</h2>\n<p>See <a href="#with-people">above</a> and <a href="security/keys#where">keys</a>.</p>\n<figure data-shot="staff-share-dialog"><figcaption>The share dialog</figcaption></figure>\n<table><thead><tr><th scope="col">Role</th><th scope="col">Can</th></tr></thead><tbody><tr><td>Viewer</td><td>Read</td></tr></tbody></table>\n`,
    'ar/staff/share.html':
        meta('مشاركة ملف', 20) +
        `<p>مقدمة.</p>\n<h2 id="with-people">مع الأشخاص</h2>\n<p>انظر <a href="security/keys#where">المفاتيح</a>.</p>\n<h2 id="links">الروابط</h2>\n<p>نص.</p>\n<figure data-shot="staff-share-dialog"><figcaption>نافذة المشاركة</figcaption></figure>\n`,
    'en/staff/upload.html': meta('Upload', 10) + `<p>Upload a file.</p>\n<aside class="note">Drag it in.</aside>\n`,
    'ar/staff/upload.html': meta('رفع', 10) + `<p>ارفع ملفًا.</p>\n`,
    'en/security/keys.html': meta('Keys') + `<h2 id="where">Where keys live</h2>\n<p>On your device. <code>AES-256</code></p>\n`,
    'ar/security/keys.html': meta('المفاتيح') + `<h2 id="where">أين تُحفظ المفاتيح</h2>\n<p>على جهازك.</p>\n`,
};

let n = 0;
const writeSite = (files) => {
    const dir = join(temp, `site-${n++}`);
    for (const [path, content] of Object.entries(files)) {
        mkdirSync(dirname(join(dir, 'pages', path)), { recursive: true });
        writeFileSync(join(dir, 'pages', path), content);
    }
    return dir;
};
const buildSite = (files, opts = {}) => {
    const dir = writeSite(files);
    const result = build({ pagesDir: join(dir, 'pages'), outDir: join(dir, 'dist'), shotsDirs: [join(dir, 'shots')], ...opts });
    return { ...result, dir, out: join(dir, 'dist') };
};
const errorsOf = (body) => checkFragment(body).errors.map((e) => e.message);

describe('the page checks', () => {
    test('a script tag is refused', () => {
        assert.match(errorsOf('<p>Hi</p>\n<script>alert(1)</script>\n').join('\n'), /<script>: no scripts/);
        assert.match(errorsOf('<p>Hi<SCRIPT src="x.js"></SCRIPT></p>').join('\n'), /<script>: no scripts/);
    });

    test('style attributes, styles and inline handlers are refused', () => {
        assert.match(errorsOf('<p style="color:red">Hi</p>').join('\n'), /no style attributes/);
        assert.match(errorsOf('<style>p{}</style>').join('\n'), /no scripts or styles/);
        assert.match(errorsOf('<p onclick="x()">Hi</p>').join('\n'), /no inline handlers/);
        assert.match(errorsOf('<p><a href="staff/x" onmouseover="x()">x</a></p>').join('\n'), /no inline handlers/);
    });

    test('unknown tags and attributes are refused', () => {
        assert.match(errorsOf('<div>Hi</div>').join('\n'), /<div> is not allowed/);
        assert.match(errorsOf('<p><img src="a.png"></p>').join('\n'), /<img> is not allowed/);
        assert.match(errorsOf('<iframe src="x"></iframe>').join('\n'), /<iframe> is not allowed/);
        assert.match(errorsOf('<p class="big">Hi</p>').join('\n'), /<p class> is not allowed/);
        assert.match(errorsOf('<aside class="danger"><p>x</p></aside>').join('\n'), /use note, warn or secure/);
        assert.match(errorsOf('<h2>No id</h2>').join('\n'), /<h2> needs id/);
    });

    test('external and absolute links are refused', () => {
        for (const href of ['https://example.com', 'http://example.com/x', '//example.com', 'mailto:a@b.c', 'javascript:alert(1)', 'JavaScript:x', '/settings']) {
            assert.ok(parseHref(href).error, href);
            assert.ok(errorsOf(`<p><a href="${href}">x</a></p>`).length, href);
        }
        assert.match(errorsOf('<p><a href="https://example.com">x</a></p>').join('\n'), /leaves the help pages/);
        assert.deepEqual(parseHref('staff/share#with-people'), { key: 'staff/share', hash: 'with-people' });
        assert.deepEqual(parseHref('#top-tip'), { key: '', hash: 'top-tip' });
        assert.deepEqual(parseHref('admin'), { key: 'admin', hash: null });
    });

    test('markup must be well formed', () => {
        assert.match(errorsOf('<p>One <strong>two</p>').join('\n'), /<strong> is not closed/);
        assert.match(errorsOf('<p>Fish & chips</p>').join('\n'), /bare "&"/);
        assert.match(errorsOf('Loose text').join('\n'), /text outside any block/);
        assert.match(errorsOf('<li>Item</li>').join('\n'), /<li> at the top level/);
        assert.match(errorsOf('<h2 id="a">A</h2><h2 id="a">B</h2>').join('\n'), /used twice/);
        assert.match(errorsOf('<h2 id="main">A</h2>').join('\n'), /used by the page frame/);
        assert.deepEqual(errorsOf('<p>Fish &amp; chips &rarr; <code>a &lt; b</code><br></p>\n<!-- a comment -->\n'), []);
    });

    test('links that hide a scheme or leave the help are refused', () => {
        const hrefs = [
            'java&#115;cript:alert(1)', 'java&#x73;cript:alert(1)', '&#106;avascript:x', ' javascript:x', '&#x20;javascript:x', '\tjavascript:x', '&#9;javascript:x',
            'java&Tab;script:x', 'javascript&colon;x', 'data:text/html,x', 'vbscript:x', '\\\\evil.example', '/\\evil.example', '..', '../x', 'staff/../../x',
            'staff/x#a&quot; onmouseover=&quot;y', 'staff/x?y=1',
        ];
        for (const href of hrefs) {
            assert.ok(errorsOf(`<p><a href="${href}">x</a></p>`).length, href);
        }
        assert.ok(errorsOf('<p><a href=javascript:alert(1)>x</a></p>').length, 'unquoted');
        for (const bad of ['<p><a href="#x" formaction="javascript:x">x</a></p>', '<base href="//evil.example">', '<p><img src="x" srcset="y"></p>', '<svg onload="x"></svg>', '<p><a/href="javascript:x">x</a></p>', '<p><a href="#x" href="javascript:y">x</a></p>', '<figure data-shot="../../etc/passwd"></figure>', '<figure data-shot="a/b"></figure>']) {
            assert.ok(errorsOf(bad).length, bad);
        }
    });

    test('a numeric reference past U+10FFFF is a page error, not a crash', () => {
        assert.doesNotThrow(() => checkFragment('<h2 id="a">&#x110000;</h2>\n<p><a href="#&#x110000;">x</a></p>'));
        const page = '<!-- title: T -->\n<h2 id="a">A &#x110000;</h2>\n<p><a href="#&#99999999;">x</a></p>\n';
        const { errors } = buildSite({ 'en/index.html': page, 'ar/index.html': page });
        assert.match(errors.join('\n'), /index.html:3: "#&#99999999;"/);
    });

    test('the metadata line', () => {
        assert.deepEqual(parseMeta('<!-- title: Share | summary: Share files. | order: 30 -->\n<p>x</p>').meta, { title: 'Share', summary: 'Share files.', order: 30 });
        assert.match(parseMeta('<p>No metadata</p>').error, /first line must be the metadata/);
        assert.match(parseMeta('<!-- title: X | order: soon -->').error, /not a whole number/);
        assert.match(parseMeta('<!-- title: X | colour: red -->').error, /unknown metadata/);
    });
});

describe('the build', () => {
    test('a broken link fails the build, with the file and line', () => {
        const { errors } = buildSite({ ...site, 'en/staff/upload.html': meta('Upload') + `<p>x</p>\n<p><a href="staff/missing">gone</a></p>\n` });
        assert.equal(errors.length, 1, errors.join('\n'));
        assert.match(errors[0], /en\/staff\/upload\.html:3: link to "staff\/missing": no such page in en/);
    });

    test('a link to an #id that does not exist fails the build, per language', () => {
        const { errors } = buildSite({ ...site, 'ar/security/keys.html': meta('المفاتيح') + `<h2 id="elsewhere">مكان آخر</h2>\n` });
        assert.ok(errors.some((e) => /ar\/staff\/share\.html:\d+: link to "security\/keys#where": .* has no id "where"/.test(e)), errors.join('\n'));
        assert.ok(!errors.some((e) => e.includes('en/staff/share.html')), errors.join('\n'));
    });

    test('a script in a page fails the build and nothing is written', () => {
        const { errors, out } = buildSite({ ...site, 'en/staff/upload.html': meta('Upload') + `<p>x</p><script>1</script>\n` });
        assert.ok(errors.some((e) => /upload\.html:2: <script>/.test(e)), errors.join('\n'));
        assert.equal(existsSync(out), false);
    });

    test('a page missing in one language warns, and fails with strict', () => {
        const { 'ar/staff/upload.html': _, ...partial } = site;
        const loose = buildSite(partial);
        assert.deepEqual(loose.errors, []);
        assert.match(loose.warnings.join('\n'), /pages\/ar\/staff\/upload\.html is missing/);
        // The English page's language link goes to the Arabic home instead.
        assert.match(readFileSync(join(loose.out, 'staff/upload/index.html'), 'utf8'), /<a href="\.\.\/\.\.\/ar\/" hreflang="ar"/);
        const strict = buildSite(partial, { strict: true });
        assert.match(strict.errors.join('\n'), /pages\/ar\/staff\/upload\.html is missing/);
    });

    test('pages come out in the frame, Arabic right to left', () => {
        const { errors, warnings, out } = buildSite(site, { strict: true });
        assert.deepEqual(errors, []);
        assert.deepEqual(warnings, []);
        const en = readFileSync(join(out, 'staff/share/index.html'), 'utf8');
        const ar = readFileSync(join(out, 'ar/staff/share/index.html'), 'utf8');
        assert.match(en, /<html lang="en" dir="ltr">/);
        assert.match(ar, /<html lang="ar" dir="rtl">/);
        // The frame: skip link, landmarks, the language switch to the same page, back to Drive.
        for (const html of [en, ar]) {
            assert.match(html, /<a class="skip" href="#main">/);
            assert.match(html, /<main id="main"/);
            assert.match(html, /<nav class="sidebar" id="nav"/);
            assert.match(html, /<a class="to-drive" href="\/">/);
            assert.doesNotMatch(html, /<script|style=|https?:\/\//);
        }
        assert.match(en, /<a href="\.\.\/\.\.\/ar\/staff\/share\/" hreflang="ar" lang="ar" dir="rtl"/);
        assert.match(ar, /<a href="\.\.\/\.\.\/\.\.\/staff\/share\/" hreflang="en" lang="en" dir="ltr"/);
        assert.match(ar, /الموظفون/);
        assert.match(ar, /العودة إلى Drive/);
        // Links rewritten for the page's place; #ids kept.
        assert.match(en, /href="\.\.\/\.\.\/security\/keys\/#where"/);
        assert.match(en, /href="#with-people"/);
        assert.match(ar, /href="\.\.\/\.\.\/security\/keys\/#where"/);
        // Contents from the h2s, the current page marked, previous and next in order.
        assert.match(en, /<nav class="toc"[^>]*>.*<a href="#with-people">With people<\/a>.*<a href="#links">Links<\/a>/s);
        assert.match(en, /<a href="\.\/" aria-current="page">Share a file<\/a>/);
        assert.match(en, /rel="prev" href="\.\.\/upload\/"/);
        assert.match(en, /rel="next" href="\.\.\/\.\.\/security\/keys\/"/);
        // Callouts get their label, tables their scrolling box, and no shot means no figure.
        assert.match(en, /<div class="callout secure" role="note"><p class="callout-label">How it is protected<\/p>/);
        assert.match(en, /<div class="table-wrap" tabindex="0"><table>/);
        assert.doesNotMatch(en, /<figure|The share dialog/);
        // Assets with hashed names, the fonts beside them.
        const pages = JSON.parse(readFileSync(join(out, 'pages.json'), 'utf8'));
        assert.match(pages.assets.css, /^assets\/help\.[0-9a-f]{10}\.css$/);
        const css = readFileSync(join(out, pages.assets.css), 'utf8');
        for (const [, font] of css.matchAll(/url\(fonts\/([^)]+)\)/g)) {
            assert.ok(existsSync(join(out, 'assets/fonts', font)), font);
        }
        assert.ok(existsSync(join(out, 'assets/fonts/LICENSE-IBM-Plex-OFL.txt')));
        assert.doesNotMatch(css, /https?:\/\/|@import/);
        // The sitemap.
        assert.deepEqual(pages.languages, { en: { dir: 'ltr', path: '' }, ar: { dir: 'rtl', path: 'ar/' } });
        const paths = pages.pages.map((p) => p.path).sort();
        assert.deepEqual(paths, ['', 'ar/', 'ar/security/', 'ar/security/keys/', 'ar/staff/', 'ar/staff/share/', 'ar/staff/upload/', 'security/', 'security/keys/', 'staff/', 'staff/share/', 'staff/upload/']);
        assert.deepEqual(pages.shots.missing, ['staff-share-dialog-ar', 'staff-share-dialog-en']);
    });

    test('section pages and the home list the guides', () => {
        const { out } = buildSite(site);
        const section = readFileSync(join(out, 'staff/index.html'), 'utf8');
        assert.match(section, /<h1>Staff<\/h1>/);
        assert.match(section, /<a href="upload\/">Upload<\/a><\/h3><p>About Upload\.<\/p>.*<a href="share\/">Share a file<\/a>/s);
        const home = readFileSync(join(out, 'ar/index.html'), 'utf8');
        assert.match(home, /<html lang="ar" dir="rtl">/);
        assert.match(home, /<h2 id="all-guides">كل الأدلة<\/h2>/);
        assert.match(home, /<h3 id="guides-staff"><a href="staff\/">الموظفون<\/a><\/h3>/);
        assert.match(home, /href="staff\/share\/">المشاركة<\/a>/);
    });

    test('a screenshot, once taken, is shown with its caption as alt', () => {
        const dir = writeSite(site);
        mkdirSync(join(dir, 'shots'));
        // A 2x3 PNG header is enough for the size.
        const png = Buffer.alloc(33);
        Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]).copy(png);
        png.writeUInt32BE(2, 16);
        png.writeUInt32BE(3, 20);
        writeFileSync(join(dir, 'shots', 'staff-share-dialog-ar.png'), png);
        const { errors } = build({ pagesDir: join(dir, 'pages'), outDir: join(dir, 'dist'), shotsDirs: [join(dir, 'shots')] });
        assert.deepEqual(errors, []);
        const ar = readFileSync(join(dir, 'dist/ar/staff/share/index.html'), 'utf8');
        assert.match(ar, /<figure class="shot"><img src="\.\.\/\.\.\/\.\.\/assets\/shots\/staff-share-dialog-ar\.[0-9a-f]{10}\.png" alt="نافذة المشاركة" width="2" height="3"/);
        assert.doesNotMatch(readFileSync(join(dir, 'dist/staff/share/index.html'), 'utf8'), /<figure/);
    });
});

describe('what a page becomes', () => {
    test('comments, even ones a browser ends early, never reach the output', () => {
        const page = (title) =>
            `<!-- title: ${title} | summary: S. -->\n<!--> <script>alert(1)</script> -->\n<!-- --!> <p onclick="x">y</p> -->\n<p>Text &lt;script&gt; <a href="index">home</a></p>\n`;
        const { errors, out } = buildSite({ 'en/index.html': page('T"><script>x</script>'), 'ar/index.html': page('ع') });
        assert.deepEqual(errors, []);
        const html = readFileSync(join(out, 'index.html'), 'utf8');
        assert.doesNotMatch(html, /<script|onclick|<!--/i);
        assert.match(html, /<title>T&quot;&gt;&lt;script&gt;x&lt;\/script&gt; · /);
        assert.match(html, /Text &lt;script&gt;/);
    });
});

describe('serving', () => {
    test('web/Caddyfile gives /help/ a strict policy', () => {
        const headers = helpHeaders(join(here, '../../Caddyfile'));
        const csp = headers['content-security-policy'];
        for (const directive of ["default-src 'none'", "style-src 'self'", "font-src 'self'", "img-src 'self'", "base-uri 'none'", "form-action 'none'", "frame-ancestors 'none'"]) {
            assert.ok(csp.split(/;\s*/).includes(directive), `${directive} in ${csp}`);
        }
        assert.doesNotMatch(csp, /script-src|unsafe|https?:|\*/);
        assert.equal(headers['x-content-type-options'], 'nosniff');
        assert.equal(headers['referrer-policy'], 'no-referrer');
    });

    test('serveHelp answers only from its directory', async () => {
        const { out } = buildSite(site);
        writeFileSync(join(out, '..', 'secret.txt'), 'secret');
        const server = http.createServer((req, res) => serveHelp(req, res, out, { 'x-help': '1' }) || res.writeHead(418).end());
        await new Promise((ok) => server.listen(0, '127.0.0.1', ok));
        const get = (path) =>
            new Promise((ok, fail) =>
                http.get({ host: '127.0.0.1', port: server.address().port, path }, (res) => {
                    let body = '';
                    res.on('data', (d) => (body += d));
                    res.on('end', () => ok({ status: res.statusCode, body, headers: res.headers }));
                }).on('error', fail)
            );
        try {
            for (const path of ['/help/../secret.txt', '/help/..%2fsecret.txt', '/help/%2e%2e%2fsecret.txt', '/help/..%2F..%2F..%2Fetc%2Fpasswd', '/help//etc/passwd', '/help/%00', '/help/%E0%A4%A']) {
                const r = await get(path);
                assert.notEqual(r.status, 200, path);
                assert.doesNotMatch(r.body, /secret|root:/, path);
            }
            const missing = await get('/help/no-such/');
            assert.equal(missing.status, 404);
            assert.equal(missing.headers['x-help'], '1');
            assert.equal((await get('/help/')).status, 200);
            assert.equal((await get('/helpfoo')).status, 418);
        } finally {
            server.close();
        }
    });
});
