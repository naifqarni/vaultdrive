#!/usr/bin/env node
// Serves the built Drive client and forwards /api to the server under test, so the browser
// sees one origin (no CORS, cookies work over plain http).
//
//   API_TARGET        base URL of the server under test       (default http://127.0.0.1:8080)
//   API_STRIP_PREFIX  "1" to forward /api/x as /x             (default: forward /api/x as is)
//   CLIENT_DIST       path to the built client                (default .cache/WebClients/applications/drive/dist)
//   PORT              port to listen on                       (default 4173)
import { createReadStream, existsSync, statSync } from 'node:fs';
import http from 'node:http';
import https from 'node:https';
import { dirname, extname, join, normalize, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const dist = resolve(process.env.CLIENT_DIST || join(here, '..', '.cache/WebClients/applications/drive/dist'));
const target = new URL(process.env.API_TARGET || 'http://127.0.0.1:8080');
const stripPrefix = process.env.API_STRIP_PREFIX === '1';
const port = Number(process.env.PORT || 4173);

if (process.env.E2E_ALLOW_REMOTE !== '1' && !['127.0.0.1', 'localhost', '[::1]'].includes(target.hostname)) {
    console.error(`serve-client: API_TARGET ${target} is not a loopback address; set E2E_ALLOW_REMOTE=1 to proxy to a remote server.`);
    process.exit(1);
}

if (!existsSync(join(dist, 'index.html'))) {
    console.error(`serve-client: no build found in ${dist}. Run "npm run build:client" first.`);
    process.exit(1);
}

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
    '.txt': 'text/plain; charset=utf-8',
    '.webmanifest': 'application/manifest+json',
};

const proxy = (req, res) => {
    const path = stripPrefix ? req.url.replace(/^\/(internal-)?api/, '') || '/' : req.url;
    const client = target.protocol === 'https:' ? https : http;
    const upstream = client.request(
        {
            protocol: target.protocol,
            hostname: target.hostname,
            port: target.port,
            method: req.method,
            path: target.pathname.replace(/\/$/, '') + path,
            // Keep the page's Host: the server builds absolute URLs from it (block storage,
            // public links), and those have to point back at this origin to stay same-origin.
            headers: { ...req.headers, 'x-forwarded-host': req.headers.host },
        },
        (upstreamRes) => {
            const headers = { ...upstreamRes.headers };
            // Same as Proton's own dev proxy: the page is served over http on another host.
            delete headers['content-security-policy'];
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

const sendFile = (res, file) => {
    res.writeHead(200, {
        'content-type': types[extname(file)] || 'application/octet-stream',
        'cache-control': 'no-store',
    });
    createReadStream(file).pipe(res);
};

// The same rewrites as the client's own dev server (applications/drive/webpack.config.ts).
const fallback = (pathname) => {
    if (pathname === '/login' || pathname.startsWith('/login/')) {
        return 'login.html';
    }
    if (pathname.startsWith('/urls')) {
        return 'urls.html';
    }
    return 'index.html';
};

http.createServer((req, res) => {
    const { pathname } = new URL(req.url, 'http://localhost');
    // /storage/* carries file blocks. The server hands out absolute block URLs on this origin.
    if (pathname.startsWith('/api/') || pathname === '/api' || pathname.startsWith('/internal-api/') || pathname.startsWith('/storage/')) {
        proxy(req, res);
        return;
    }
    const file = normalize(join(dist, decodeURIComponent(pathname)));
    if (file.startsWith(dist) && existsSync(file) && statSync(file).isFile()) {
        sendFile(res, file);
        return;
    }
    if (extname(pathname) && !pathname.startsWith('/urls')) {
        res.writeHead(404).end();
        return;
    }
    sendFile(res, join(dist, fallback(pathname)));
}).listen(port, () => {
    console.log(`serve-client: http://127.0.0.1:${port} -> ${dist}`);
    console.log(`serve-client: /api -> ${target.origin}${stripPrefix ? ' (prefix stripped)' : ''}`);
});
