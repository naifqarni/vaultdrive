#!/usr/bin/env node
// Sends a member who must set up two-factor authentication to the Account app's page for it,
// instead of Drive's "Something went wrong" page.
//
// When an organization requires two-factor authentication and a member has no second factor (past
// the grace period, or just after an administrator reset theirs), the server lets their session
// set one up and nothing else (internal/server/org_2fa_enforce.go). Proton has no such state, so
// Drive's start-up fails on the first refused call and shows its load error page. The server marks
// that refusal with Details.TwoFactorSetup (internal/server/account_2fa.go, checkLimit); on it,
// Drive goes to Account > Account and password, where the authenticator app and security keys are
// set up. Once a factor is added the session is a full one again and Drive opens as usual.
//
//   node web/scripts/twofactor-setup-redirect.mjs <WebClients checkout>
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

export const file = 'applications/drive/src/app/App.tsx';

const marker = '/* vaultdrive: twofactor-setup-redirect */';

const edits = [
    [
        `import noop from '@proton/utils/noop';`,
        `import noop from '@proton/utils/noop';
${marker}
import { getAppHref } from '@proton/shared/lib/apps/helper';
import { getLocalIDFromPathname } from '@proton/shared/lib/authentication/pathnameHelper';
import { APPS } from '@proton/shared/lib/constants';`,
    ],
    [
        `            } catch (error: any) {
                setState({`,
        `            } catch (error: any) {
                // vaultdrive: the organization requires two-factor and this member has none yet
                if (error?.data?.Details?.TwoFactorSetup === 1) {
                    window.location.replace(
                        getAppHref('/drive/account-password#two-fa', APPS.PROTONACCOUNT, getLocalIDFromPathname(window.location.pathname))
                    );
                    return;
                }
                setState({`,
    ],
];

export const patchSource = (text) => {
    if (text.includes(marker)) {
        return text;
    }
    for (const [from, to] of edits) {
        if (!text.includes(from)) {
            return null;
        }
        text = text.replace(from, to);
    }
    return text;
};

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) {
    const root = process.argv[2];
    if (!root) {
        console.error('usage: twofactor-setup-redirect.mjs <WebClients checkout>');
        process.exit(2);
    }
    let text;
    try {
        text = readFileSync(join(root, file), 'utf8');
    } catch {
        process.exit(0); // a checkout without the Drive app (the Docs pin)
    }
    const patched = patchSource(text);
    if (patched === null) {
        console.error(`twofactor-setup-redirect: ${file}: Drive's start-up moved; update this patch`);
        process.exit(1);
    }
    writeFileSync(join(root, file), patched);
    console.log('twofactor-setup-redirect: Drive sends members who must set up two-factor to their settings');
}
