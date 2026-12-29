#!/usr/bin/env node
// The sign-in page on an organization's own address (account.acme.<our domain>) whose organization
// signs in through its identity provider. GET /api/auth/sso/org?check=1
// (internal/server/idp_oidc_signin.go, ssoOrgStart) says whether it does, and whether it requires
// single sign-on; everywhere else it answers false and the page stays as it was.
//
//   - Single sign-on required: one "Sign in with single sign-on" button, and a small "Sign in with
//     a password" link under it. The link opens the usual form, titled "Sign in with a password",
//     with a note that only the owner (and people outside its domain) may use it there, and "Back
//     to single sign-on". The server still refuses everyone else's password (passwordRefusedBySSO),
//     so the link weakens nothing; every visitor sees the same page, so it says nothing about which
//     accounts may use one.
//   - Single sign-on optional: the form first, with Continue as the main button, then "or" and
//     single sign-on as the lighter second button.
//   - On both, no "Create account": an organization's address is for its own people.
//
// The button opens GET /api/auth/sso/org, which goes on to the provider in the same tab; the answer
// comes back to /sso/login as a redirect sign-in. Nothing happens on its own. /login?password=1
// opens the password form straight away.
//
// Usage: node web/scripts/org-signin.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is reported, and the build fails
// on it (web/build-deps.sh, patch_step).
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const root = process.argv[2];
if (!root) {
    console.error('usage: org-signin.mjs <path-to-WebClients>');
    process.exit(2);
}
const dir = join(root, 'applications/account/src/app/public-app/sign-in/steps/credentials');
const screen = join(dir, 'screens/AutoScreen.tsx');
const header = join(dir, 'SignInFormHeader.tsx');
if (!existsSync(screen) || !existsSync(header)) {
    console.warn('org-signin: not patched, the sign-in page moved');
    process.exit(0);
}
const marker = 'vaultdrive: company sign-in';

const apply = (file, edits) => {
    let text = readFileSync(file, 'utf8');
    if (text.includes(marker)) {
        return true;
    }
    for (const [from, to] of edits) {
        if (!text.includes(from)) {
            return false;
        }
        text = text.replace(from, to);
    }
    writeFileSync(file, text);
    return true;
};

// The header takes the password form's own title.
const headerOK = apply(header, [
    [
        'export const SignInFormHeader = ({ onBack }: SignInScreenProps) => {',
        `// ${marker} (web/scripts/org-signin.mjs): the password form's own title.
export const SignInFormHeader = ({ onBack, title: vdTitle }: SignInScreenProps & { title?: string }) => {`,
    ],
    [
        "    const title = testflightTitle ?? c('Title').t`Sign in`;",
        "    const title = vdTitle ?? testflightTitle ?? c('Title').t`Sign in`;",
    ],
]);

const screenOK = apply(screen, [
    ["import { useState } from 'react';", "import { useEffect, useState } from 'react';"],
    [
        "import { useFormErrors } from '@proton/atoms/Form/useFormErrors';",
        "import { Button } from '@proton/atoms/Button/Button';\nimport { useFormErrors } from '@proton/atoms/Form/useFormErrors';",
    ],
    [
        "/**\n * The auto sign-in's first step",
        `// ${marker} (web/scripts/org-signin.mjs). undefined while asking, null where the address
// is not an organization's with single sign-on. A server that does not answer counts as no.
type OrgSSO = { Required: boolean } | null | undefined;
const useOrgSSO = (): OrgSSO => {
    const [sso, setSSO] = useState<OrgSSO>(undefined);
    useEffect(() => {
        const ac = new AbortController();
        let gone = false;
        const timer = window.setTimeout(() => ac.abort(), 2500);
        fetch('/api/auth/sso/org?check=1', { credentials: 'same-origin', signal: ac.signal })
            .then((r) => (r.ok ? r.json() : null))
            .then((j) => !gone && setSSO(j && j.SSO === true ? { Required: j.Required === true } : null))
            .catch(() => !gone && setSSO(null))
            .finally(() => window.clearTimeout(timer));
        return () => {
            gone = true;
            ac.abort();
        };
    }, []);
    return sso;
};

const startOrgSSO = () => window.location.assign('/api/auth/sso/org');

const OrgSSOButton = ({ main }: { main: boolean }) => (
    <Button
        size="large"
        type="button"
        color={main ? 'norm' : 'weak'}
        shape={main ? 'solid' : 'outline'}
        fullWidth
        data-testid="org-sso-signin-button"
        onClick={startOrgSSO}
    >
        {c('vd:OrgSignIn').t\`Sign in with single sign-on\`}
    </Button>
);

/**
 * The auto sign-in's first step`,
    ],
    [
        '    const handleSubmit = async () => {',
        `    const vdOrg = useOrgSSO();
    // Kept in the address (?password=1), so coming back from the password step keeps the form.
    const [vdPassword, setVdPasswordState] = useState(
        () => new URLSearchParams(window.location.search).get('password') === '1'
    );
    const setVdPassword = (on: boolean) => {
        const url = new URL(window.location.href);
        if (on) {
            url.searchParams.set('password', '1');
        } else {
            url.searchParams.delete('password');
        }
        window.history.replaceState(window.history.state, '', url);
        setVdPasswordState(on);
    };
    const vdSSOOnly = !!vdOrg?.Required && !vdPassword;
    const vdOwnerForm = !!vdOrg?.Required && vdPassword;
    // The field asks for focus while the form waits for the answer, hidden; give it once shown.
    useEffect(() => {
        if (vdOrg !== undefined && !vdSSOOnly && document.activeElement === document.body) {
            document.getElementById('username')?.focus();
        }
    }, [vdOrg, vdSSOOnly]);

    const handleSubmit = async () => {`,
    ],
    [
        '            <SignInFormHeader onBack={onBack} />\n            <layout.Body>\n                <form',
        `            <SignInFormHeader
                onBack={onBack}
                title={vdOwnerForm ? c('vd:OrgSignIn').t\`Sign in with a password\` : undefined}
            />
            <layout.Body>
                {vdSSOOnly && (
                    <div data-testid="org-sso-signin" data-required="true">
                        {(errorMessage || sessionExpired) && (
                            <div className="mb-4">
                                <LoginErrorBlock message={errorMessage || getSessionExpiredMessage()} />
                            </div>
                        )}
                        <OrgSSOButton main />
                        <div className="text-center mt-6">
                            <Button
                                shape="underline"
                                color="norm"
                                type="button"
                                data-testid="org-password-link"
                                onClick={() => setVdPassword(true)}
                            >
                                {c('vd:OrgSignIn').t\`Sign in with a password\`}
                            </Button>
                        </div>
                        {!compactForm && !layout.hideTroubleSigningIn && (
                            <TroubleSigningInDropdown paths={paths} {...getHelpLinks(paths, username)} />
                        )}
                    </div>
                )}
                {!vdSSOOnly && (
                <form
                    style={vdOrg === undefined ? { visibility: 'hidden' } : undefined}`,
    ],
    [
        '                    <TestflightBanner />\n',
        `                    <TestflightBanner />
                    {vdOwnerForm && (
                        <p className="color-weak mt-0 mb-6" data-testid="org-password-note">
                            {c('vd:OrgSignIn').t\`Only the organization's owner and people outside its domain can use a password here.\`}
                        </p>
                    )}
`,
    ],
    [
        '                    {!compactForm && !isPorkbun && showSignUpPrompt && (',
        `                    {vdOwnerForm && (
                        <div className="text-center mt-6">
                            <Button
                                shape="underline"
                                color="norm"
                                type="button"
                                data-testid="org-sso-back"
                                onClick={() => setVdPassword(false)}
                            >
                                {c('vd:OrgSignIn').t\`Back to single sign-on\`}
                            </Button>
                        </div>
                    )}
                    {vdOrg && !vdOrg.Required && (
                        <div data-testid="org-sso-signin" data-required="false">
                            <div className="flex flex-nowrap items-center gap-4 my-6 color-weak text-sm" aria-hidden="true">
                                <hr className="flex-1 m-0" />
                                <span>{c('vd:OrgSignIn').t\`or\`}</span>
                                <hr className="flex-1 m-0" />
                            </div>
                            <OrgSSOButton main={false} />
                        </div>
                    )}
                    {!vdOrg && !compactForm && !isPorkbun && showSignUpPrompt && (`,
    ],
    [
        '                </form>\n            </layout.Body>',
        '                </form>\n                )}\n            </layout.Body>',
    ],
]);

if (!headerOK || !screenOK) {
    console.warn('org-signin: not patched, the sign-in page changed');
    process.exit(0);
}
console.log('org-signin: the sign-in page offers the company sign-in on organization addresses');
