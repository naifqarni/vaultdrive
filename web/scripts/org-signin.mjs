#!/usr/bin/env node
// On an organization's own address (account.acme.<our domain>) whose organization signs in
// through its identity provider, the sign-in page shows a "Sign in with single sign-on" button
// above the usual form. The button opens GET /api/auth/sso/org (internal/server/idp_oidc_signin.go,
// ssoOrgStart), which goes on to the organization's provider in the same tab, without asking for
// an address first; the answer comes back to /sso/login as a redirect sign-in.
//
// Nothing happens on its own: the page used to go straight to the provider, which hid the password
// form from the owner and from everyone else who still signs in with a password. Where the
// organization requires single sign-on, the button is the page's main action; the password form
// stays, because the owner keeps a password, and the server refuses everyone else's
// (passwordRefusedBySSO). The page shows the same thing to everyone, so it says nothing about
// which accounts may use a password. /login?password=1, the address the page used to need for the
// password form, still opens the page.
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
const file = join(root, 'applications/account/src/app/public-app/sign-in/steps/credentials/screens/AutoScreen.tsx');
if (!existsSync(file)) {
    console.warn('org-signin: not patched, the sign-in page moved');
    process.exit(0);
}
let text = readFileSync(file, 'utf8');
const marker = 'vaultdrive: company sign-in button';
if (text.includes(marker)) {
    process.exit(0);
}
const edits = [
    ["import { useState } from 'react';", "import { useEffect, useState } from 'react';"],
    [
        "import useFormErrors from '@proton/components/components/v2/useFormErrors';",
        "import { Button } from '@proton/atoms/Button/Button';\nimport useFormErrors from '@proton/components/components/v2/useFormErrors';",
    ],
    [
        '/**\n * The auto sign-in\'s first step',
        `// ${marker} (web/scripts/org-signin.mjs): on an organization's own address whose
// organization signs in through its identity provider. GET /api/auth/sso/org?check=1 answers
// false everywhere else, and the page stays as it was.
const OrgSSOButton = () => {
    const [sso, setSSO] = useState<{ SSO: boolean; Required: boolean } | null>(null);
    useEffect(() => {
        const ac = new AbortController();
        fetch('/api/auth/sso/org?check=1', { credentials: 'same-origin', signal: ac.signal })
            .then((r) => (r.ok ? r.json() : null))
            .then((j) => {
                if (j && j.SSO === true) {
                    setSSO({ SSO: true, Required: j.Required === true });
                }
            })
            .catch(() => undefined);
        return () => ac.abort();
    }, []);
    if (!sso) {
        return null;
    }
    return (
        <div className="mb-6" data-testid="org-sso-signin">
            <Button
                size="large"
                type="button"
                color="norm"
                shape={sso.Required ? 'solid' : 'outline'}
                fullWidth
                data-testid="org-sso-signin-button"
                onClick={() => window.location.assign('/api/auth/sso/org')}
            >
                {c('vd:OrgSignIn').t\`Sign in with single sign-on\`}
            </Button>
            <div className="flex flex-nowrap items-center gap-2 mt-6 color-weak text-sm" aria-hidden="true">
                <hr className="flex-1 m-0" />
                <span>{c('vd:OrgSignIn').t\`or use your password\`}</span>
                <hr className="flex-1 m-0" />
            </div>
        </div>
    );
};

/**
 * The auto sign-in's first step`,
    ],
    [
        '            <layout.Body>\n                <form\n                    name="loginForm"\n                    data-testid="login-form-auto"',
        '            <layout.Body>\n                <OrgSSOButton />\n                <form\n                    name="loginForm"\n                    data-testid="login-form-auto"',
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
console.log('org-signin: the sign-in page offers the company sign-in on organization addresses');
