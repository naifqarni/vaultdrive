#!/usr/bin/env node
// On an organization's own address (drive.acme.<our domain>) whose organization signs in
// through its identity provider, the Account app's sign-in page goes straight to that
// provider in the same tab, without asking for an address first: GET /api/auth/sso/org
// (internal/server/sso.go, ssoOrgStart) starts the sign-in, and the provider's answer comes
// back to /sso/login as a redirect sign-in. The web proxy already does this before the app
// loads for / and /login (web/Caddyfile, org_signin); this covers the pages it cannot see,
// such as a move to /login inside the app. /login?password=1 keeps the page, for the
// organization's owner, who signs in with a password. Once per tab, so a failed or cancelled
// sign-in shows the page instead of going round again.
//
// Usage: node web/scripts/org-signin.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const root = process.argv[2];
if (!root) {
    console.error('usage: org-signin.mjs <path-to-WebClients>');
    process.exit(2);
}
const file = join(root, 'applications/account/src/app/public-app/sign-in/SignInContainer.tsx');
if (!existsSync(file)) {
    console.warn('org-signin: not patched, the sign-in page moved');
    process.exit(0);
}
let text = readFileSync(file, 'utf8');
const marker = 'vaultdrive: company sign-in';
if (text.includes(marker)) {
    process.exit(0);
}
const edits = [
    ["import { useState } from 'react';", "import { useEffect, useState } from 'react';"],
    [
        '    const authTypeData = getInitialAuthTypeData(state);\n',
        `    // ${marker} on an organization's own address (web/scripts/org-signin.mjs).
    useEffect(() => {
        // A sign-in already under way (an address, a method or a provider's answer handed over by
        // another page) is left alone; the redirect from / to /login only carries where to go
        // afterwards ({ from }), which is no reason to skip the company sign-in.
        const busy = state && (state.username || state.authTypeData || state.externalSSO);
        if (new URLSearchParams(window.location.search).has('password')) {
            // The owner's password page: remembered until the browser closes, so the web proxy
            // (web/Caddyfile, org_signin) stops sending this address to the provider meanwhile.
            // A session cookie, so the company sign-in comes back on its own afterwards.
            document.cookie = 'vd-password=1; path=/; secure; samesite=lax';
            return;
        }
        if (busy || /(^|; )vd-password=1/.test(document.cookie) || sessionStorage.getItem('vd-org-sso')) {
            return;
        }
        fetch('/api/auth/sso/org?check=1', { credentials: 'same-origin' })
            .then((r) => (r.ok ? r.json() : null))
            .then((j) => {
                if (j && j.SSO === true) {
                    sessionStorage.setItem('vd-org-sso', '1');
                    window.location.replace('/api/auth/sso/org');
                }
            })
            .catch(() => undefined);
    }, []);

    const authTypeData = getInitialAuthTypeData(state);
`,
    ],
];
for (const [from, to] of edits) {
    if (!text.includes(from)) {
        console.warn('org-signin: not patched, the sign-in page changed');
        process.exit(0);
    }
    text = text.replace(from, to);
}
writeFileSync(file, text);
console.log('org-signin: the sign-in page goes to the company sign-in on organization addresses');
