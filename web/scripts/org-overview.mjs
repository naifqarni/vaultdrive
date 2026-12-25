#!/usr/bin/env node
// Adds an "Overview" page at the top of the Account app's Organization settings: seats and
// storage, how many accounts have two-factor sign-in and a way to recover, and the setup steps
// an administrator has left, each with a link to its page (web/org-overview; the server side is
// internal/server/org_overview.go).
//
// Four changes: the page and its logic (overview.ts) are copied next to the organization
// settings router, the page's sidebar entry goes first in organization/routes.ts, its icon is
// imported there, and its Route is added to OrganizationSettingsRouter.tsx. Shown to
// administrators of an organization that is set up, with or without its key, since a missing
// key is the first step the page points to.
//
// Usage: node web/scripts/org-overview.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: org-overview.mjs <path-to-WebClients>');
    process.exit(2);
}
const dir = join(root, 'packages/settings/src/containers/organization');
const routes = join(dir, 'routes.ts');
const router = join(dir, 'OrganizationSettingsRouter.tsx');
if (!existsSync(routes) || !existsSync(router)) {
    console.warn('org-overview: not patched, the organization settings moved');
    process.exit(0);
}
const here = dirname(fileURLToPath(import.meta.url));
// Next to the router: @proton/organization only lets in the paths its package.json exports.
copyFileSync(join(here, '../org-overview/OrgOverviewPage.tsx'), join(dir, 'OrgOverviewPage.tsx'));
copyFileSync(join(here, '../org-overview/overview.ts'), join(dir, 'overview.ts'));
copyFileSync(join(here, '../org-overview/org-overview.scss'), join(dir, 'org-overview.scss'));

let applied = 0;
const patch = (file, from, to) => {
    const text = readFileSync(file, 'utf8');
    if (text.includes(to)) {
        return;
    }
    if (!text.includes(from)) {
        console.warn(`org-overview: ${file}: not patched, the code changed`);
        return;
    }
    writeFileSync(file, text.replace(from, to));
    applied++;
};

patch(
    routes,
    `import { IcUsers } from '@proton/icons/icons/IcUsers';\n`,
    `import { IcUsers } from '@proton/icons/icons/IcUsers';\nimport { IcHouse } from '@proton/icons/icons/IcHouse';\n`
);
patch(
    routes,
    `    const routes = {\n        users: {\n`,
    `    const routes = {
        overview: {
            id: 'overview',
            text: c('vd:OrgOverview').t\`Overview\`,
            to: '/organization-overview',
            icon: IcHouse,
            available: !!canManageOrganization && isOrgConfigured,
            subsections: [{ id: 'organization-overview' }],
        },
        users: {\n`
);
patch(
    router,
    `import SsoPage from '@proton/organization/sso/SsoPage';\n`,
    `import SsoPage from '@proton/organization/sso/SsoPage';\nimport OrgOverviewPage from './OrgOverviewPage';\n`
);
patch(router, `            users,\n            filter,\n`, `            users,\n            overview,\n            filter,\n`);
patch(
    router,
    `            {getIsSectionAvailable(domains) && (\n`,
    `            {getIsSectionAvailable(overview) && (
                <Route path={getSectionPath(path, overview)}>
                    <PrivateMainSettingsAreaBase title={overview.title || overview.text}>
                        <OrgOverviewPage app={app} />
                    </PrivateMainSettingsAreaBase>
                </Route>
            )}
            {getIsSectionAvailable(domains) && (\n`
);
console.log(`org-overview: page copied, ${applied} of 5 patches applied`);
