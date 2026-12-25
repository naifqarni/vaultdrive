#!/usr/bin/env node
// The organization's administrator finishes its setup first (web/org-setup): in the Account
// app, an administrator of an organization that has no key yet gets a prompt that cannot be put
// off, and goes through the password and Proton's SetupOrganizationModal, which makes the key
// in the browser (VdOrgSetupGate.tsx). Drive sends that administrator there instead of opening
// as if all were ready (VdOrgSetupNotice.tsx). The organization's name, which the operator set
// when creating it, is filled in already.
//
// Usage: node web/scripts/org-setup.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: org-setup.mjs <path-to-WebClients>');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));
const src = join(here, '../org-setup');

let applied = 0;
let skipped = 0;
const patch = (file, from, to, what) => {
    const path = join(root, file);
    if (!existsSync(path)) {
        console.warn(`org-setup: ${file} is not in this checkout, ${what} not patched`);
        skipped++;
        return;
    }
    const text = readFileSync(path, 'utf8');
    if (text.includes(to)) {
        return;
    }
    if (!text.includes(from)) {
        console.warn(`org-setup: ${file}: ${what} not patched, the code changed`);
        skipped++;
        return;
    }
    writeFileSync(path, text.replace(from, () => to));
    applied++;
};
const exportFrom = (pkgFile, entries) => {
    const path = join(root, pkgFile);
    const pkg = JSON.parse(readFileSync(path, 'utf8'));
    if (pkg.exports && typeof pkg.exports === 'object') {
        Object.assign(pkg.exports, entries);
        writeFileSync(path, JSON.stringify(pkg, null, 4) + '\n');
    }
};

// The Account app: the prompt, next to SetupOrganizationModal in @proton/organization.
const org = join(root, 'packages/organization');
if (existsSync(join(org, 'SetupOrganizationModal.tsx'))) {
    copyFileSync(join(src, 'VdOrgSetupGate.tsx'), join(org, 'VdOrgSetupGate.tsx'));
    copyFileSync(join(src, 'vdOrgSetup.ts'), join(org, 'vdOrgSetup.ts'));
    copyFileSync(join(src, 'VdOrgSetupSteps.tsx'), join(org, 'VdOrgSetupSteps.tsx'));
    copyFileSync(join(src, 'vd-org-setup.scss'), join(org, 'vd-org-setup.scss'));
    exportFrom('packages/organization/package.json', { './VdOrgSetupGate': './VdOrgSetupGate.tsx' });
    patch(
        'applications/account/src/app/private-app/MainContainer.tsx',
        "import SSODomainUnverifiedBanner from '@proton/organization/sso/SSODomainUnverifiedBanner';",
        "import SSODomainUnverifiedBanner from '@proton/organization/sso/SSODomainUnverifiedBanner';\nimport VdOrgSetupGate from '@proton/organization/VdOrgSetupGate';",
        'gate import'
    );
    patch(
        'applications/account/src/app/private-app/MainContainer.tsx',
        '                <AccountStartupModals />\n',
        '                <AccountStartupModals />\n                <VdOrgSetupGate app={app} />\n',
        'gate'
    );
    // The name is the one the operator gave the organization: filled in, so the first step is
    // a check rather than a question.
    patch(
        'packages/organization/SetupOrganizationModal.tsx',
        "    const [model, setModel] = useState({\n        name: '',",
        "    const [model, setModel] = useState({\n        name: organization?.Name || '',",
        'name filled in'
    );
} else {
    console.warn('org-setup: SetupOrganizationModal moved, the Account app prompt not added');
    skipped++;
}

// Drive: the notice, in @proton/components.
const comp = join(root, 'packages/components/containers/vdOrgSetup');
mkdirSync(comp, { recursive: true });
copyFileSync(join(src, 'VdOrgSetupNotice.tsx'), join(comp, 'VdOrgSetupNotice.tsx'));
copyFileSync(join(src, 'vdOrgSetup.ts'), join(comp, 'vdOrgSetup.ts'));
copyFileSync(join(src, 'VdOrgSetupSteps.tsx'), join(comp, 'VdOrgSetupSteps.tsx'));
copyFileSync(join(src, 'vd-org-setup.scss'), join(comp, 'vd-org-setup.scss'));
exportFrom('packages/components/package.json', {
    './containers/vdOrgSetup/VdOrgSetupNotice': './containers/vdOrgSetup/VdOrgSetupNotice.tsx',
});
patch(
    'applications/drive/src/app/containers/MainContainer.tsx',
    "import TrashContainer from './TrashContainer';",
    "import TrashContainer from './TrashContainer';\nimport VdOrgSetupNotice from '@proton/components/containers/vdOrgSetup/VdOrgSetupNotice';",
    'notice import'
);
patch(
    'applications/drive/src/app/containers/MainContainer.tsx',
    '            <ModalsChildren />\n            <FloatingElements>',
    '            <ModalsChildren />\n            <VdOrgSetupNotice />\n            <FloatingElements>',
    'notice'
);

console.log(`org-setup: ${applied} patches applied${skipped ? `, ${skipped} skipped` : ''}`);
