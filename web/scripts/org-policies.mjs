#!/usr/bin/env node
// The organization admin's policy pages in the Account app (docs/org-password-rules.md).
//
// Password rules: Proton's Security page says administrators "enforce" the rules. Here the
// server gives the rules to the apps, which check a new password against them; the password
// never reaches the server (SRP), so it cannot check them itself. The page says so, and says
// what NIST SP 800-63B recommends (length and a blocklist over composition rules).
//
// Usage: node web/scripts/org-policies.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const root = process.argv[2];
if (!root) {
    console.error('usage: org-policies.mjs <path-to-WebClients>');
    process.exit(2);
}

let applied = 0;
let wanted = 0;
const patch = (file, from, to) => {
    wanted++;
    if (!existsSync(file)) {
        console.warn(`org-policies: ${file}: not patched, the file moved`);
        return;
    }
    const text = readFileSync(file, 'utf8');
    if (text.includes(to)) {
        applied++;
        return;
    }
    if (!text.includes(from)) {
        console.warn(`org-policies: ${file}: not patched, the code changed`);
        return;
    }
    writeFileSync(file, text.replace(from, to));
    applied++;
};

// 1. Password rules: what the rules do, honestly.
patch(
    join(root, 'packages/organization/OrganizationPasswordPoliciesSection.tsx'),
    `                {c('Info')
                    .t\`You can enforce the password rules members of your organization will use when they create or reset the password to their \${BRAND_NAME} Account.\`}`,
    `                {c('vd:OrgPolicies')
                    .t\`Members' apps check a new password against these rules when it is created, changed or reset. Passwords never reach the server, so it cannot check them itself. Length counts most: NIST recommends at least 15 characters, or 8 with a second factor, and blocking common passwords, rather than requiring symbols.\`}`
);

console.log(`org-policies: ${applied} of ${wanted} patches applied`);
