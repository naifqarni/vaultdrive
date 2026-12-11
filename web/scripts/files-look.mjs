#!/usr/bin/env node
// Lays out Drive's file pages the way Nextcloud Files is, for people moving from Nextcloud:
//
//   - Sidebar: the logo (a file-sharing mark) centred at the top, the search field under it, the
//     navigation ("All files" for My files), and at the bottom "Deleted files", the storage
//     meter ("1.4 GB of 5 GB used") and "Files settings". "New" moves next to the folder path.
//   - Top: an app bar with Files, Activity, Contacts, Photos and Shared, and search.
//   - File list: name with the extension dimmed, a share button on every row ("Shared" on shared
//     ones), the actions menu, size, then the date, relative when recent ("2 hours ago").
//   - Recent and Favorites under All files, "Add to favorites" in the item menu, and a star after
//     the name of a favorite. These read vaultdrive's /drive/v2/recent and /drive/v2/favorites
//     (internal/server/favorites.go); the names are decrypted in the browser as everywhere else.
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

// Sidebar: logo, search instead of New, Deleted files and Files settings at the bottom.
const sidebar = `${drive}/sections/sidebar/DriveSidebar.tsx`;
patch(
    sidebar,
    "import { useSidebarStore } from './hooks/useSidebar.store';",
    `import { useSidebarStore } from './hooks/useSidebar.store';
import { VdLogo } from '../../vaultdrive/VdLogo';
import { VdDeletedFiles, VdFilesSettings, VdSidebarSearch } from '../../vaultdrive/VdSidebarParts';`,
    'sidebar imports'
);
patch(
    sidebar,
    'const logo = <SidebarLogo collapsed={collapsed} to="/drive" app={APPS.PROTONDRIVE} />;',
    'const logo = <VdLogo collapsed={collapsed} />;',
    'logo'
);
patch(
    sidebar,
    `            primary={
                <ActionMenuButton className="hidden md:flex" collapsed={collapsed} disabled={isNewUploadDisabled} />
            }`,
    '            primary={<VdSidebarSearch collapsed={collapsed} />}',
    'search in place of New'
);
patch(
    sidebar,
    '            postFooter={showStorage ? <SidebarStorageUpsell storageRef={storageRef} app={APPS.PROTONDRIVE} /> : null}',
    `            preFooter={<VdDeletedFiles shareId={activeShareId} collapsed={collapsed} />}
            postFooter={
                <>
                    {showStorage ? <SidebarStorageUpsell storageRef={storageRef} app={APPS.PROTONDRIVE} /> : null}
                    <VdFilesSettings collapsed={collapsed} />
                </>
            }`,
    'sidebar bottom'
);

// Trash is "Deleted files" at the bottom; a collapsed sidebar has no bottom block, so it keeps
// the entry in the list.
patch(
    `${drive}/sections/sidebar/DriveSidebarList.tsx`,
    `            <DriveSidebarListItem to="/trash" icon={IcTrash} shareId={shareId} collapsed={isCollapsed}>
                <span className={clsx('text-ellipsis', isCollapsed && 'sr-only')} title={c('Link').t\`Trash\`}>{c('Link')
                    .t\`Trash\`}</span>
            </DriveSidebarListItem>`,
    `            {isCollapsed && (
                <DriveSidebarListItem to="/trash" icon={IcTrash} shareId={shareId} collapsed={isCollapsed}>
                    <span className="sr-only">{c('vd:Files').t\`Deleted files\`}</span>
                </DriveSidebarListItem>
            )}`,
    'trash entry'
);

// "My files" is "All files", as in Nextcloud, in the sidebar and the breadcrumbs.
patch(
    `${drive}/sections/sidebar/DriveSidebarFolders/DriveSidebarFoldersRoot.tsx`,
    "{c('Title').t`My files`}",
    "{c('vd:Files').t`All files`}",
    'All files in the sidebar'
);

patch(
    `${drive}/sections/folders/FolderViewBreadcrumbs/useFolderViewBreadcrumbs.ts`,
    "pathItems[0].name = c('Title').t`My files`;",
    "pathItems[0].name = c('vd:Files').t`All files`;",
    'All files in the breadcrumbs'
);

// Storage: "1.4 GB of 5 GB used".
patch(
    'packages/components/components/sidebar/Sidebar.tsx',
    '&nbsp;/&nbsp;<span className="max-space">{humanMaxSpace}</span>',
    `{' '}
            {c('vd:Files').t\`of\`} <span className="max-space">{humanMaxSpace}</span> {c('vd:Files').t\`used\`}`,
    'storage text'
);

// Header: the app bar on wide screens; phones keep Proton's search field.
const header = `${drive}/legacy/components/layout/header/DriveHeaderPrivate.tsx`;
patch(
    header,
    "import { DownloadAppButton } from './DownloadAppButton';",
    "import { DownloadAppButton } from './DownloadAppButton';\nimport { VdAppBar, VdChatLink } from '../../../../vaultdrive/VdAppBar';",
    'app bar import'
);
patch(
    header,
    'actionArea={<OptionalSearchField />}',
    "actionArea={viewportWidth['<=small'] ? <div className=\"vd-appbar flex flex-nowrap items-center w-full\"><div className=\"flex-1\"><OptionalSearchField /></div><VdChatLink /></div> : <VdAppBar />}",
    'app bar'
);

// "New" next to the folder path.
const browser = `${drive}/sections/folders/FolderView/FolderBrowser.tsx`;
patch(
    browser,
    "import { ToolbarRow } from '../../../statelessComponents/ToolbarRow/ToolbarRow';",
    "import { ToolbarRow } from '../../../statelessComponents/ToolbarRow/ToolbarRow';\nimport { VdNewButton } from '../../../vaultdrive/VdNewButton';",
    'New button import'
);
patch(
    browser,
    'titleArea={breadcrumbs}',
    'titleArea={<>{breadcrumbs}<VdNewButton disabled={!permissions.canEdit} /></>}',
    'New button',
    { all: true }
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

// Dates: relative when recent ("2 hours ago", "3 days ago"), else "November 3".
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
    '// Generic date presenter',
    `// vaultdrive: Nextcloud's dates. Within a month relative to now, older ones as a day and month.
const vdFriendlyDate = (date: Date) => {
    const locale = dateLocale.code || 'en-US';
    const seconds = (date.getTime() - Date.now()) / 1000;
    const abs = Math.abs(seconds);
    const relative = new Intl.RelativeTimeFormat(locale, { numeric: 'auto' });
    if (abs < 60) {
        return relative.format(0, 'second');
    }
    if (abs < 3600) {
        return relative.format(Math.round(seconds / 60), 'minute');
    }
    if (abs < 86400) {
        return relative.format(Math.round(seconds / 3600), 'hour');
    }
    if (abs < 7 * 86400) {
        return relative.format(Math.round(seconds / 86400), 'day');
    }
    if (abs < 30 * 86400) {
        return relative.format(Math.round(seconds / (7 * 86400)), 'week');
    }
    const sameYear = date.getFullYear() === new Date().getFullYear();
    return date.toLocaleDateString(locale, { month: 'long', day: 'numeric', ...(sameYear ? {} : { year: 'numeric' }) });
};

// Generic date presenter`,
    'relative date helper'
);

// Share button on every row the user may share, labelled "Shared" when it is.
patch(
    `${drive}/sections/folders/FolderDriveExplorerCells.tsx`,
    `    if (!isShared || !volumeId || !linkId || trashed || role !== MemberRole.Admin) {
        return null;
    }

    return <ShareOptionsCell nodeUid={uid} drive={getDrive()} />;`,
    `    if (!volumeId || !linkId || trashed || role !== MemberRole.Admin) {
        return null;
    }

    return <ShareOptionsCell nodeUid={uid} drive={getDrive()} isShared={!!isShared} />;`,
    'share button on every row'
);
const shareCell = `${drive}/sections/commonDriveExplorerCells/ShareOptionsCell.tsx`;
patch(
    shareCell,
    "import { IcUsers } from '@proton/icons/icons/IcUsers';",
    "import { IcUsers } from '@proton/icons/icons/IcUsers';\nimport { IcUserPlus } from '@proton/icons/icons/IcUserPlus';",
    'share icon import'
);
patch(
    shareCell,
    `    className?: string;
}

export function ShareOptionsCell({ nodeUid, drive, className }: ShareOptionsCellProps) {`,
    `    className?: string;
    /** vaultdrive: set on folder rows; false shows a "Share" button, true a "Shared" label. */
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
                    icon={isShared !== true}
                    shape="ghost"
                    size="small"
                    className={className ?? (isShared === undefined ? undefined : 'vd-share-button')}
                    onClick={() => showSharingModal({ nodeUid, drive })}
                >
                    {isShared === true && <span className="vd-shared-label">{c('Link').t\`Shared\`}</span>}
                    {isShared === false ? (
                        <IcUserPlus alt={c('Action').t\`Share\`} />
                    ) : (
                        <IcUsers alt={c('Action').t\`Manage share\`} />
                    )}
                </Button>
            </Tooltip>`,
    'share cell label'
);

// Recent and Favorites: two views (web/files-look/components/VdNodeList.tsx) over vaultdrive's
// GET /drive/v2/recent and /drive/v2/favorites, their sidebar entries under All files, "Add to
// favorites" in the item menu, and a star after the name of a favorite.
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
                <span className={clsx('text-ellipsis', isCollapsed && 'sr-only')} title={c('vd:Files').t\`Favorites\`}>
                    {c('vd:Files').t\`Favorites\`}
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
