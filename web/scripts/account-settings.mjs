#!/usr/bin/env node
// Keeps the account-wide settings pages that Proton files under Mail reachable in the Account
// app, although the app switcher (GET /core/v4/users/apps) lists only Drive, Calendar and Docs.
//
// The Account app sends a settings page of an app the user can't switch to on to the first app
// they can: /u/0/mail/encryption-keys became /u/0/drive/encryption-keys, which Drive has no page
// for, so it landed on the dashboard. But these pages are not Mail's alone:
//   - encryption-keys: the account's and addresses' keys, post-quantum opt-in, key transparency
//     (KeyTransparencyDetailsModal and the PQ opt-in link here);
//   - identity-addresses: the addresses, display name and their order.
// So the redirect skips them; every other Mail page still redirects.
//
//   node web/scripts/account-settings.mjs <WebClients checkout>
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

export const file = 'applications/account/src/app/private-app/MainContainer.tsx';
export const keptMailPages = ['encryption-keys', 'identity-addresses'];

const from = `        availableApps.length &&
        !availableApps.includes(app) &&`;
const to = `        availableApps.length &&
        !availableApps.includes(app) &&
        /* vaultdrive: account-wide pages Proton files under Mail stay reachable (web/scripts/account-settings.mjs) */
        !(app === APPS.PROTONMAIL && /\\/(${keptMailPages.join('|')})(\\/|$)/.test(location.pathname)) &&`;

/** Returns the patched source, or null when the upstream code moved. Patching twice changes nothing. */
export const patchSource = (text) => {
    if (text.includes(to)) {
        return text;
    }
    return text.includes(from) ? text.replace(from, to) : null;
};

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) {
    const root = process.argv[2];
    if (!root) {
        console.error('usage: account-settings.mjs <WebClients checkout>');
        process.exit(2);
    }
    let text;
    try {
        text = readFileSync(join(root, file), 'utf8');
    } catch {
        process.exit(0); // a checkout without the Account app (the Docs pin)
    }
    const patched = patchSource(text);
    if (patched === null) {
        console.error(`account-settings: ${file}: the redirect away from unavailable apps moved; update this patch`);
        process.exit(1);
    }
    writeFileSync(join(root, file), patched);
    console.log('account-settings: Encryption and keys, and Identity and addresses, stay reachable');
}
