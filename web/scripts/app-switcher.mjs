#!/usr/bin/env node
// Drive, Docs, Chat, Calendar and Contacts are separate apps on one account, reached from the
// app switcher in the top bar of each (the way Google Workspace and Proton do it), not tabs
// inside Drive. All of them are still served by the one vaultdrive server.
//
//   - The switcher (web/apps/VdAppSwitcher.tsx, with the app icons in VdAppIcon.tsx) replaces
//     Proton's own app switcher, so Calendar, Docs and the account settings show it where Proton
//     shows theirs. Drive shows it in its top bar (web/files-look); Drive's sidebar no longer has one.
//   - Contacts: an app page of its own, /people in the Drive app (web/apps/VdContactsApp.tsx), with
//     no Drive around it. Drive's Contacts side panel goes.
//   - Calendar: the page that showed Calendar in a frame inside Drive (/cal) is gone; /cal, kept
//     for old links and bookmarks, goes on to calendar.<domain>.
//   - Docs: "New document" makes a Proton document in Drive's current folder and opens it in Docs,
//     in a new tab (Proton's own flow). The office suite keeps "New spreadsheet" and
//     "New presentation", and still opens .docx files; its "New document" goes so the menu has one.
//
// Run after files-look.mjs, chat.mjs and office.mjs (it uses and adjusts their files). Every app
// that has Proton's switcher gets this one, so the script patches the shared packages and, when
// present, the Drive app.
//
// Usage: node web/scripts/app-switcher.mjs <path-to-WebClients> [--packages-only]
//
// --packages-only leaves applications/drive alone, for the Docs checkout (a different commit,
// whose Drive app is not built).
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
const packagesOnly = process.argv.includes('--packages-only');
if (!root || !existsSync(join(root, 'packages/components'))) {
    console.error('usage: app-switcher.mjs <path-to-WebClients>');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));
const web = join(here, '..');

let applied = 0;
let skipped = 0;
const patch = (file, from, to, what) => {
    const path = join(root, file);
    if (!existsSync(path)) {
        return;
    }
    const text = readFileSync(path, 'utf8');
    if (text.includes(to)) {
        return; // already applied
    }
    if (!text.includes(from)) {
        console.warn(`app-switcher: ${file}: ${what} not patched, the code changed`);
        skipped++;
        return;
    }
    writeFileSync(path, text.replace(from, to));
    applied++;
};

// The switcher, in the shared components so that every app has the same one. The chat address
// helpers are the ones Drive's chat connector uses (web/chat), so chat is found the same way.
const pkg = join(root, 'packages/components/containers/app/vaultdrive');
mkdirSync(pkg, { recursive: true });
for (const name of ['VdAppSwitcher.tsx', 'VdAppSwitcher.scss', 'VdAppIcon.tsx']) {
    copyFileSync(join(web, 'apps', name), join(pkg, name));
}
for (const name of ['chatOrigin.ts', 'chatLink.ts']) {
    copyFileSync(join(web, 'chat', name), join(pkg, name));
}

// The package lists the files other packages and apps may import; Drive imports these two.
patch(
    'packages/components/package.json',
    '        "./containers/app/AppsDropdown": "./containers/app/AppsDropdown.tsx",\n',
    '        "./containers/app/AppsDropdown": "./containers/app/AppsDropdown.tsx",\n        "./containers/app/vaultdrive/VdAppIcon": "./containers/app/vaultdrive/VdAppIcon.tsx",\n        "./containers/app/vaultdrive/VdAppSwitcher": "./containers/app/vaultdrive/VdAppSwitcher.tsx",\n',
    'package exports'
)

// Proton's switcher (Calendar's and the account settings' sidebars, Docs' header and home) is ours.
const appsDropdown = 'packages/components/containers/app/AppsDropdown.tsx';
patch(
    appsDropdown,
    "import ProductLink from './ProductLink';",
    "import ProductLink from './ProductLink';\nimport { VdAppSwitcher } from './vaultdrive/VdAppSwitcher';",
    'switcher import'
);
patch(
    appsDropdown,
    `        // The desktop Mail app (Mail, Calendar, Account) has its own app switcher
        if (isElectronMail) {`,
    `        // vaultdrive: one switcher for every app (web/apps/VdAppSwitcher.tsx).
        if (!isElectronMail) {
            return <VdAppSwitcher />;
        }
        // The desktop Mail app (Mail, Calendar, Account) has its own app switcher
        if (isElectronMail) {`,
    'switcher'
);

const drive = 'applications/drive/src/app';
if (!packagesOnly && existsSync(join(root, drive))) {
    mkdirSync(join(root, drive, 'vaultdrive'), { recursive: true });
    copyFileSync(join(web, 'apps/VdContactsApp.tsx'), join(root, drive, 'vaultdrive/VdContactsApp.tsx'));
    // Drive's top bar imports the switcher from here (web/files-look); this replaces its stand-in.
    writeFileSync(
        join(root, drive, 'vaultdrive/VdAppSwitcher.tsx'),
        "// vaultdrive: the app switcher, shared by every app (web/scripts/app-switcher.mjs).\nexport { VdAppSwitcher, VdAppSwitcher as default } from '@proton/components/containers/app/vaultdrive/VdAppSwitcher';\n"
    );

    // Until Drive's top bar has the switcher, the Nextcloud-style app bar gets it at its end, in
    // place of the Contacts panel button. (Skipped quietly once that app bar is gone.)
    const appBar = `${drive}/vaultdrive/VdAppBar.tsx`;
    if (existsSync(join(root, appBar))) {
        patch(appBar, "import clsx from '@proton/utils/clsx';", "import clsx from '@proton/utils/clsx';\nimport { VdAppSwitcher } from './VdAppSwitcher';", 'app bar switcher import');
        patch(appBar, '            <span className="flex-1" />', '            <span className="flex-1" />\n            <VdAppSwitcher />', 'app bar switcher');
        // Its Contacts button opens the Contacts app (the side panel is gone).
        patch(
            appBar,
            'onClick={() => toggleDrawerApp({ app: DRAWER_NATIVE_APPS.CONTACTS })()}',
            "onClick={() => window.location.assign(getAppHref(VD_CONTACTS_PATH, APPS.PROTONDRIVE, getLocalID?.()))}",
            'app bar Contacts'
        );
        patch(
            appBar,
            '    const { toggleDrawerApp } = useDrawer();',
            '    const { getLocalID } = useAuthentication();',
            'app bar Contacts hook'
        );
        patch(
            appBar,
            "import { VdAppSwitcher } from './VdAppSwitcher';",
            "import { VdAppSwitcher } from './VdAppSwitcher';\nimport { VD_CONTACTS_PATH } from '@proton/components/containers/app/vaultdrive/VdAppSwitcher';\nimport useAuthentication from '@proton/components/hooks/useAuthentication';\nimport { getAppHref } from '@proton/shared/lib/apps/helper';\nimport { APPS } from '@proton/shared/lib/constants';",
            'app bar Contacts imports'
        );
    }

    // The top bar has the switcher; the sidebar's own (Proton's place for it) goes.
    patch(
        `${drive}/sections/sidebar/DriveSidebar.tsx`,
        'appsDropdown={<AppsDropdown app={APPS.PROTONDRIVE} />}',
        'appsDropdown={null}',
        "sidebar's switcher"
    );

    // Contacts is its own app now: no Contacts side panel in Drive.
    patch(
        `${drive}/legacy/components/layout/DriveWindow.tsx`,
        `        permissions.contacts && (
            <ContactDrawerAppButton`,
        `        false && (
            <ContactDrawerAppButton`,
        'no Contacts side panel'
    );

    // Contacts at /people, a page of its own: outside Drive's window (sidebar, top bar, panels).
    const main = `${drive}/containers/MainContainer.tsx`;
    patch(
        main,
        "import TrashContainer from './TrashContainer';",
        `import TrashContainer from './TrashContainer';
import { VdContactsApp } from '../vaultdrive/VdContactsApp';
import { getAppHref } from '@proton/shared/lib/apps/helper';
import { APPS } from '@proton/shared/lib/constants';
import { useAvailableApps } from '@proton/account/availableApps/hooks';
import useAuthentication from '@proton/components/hooks/useAuthentication';

// vaultdrive: Calendar was a page inside Drive (/cal); old links go on to the Calendar app, as
// the same signed-in account, when the server has it (GET /core/v4/users/apps), else to My files.
const VdCalendarMoved = () => {
    const served = useAvailableApps();
    const { getLocalID } = useAuthentication();
    const hasCalendar = served.includes(APPS.PROTONCALENDAR);
    useEffect(() => {
        if (hasCalendar) {
            window.location.replace(getAppHref('/', APPS.PROTONCALENDAR, getLocalID?.()));
        }
    }, [hasCalendar]);
    return hasCalendar ? null : <Navigate to="/" replace={true} />;
};`,
        'contacts and calendar imports'
    );
    patch(
        main,
        `            <DriveWindow>
                <Routes>
                    <Route path="/u/:clientId">{routes}</Route>
                    {routes}
                </Routes>
            </DriveWindow>`,
        `            <Routes>
                <Route path="people/*" element={<VdContactsApp />} />
                <Route path="u/:clientId/people/*" element={<VdContactsApp />} />
                <Route path="cal/*" element={<VdCalendarMoved />} />
                <Route path="u/:clientId/cal/*" element={<VdCalendarMoved />} />
                <Route
                    path="*"
                    element={
                        <DriveWindow>
                            <Routes>
                                <Route path="/u/:clientId">{routes}</Route>
                                {routes}
                            </Routes>
                        </DriveWindow>
                    }
                />
            </Routes>`,
        'contacts page and old calendar links'
    );

    // "New document" makes a Proton document and opens Docs in a new tab, which the entry says
    // with the usual "opens elsewhere" arrow. files-look.mjs hid it behind a test flag; spreadsheets
    // (Proton Sheets) stay hidden.
    const unhide = '\n    if (!vdProtonDocsCreation()) {\n        return null;\n    }';
    for (const file of [
        `${drive}/sections/sidebar/ActionMenu/ActionMenuButtons/CreateDocumentButton.tsx`,
        `${drive}/sections/folders/buttons/CreateNewDocumentButton.tsx`,
    ]) {
        patch(file, unhide, '\n    // vaultdrive: "New document" opens Docs (web/scripts/app-switcher.mjs).', 'New document shown');
    }
    const createDoc = `${drive}/sections/sidebar/ActionMenu/ActionMenuButtons/CreateDocumentButton.tsx`;
    patch(
        createDoc,
        "import { MimeProtonDoc } from '@proton/file-icons/icons/MimeProtonDoc';",
        "import { MimeProtonDoc } from '@proton/file-icons/icons/MimeProtonDoc';\nimport { IcArrowOutSquare } from '@proton/icons/icons/IcArrowOutSquare';",
        'new-tab arrow import'
    );
    patch(
        createDoc,
        `                }</span>
            </span>
        </DropdownMenuButton>`,
        `                }</span>
            </span>
            <IcArrowOutSquare className="color-hint shrink-0" alt={c('vd:Apps').t\`Opens in Docs, in a new tab\`} />
        </DropdownMenuButton>`,
        'new-tab arrow'
    );

    // One "New document" in the menus: the office suite's (an empty .docx) goes.
    patch(
        `${drive}/containers/OfficeNewButtons.tsx`,
        "    { kind: 'document', Icon: MimeDoc },\n",
        "    // vaultdrive: no office \"New document\"; it opens Docs (web/scripts/app-switcher.mjs).\n",
        "office's New document"
    );
}

console.log(`app-switcher: ${applied} patches applied${skipped ? `, ${skipped} skipped` : ''}`);
