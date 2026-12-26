#!/usr/bin/env node
// Adds a "Sessions and devices" page to the Account app's Organization settings: how long members
// and administrators stay signed in, how many browsers and devices one person may use at once,
// people with their own limits, and each member's sign-ins with a sign-out button
// (web/org-sessions/OrgSessionsPage.tsx; internal/server/org_sessions.go, org_session_limits.go,
// docs/org-sessions.md).
//
// Three changes: the page is copied next to the organization settings router, its sidebar entry is
// added to organization/routes.ts (anchored on the Service accounts entry, which follows it), and
// its Route to OrganizationSettingsRouter.tsx, which reads the entry from organizationAppRoutes
// itself so that it leaves the router's list of entries to the other patches. Shown to
// administrators; the server checks the role on every call.
//
// Usage: node web/scripts/org-sessions.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: org-sessions.mjs <path-to-WebClients>');
    process.exit(2);
}
const dir = join(root, 'packages/settings/src/containers/organization');
const routes = join(dir, 'routes.ts');
const router = join(dir, 'OrganizationSettingsRouter.tsx');
if (!existsSync(routes) || !existsSync(router)) {
    console.warn('org-sessions: not patched, the organization settings moved');
    process.exit(0);
}
const here = dirname(fileURLToPath(import.meta.url));
// Next to the router: @proton/organization only lets in the paths its package.json exports.
copyFileSync(join(here, '../org-sessions/OrgSessionsPage.tsx'), join(dir, 'OrgSessionsPage.tsx'));

let applied = 0;
const patch = (file, from, to) => {
    const text = readFileSync(file, 'utf8');
    if (text.includes(to)) {
        return;
    }
    if (!text.includes(from)) {
        console.warn(`org-sessions: ${file}: not patched, the code changed`);
        return;
    }
    writeFileSync(file, text.replace(from, to));
    applied++;
};

patch(
    routes,
    `        serviceAccounts: {\n`,
    `        orgSessions: {
            id: 'org-sessions',
            text: c('vd:Sessions').t\`Sessions and devices\`,
            to: '/sessions-and-devices',
            icon: IcMonitor,
            available: !!canManageOrganization,
            subsections: [{ id: 'org-sessions' }],
        },
        serviceAccounts: {\n`
);
patch(
    router,
    `import SsoPage from '@proton/organization/sso/SsoPage';\n`,
    `import SsoPage from '@proton/organization/sso/SsoPage';\nimport OrgSessionsPage from './OrgSessionsPage';\n`
);
patch(
    router,
    `            {getIsSectionAvailable(serviceAccounts) && (\n`,
    `            {getIsSectionAvailable(organizationAppRoutes.routes.orgSessions) && (
                <Route path={getSectionPath(path, organizationAppRoutes.routes.orgSessions)}>
                    <PrivateMainSettingsAreaBase title={organizationAppRoutes.routes.orgSessions.text}>
                        <OrgSessionsPage app={app} />
                    </PrivateMainSettingsAreaBase>
                </Route>
            )}
            {getIsSectionAvailable(serviceAccounts) && (\n`
);
console.log(`org-sessions: page copied, ${applied} of 3 patches applied`);
