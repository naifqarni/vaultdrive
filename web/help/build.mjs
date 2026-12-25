#!/usr/bin/env node
// The help pages (web/help/README.md): pages/<lang>/**/*.html -> dist/, one index.html per page
// inside the frame (header, navigation by section, contents, previous and next), English at
// dist/ and Arabic at dist/ar/. No dependencies but Node itself.
//
//   node web/help/build.mjs              build; a page missing in one language is a warning
//   node web/help/build.mjs --strict     the same, and a page missing in one language fails
//   node web/help/build.mjs --serve      build, then serve dist at http://127.0.0.1:4180/help/
//   --pages <dir>  --out <dir>  --port <n>   other places (the tests use them)
//
// Every page is checked before anything is written: only the tags and attributes the README
// allows, no scripts, styles or inline handlers, no link that leaves the help pages, and no
// link to a page or #id that does not exist in that language. Any error fails the build.
//
// Links between pages are written relative to the help root without the language
// ("staff/share#with-people", "admin", "index" for the help home) and come out relative to the
// page ("../share/#with-people"), so the build works under /help/ or from any other path.
//
// A <figure data-shot="name"> is a screenshot: dist-shots/<name>-<lang>.png or
// shots/<name>-<lang>.png, if one is there; otherwise it renders as nothing.
//
// dist/pages.json lists every page (language, path, title, ids) for the tests.

import { createHash } from 'node:crypto';
import { createReadStream, existsSync, mkdirSync, readFileSync, readdirSync, rmSync, statSync, writeFileSync } from 'node:fs';
import http from 'node:http';
import { basename, dirname, extname, join, posix, relative, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));

export const SECTIONS = ['staff', 'admin', 'security'];

// Everything the frame says, per language. The Arabic needs a native speaker's review (as all
// Arabic copy does, ui-redesign/final/FINAL.md).
export const LANGS = {
    en: {
        prefix: '',
        dir: 'ltr',
        name: 'English',
        help: 'Help',
        titleSuffix: 'FSS Help',
        skip: 'Skip to content',
        backToDrive: 'Back to Drive',
        source: 'Source code',
        sourceNote: 'FSS is free software under the GNU AGPL version 3.',
        sectionsNav: 'Help sections',
        home: 'Help home',
        breadcrumb: 'Breadcrumb',
        onThisPage: 'On this page',
        pager: 'Previous and next guide',
        previous: 'Previous',
        next: 'Next',
        inSection: 'Guides in this section',
        allGuides: 'All guides',
        switchTo: 'اقرأ هذه الصفحة بالعربية',
        callouts: { note: 'Tip', warn: 'Warning', secure: 'How it is protected' },
        sections: {
            staff: { label: 'Staff', summary: 'Everyday use of Drive: your files, sharing and your account.' },
            admin: { label: 'Organization admins', summary: "Running your organization's account: members, settings and what admins can see." },
            security: { label: 'Security', summary: 'How your files are protected, written for your IT and security team.' },
        },
    },
    ar: {
        prefix: 'ar',
        dir: 'rtl',
        name: 'العربية',
        help: 'المساعدة',
        titleSuffix: 'مساعدة FSS',
        skip: 'انتقل إلى المحتوى',
        backToDrive: 'العودة إلى Drive',
        source: 'الشيفرة المصدرية',
        sourceNote: 'FSS برنامج حر مرخّص بموجب رخصة GNU AGPL الإصدار 3.',
        sectionsNav: 'أقسام المساعدة',
        home: 'صفحة المساعدة الرئيسية',
        breadcrumb: 'مسار التنقل',
        onThisPage: 'في هذه الصفحة',
        pager: 'الدليل السابق والتالي',
        previous: 'السابق',
        next: 'التالي',
        inSection: 'الأدلة في هذا القسم',
        allGuides: 'كل الأدلة',
        switchTo: 'Read this page in English',
        callouts: { note: 'نصيحة', warn: 'تنبيه', secure: 'كيف تُحمى بياناتك' },
        sections: {
            staff: { label: 'الموظفون', summary: 'الاستخدام اليومي لـ Drive: ملفاتك والمشاركة وحسابك.' },
            admin: { label: 'مسؤولو المؤسسة', summary: 'إدارة حساب مؤسستك: الأعضاء والإعدادات وما يمكن للمسؤولين رؤيته.' },
            security: { label: 'الأمان', summary: 'كيف تُحمى ملفاتك، مكتوب لفريق تقنية المعلومات والأمان لديك.' },
        },
    },
};

// ---------------------------------------------------------------------------------------------
// The page format: what a page may contain.

const VOID = new Set(['br']);
// Tag -> attributes it may carry (name -> check(value) returning an error or '').
const ID_RE = /^[a-z][a-z0-9-]*$/;
const idCheck = (v) => (ID_RE.test(v) ? '' : `id "${v}" must be lowercase letters, digits and dashes, starting with a letter`);
const ALLOWED = {
    h2: { id: idCheck },
    h3: { id: idCheck },
    p: {},
    ul: {},
    ol: { class: (v) => (v === 'steps' ? '' : `<ol class="${v}">: the only class is "steps"`) },
    li: {},
    table: {},
    thead: {},
    tbody: {},
    tr: {},
    th: { scope: (v) => (['col', 'row'].includes(v) ? '' : `scope="${v}": use col or row`), colspan: (v) => (/^[1-9]\d?$/.test(v) ? '' : 'colspan must be a number'), rowspan: (v) => (/^[1-9]\d?$/.test(v) ? '' : 'rowspan must be a number') },
    td: { colspan: (v) => (/^[1-9]\d?$/.test(v) ? '' : 'colspan must be a number'), rowspan: (v) => (/^[1-9]\d?$/.test(v) ? '' : 'rowspan must be a number') },
    strong: {},
    em: {},
    code: {},
    kbd: {},
    a: { href: () => '' }, // checked with the links, below
    br: {},
    aside: { class: (v) => (['note', 'warn', 'secure'].includes(v) ? '' : `<aside class="${v}">: use note, warn or secure`) },
    figure: { 'data-shot': (v) => (/^[a-z0-9][a-z0-9-]*$/.test(v) ? '' : `data-shot="${v}" must be lowercase letters, digits and dashes`) },
    figcaption: {},
};
const REQUIRED = { h2: ['id'], a: ['href'], aside: ['class'], figure: ['data-shot'] };
const INLINE = new Set(['strong', 'em', 'code', 'kbd', 'a', 'br']);
const FLOW_TEXT = new Set(['p', 'li', 'td', 'th', 'h2', 'h3', 'figcaption', 'aside', 'strong', 'em', 'a']);
// Which parents an element may have ('' is the top level of the page).
const PARENTS = {
    h2: [''],
    h3: [''],
    p: ['', 'aside', 'li', 'td', 'th'],
    ul: ['', 'aside', 'li', 'td'],
    ol: ['', 'aside', 'li', 'td'],
    li: ['ul', 'ol'],
    table: [''],
    thead: ['table'],
    tbody: ['table'],
    tr: ['thead', 'tbody'],
    th: ['tr'],
    td: ['tr'],
    aside: [''],
    figure: [''],
    figcaption: ['figure'],
};
// Ids the frame uses itself.
const RESERVED_IDS = new Set(['main', 'nav', 'toc-title', 'sections']);

const ENTITIES = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: '\u00a0' };
// A numeric reference past U+10FFFF (&#x110000;) stays as written: String.fromCodePoint would
// throw, and the build would crash instead of reporting the page.
const codePoint = (e) => (e[1] === 'x' || e[1] === 'X' ? parseInt(e.slice(2), 16) : Number(e.slice(1)));
const decode = (s) =>
    s.replace(/&(#x[0-9a-f]+|#\d+|[a-z]+);/gi, (m, e) =>
        e[0] === '#' ? (codePoint(e) <= 0x10ffff ? String.fromCodePoint(codePoint(e)) : m) : (ENTITIES[e.toLowerCase()] ?? m)
    );
const esc = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');

// Splits an HTML fragment into text, comment, start and end tokens, each with its line.
export function tokenize(html) {
    const tokens = [];
    const errors = [];
    let i = 0;
    let line = 1;
    const advance = (to) => {
        for (let k = i; k < to; k++) if (html.charCodeAt(k) === 10) line++;
        i = to;
    };
    while (i < html.length) {
        const at = line;
        if (html.startsWith('<!--', i)) {
            const end = html.indexOf('-->', i + 4);
            if (end < 0) {
                errors.push({ line: at, message: 'comment is not closed (-->)' });
                break;
            }
            tokens.push({ type: 'comment', text: html.slice(i + 4, end), line: at });
            advance(end + 3);
            continue;
        }
        if (html[i] === '<') {
            const m = /^<(\/?)([A-Za-z][A-Za-z0-9-]*)/.exec(html.slice(i, i + 64));
            if (!m) {
                if (html.startsWith('<!', i) || html.startsWith('<?', i)) {
                    errors.push({ line: at, message: `"${html.slice(i, i + 12)}...": no declarations or processing instructions in a page` });
                } else {
                    errors.push({ line: at, message: 'a bare "<": write &lt;' });
                }
                advance(i + 1);
                continue;
            }
            const close = m[1] === '/';
            const name = m[2].toLowerCase();
            let j = i + m[0].length;
            const attrs = [];
            let selfClosing = false;
            let broken = false;
            for (;;) {
                while (j < html.length && /\s/.test(html[j])) j++;
                if (j >= html.length) {
                    broken = true;
                    break;
                }
                if (html[j] === '>') {
                    j++;
                    break;
                }
                if (html.startsWith('/>', j)) {
                    selfClosing = true;
                    j += 2;
                    break;
                }
                const an = /^[^\s"'>/=]+/.exec(html.slice(j));
                if (!an) {
                    broken = true;
                    break;
                }
                j += an[0].length;
                let value = null;
                let k = j;
                while (k < html.length && /\s/.test(html[k])) k++;
                if (html[k] === '=') {
                    k++;
                    while (k < html.length && /\s/.test(html[k])) k++;
                    const q = html[k];
                    if (q === '"' || q === "'") {
                        const end = html.indexOf(q, k + 1);
                        if (end < 0) {
                            broken = true;
                            break;
                        }
                        value = html.slice(k + 1, end);
                        j = end + 1;
                    } else {
                        const uv = /^[^\s>]+/.exec(html.slice(k));
                        value = uv ? uv[0] : '';
                        j = k + value.length;
                    }
                }
                attrs.push({ name: an[0].toLowerCase(), value: value === null ? null : decode(value) });
            }
            if (broken) {
                errors.push({ line: at, message: `<${name}> is not closed or has a broken attribute` });
                advance(html.length);
                break;
            }
            tokens.push(close ? { type: 'end', name, line: at } : { type: 'start', name, attrs, selfClosing, line: at });
            advance(j);
            continue;
        }
        const next = html.indexOf('<', i);
        const end = next < 0 ? html.length : next;
        const text = html.slice(i, end);
        for (const m of text.matchAll(/&([^;\s<&]{0,32})(;?)/g)) {
            const ok = m[2] === ';' && (/^#\d+$/.test(m[1]) || /^#x[0-9a-f]+$/i.test(m[1]) || /^[a-z][a-z0-9]*$/i.test(m[1]));
            if (!ok) {
                errors.push({ line: at + (text.slice(0, m.index).match(/\n/g) || []).length, message: 'a bare "&": write &amp;' });
            }
        }
        tokens.push({ type: 'text', text, line: at });
        advance(end);
    }
    return { tokens, errors };
}

// The first line: <!-- title: ... | summary: ... | order: N -->
export function parseMeta(html) {
    const first = html.replace(/^\uFEFF/, '').split('\n', 1)[0].trim();
    const m = /^<!--([\s\S]*?)-->$/.exec(first);
    if (!m) {
        return { meta: null, error: 'the first line must be the metadata comment: <!-- title: ... | summary: ... | order: N -->' };
    }
    const meta = {};
    for (const part of m[1].split('|')) {
        const kv = /^\s*([a-z]+)\s*:\s*([\s\S]*?)\s*$/.exec(part);
        if (!kv) {
            return { meta: null, error: `metadata "${part.trim()}" is not "key: value"` };
        }
        meta[kv[1]] = kv[2];
    }
    for (const key of Object.keys(meta)) {
        if (!['title', 'summary', 'order'].includes(key)) {
            return { meta: null, error: `unknown metadata "${key}" (title, summary, order)` };
        }
    }
    if (!meta.title) {
        return { meta: null, error: 'the metadata has no title' };
    }
    if (meta.order !== undefined && !/^-?\d+$/.test(meta.order)) {
        return { meta: null, error: `order "${meta.order}" is not a whole number` };
    }
    return { meta: { title: meta.title, summary: meta.summary || '', order: meta.order === undefined ? 1000 : Number(meta.order) }, error: '' };
}

// Where a link in a page points: { key, hash } for a page of the help, or an error.
// key: 'index' (help home), '<section>' (section index), '<section>/<slug>'; '' for "#id".
export function parseHref(href) {
    if (href === null || href.trim() === '') {
        return { error: 'a link with no href' };
    }
    if (/^[a-z][a-z0-9+.-]*:/i.test(href) || href.startsWith('//')) {
        return { error: `"${href}" leaves the help pages: no outside links (they must work on a server with no internet access)` };
    }
    if (href.startsWith('/')) {
        return { error: `"${href}" is absolute: link to another guide as "section/slug", relative to the help root` };
    }
    if (/[?\\\s]/.test(href)) {
        return { error: `"${href}": a link is "section/slug#id", with no query or spaces` };
    }
    const [path, hash = null, ...more] = href.split('#');
    if (more.length) {
        return { error: `"${href}" has more than one #` };
    }
    const key = path.replace(/\/$/, '');
    if (key !== '' && key !== 'index' && !/^[a-z0-9-]+(\/[a-z0-9-]+)?$/.test(key)) {
        return { error: `"${href}": a link is "section/slug", "section", "index" or "#id"` };
    }
    if (key === '' && hash === null) {
        return { error: `"${href}" points nowhere` };
    }
    return { key, hash };
}

// Checks a page's body (the fragment after the metadata line). Returns the errors, the ids it
// defines, its h2s (for the contents), its links and shots, and its tokens for rendering.
export function checkFragment(body, firstLine = 2) {
    const { tokens, errors } = tokenize(body);
    for (const e of errors) e.line += firstLine - 1;
    const ids = new Set();
    const h2s = [];
    const links = [];
    const shots = [];
    const stack = [];
    let h2 = null;
    const err = (t, message) => errors.push({ line: t.line + firstLine - 1, message });
    for (const t of tokens) {
        const parent = stack.length ? stack[stack.length - 1].name : '';
        if (t.type === 'comment') {
            continue;
        }
        if (t.type === 'text') {
            if (h2) h2.text += t.text;
            if (t.text.trim() === '') continue;
            if (!FLOW_TEXT.has(parent) && !['code', 'kbd'].includes(parent)) {
                err(t, parent ? `text directly inside <${parent}>: put it in a <p>` : 'text outside any block: put it in a <p>');
            }
            continue;
        }
        if (t.type === 'end') {
            if (VOID.has(t.name)) {
                err(t, `</${t.name}>: <${t.name}> has no closing tag`);
                continue;
            }
            const open = stack.findLastIndex((s) => s.name === t.name);
            if (open < 0) {
                err(t, `</${t.name}> closes nothing`);
                continue;
            }
            for (const unclosed of stack.splice(open).slice(1)) {
                err(unclosed, `<${unclosed.name}> is not closed`);
            }
            if (t.name === 'h2') h2 = null;
            continue;
        }
        // A start tag.
        const { name } = t;
        if (name === 'script' || name === 'style') {
            err(t, `<${name}>: no scripts or styles in a page`);
            continue;
        }
        if (!(name in ALLOWED)) {
            err(t, `<${name}> is not allowed (see web/help/README.md, "Page format")`);
            continue;
        }
        const seen = new Set();
        for (const a of t.attrs) {
            if (seen.has(a.name)) err(t, `<${name}> has ${a.name} twice`);
            seen.add(a.name);
            if (a.name === 'style') {
                err(t, `<${name} style>: no style attributes`);
            } else if (a.name.startsWith('on')) {
                err(t, `<${name} ${a.name}>: no inline handlers`);
            } else if (!(a.name in ALLOWED[name])) {
                err(t, `<${name} ${a.name}> is not allowed`);
            } else if (a.value === null) {
                err(t, `<${name} ${a.name}> has no value`);
            } else {
                const problem = ALLOWED[name][a.name](a.value);
                if (problem) err(t, problem);
            }
        }
        for (const r of REQUIRED[name] || []) {
            if (!seen.has(r)) err(t, `<${name}> needs ${r}="..."`);
        }
        const id = t.attrs.find((a) => a.name === 'id')?.value;
        if (id) {
            if (ids.has(id)) err(t, `id "${id}" is used twice`);
            if (RESERVED_IDS.has(id)) err(t, `id "${id}" is used by the page frame; pick another`);
            ids.add(id);
        }
        if (INLINE.has(name)) {
            if (!FLOW_TEXT.has(parent)) {
                err(t, parent ? `<${name}> directly inside <${parent}>` : `<${name}> outside any block: put it in a <p>`);
            }
            if (name === 'a' && stack.some((s) => s.name === 'a')) err(t, '<a> inside <a>');
        } else if (!PARENTS[name].includes(parent)) {
            err(t, `<${name}> ${parent ? `inside <${parent}>` : 'at the top level'}: it goes ${PARENTS[name].map((p) => (p ? `in <${p}>` : 'at the top level')).join(' or ')}`);
        }
        if (stack.some((s) => s.name === 'code' || s.name === 'kbd')) {
            err(t, `<${name}> inside <${stack.find((s) => s.name === 'code' || s.name === 'kbd').name}>: code and keys hold text only`);
        }
        if (name === 'a') {
            const href = t.attrs.find((a) => a.name === 'href')?.value ?? null;
            const target = parseHref(href);
            if (target.error) err(t, target.error);
            else links.push({ ...target, line: t.line + firstLine - 1 });
        }
        if (name === 'figure') {
            const shot = t.attrs.find((a) => a.name === 'data-shot')?.value;
            if (shot) shots.push(shot);
        }
        if (name === 'h2') {
            h2 = { id: id || '', text: '', line: t.line };
            h2s.push(h2);
        } else if (h2 && !INLINE.has(name)) {
            h2 = null;
        }
        if (!VOID.has(name)) {
            if (t.selfClosing) err(t, `<${name} />: only <br> closes itself`);
            else stack.push(t);
        }
    }
    for (const unclosed of stack) err(unclosed, `<${unclosed.name}> is not closed`);
    for (const h of h2s) h.text = decode(h.text.replace(/<[^>]*>/g, '')).replace(/\s+/g, ' ').trim();
    return { errors, ids, h2s, links, shots, tokens };
}

// ---------------------------------------------------------------------------------------------
// Reading the pages.

function walk(dir) {
    if (!existsSync(dir)) return [];
    return readdirSync(dir, { withFileTypes: true }).flatMap((d) => (d.isDirectory() ? walk(join(dir, d.name)) : d.name.endsWith('.html') ? [join(dir, d.name)] : []));
}

// All pages of one language: key -> page.
function readLanguage(pagesDir, lang, errors) {
    const root = join(pagesDir, lang);
    const pages = new Map();
    for (const file of walk(root).sort()) {
        const rel = relative(root, file).split(sep).join('/');
        const display = relative(process.cwd(), file) || file;
        let key;
        let section = null;
        let slug = null;
        if (rel === 'index.html') {
            key = 'index';
        } else {
            const m = /^([a-z0-9-]+)\/([a-z0-9-]+)\.html$/.exec(rel);
            if (!m) {
                errors.push(`${display}: a page is pages/${lang}/<section>/<slug>.html, with lowercase letters, digits and dashes`);
                continue;
            }
            [, section, slug] = m;
            if (!SECTIONS.includes(section)) {
                errors.push(`${display}: "${section}" is not a section (${SECTIONS.join(', ')})`);
                continue;
            }
            if (slug === 'index') {
                errors.push(`${display}: "index" is the section's own page; pick another slug`);
                continue;
            }
            key = `${section}/${slug}`;
        }
        const html = readFileSync(file, 'utf8').replace(/^\uFEFF/, '');
        const { meta, error } = parseMeta(html);
        if (error) {
            errors.push(`${display}:1: ${error}`);
            continue;
        }
        if (key !== 'index' && !meta.summary) {
            errors.push(`${display}:1: the metadata has no summary (the section page lists it)`);
        }
        const nl = html.indexOf('\n');
        const body = nl < 0 ? '' : html.slice(nl + 1);
        const checked = checkFragment(body, 2);
        for (const e of checked.errors) errors.push(`${display}:${e.line}: ${e.message}`);
        // The home page's list of every guide has ids of its own.
        for (const id of key === 'index' ? ['all-guides', ...SECTIONS.map((s) => `guides-${s}`)] : []) {
            if (checked.ids.has(id)) errors.push(`${display}: id "${id}" is the home page's list of guides; pick another`);
        }
        pages.set(key, { lang, key, section, slug, file: display, meta, ...checked });
    }
    return pages;
}

const outDirOf = (lang, key) => {
    const prefix = LANGS[lang].prefix;
    const path = key === 'index' ? '' : key;
    return [prefix, path].filter(Boolean).join('/');
};

// A URL from one output directory to another (both relative to dist, '' for its root).
const relUrl = (fromDir, toDir) => {
    const r = posix.relative(`/${fromDir}`, `/${toDir}`);
    return r === '' ? './' : `${r}/`;
};
const relFile = (fromDir, file) => posix.relative(`/${fromDir}`, `/${file}`);

// ---------------------------------------------------------------------------------------------
// Rendering.

const MARK = (cls = 'mark') =>
    `<svg class="${cls}" width="28" height="28" viewBox="0 0 36 36" aria-hidden="true" focusable="false"><rect class="tile" x=".5" y=".5" width="35" height="35" rx="7"/><path class="mk-page" d="M10.5 7h8.75L25.5 13.25V29h-15z"/><path class="mk-fold" d="M19.25 7v6.25h6.25z"/></svg>`;
const FAVICON = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 36 36"><rect x=".5" y=".5" width="35" height="35" rx="7" fill="#1B1B1A"/><path d="M10.5 7h8.75L25.5 13.25V29h-15z" fill="#fff"/><path d="M19.25 7v6.25h6.25z" fill="#2F64D6"/></svg>\n`;

const pngSize = (file) => {
    const b = readFileSync(file);
    if (b.length < 24 || b.toString('ascii', 1, 4) !== 'PNG') return null;
    return { width: b.readUInt32BE(16), height: b.readUInt32BE(20) };
};

// The page's body, with its links rewritten for its place, callouts labelled and screenshots.
function renderBody(page, ctx) {
    const L = LANGS[page.lang];
    const out = [];
    let figure = null; // { shot, caption: [] } while inside a <figure>
    for (const t of page.tokens) {
        if (t.type === 'comment') continue;
        if (figure) {
            if (t.type === 'end' && t.name === 'figure') {
                const captionHtml = figure.caption.join('').trim();
                const shot = ctx.shot(figure.shot, page.lang);
                if (shot) {
                    const alt = decode(captionHtml.replace(/<[^>]*>/g, '')).replace(/\s+/g, ' ').trim();
                    const size = shot.size ? ` width="${shot.size.width}" height="${shot.size.height}"` : '';
                    out.push(
                        `<figure class="shot"><img src="${esc(relFile(ctx.dir, shot.path))}" alt="${esc(alt)}"${size} loading="lazy" decoding="async">` +
                            (captionHtml ? `<figcaption>${captionHtml}</figcaption>` : '') +
                            '</figure>'
                    );
                }
                figure = null;
                continue;
            }
            if (t.type === 'start' && t.name === 'figcaption') { figure.inCaption = true; continue; }
            if (t.type === 'end' && t.name === 'figcaption') { figure.inCaption = false; continue; }
            if (figure.inCaption) figure.caption.push(renderToken(t, page, ctx));
            continue;
        }
        if (t.type === 'start' && t.name === 'figure') {
            figure = { shot: t.attrs.find((a) => a.name === 'data-shot').value, caption: [], inCaption: false };
            continue;
        }
        if (t.type === 'start' && t.name === 'aside') {
            const kind = t.attrs.find((a) => a.name === 'class').value;
            out.push(`<div class="callout ${kind}" role="note"><p class="callout-label">${esc(L.callouts[kind])}</p>`);
            continue;
        }
        if (t.type === 'end' && t.name === 'aside') {
            out.push('</div>');
            continue;
        }
        if (t.type === 'start' && t.name === 'table') {
            out.push('<div class="table-wrap" tabindex="0"><table>');
            continue;
        }
        if (t.type === 'end' && t.name === 'table') {
            out.push('</table></div>');
            continue;
        }
        out.push(renderToken(t, page, ctx));
    }
    return out.join('');
}

function renderToken(t, page, ctx) {
    if (t.type === 'text') return t.text;
    if (t.type === 'end') return `</${t.name}>`;
    const attrs = t.attrs.map((a) => {
        let value = a.value;
        if (t.name === 'a' && a.name === 'href') value = ctx.href(value);
        return ` ${a.name}="${esc(value)}"`;
    });
    return `<${t.name}${attrs.join('')}>`;
}

function frame({ lang, dir, title, summary, main, nav, other, cssPath, iconPath, breadcrumbs }) {
    const L = LANGS[lang];
    const O = LANGS[other.lang];
    const crumbs = breadcrumbs.length
        ? `<nav class="crumbs" aria-label="${esc(L.breadcrumb)}"><ol>${breadcrumbs.map((c) => `<li><a href="${esc(c.href)}">${esc(c.label)}</a></li>`).join('')}</ol></nav>`
        : '';
    return `<!doctype html>
<html lang="${lang}" dir="${L.dir}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<meta name="color-scheme" content="light dark">
<title>${esc(title)} · ${esc(L.titleSuffix)}</title>
${summary ? `<meta name="description" content="${esc(summary)}">\n` : ''}<link rel="stylesheet" href="${esc(relFile(dir, cssPath))}">
<link rel="icon" href="${esc(relFile(dir, iconPath))}" type="image/svg+xml">
<link rel="alternate" hreflang="${other.lang}" href="${esc(other.href)}">
</head>
<body>
<a class="skip" href="#main">${esc(L.skip)}</a>
<header class="topbar">
<a class="lockup" href="${esc(relUrl(dir, LANGS[lang].prefix))}">${MARK()}<span class="wm"><b dir="ltr">FSS</b><span>${esc(L.help)}</span></span></a>
<nav class="toplinks" aria-label="${esc(L.help)}">
<a class="to-nav" href="#nav">${esc(L.sectionsNav)}</a>
<a href="${esc(other.href)}" hreflang="${other.lang}" lang="${other.lang}" dir="${O.dir}" title="${esc(L.switchTo)}">${esc(O.name)}</a>
<a class="to-drive" href="/">${esc(L.backToDrive)}</a>
</nav>
</header>
<div class="layout">
${nav}
<main id="main" tabindex="-1">
<div class="sheet">
${crumbs}
${main}
</div>
</main>
</div>
<footer class="foot"><p>${esc(L.sourceNote)} <a href="/source">${esc(L.source)}</a></p></footer>
</body>
</html>
`;
}

function renderNav(lang, dir, currentKey, sectionPages) {
    const L = LANGS[lang];
    const items = SECTIONS.filter((s) => sectionPages[s].length).map((s) => {
        const sdir = outDirOf(lang, s);
        const here = currentKey === s ? ' aria-current="page"' : '';
        const pages = sectionPages[s]
            .map((p) => `<li><a href="${esc(relUrl(dir, outDirOf(lang, p.key)))}"${p.key === currentKey ? ' aria-current="page"' : ''}>${esc(p.meta.title)}</a></li>`)
            .join('\n');
        return `<li class="nav-section"><a class="nav-group" href="${esc(relUrl(dir, sdir))}"${here}>${esc(L.sections[s].label)}</a>\n<ul>\n${pages}\n</ul></li>`;
    });
    return `<nav class="sidebar" id="nav" aria-label="${esc(L.sectionsNav)}">
<a class="nav-home" href="${esc(relUrl(dir, L.prefix))}"${currentKey === 'index' ? ' aria-current="page"' : ''}>${esc(L.home)}</a>
<ul class="nav-list">
${items.join('\n')}
</ul>
</nav>`;
}

const toc = (L, h2s) =>
    h2s.length < 2
        ? ''
        : `<nav class="toc" aria-labelledby="toc-title"><h2 id="toc-title">${esc(L.onThisPage)}</h2><ul>${h2s.map((h) => `<li><a href="#${esc(h.id)}">${esc(h.text)}</a></li>`).join('')}</ul></nav>`;

// ---------------------------------------------------------------------------------------------
// The build.

const hashed = (name, content) => {
    const h = createHash('sha256').update(content).digest('hex').slice(0, 10);
    const ext = extname(name);
    return `${basename(name, ext)}.${h}${ext}`;
};

// build({ pagesDir, outDir, strict, shotsDirs }) -> { errors, warnings, pages }. Writes nothing
// when there is an error.
export function build({
    pagesDir = join(here, 'pages'),
    outDir = join(here, 'dist'),
    strict = false,
    shotsDirs = [join(here, 'dist-shots'), join(here, 'shots')],
    cssFiles = [join(here, 'tokens.css'), join(here, 'help.css')],
    fontsDir = join(here, 'fonts'),
} = {}) {
    const errors = [];
    const warnings = [];
    const langs = Object.keys(LANGS);
    const byLang = Object.fromEntries(langs.map((lang) => [lang, readLanguage(pagesDir, lang, errors)]));

    if (!byLang.en.has('index')) errors.push(`${relative(process.cwd(), join(pagesDir, 'en', 'index.html'))}: no help home page`);
    // The same pages in both languages.
    for (const lang of langs) {
        for (const other of langs) {
            if (other === lang) continue;
            for (const key of byLang[lang].keys()) {
                if (!byLang[other].has(key)) {
                    const message = `pages/${other}/${key}.html is missing (pages/${lang}/${key}.html has no ${other} version)`;
                    (strict ? errors : warnings).push(message);
                }
            }
        }
    }
    // Links and ids, per language.
    for (const lang of langs) {
        for (const page of byLang[lang].values()) {
            for (const link of page.links) {
                const target = link.key === '' ? page : link.key === 'index' ? byLang[lang].get('index') : SECTIONS.includes(link.key) ? 'section' : byLang[lang].get(link.key);
                const where = `${page.file}:${link.line}`;
                const shown = `${link.key}${link.hash !== null ? `#${link.hash}` : ''}`;
                if (!target) {
                    errors.push(`${where}: link to "${shown}": no such page in ${lang}`);
                } else if (target === 'section') {
                    if (link.hash !== null) errors.push(`${where}: link to "${shown}": a section page has no #ids`);
                    else if (![...byLang[lang].values()].some((p) => p.section === link.key)) errors.push(`${where}: link to "${shown}": the section has no pages in ${lang}`);
                } else if (link.hash !== null && !target.ids.has(link.hash)) {
                    errors.push(`${where}: link to "${shown}": ${target.key === page.key ? 'this page' : target.file} has no id "${link.hash}"`);
                }
            }
            for (const h of page.h2s) {
                if (!h.text) errors.push(`${page.file}: an <h2> with no text`);
            }
        }
    }
    if (errors.length) return { errors, warnings, pages: [] };

    // Assets: one stylesheet (tokens, then the help styles) and the fonts, with hashed names.
    rmSync(outDir, { recursive: true, force: true });
    mkdirSync(join(outDir, 'assets'), { recursive: true });
    const fontNames = {};
    if (existsSync(fontsDir)) {
        for (const f of readdirSync(fontsDir)) {
            const content = readFileSync(join(fontsDir, f));
            const out = /\.woff2?$/.test(f) ? hashed(f, content) : f;
            fontNames[f] = out;
            mkdirSync(join(outDir, 'assets', 'fonts'), { recursive: true });
            writeFileSync(join(outDir, 'assets', 'fonts', out), content);
        }
    }
    let css = cssFiles.filter(existsSync).map((f) => readFileSync(f, 'utf8')).join('\n');
    css = css.replace(/url\((["']?)fonts\/([^)"']+)\1\)/g, (m, q, f) => {
        if (!fontNames[f]) throw new Error(`a stylesheet names fonts/${f}, which is not in ${fontsDir}`);
        return `url(fonts/${fontNames[f]})`;
    });
    const cssPath = `assets/${hashed('help.css', css)}`;
    writeFileSync(join(outDir, cssPath), css);
    const iconPath = `assets/${hashed('mark.svg', FAVICON)}`;
    writeFileSync(join(outDir, iconPath), FAVICON);

    // Screenshots, copied in when there is one.
    const shotCache = new Map();
    const shot = (name, lang) => {
        const id = `${name}-${lang}`;
        if (!shotCache.has(id)) {
            const file = shotsDirs.map((d) => join(d, `${id}.png`)).find(existsSync);
            if (!file) {
                shotCache.set(id, null);
            } else {
                const content = readFileSync(file);
                const path = `assets/shots/${hashed(`${id}.png`, content)}`;
                mkdirSync(join(outDir, 'assets', 'shots'), { recursive: true });
                writeFileSync(join(outDir, path), content);
                shotCache.set(id, { path, size: pngSize(file) });
            }
        }
        return shotCache.get(id);
    };

    const sitemap = { languages: {}, pages: [], shots: { shown: [], missing: [] } };
    for (const lang of langs) {
        const L = LANGS[lang];
        const otherLang = langs.find((l) => l !== lang);
        sitemap.languages[lang] = { dir: L.dir, path: L.prefix ? `${L.prefix}/` : '' };
        const pages = byLang[lang];
        const sectionPages = Object.fromEntries(
            SECTIONS.map((s) => [s, [...pages.values()].filter((p) => p.section === s).sort((a, b) => a.meta.order - b.meta.order || a.meta.title.localeCompare(b.meta.title, lang))])
        );
        const sequence = SECTIONS.flatMap((s) => sectionPages[s]);
        // The same page in the other language, or its help home when it has no such page.
        const otherHref = (dir, key) => {
            const others = byLang[otherLang];
            const exists = SECTIONS.includes(key) ? [...others.values()].some((p) => p.section === key) : others.has(key);
            return relUrl(dir, outDirOf(otherLang, exists ? key : 'index'));
        };
        const homeCrumb = (dir) => ({ href: relUrl(dir, L.prefix), label: L.help });
        const write = (key, html, entry) => {
            const dir = outDirOf(lang, key);
            mkdirSync(join(outDir, dir), { recursive: true });
            writeFileSync(join(outDir, dir, 'index.html'), html);
            sitemap.pages.push({ lang, key, path: dir ? `${dir}/` : '', ...entry });
        };

        // Guides.
        for (const page of sequence) {
            const dir = outDirOf(lang, page.key);
            const ctx = {
                dir,
                shot: (name, l) => {
                    const s = shot(name, l);
                    (s ? sitemap.shots.shown : sitemap.shots.missing).push(`${name}-${l}`);
                    return s;
                },
                href: (href) => {
                    const { key, hash } = parseHref(href);
                    const anchor = hash !== null ? `#${hash}` : '';
                    return key === '' ? anchor : relUrl(dir, outDirOf(lang, key)) + anchor;
                },
            };
            const i = sequence.indexOf(page);
            const prev = sequence[i - 1];
            const next = sequence[i + 1];
            const pager =
                prev || next
                    ? `<nav class="pager" aria-label="${esc(L.pager)}">${prev ? `<a class="prev" rel="prev" href="${esc(relUrl(dir, outDirOf(lang, prev.key)))}"><span>${esc(L.previous)}</span>${esc(prev.meta.title)}</a>` : ''}${next ? `<a class="next" rel="next" href="${esc(relUrl(dir, outDirOf(lang, next.key)))}"><span>${esc(L.next)}</span>${esc(next.meta.title)}</a>` : ''}</nav>`
                    : '';
            const main = `<h1>${esc(page.meta.title)}</h1>
${page.meta.summary ? `<p class="lead">${esc(page.meta.summary)}</p>` : ''}
<hr class="ledger-rule">
${toc(L, page.h2s)}
<div class="prose">
${renderBody(page, ctx)}
</div>
${pager}`;
            write(
                page.key,
                frame({
                    lang,
                    dir,
                    title: page.meta.title,
                    summary: page.meta.summary,
                    main,
                    nav: renderNav(lang, dir, page.key, sectionPages),
                    other: { lang: otherLang, href: otherHref(dir, page.key) },
                    cssPath,
                    iconPath,
                    breadcrumbs: [homeCrumb(dir), { href: relUrl(dir, outDirOf(lang, page.section)), label: L.sections[page.section].label }],
                }),
                { section: page.section, slug: page.slug, title: page.meta.title, summary: page.meta.summary, ids: [...page.ids].sort() }
            );
        }

        // Section pages.
        const sectionList = (dir, s, headingLevel) =>
            `<ul class="guide-list">${sectionPages[s]
                .map((p) => `<li><${headingLevel}><a href="${esc(relUrl(dir, outDirOf(lang, p.key)))}">${esc(p.meta.title)}</a></${headingLevel}><p>${esc(p.meta.summary)}</p></li>`)
                .join('')}</ul>`;
        for (const s of SECTIONS) {
            if (!sectionPages[s].length) continue;
            const dir = outDirOf(lang, s);
            const main = `<h1>${esc(L.sections[s].label)}</h1>
<p class="lead">${esc(L.sections[s].summary)}</p>
<hr class="ledger-rule">
<h2 class="visually-hidden">${esc(L.inSection)}</h2>
${sectionList(dir, s, 'h3')}`;
            write(
                s,
                frame({
                    lang,
                    dir,
                    title: L.sections[s].label,
                    summary: L.sections[s].summary,
                    main,
                    nav: renderNav(lang, dir, s, sectionPages),
                    other: { lang: otherLang, href: otherHref(dir, s) },
                    cssPath,
                    iconPath,
                    breadcrumbs: [homeCrumb(dir)],
                }),
                { section: s, title: L.sections[s].label, summary: L.sections[s].summary, ids: [] }
            );
        }

        // The help home: its own page, then every section with its guides.
        const home = pages.get('index');
        if (home) {
            const dir = outDirOf(lang, 'index');
            const ctx = {
                dir,
                shot: (name, l) => shot(name, l),
                href: (href) => {
                    const { key, hash } = parseHref(href);
                    const anchor = hash !== null ? `#${hash}` : '';
                    return key === '' ? anchor : relUrl(dir, outDirOf(lang, key)) + anchor;
                },
            };
            const sections = SECTIONS.filter((s) => sectionPages[s].length)
                .map(
                    (s) => `<section class="home-section" aria-labelledby="guides-${s}">
<h3 id="guides-${s}"><a href="${esc(relUrl(dir, outDirOf(lang, s)))}">${esc(L.sections[s].label)}</a></h3>
<p class="section-summary">${esc(L.sections[s].summary)}</p>
${sectionList(dir, s, 'h4')}
</section>`
                )
                .join('\n');
            const main = `<h1 class="home-title">${esc(home.meta.title)}</h1>
${home.meta.summary ? `<p class="lead">${esc(home.meta.summary)}</p>` : ''}
<hr class="ledger-rule">
<div class="prose">
${renderBody(home, ctx)}
</div>
<div class="sections" id="sections">
<h2 id="all-guides">${esc(L.allGuides)}</h2>
${sections}
</div>`;
            write(
                'index',
                frame({
                    lang,
                    dir,
                    title: home.meta.title,
                    summary: home.meta.summary,
                    main,
                    nav: renderNav(lang, dir, 'index', sectionPages),
                    other: { lang: otherLang, href: otherHref(dir, 'index') },
                    cssPath,
                    iconPath,
                    breadcrumbs: [],
                }),
                { title: home.meta.title, summary: home.meta.summary, ids: [...home.ids].sort() }
            );
        }
    }
    sitemap.assets = { css: cssPath, icon: iconPath };
    sitemap.shots.shown = [...new Set(sitemap.shots.shown)].sort();
    sitemap.shots.missing = [...new Set(sitemap.shots.missing)].sort();
    writeFileSync(join(outDir, 'pages.json'), JSON.stringify(sitemap, null, 2) + '\n');
    return { errors, warnings, pages: sitemap.pages };
}

// ---------------------------------------------------------------------------------------------
// The headers web/Caddyfile gives /help/ (help_headers), for --serve and e2e/scripts/serve-client.mjs.

export function helpHeaders(caddyfile = join(here, '..', 'Caddyfile')) {
    const text = readFileSync(caddyfile, 'utf8');
    const block = /\(help_headers\) \{\n\theader \{\n([\s\S]*?)\n\t\}/.exec(text);
    if (!block) throw new Error(`no (help_headers) snippet in ${caddyfile}`);
    return Object.fromEntries(
        block[1]
            .split('\n')
            .map((line) => line.trim().match(/^(\S+) "(.*)"$/))
            .filter(Boolean)
            .map(([, name, value]) => [name.toLowerCase(), value])
    );
}

const TYPES = { '.html': 'text/html; charset=utf-8', '.css': 'text/css; charset=utf-8', '.woff2': 'font/woff2', '.png': 'image/png', '.svg': 'image/svg+xml', '.json': 'application/json', '.txt': 'text/plain; charset=utf-8' };

// Answers a request for /help or /help/... from dist, as Caddy does. Returns false when the
// path is not under /help.
export function serveHelp(req, res, dist, headers) {
    const { pathname } = new URL(req.url, 'http://localhost');
    if (pathname !== '/help' && !pathname.startsWith('/help/')) return false;
    if (pathname === '/help') {
        res.writeHead(308, { location: '/help/' }).end();
        return true;
    }
    let rel;
    try {
        rel = decodeURIComponent(pathname.slice('/help/'.length));
    } catch {
        rel = '\0';
    }
    let file = resolve(dist, rel);
    const inside = file === resolve(dist) || file.startsWith(resolve(dist) + sep);
    if (inside && existsSync(file) && statSync(file).isDirectory()) {
        if (!pathname.endsWith('/')) {
            res.writeHead(308, { location: `${pathname}/` }).end();
            return true;
        }
        file = join(file, 'index.html');
    }
    if (!inside || rel.includes('\0') || !existsSync(file) || !statSync(file).isFile()) {
        res.writeHead(404, { 'content-type': 'text/plain; charset=utf-8', ...headers }).end('Not found');
        return true;
    }
    res.writeHead(200, {
        'content-type': TYPES[extname(file)] || 'application/octet-stream',
        'cache-control': pathname.startsWith('/help/assets/') ? 'public, max-age=1209600' : 'no-cache',
        ...headers,
    });
    createReadStream(file).pipe(res);
    return true;
}

// ---------------------------------------------------------------------------------------------

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
    const args = process.argv.slice(2);
    const opt = (name) => {
        const i = args.indexOf(name);
        return i >= 0 ? args[i + 1] : undefined;
    };
    const strict = args.includes('--strict');
    const outDir = resolve(opt('--out') || join(here, 'dist'));
    const pagesDir = resolve(opt('--pages') || join(here, 'pages'));
    const result = build({ pagesDir, outDir, strict });
    for (const w of result.warnings) console.warn(`help: warning: ${w}`);
    for (const e of result.errors) console.error(`help: ${e}`);
    if (result.errors.length) {
        console.error(`help: ${result.errors.length} error(s); nothing written.`);
        process.exit(1);
    }
    const count = (lang) => result.pages.filter((p) => p.lang === lang).length;
    console.log(`help: ${count('en')} English and ${count('ar')} Arabic pages in ${relative(process.cwd(), outDir) || outDir}`);
    if (args.includes('--serve')) {
        const port = Number(opt('--port') || 4180);
        const headers = helpHeaders();
        http
            .createServer((req, res) => {
                if (!serveHelp(req, res, outDir, headers)) {
                    res.writeHead(302, { location: '/help/' }).end();
                }
            })
            .listen(port, '127.0.0.1', () => console.log(`help: http://127.0.0.1:${port}/help/ (Arabic: /help/ar/)`));
    }
}
