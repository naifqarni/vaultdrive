#!/usr/bin/env node
// Makes the Account app's Single sign-on page (Organization settings) show vaultdrive's own
// single sign-on: OpenID Connect through the organization's identity provider, from
// GET and PUT /core/v4/organizations/sso (internal/server/org_sso.go).
//
// Proton's page sets up SAML against Proton's servers, and only shows inside the VPN, Pass,
// Lumo and Console settings. Two changes: the page's content is replaced by
// web/org-sso/SsoPage.tsx, and the page shows to anyone with the permission to read the
// organization's single sign-on (its administrators), whichever app's settings are open.
//
// Usage: node web/scripts/org-sso.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: org-sso.mjs <path-to-WebClients>');
    process.exit(2);
}
const page = join(root, 'packages/organization/sso/SsoPage.tsx');
const routes = join(root, 'packages/settings/src/containers/organization/routes.ts');
if (!existsSync(page) || !existsSync(routes)) {
    console.warn('org-sso: not patched, the Single sign-on page moved');
    process.exit(0);
}
const here = dirname(fileURLToPath(import.meta.url));

copyFileSync(join(here, '../org-sso/SsoPage.tsx'), page);

let applied = 0;
const from = `            available: singleSignOnPageAvailability.singleSignOn,
            upgradeRequired: singleSignOnPageAvailability.upgradeRequired,`;
const to = `            available: !!permissions['account.sso_config.read'],
            upgradeRequired: false,`;
const text = readFileSync(routes, 'utf8');
if (text.includes(from)) {
    writeFileSync(routes, text.replace(from, to));
    applied++;
} else if (!text.includes(to)) {
    console.warn('org-sso: routes.ts: availability not patched, the code changed');
}
console.log(`org-sso: page replaced, ${applied} patches applied`);
