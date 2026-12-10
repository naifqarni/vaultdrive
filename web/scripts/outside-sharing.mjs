#!/usr/bin/env node
// Adds an "Outside sharing" page to the Account app's Organization settings: the sharing
// policy for people outside the organization, linked organizations and guest accounts
// (web/outside-sharing/OutsideSharingPage.tsx; internal/server/org_links.go, guests.go).
//
// Three changes: the page is copied into packages/organization/outside-sharing, its sidebar
// entry is added to organization/routes.ts (anchored on the Service accounts entry, which
// follows it), and its Route to OrganizationSettingsRouter.tsx. Shown to administrators of an
// organization that has its key.
//
// Usage: node web/scripts/outside-sharing.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: outside-sharing.mjs <path-to-WebClients>');
    process.exit(2);
}
const dir = join(root, 'packages/settings/src/containers/organization');
const routes = join(dir, 'routes.ts');
const router = join(dir, 'OrganizationSettingsRouter.tsx');
if (!existsSync(routes) || !existsSync(router)) {
    console.warn('outside-sharing: not patched, the organization settings moved');
    process.exit(0);
}
const here = dirname(fileURLToPath(import.meta.url));
const pageDir = join(root, 'packages/organization/outside-sharing');
mkdirSync(pageDir, { recursive: true });
copyFileSync(join(here, '../outside-sharing/OutsideSharingPage.tsx'), join(pageDir, 'OutsideSharingPage.tsx'));

let applied = 0;
const patch = (file, from, to) => {
    const text = readFileSync(file, 'utf8');
    if (text.includes(to)) {
        return;
    }
    if (!text.includes(from)) {
        console.warn(`outside-sharing: ${file}: not patched, the code changed`);
        return;
    }
    writeFileSync(file, text.replace(from, to));
    applied++;
};

patch(
    routes,
    `        serviceAccounts: {\n`,
    `        outsideSharing: {
            id: 'outside-sharing',
            text: c('vd:OutsideSharing').t\`Outside sharing\`,
            to: '/outside-sharing',
            icon: IcEarth,
            available: !!canManageOrganization && hasOrganizationKey,
            subsections: [{ id: 'outside-sharing' }],
        },
        serviceAccounts: {\n`
);
patch(
    router,
    `import SsoPage from '@proton/organization/sso/SsoPage';\n`,
    `import SsoPage from '@proton/organization/sso/SsoPage';\nimport OutsideSharingPage from '@proton/organization/outside-sharing/OutsideSharingPage';\n`
);
patch(router, `            serviceAccounts,\n            sharedServers,\n`, `            serviceAccounts,\n            outsideSharing,\n            sharedServers,\n`);
patch(
    router,
    `            {getIsSectionAvailable(serviceAccounts) && (\n`,
    `            {getIsSectionAvailable(outsideSharing) && (
                <Route path={getSectionPath(path, outsideSharing)}>
                    <PrivateMainSettingsAreaBase title={outsideSharing.title || outsideSharing.text}>
                        <OutsideSharingPage app={app} />
                    </PrivateMainSettingsAreaBase>
                </Route>
            )}
            {getIsSectionAvailable(serviceAccounts) && (\n`
);
console.log(`outside-sharing: page copied, ${applied} of 4 patches applied`);
