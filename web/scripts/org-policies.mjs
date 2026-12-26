#!/usr/bin/env node
// The organization admin's policy pages in the Account app (docs/org-password-rules.md).
//
// Password rules: Proton's Security page says administrators "enforce" the rules. Here the
// server gives the rules to the apps, which check a new password against them; the password
// never reaches the server (SRP), so it cannot check them itself. The page says so, and says
// what NIST SP 800-63B recommends (length and a blocklist over composition rules).
//
// Policy pages for the settings the server had only as an API (web/org-policies):
//   - Security: the two-factor grace period and lock-out, password reset by code, allowed
//     networks (SecurityPolicySections.tsx), after Proton's two-factor sections.
//   - Users: storage tiers and inviting an existing account (UsersPolicySections.tsx), after
//     Proton's bulk import.
//   - "Records and reports", a page of its own: audit log retention, legal holds, the audit
//     log's check and export, and the members and sharing reports (RecordsPage.tsx).
// The files are copied next to the organization settings router; their sidebar entry and
// subsections go into organization/routes.ts, their Routes into OrganizationSettingsRouter.tsx.
// Public links (Outside sharing) and device approval (Single sign-on) are in those pages' own
// files, web/outside-sharing and web/org-sso.
//
// Usage: node web/scripts/org-policies.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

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

// 2. The policy pages.
const dir = join(root, 'packages/settings/src/containers/organization');
const routes = join(dir, 'routes.ts');
const router = join(dir, 'OrganizationSettingsRouter.tsx');
const here = dirname(fileURLToPath(import.meta.url));
if (existsSync(routes) && existsSync(router)) {
    // Next to the router: @proton/organization only lets in the paths its package.json exports.
    for (const f of ['OrgPolicyParts.tsx', 'SecurityPolicySections.tsx', 'RecordsPage.tsx', 'UsersPolicySections.tsx']) {
        copyFileSync(join(here, '../org-policies', f), join(dir, f));
    }

    // Security page: three subsections after Proton's two-factor enforcement.
    patch(
        routes,
        `                    keywords: [c('Label').t\`Require 2FA for administrators\`, c('Label').t\`Require 2FA for everyone\`],
                },
`,
        `                    keywords: [c('Label').t\`Require 2FA for administrators\`, c('Label').t\`Require 2FA for everyone\`],
                },
                {
                    text: c('vd:OrgPolicies').t\`Two-factor grace period\`,
                    id: 'vd-two-factor-deadline',
                    keywords: [c('vd:OrgPolicies').t\`Grace period\`, c('vd:OrgPolicies').t\`Lock out after the grace period\`],
                },
                {
                    text: c('vd:OrgPolicies').t\`Password reset by code\`,
                    id: 'vd-reset-by-code',
                    keywords: [c('vd:OrgPolicies').t\`Allow reset by email or text code\`],
                },
                {
                    text: c('vd:OrgPolicies').t\`Allowed networks\`,
                    id: 'vd-allowed-networks',
                    keywords: [c('vd:OrgPolicies').t\`Only allow these networks\`, c('vd:OrgPolicies').t\`IP address\`, 'VPN'],
                },
`
    );
    patch(
        router,
        `                        <OrganizationTwoFAEnforcementSection organization={organization} />\n`,
        `                        <OrganizationTwoFAEnforcementSection organization={organization} />
                        <TwoFactorDeadlineSection />
                        <ResetByCodeSection />
                        <AllowedNetworksSection />\n`
    );

    // Users page: storage tiers and inviting an existing account, after bulk import.
    patch(
        routes,
        `                        c('account_search_index').t\`Bulk user import\`,
                    ],
                },
            ],
`,
        `                        c('account_search_index').t\`Bulk user import\`,
                    ],
                },
                {
                    text: c('vd:OrgPolicies').t\`Storage tiers\`,
                    id: 'vd-storage-tiers',
                    available: !!canManageOrganization && hasOrganizationKey,
                    keywords: [c('vd:OrgPolicies').t\`Add tier\`, c('vd:OrgPolicies').t\`Default tier\`],
                },
                {
                    text: c('vd:OrgPolicies').t\`Invite an existing account\`,
                    id: 'vd-invite-existing',
                    available: !!canManageOrganization && hasOrganizationKey,
                    keywords: [c('vd:OrgPolicies').t\`Invite\`],
                },
            ],
`
    );
    patch(
        router,
        `                        <MultiUserCreationSection app={app} />\n`,
        `                        <MultiUserCreationSection app={app} />
                        <StorageTiersSection />
                        <InviteExistingSection />\n`
    );

    // Records and reports: a page of its own, before Service accounts.
    patch(
        routes,
        `        serviceAccounts: {\n`,
        `        vdRecords: {
            id: 'vd-records',
            text: c('vd:OrgPolicies').t\`Records and reports\`,
            to: '/records',
            icon: IcArchiveBox,
            available: !!canManageOrganization && hasOrganizationKey,
            subsections: [
                {
                    id: 'vd-records',
                    keywords: [
                        c('vd:OrgPolicies').t\`Audit log retention\`,
                        c('vd:OrgPolicies').t\`Legal holds\`,
                        c('vd:OrgPolicies').t\`Audit log integrity\`,
                        c('vd:OrgPolicies').t\`Reports\`,
                    ],
                },
            ],
        },
        serviceAccounts: {\n`
    );
    patch(
        router,
        `import OrganizationTwoFAEnforcementSection from`,
        `import RecordsPage from './RecordsPage';
import { AllowedNetworksSection, ResetByCodeSection, TwoFactorDeadlineSection } from './SecurityPolicySections';
import { InviteExistingSection, StorageTiersSection } from './UsersPolicySections';
import OrganizationTwoFAEnforcementSection from`
    );
    patch(router, `            serviceAccounts,\n`, `            serviceAccounts,\n            vdRecords,\n`);
    patch(
        router,
        `            {getIsSectionAvailable(serviceAccounts) && (\n`,
        `            {getIsSectionAvailable(vdRecords) && (
                <Route path={getSectionPath(path, vdRecords)}>
                    <PrivateMainSettingsAreaBase title={vdRecords.title || vdRecords.text}>
                        <RecordsPage app={app} />
                    </PrivateMainSettingsAreaBase>
                </Route>
            )}
            {getIsSectionAvailable(serviceAccounts) && (\n`
    );
} else {
    console.warn('org-policies: pages not added, the organization settings moved');
}

console.log(`org-policies: ${applied} of ${wanted} patches applied`);
