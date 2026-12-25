#!/usr/bin/env node
// Lays out Drive's file pages in the FSS look (the v7 design, docs/files-look.md):
//
//   - One top bar across the page: the FSS Drive logo, a wide search field, settings, the app
//     switcher's slot (web/scripts/app-switcher.mjs fills it) and the account menu.
//   - Sidebar: "New" at the top, then My files, Recent, Starred, Shared, Shared with me; a divider;
//     Photos, Computers, Shared drives, Activity and Trash; the storage meter ("1.2 GB of 5 GB used")
//     at the bottom. Drive opens on My files.
//   - File list: Name (the extension dimmed, a star after a starred item), Sharing ("Only you",
//     "Link" or "Shared"), Modified (relative while recent: "2 hours ago", then "Dec 3"), Size,
//     and Share, Download and the item menu, shown when the row is hovered.
//   - Recent and Starred, with "Add to Starred" in the item menu. These read vaultdrive's
//     /drive/v2/recent and /drive/v2/favorites (internal/server/favorites.go); the names are
//     decrypted in the browser as everywhere else.
//
// The look is web/files-look/files-look.scss; the new pieces are the small components in
// web/files-look/components, copied to applications/drive/src/app/vaultdrive. The patches below
// only place those pieces and change a few labels: no encryption or data logic changes.
//
// Usage: node web/scripts/files-look.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: files-look.mjs <path-to-WebClients>');
    process.exit(2);
}
const app = join(root, 'applications/drive/src/app');
if (!existsSync(app)) {
    console.log('files-look: no Drive app in this checkout');
    process.exit(0);
}
const here = dirname(fileURLToPath(import.meta.url));
const look = join(here, '../files-look');

let applied = 0;
let skipped = 0;
const patch = (file, from, to, what, { all = false } = {}) => {
    const path = join(root, file);
    const text = readFileSync(path, 'utf8');
    if (text.includes(to)) {
        return; // already applied
    }
    if (!text.includes(from)) {
        console.warn(`files-look: ${file}: ${what} not patched, the code changed`);
        skipped++;
        return;
    }
    writeFileSync(path, all ? text.replaceAll(from, to) : text.replace(from, to));
    applied++;
};

// The stylesheet and the components.
copyFileSync(join(look, 'files-look.scss'), join(app, '_vaultdrive-files-look.scss'));
mkdirSync(join(app, 'vaultdrive'), { recursive: true });
for (const name of readdirSync(join(look, 'components'))) {
    copyFileSync(join(look, 'components', name), join(app, 'vaultdrive', name));
}

const drive = 'applications/drive/src/app';

patch(
    `${drive}/app.scss`,
    "@use './legacy/components/sections/sections';",
    "@use './legacy/components/sections/sections';\n@use './vaultdrive-files-look';",
    'stylesheet'
);

// Sidebar: the FSS logo; New stays at the top, as in Proton's Drive.
const sidebar = `${drive}/sections/sidebar/DriveSidebar.tsx`;
patch(
    sidebar,
    "import { useSidebarStore } from './hooks/useSidebar.store';",
    `import { useSidebarStore } from './hooks/useSidebar.store';
import { VdLogo } from '../../vaultdrive/VdLogo';`,
    'sidebar imports'
);
patch(
    sidebar,
    'const logo = <SidebarLogo collapsed={collapsed} to="/drive" app={APPS.PROTONDRIVE} />;',
    'const logo = <VdLogo collapsed={collapsed} />;',
    'logo'
);
// Storage: "1.2 GB of 5 GB used".
patch(
    'packages/components/components/sidebar/Sidebar.tsx',
    '&nbsp;/&nbsp;<span className="max-space">{humanMaxSpace}</span>',
    `{' '}
            {c('vd:Files').t\`of\`} <span className="max-space">{humanMaxSpace}</span> {c('vd:Files').t\`used\`}`,
    'storage text'
);

// Header: the search field, wide and centred on large screens (the stylesheet), then settings, the
// app switcher and the account menu.
const header = `${drive}/legacy/components/layout/header/DriveHeaderPrivate.tsx`;
patch(
    header,
    "import { DownloadAppButton } from './DownloadAppButton';",
    "import { DownloadAppButton } from './DownloadAppButton';\nimport { VdAppSwitcher } from '../../../../vaultdrive/VdAppSwitcher';",
    'app switcher import'
);
patch(
    header,
    'actionArea={<OptionalSearchField />}',
    'actionArea={<div className="vd-topbar-search flex-1 flex items-center"><OptionalSearchField /></div>}',
    'search'
);
// No "Get mobile and desktop apps": Proton's apps don't connect to this server.
patch(header, 'downloadAppButton={<DownloadAppButton />}', 'downloadAppButton={null}', 'no desktop app button');
patch(
    header,
    '                settingsButton={settingsButton}',
    `                settingsButton={
                    <>
                        {settingsButton}
                        <VdAppSwitcher />
                    </>
                }`,
    'app switcher slot'
);

// Names: the extension in a second span, so the stylesheet can dim it.
patch(
    `${drive}/sections/commonDriveExplorerCells/NameCell.tsx`,
    `                data-testid={'name-cell'}
                splitOnlyTooLong`,
    `                data-testid={'name-cell'}
                splitOnlyTooLong={!hasExtension}`,
    'name extension'
);

// Dates: relative when recent ("2 hours ago", "yesterday"), else "Dec 3" (components/vdDate.ts).
patch(
    `${drive}/sections/commonDriveExplorerCells/DateCell.tsx`,
    `            <TimeIntl
                options={{
                    year: 'numeric',
                    day: 'numeric',
                    month: 'short',
                    hour: 'numeric',
                    minute: 'numeric',
                }}
            >
                {dateToLegacyTimestamp(date)}
            </TimeIntl>`,
    '            {vdFriendlyDate(date)}',
    'relative dates'
);
patch(
    `${drive}/sections/commonDriveExplorerCells/DateCell.tsx`,
    "import { dateToLegacyTimestamp } from '../../utils/sdk/legacyTime';",
    "import { dateToLegacyTimestamp } from '../../utils/sdk/legacyTime';\nimport { vdFriendlyDate } from '../../vaultdrive/vdDate';",
    'relative date import'
);

// The file list's columns: Name, Sharing, Modified, Size, then Share, Download and the item menu,
// which the stylesheet shows when the row is hovered or selected (components/VdRowParts.tsx).
const folderCells = `${drive}/sections/folders/FolderDriveExplorerCells.tsx`;
patch(
    folderCells,
    "import { useFolderStore } from './useFolder.store';",
    "import { useFolderStore } from './useFolder.store';\nimport { VdRowDownload, VdSharingLabel } from '../../vaultdrive/VdRowParts';",
    'row parts import'
);
patch(
    folderCells,
    `    const { isShared, trashed, volumeId, linkId, role } = useFolderStore(
        useShallow((state) => {
            const item = state.items.get(uid);
            return {
                isShared: item?.isShared,
                trashed: item?.trashed ?? null,
                volumeId: item?.volumeId,
                linkId: item?.linkId,
                role: state?.role,
            };
        })
    );

    if (!isShared || !volumeId || !linkId || trashed || role !== MemberRole.Admin) {
        return null;
    }

    return <ShareOptionsCell nodeUid={uid} drive={getDrive()} />;`,
    `    const { isShared, trashed, volumeId, linkId, role, mimeType, isFile } = useFolderStore(
        useShallow((state) => {
            const item = state.items.get(uid);
            return {
                isShared: item?.isShared,
                trashed: item?.trashed ?? null,
                volumeId: item?.volumeId,
                linkId: item?.linkId,
                role: state?.role,
                mimeType: item?.mimeType,
                isFile: item?.isFile,
            };
        })
    );

    if (!volumeId || !linkId || trashed) {
        return null;
    }

    return (
        <span className="vd-row-actions flex flex-nowrap items-center">
            {role === MemberRole.Admin && <ShareOptionsCell nodeUid={uid} drive={getDrive()} isShared={!!isShared} />}
            {isFile && <VdRowDownload uid={uid} mimeType={mimeType} />}
        </span>
    );`,
    'row actions'
);
patch(
    folderCells,
    `    {
        ...defaultModifiedTimeCellConfig,
        disabled: !viewportWidth['>=large'],`,
    `    {
        id: 'vd-sharing',
        headerText: c('vd:Files').t\`Sharing\`,
        className: 'w-1/6 vd-sharing-column',
        testId: 'column-sharing',
        disabled: !viewportWidth['>=large'],
        render: (uid) => {
            const SharingCellComponent = () => {
                const { isShared, isSharedPublicly, trashed } = useFolderStore(
                    useShallow((state) => {
                        const item = state.items.get(uid);
                        return { isShared: item?.isShared, isSharedPublicly: item?.isSharedPublicly, trashed: item?.trashed };
                    })
                );
                if (trashed) {
                    return null;
                }
                return <VdSharingLabel isShared={isShared} isSharedPublicly={isSharedPublicly} />;
            };
            return <SharingCellComponent />;
        },
    },
    {
        ...defaultModifiedTimeCellConfig,
        disabled: !viewportWidth['>=large'],`,
    'sharing column'
);
patch(
    folderCells,
    `        ...defaultShareOptionsCellConfig,
        disabled: !viewportWidth['>=large'],`,
    `        ...defaultShareOptionsCellConfig,
        className: \`\${defaultShareOptionsCellConfig.className} vd-row-actions-column\`,
        disabled: !viewportWidth['>=large'],`,
    'row actions column'
);
patch(
    folderCells,
    "import { useShallow } from 'zustand/react/shallow';",
    "import { c } from 'ttag';\nimport { useShallow } from 'zustand/react/shallow';",
    'ttag import'
);
const shareCell = `${drive}/sections/commonDriveExplorerCells/ShareOptionsCell.tsx`;
patch(
    shareCell,
    "import { IcUsers } from '@proton/icons/icons/IcUsers';",
    "import { IcUsers } from '@proton/icons/icons/IcUsers';\nimport { IcUserPlus } from '@proton/icons/icons/IcUserPlus';",
    'share icon'
);
patch(
    shareCell,
    `    className?: string;
}

export function ShareOptionsCell({ nodeUid, drive, className }: ShareOptionsCellProps) {`,
    `    className?: string;
    /** vaultdrive: set on folder rows, where the button shows on hover: "Share", or "Manage share" once shared. */
    isShared?: boolean;
}

export function ShareOptionsCell({ nodeUid, drive, className, isShared }: ShareOptionsCellProps) {`,
    'share cell prop'
);
patch(
    shareCell,
    `            <Tooltip title={c('Action').t\`Manage share\`}>
                <Button
                    icon
                    shape="ghost"
                    size="small"
                    className={className}
                    onClick={() => showSharingModal({ nodeUid, drive })}
                >
                    <IcUsers alt={c('Action').t\`Manage share\`} />
                </Button>
            </Tooltip>`,
    `            <Tooltip title={isShared === false ? c('Action').t\`Share\` : c('Action').t\`Manage share\`}>
                <Button
                    icon
                    shape="ghost"
                    size="small"
                    className={className ?? (isShared === undefined ? undefined : 'vd-row-action')}
                    data-testid={isShared === undefined ? undefined : 'vd-row-share'}
                    onClick={() => showSharingModal({ nodeUid, drive })}
                >
                    {isShared === undefined ? (
                        <IcUsers alt={c('Action').t\`Manage share\`} />
                    ) : (
                        <IcUserPlus alt={isShared ? c('Action').t\`Manage share\` : c('Action').t\`Share\`} />
                    )}
                </Button>
            </Tooltip>`,
    'share cell button'
);

// Recent and Starred: two views (web/files-look/components/VdNodeList.tsx) over vaultdrive's
// GET /drive/v2/recent and /drive/v2/favorites, their sidebar entries under My files, "Add to
// Starred" in the item menu, and a star after the name of a starred item.
const main = `${drive}/containers/MainContainer.tsx`;
patch(
    main,
    "import TrashContainer from './TrashContainer';",
    "import TrashContainer from './TrashContainer';\nimport { VdFavoritesView, VdRecentView } from '../vaultdrive/VdNodeList';",
    'recent and favorites imports'
);
patch(
    main,
    '<Route path="trash/*" element={<TrashContainer />} />',
    '<Route path="trash/*" element={<TrashContainer />} />\n            <Route path="recent" element={<VdRecentView />} />\n            <Route path="favorites" element={<VdFavoritesView />} />',
    'recent and favorites routes'
);
const sidebarList = `${drive}/sections/sidebar/DriveSidebarList.tsx`;
patch(
    sidebarList,
    "import { IcTrash } from '@proton/icons/icons/IcTrash';",
    "import { IcTrash } from '@proton/icons/icons/IcTrash';\nimport { IcClock } from '@proton/icons/icons/IcClock';\nimport { IcStar } from '@proton/icons/icons/IcStar';",
    'recent and favorites icons'
);
patch(
    sidebarList,
    `            {devicesRoot && (
                <DevicesSidebar`,
    `            <DriveSidebarListItem to="/recent" icon={IcClock} collapsed={isCollapsed}>
                <span className={clsx('text-ellipsis', isCollapsed && 'sr-only')} title={c('vd:Files').t\`Recent\`}>
                    {c('vd:Files').t\`Recent\`}
                </span>
            </DriveSidebarListItem>

            <DriveSidebarListItem to="/favorites" icon={IcStar} collapsed={isCollapsed}>
                <span className={clsx('text-ellipsis', isCollapsed && 'sr-only')} title={c('vd:Files').t\`Starred\`}>
                    {c('vd:Files').t\`Starred\`}
                </span>
            </DriveSidebarListItem>

            {devicesRoot && (
                <DevicesSidebar`,
    'recent and favorites entries'
);
const itemMenu = `${drive}/sections/folders/menus/FolderItemContextMenu.tsx`;
patch(
    itemMenu,
    "import { TrashButton } from '../buttons/TrashButton';",
    "import { TrashButton } from '../buttons/TrashButton';\nimport { VdFavoriteButton } from '../../../vaultdrive/VdFavoriteParts';",
    'favorite menu import'
);
patch(
    itemMenu,
    '<DetailsButton type="context" selectedItems={selectedItems} onClick={showDetailsModal} close={close} />',
    '<DetailsButton type="context" selectedItems={selectedItems} onClick={showDetailsModal} close={close} />\n            <VdFavoriteButton selectedItems={selectedItems} close={close} />',
    'favorite menu entry'
);
const nameCell = `${drive}/sections/commonDriveExplorerCells/NameCell.tsx`;
patch(
    nameCell,
    "import { rtlSanitize } from '@proton/shared/lib/helpers/string';",
    "import { rtlSanitize } from '@proton/shared/lib/helpers/string';\n\nimport { VdFavoriteStar } from '../../vaultdrive/VdFavoriteParts';",
    'favorite star import'
);
patch(
    nameCell,
    `export const NameCell = ({
    name,`,
    `export const NameCell = ({
    uid,
    name,`,
    'favorite star uid'
);
patch(
    nameCell,
    `                splitOnlyTooLong={!hasExtension}
            />
        </span>`,
    `                splitOnlyTooLong={!hasExtension}
            />
            {!isInvitation && <VdFavoriteStar uid={uid} />}
        </span>`,
    'favorite star'
);

// The sidebar's order: the places for files first (My files, Recent, Starred, Shared, Shared
// with me), a divider, then the rest (Photos, Computers, Shared drives, Activity, Trash). Recent
// and Starred are added above; Activity and Shared drives by activity.mjs and shared-drives.mjs,
// which run before this script.
{
    const path = join(root, sidebarList);
    let text = readFileSync(path, 'utf8');
    const cut = (from, to) => {
        const i = text.indexOf(from);
        const j = i < 0 ? -1 : text.indexOf(to, i);
        if (i < 0 || j < 0) {
            return null;
        }
        const block = text.slice(i, j);
        text = text.slice(0, i) + text.slice(j);
        return block;
    };
    if (text.includes('vd-nav-sep')) {
        // already applied
    } else {
        const devicesAndPhotos = cut('            {devicesRoot && (\n                <DevicesSidebar', '            <DriveSidebarListItem to="/shared-urls"');
        const trash = cut('            <DriveSidebarListItem to="/trash"', '            <DriveSidebarListItem to="/activity"');
        const activityAndDrives = cut('            <DriveSidebarListItem to="/activity"', '            <EasySwitchSidebarSection');
        const anchor = '            {showSharedWithMeSection && <DriveSidebarSharedWithMe shareId={shareId} collapsed={isCollapsed} />}\n';
        if (!devicesAndPhotos || !trash || !activityAndDrives || !text.includes(anchor)) {
            console.warn(`files-look: ${sidebarList}: sidebar order not patched, the code changed`);
            skipped++;
        } else {
            // Photos before Computers.
            const photosAt = devicesAndPhotos.indexOf('            <DriveSidebarListItem to="/photos"');
            const devices = devicesAndPhotos.slice(0, photosAt);
            const photos = devicesAndPhotos.slice(photosAt);
            // Shared drives before Activity: the places for files first, then the log.
            const drivesAt = activityAndDrives.indexOf('            <DriveSidebarListItem to="/shared-drives"');
            const activity = drivesAt < 0 ? activityAndDrives : activityAndDrives.slice(0, drivesAt);
            const drives = drivesAt < 0 ? '' : activityAndDrives.slice(drivesAt);
            text = text.replace(
                anchor,
                anchor +
                    '\n            <li className="vd-nav-sep" aria-hidden="true" />\n\n' +
                    photos +
                    devices +
                    drives +
                    activity +
                    trash
            );
            writeFileSync(path, text);
            applied++;
        }
    }
}

// Drive opens on My files: the root, with or without an account prefix ("/u/0/"), goes there.
// Proton's catch-all route does not match an empty path under "/u/:clientId", so an index route
// does it.
patch(
    main,
    `            <Route
                path="*"
                element={
                    <Navigate to={\`\${defaultShareRoot?.shareId}/folder/\${defaultShareRoot?.linkId}\`} replace={true} />`,
    `            <Route
                index
                element={
                    <Navigate to={\`\${defaultShareRoot?.shareId}/folder/\${defaultShareRoot?.linkId}\`} replace={true} />
                }
            />
            <Route
                path="*"
                element={
                    <Navigate to={\`\${defaultShareRoot?.shareId}/folder/\${defaultShareRoot?.linkId}\`} replace={true} />`,
    'My files at the root'
);

// Only the office suite makes new documents: Proton's "New document" and "New spreadsheet" are
// hidden in the New menu, the toolbar and the folder's menu (components/vdProtonDocs.ts).
for (const [file, from] of [
    ['sections/sidebar/ActionMenu/ActionMenuButtons/CreateDocumentButton.tsx', 'export const CreateDocumentButton = ({ onClick }: Props) => {'],
    ['sections/sidebar/ActionMenu/ActionMenuButtons/CreateSheetButton.tsx', 'export const CreateSheetButton = ({ onClick }: Props) => {'],
    ['sections/folders/buttons/CreateNewDocumentButton.tsx', 'export const CreateNewDocumentButton = ({ type, close, onClick }: ActionButtonProps) => {'],
    ['sections/folders/buttons/CreateNewSheetButton.tsx', 'export const CreateNewSheetButton = ({ type, close, onClick }: ActionButtonProps) => {'],
]) {
    const depth = file.split('/').length - 1;
    const path = `${drive}/${file}`;
    patch(path, "import { c } from 'ttag';", `import { c } from 'ttag';\n\nimport { vdProtonDocsCreation } from '${'../'.repeat(depth)}vaultdrive/vdProtonDocs';`, 'Proton docs flag import');
    patch(path, from, `${from}\n    if (!vdProtonDocsCreation()) {\n        return null;\n    }`, 'Proton docs creation hidden');
}

console.log(`files-look: ${applied} patches applied${skipped ? `, ${skipped} skipped` : ''}`);
