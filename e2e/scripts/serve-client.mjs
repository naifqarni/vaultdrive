#!/usr/bin/env node
// Serves the built Drive client and forwards /api to the server under test, so the browser
// sees one origin (no CORS, cookies work over plain http).
//
//   API_TARGET        base URL of the server under test       (default http://127.0.0.1:8080)
//   API_STRIP_PREFIX  "1" to forward /api/x as /x             (default: forward /api/x as is)
//   CLIENT_DIST       path to the built client                (default .cache/WebClients/applications/drive/dist)
//   PORT              port to listen on                       (default 4173)
//   DOCS_DIST         built Docs client                       (default .cache/docs-WebClients/applications/docs/dist)
//   DOCS_EDITOR_DIST  built Docs editor                       (default .cache/docs-WebClients/applications/docs-editor/dist)
//   DOCS_DOMAIN       domain Docs is served under             (default vaultdrive.localhost)
//   DOCS_SERVER_COMPAT "1" to also work with a server older than the Docs fixes (see below)
//   ACCOUNT_DIST      built Account app (sign-in, sign-up)    (default .cache/WebClients/applications/account/dist)
//   DRIVE_SSO_DIST    Drive built in SSO mode, for drive.*    (default dist-sso next to CLIENT_DIST)
//   CALENDAR_DIST     built Calendar app, for calendar.*      (default .cache/WebClients/applications/calendar/dist)
//   KT_TEST_ROOTS     PEM file of the test certificate authority's roots, which the test build of
//                     the apps trusts for epoch certificates (web/scripts/key-transparency.mjs)
//   HELP_DIST         built help pages, served at /help/      (default: web/help/dist, built at start)
//
// Proton's apps find each other by host name: Drive opens a document at docs.<its domain>,
// Docs loads its editor from docs-editor.<domain> and opens its realtime websocket at
// docs-rts.<domain>/websockets; some calls go to <app>-api.<domain>. Browsers resolve every
// *.localhost name to the loopback address, so all of them reach this server, which picks the
// app by the first label of the Host header. docs-rts.* and *-api.* go to the server under test
// as they are, websocket upgrades included.
//
// Those host names only work out when the domain has two labels or more: from
// docs.localhost the editor would compute docs.docs.localhost as its parent's origin and refuse
// to talk to it. So Docs on a shorter host (Drive at http://localhost:4173 opens
// docs.localhost) is redirected to docs.<DOCS_DOMAIN>, keeping the path.
//
// The office editor (web/office) runs on office.<domain> next to drive.<domain>, and Drive on
// localhost frames office.localhost; that host serves only /assets/office/* and the co-editing
// relay's websocket. Its pages get the headers web/Caddyfile gives them (office_headers, read
// from there), and Drive's pages the frame-src policy (drive_frames), so the tests run under the
// same policies as production. On 127.0.0.1 Drive frames the editor from its own origin.
//
// Every app page, and every answer of the server under test, gets the web apps' own headers
// (app_headers in web/Caddyfile, read from there): their Content-Security-Policy,
// Cross-Origin-Opener-Policy and the rest, so the apps run under the policy they have in
// production. The policy carries a report-uri to this server (/__csp-report), which keeps every
// violation in results/csp-violations.jsonl; scripts/csp-check.ts fails the run on any of them.
// E2E_CSP=report sends the policy as Content-Security-Policy-Report-Only instead (nothing is
// blocked, violations are only listed). A spec that makes the browser block something on
// purpose names the origin it tried to reach with POST /__csp-expect first.
//
// The help pages (web/help) are at /help/ on Drive's hosts, with the headers web/Caddyfile gives
// them (help_headers, read from there), built from web/help/pages when the server starts.
//
// Sign-in and sign-up live in Proton's Account app, served for account.* hosts. Drive built in
// SSO mode (E2E_APP_MODE=sso, DRIVE_SSO_DIST) is served for drive.* hosts: it sends the browser
// to account.<domain> to sign in or sign up, and the Account app hands a forked session back to
// drive.<domain>/login. Open http://drive.vaultdrive.localhost:4173. Any other host (localhost,
// 127.0.0.1) gets the standalone build in CLIENT_DIST, with its own sign-in page.
import { appendFileSync, createReadStream, existsSync, mkdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import http from 'node:http';
import https from 'node:https';
import { dirname, extname, join, normalize, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

import { build as buildHelp, helpHeaders, serveHelp } from '../../web/help/build.mjs';
import { checkBuilds } from '../../web/scripts/csp-inline.mjs';

const here = dirname(fileURLToPath(import.meta.url));
const dist = resolve(process.env.CLIENT_DIST || join(here, '..', '.cache/WebClients/applications/drive/dist'));
const target = new URL(process.env.API_TARGET || 'http://127.0.0.1:8080');
const stripPrefix = process.env.API_STRIP_PREFIX === '1';
const port = Number(process.env.PORT || 4173);
const docsDist = resolve(process.env.DOCS_DIST || join(here, '..', '.cache/docs-WebClients/applications/docs/dist'));
const editorDist = resolve(
    process.env.DOCS_EDITOR_DIST || join(here, '..', '.cache/docs-WebClients/applications/docs-editor/dist')
);
const driveSsoDist = resolve(process.env.DRIVE_SSO_DIST || join(dist, '..', 'dist-sso'));
const calendarDist = resolve(process.env.CALENDAR_DIST || join(here, '..', '.cache/WebClients/applications/calendar/dist'));
const accountDist = resolve(process.env.ACCOUNT_DIST || join(here, '..', '.cache/WebClients/applications/account/dist'));
const docsDomain = process.env.DOCS_DOMAIN || 'vaultdrive.localhost';
const serverCompat = process.env.DOCS_SERVER_COMPAT === '1';

if (process.env.E2E_ALLOW_REMOTE !== '1' && !['127.0.0.1', 'localhost', '[::1]'].includes(target.hostname)) {
    console.error(`serve-client: API_TARGET ${target} is not a loopback address; set E2E_ALLOW_REMOTE=1 to proxy to a remote server.`);
    process.exit(1);
}

if (!existsSync(join(dist, 'index.html'))) {
    console.error(`serve-client: no build found in ${dist}. Run "npm run build:client" first.`);
    process.exit(1);
}

// The help pages, built now unless HELP_DIST names a build. A page with an error leaves the last
// build in place (and is reported here); CI's Node job builds them with --strict.
const helpDist = resolve(process.env.HELP_DIST || join(here, '../../web/help/dist'));
if (!process.env.HELP_DIST) {
    const result = buildHelp({ outDir: helpDist });
    for (const e of result.errors) console.error(`serve-client: help: ${e}`);
}
const helpHeaderValues = helpHeaders(join(here, '../../web/Caddyfile'));

// Every inline script of the builds served here is one the apps' policy allows by its hash.
{
    const builds = [dist, driveSsoDist, accountDist, calendarDist].filter((d) => existsSync(join(d, 'index.html')));
    const problems = checkBuilds(join(here, '../../web/Caddyfile'), builds);
    for (const p of problems) console.error(`serve-client: ${p}`);
    if (problems.length) {
        console.error("serve-client: the apps' policy (app_headers in web/Caddyfile) would block these; see web/scripts/csp-inline.mjs");
        process.exit(1);
    }
}

// The headers web/Caddyfile sends: office_headers for the editor, drive_frames for Drive.
const caddyfile = readFileSync(join(here, '../../web/Caddyfile'), 'utf8');
const officeHeaderLines = (caddyfile.match(/\(office_headers\) \{\n\theader \{\n([\s\S]*?)\n\t\}/) || [])[1];
const driveFrameSrc = (caddyfile.match(/\(drive_frames\) \{[\s\S]*?Content-Security-Policy "([^"]*)"/) || [])[1];
if (!officeHeaderLines || !driveFrameSrc) {
    console.error('serve-client: no office_headers or drive_frames snippet in web/Caddyfile');
    process.exit(1);
}
const officeHeaders = (frameAncestors) =>
    Object.fromEntries(
        officeHeaderLines
            .split('\n')
            .map((line) => line.trim().match(/^(\S+) "(.*)"$/))
            .filter(Boolean)
            .map(([, name, value]) => [name.toLowerCase(), value.replace('{args[0]}', frameAncestors)])
    );
// The base domain (with port) Drive's office host hangs off: drive.<base>, or localhost.
const driveBase = (host) => (host.startsWith('drive.') ? host.slice('drive.'.length) : /^localhost(:\d+)?$/.test(host) ? host : '');
const driveHeaders = (host) => {
    const base = driveBase(host);
    return base ? { 'content-security-policy': driveFrameSrc.replace(/\*\.\{re\.drivebase\.1\}\{re\.drivebase\.2\}/, `*.${base}`) } : {};
};

// The web apps' headers (app_headers in web/Caddyfile): the fixed ones, and the policy of a host
// with app siblings (drive.<base>, ...) or without. On localhost Drive frames office.localhost
// (web/office/drive/officeFiles.ts), so localhost gets the siblings' policy here with itself as
// the base; Caddy serves no office.localhost, and gives localhost 'self' alone.
const appHeadersBlock = (caddyfile.match(/\(app_headers\) \{\n([\s\S]*?)\n\}/) || [])[1] || '';
const appFixedHeaders = Object.fromEntries(
    ((appHeadersBlock.match(/^\theader \{\n([\s\S]*?)\n\t\}/m) || [])[1] || '')
        .split('\n')
        .map((line) => line.trim().match(/^(\S+) "(.*)"$/))
        .filter(Boolean)
        .map(([, name, value]) => [name.toLowerCase(), value])
);
const appSiblingHost = new RegExp((appHeadersBlock.match(/@appsibling header_regexp appbase Host (\S+)/) || [])[1] || '^$');
const appSiblingPolicy = (appHeadersBlock.match(/header @appsibling \+Content-Security-Policy "([^"]*)"/) || [])[1];
const appAlonePolicy = (appHeadersBlock.match(/header @appalone \+Content-Security-Policy "([^"]*)"/) || [])[1];
if (!appSiblingPolicy || !appAlonePolicy || !appFixedHeaders['cross-origin-opener-policy']) {
    console.error('serve-client: no (app_headers) snippet with both policies in web/Caddyfile');
    process.exit(1);
}
const cspMode = process.env.E2E_CSP || 'enforce';
if (!['enforce', 'report'].includes(cspMode)) {
    console.error(`serve-client: E2E_CSP=${cspMode}: use enforce or report`);
    process.exit(1);
}
const cspReports = resolve(process.env.E2E_CSP_REPORTS || join(here, '..', 'results', 'csp-violations.jsonl'));
mkdirSync(dirname(cspReports), { recursive: true });
writeFileSync(cspReports, '');
const cspExpected = new Set();
const appPolicy = (host) => {
    const m = host.match(appSiblingHost);
    const base = m ? m[1] + (m[2] || '') : /^localhost(:\d+)?$/.test(host) ? host : '';
    const policy = base ? appSiblingPolicy.replaceAll('{re.appbase.1}{re.appbase.2}', base) : appAlonePolicy;
    return `${policy}; report-uri /__csp-report`;
};
// The headers app_headers gives every answer on host; `extra` is another policy to send with it.
const appHeaders = (host, extra) => {
    const name = cspMode === 'report' ? 'content-security-policy-report-only' : 'content-security-policy';
    const headers = { ...appFixedHeaders, [name]: appPolicy(host) };
    delete headers['strict-transport-security']; // plain http here
    if (extra) {
        headers['content-security-policy'] = [headers['content-security-policy'], extra].filter(Boolean);
    }
    return headers;
};

// A violation report (report-uri's application/csp-report, or the Reporting API's list).
const keepReport = (req, res) => {
    let body = '';
    req.setEncoding('utf8');
    req.on('data', (chunk) => {
        if (body.length < 1 << 20) body += chunk;
    });
    req.on('end', () => {
        let reports = [];
        try {
            const parsed = JSON.parse(body);
            reports = Array.isArray(parsed) ? parsed.map((r) => r.body || r) : [parsed['csp-report'] || parsed];
        } catch {
            reports = [{ unparsed: body.slice(0, 500) }];
        }
        for (const r of reports) {
            const blocked = String(r['blocked-uri'] || r.blockedURL || '');
            const expected = [...cspExpected].some((origin) => blocked.startsWith(origin));
            appendFileSync(cspReports, JSON.stringify({ host: req.headers.host, expected, ...r }) + '\n');
        }
        res.writeHead(204).end();
    });
};

const types = {
    '.html': 'text/html; charset=utf-8',
    '.js': 'text/javascript; charset=utf-8',
    '.mjs': 'text/javascript; charset=utf-8',
    '.css': 'text/css; charset=utf-8',
    '.json': 'application/json',
    '.map': 'application/json',
    '.wasm': 'application/wasm',
    '.svg': 'image/svg+xml',
    '.png': 'image/png',
    '.jpg': 'image/jpeg',
    '.ico': 'image/x-icon',
    '.woff': 'font/woff',
    '.woff2': 'font/woff2',
    // The recovery kit's page: pdfme only reads a basePdf served as a PDF.
    '.pdf': 'application/pdf',
    '.ttf': 'font/ttf',
    '.txt': 'text/plain; charset=utf-8',
    '.webmanifest': 'application/manifest+json',
};

// DOCS_SERVER_COMPAT: two calls servers built before the Docs fixes did not answer, rewritten
// to the forms they did. The websocket URL the client builds ends in "/websockets/?token=", and
// the Docs client sets its cookies through the older path /core/v4/auth/cookies.
const compat = (url) =>
    serverCompat ? url.replace(/^\/websockets\/\?/, '/websockets?').replace(/^\/api\/core\/v4\/auth\/cookies/, '/api/auth/v4/cookies') : url;

const upstreamPath = (req) => {
    const url = compat(req.url);
    return target.pathname.replace(/\/$/, '') + (stripPrefix ? url.replace(/^\/(internal-)?api/, '') || '/' : url);
};

const proxy = (req, res) => {
    const client = target.protocol === 'https:' ? https : http;
    const upstream = client.request(
        {
            protocol: target.protocol,
            hostname: target.hostname,
            port: target.port,
            method: req.method,
            path: upstreamPath(req),
            // Keep the page's Host: the server builds absolute URLs from it (block storage,
            // public links), and those have to point back at this origin to stay same-origin.
            headers: { ...req.headers, 'x-forwarded-host': req.headers.host },
        },
        (upstreamRes) => {
            // The server's own policy (the challenge frame's) goes with the apps', as from Caddy.
            // Not on docs-api.* and docs-rts.*: only Proton's old Docs app (docs.*, served here for
            // docs-flows, a redirect to Drive in production) uses them, and frames docs-api.*.
            const { 'content-security-policy': own, ...rest } = upstreamRes.headers;
            const oldDocs = /^docs-(api|rts)\./.test(req.headers.host || '');
            const headers = { ...rest, ...(oldDocs ? (own ? { 'content-security-policy': own } : {}) : appHeaders(req.headers.host || '', own)) };
            // Same as Proton's own dev proxy: the page is served over http on another host.
            delete headers['x-frame-options'];
            if (headers['set-cookie']) {
                headers['set-cookie'] = headers['set-cookie'].map((cookie) =>
                    cookie
                        .split('; ')
                        .filter((part) => !/(^secure$|^samesite=|^domain=)/i.test(part))
                        .join('; ')
                );
            }
            res.writeHead(upstreamRes.statusCode || 502, headers);
            upstreamRes.pipe(res);
        }
    );
    upstream.on('error', (error) => {
        res.writeHead(502, { 'content-type': 'application/json' });
        res.end(JSON.stringify({ Code: 502, Error: `serve-client: ${target.origin} unreachable: ${error.message}` }));
    });
    req.pipe(upstream);
};

const sendFile = (res, file, headers = {}) => {
    res.writeHead(200, {
        'content-type': types[extname(file)] || 'application/octet-stream',
        'cache-control': 'no-store',
        ...headers,
    });
    createReadStream(file).pipe(res);
};

// The same rewrites as the Account app's dev server (applications/account/webpack.config.ts):
// signed-in pages under /u/, the lite app, and one generated page per public path
// (/drive/signup -> drive/signup/index.html, /signup -> signup/index.html, ...).
const accountFallback = (pathname) => {
    if (pathname.startsWith('/u/')) {
        return 'private.html';
    }
    if (pathname.startsWith('/lite')) {
        return 'lite/index.html';
    }
    const page = pathname.replace(/^\/+|\/+$/g, '');
    for (const candidate of [`${page}.html`, `${page}/index.html`]) {
        if (page && existsSync(join(accountDist, candidate))) {
            return candidate;
        }
    }
    return 'index.html';
};

// The same rewrites as the client's own dev server (applications/drive/webpack.config.ts).
const fallback = (pathname, root) => {
    if (root === accountDist) {
        return accountFallback(pathname);
    }
    if (root === driveSsoDist) {
        // No sign-in page of its own: /login takes the forked session in the app itself.
        return pathname.startsWith('/urls') ? 'urls.html' : 'index.html';
    }
    if (root === calendarDist) {
        // Calendar (SSO mode, like Drive): booking pages, then a single-page app.
        return /^\/(u\/\d+\/)?bookings(\/|$)/.test(pathname) ? 'bookings.html' : 'index.html';
    }
    if (root !== dist) {
        // Docs and its editor: the sign-in page, then a single-page app.
        return root === docsDist && (pathname === '/login' || pathname.startsWith('/login/')) ? 'login.html' : 'index.html';
    }
    if (pathname === '/login' || pathname.startsWith('/login/')) {
        return 'login.html';
    }
    if (pathname.startsWith('/urls')) {
        return 'urls.html';
    }
    return 'index.html';
};

// Which app a request is for, from the first label of its Host header.
const appFor = (req) => {
    const labels = (req.headers.host || '').split(':')[0].split('.');
    if (labels[0] === 'docs-rts' || labels[0].endsWith('-api')) {
        return 'api';
    }
    if (labels[0] === 'office') {
        return 'office';
    }
    if (labels[0] === 'account') {
        return accountDist;
    }
    if (labels[0] === 'drive' && existsSync(join(driveSsoDist, 'index.html'))) {
        return driveSsoDist;
    }
    if (labels[0] === 'calendar') {
        return calendarDist;
    }
    if (labels[0] === 'docs' || labels[0] === 'docs-editor') {
        return labels.length < 3 ? 'redirect' : labels[0] === 'docs' ? docsDist : editorDist;
    }
    return dist;
};

const isApi = (pathname) =>
    pathname.startsWith('/api/') || pathname === '/api' || pathname.startsWith('/internal-api/') || pathname.startsWith('/storage/');

const officeRelay = '/api/drive/v2/office/ws';

// office.<base>: the editor's files and the relay, framed by drive.<base> (or localhost).
const serveOffice = (req, res, pathname) => {
    const host = req.headers.host || '';
    const base = host.slice('office.'.length);
    const ancestors = `drive.${base}` + (/^localhost(:\d+)?$/.test(base) ? ` ${base}` : '');
    const file = normalize(join(dist, decodeURIComponent(pathname)));
    if (
        pathname.startsWith('/assets/office/') &&
        !pathname.endsWith('/document_editor_service_worker.js') &&
        file.startsWith(join(dist, 'assets/office')) &&
        existsSync(file) &&
        statSync(file).isFile()
    ) {
        sendFile(res, file, officeHeaders(ancestors));
        return;
    }
    res.writeHead(404, { 'content-type': 'text/plain', ...officeHeaders(ancestors) }).end('Not found');
};

const server = http.createServer((req, res) => {
    const { pathname } = new URL(req.url, 'http://localhost');
    if (pathname === '/__csp-report' && req.method === 'POST') {
        keepReport(req, res);
        return;
    }
    // A spec about to make the browser block a request on purpose: its origin, in the body.
    if (pathname === '/__csp-expect' && req.method === 'POST') {
        let origin = '';
        req.setEncoding('utf8');
        req.on('data', (chunk) => (origin += chunk));
        req.on('end', () => {
            cspExpected.add(origin.trim());
            res.writeHead(204).end();
        });
        return;
    }
    // The test build of the apps loads this before its code (KT_E2E_TEST in
    // web/scripts/key-transparency.mjs): the roots its key transparency trusts.
    if (pathname === '/kt-test-roots.js') {
        const file = process.env.KT_TEST_ROOTS;
        const pem = file && existsSync(file) ? readFileSync(file, 'utf8') : '';
        const roots = pem.match(/-----BEGIN CERTIFICATE-----[\s\S]*?-----END CERTIFICATE-----/g) || [];
        res.writeHead(200, { 'content-type': 'text/javascript; charset=utf-8', 'cache-control': 'no-store' }).end(
            `window.__vaultdriveKTTest = ${roots.length ? JSON.stringify({ roots }) : 'null'};\n`
        );
        return;
    }
    const root = appFor(req);
    // The help pages on Drive's hosts (help_pages in web/Caddyfile), never the app's page.
    if ((root === dist || root === driveSsoDist) && serveHelp(req, res, helpDist, helpHeaderValues)) {
        return;
    }
    if (root === 'office') {
        if (pathname === officeRelay) {
            proxy(req, res);
        } else {
            serveOffice(req, res, pathname);
        }
        return;
    }
    // /storage/* carries file blocks. The server hands out absolute block URLs on this origin.
    if (root === 'api' || isApi(pathname)) {
        proxy(req, res);
        return;
    }
    if (root === 'redirect') {
        const label = req.headers.host.split('.')[0];
        res.writeHead(302, { location: `http://${label}.${docsDomain}:${port}${req.url}` }).end();
        return;
    }
    if (!existsSync(join(root, 'index.html'))) {
        const hint =
            root === accountDist
                ? 'E2E_BUILD_ACCOUNT=1 npm run build:client'
                : root === calendarDist
                  ? 'E2E_BUILD_CALENDAR=1 npm run build:client'
                  : 'npm run build:docs';
        res.writeHead(404, { 'content-type': 'text/plain' }).end(`serve-client: no build in ${root}; run "${hint}".`);
        return;
    }
    const file = normalize(join(root, decodeURIComponent(pathname)));
    // The editor framed by Drive on Drive's own origin (no office host, as on 127.0.0.1): what
    // deploy/Caddyfile serves only with VAULTDRIVE_OFFICE_SAME_ORIGIN=on (office_same_origin).
    const host = req.headers.host || '';
    // Proton Docs' old apps (docs.*, docs-editor.*) are not served in production: no headers.
    const proton = root === docsDist || root === editorDist;
    const headers = pathname.startsWith('/assets/office/')
        ? officeHeaders("'self'")
        : proton
          ? {}
          : appHeaders(host, driveHeaders(host)['content-security-policy']);
    if (pathname.endsWith('/document_editor_service_worker.js')) {
        res.writeHead(404, headers).end();
        return;
    }
    if (file.startsWith(root) && existsSync(file) && statSync(file).isFile()) {
        sendFile(res, file, headers);
        return;
    }
    if (extname(pathname) && !pathname.startsWith('/urls')) {
        res.writeHead(404).end();
        return;
    }
    sendFile(res, join(root, fallback(pathname, root)), headers);
});

const rawHead = (res) => {
    const lines = [`HTTP/1.1 ${res.statusCode} ${res.statusMessage}`];
    for (let i = 0; i < res.rawHeaders.length; i += 2) {
        lines.push(`${res.rawHeaders[i]}: ${res.rawHeaders[i + 1]}`);
    }
    return lines.join('\r\n') + '\r\n\r\n';
};

// Websockets: the Docs realtime connection (docs-rts.<domain>/websockets/) and anything under /api.
server.on('upgrade', (req, socket, head) => {
    const { pathname } = new URL(req.url, 'http://localhost');
    const app = appFor(req);
    if (app === 'office' ? pathname !== officeRelay : app !== 'api' && !isApi(pathname)) {
        socket.destroy();
        return;
    }
    const client = target.protocol === 'https:' ? https : http;
    const upstream = client.request({
        protocol: target.protocol,
        hostname: target.hostname,
        port: target.port,
        method: req.method,
        path: upstreamPath(req),
        headers: { ...req.headers, 'x-forwarded-host': req.headers.host },
    });
    upstream.on('upgrade', (upstreamRes, upstreamSocket, upstreamHead) => {
        socket.write(rawHead(upstreamRes));
        if (upstreamHead.length) {
            socket.write(upstreamHead);
        }
        if (head.length) {
            upstreamSocket.write(head);
        }
        upstreamSocket.pipe(socket).pipe(upstreamSocket);
        upstreamSocket.on('error', () => socket.destroy());
        socket.on('error', () => upstreamSocket.destroy());
    });
    // The server refused the upgrade (a bad token, for example): pass its answer on.
    upstream.on('response', (upstreamRes) => {
        socket.write(rawHead(upstreamRes));
        upstreamRes.pipe(socket);
    });
    upstream.on('error', () => socket.destroy());
    upstream.end();
});

server.listen(port, () => {
    console.log(`serve-client: http://127.0.0.1:${port} -> ${dist}`);
    console.log(`serve-client: http://drive.${docsDomain}:${port} -> ${existsSync(join(driveSsoDist, 'index.html')) ? driveSsoDist : dist}`);
    console.log(`serve-client: http://account.${docsDomain}:${port} -> ${accountDist}`);
    console.log(`serve-client: http://calendar.${docsDomain}:${port} -> ${calendarDist}`);
    console.log(`serve-client: http://docs.${docsDomain}:${port} -> ${docsDist}`);
    console.log(`serve-client: http://docs-editor.${docsDomain}:${port} -> ${editorDist}`);
    console.log(`serve-client: http://office.localhost:${port}, office.* -> ${join(dist, 'assets/office')} (the office editor)`);
    console.log(`serve-client: /help/ on Drive's hosts -> ${helpDist}`);
    console.log(`serve-client: /api, /storage, docs-rts.* and *-api.* -> ${target.origin}${stripPrefix ? ' (prefix stripped)' : ''}${serverCompat ? ', with old-server rewrites' : ''}`);
});
