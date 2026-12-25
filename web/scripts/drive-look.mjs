#!/usr/bin/env node
// Ledger's Drive pages, past the theme (spec: the design review's FINAL.md; web/drive-look):
//
//   - File-type icons (decision 17): Proton's coloured squares become the FSS sheet with a fold in
//     the family colour and a band with the extension (web/drive-look/VdFileIcon.tsx), wherever
//     Drive draws a file icon (getFileIcon and the Mime* components). Folders in the warm grey.
//   - File names (decision 16): the base and the extension in two isolates, so an Arabic name keeps
//     ".xlsx" at its reading end (web/drive-look/VdFileName.tsx), in the lists and the details.
//   - Empty states: the FSS sheet, one true sentence, at most one or two buttons, no illustrations
//     (Proton's DriveEmptyView is redrawn; the texts of each view are FSS's). The Computers page
//     no longer offers Proton's desktop apps, which don't connect to this server.
//   - Share dialog (decisions 2, 7, 12): one sheet instead of two floating cards; the link rung reads
//     "Anyone with the link", tagged Public when on; roles in sentence case; the footer says what is
//     true for this item: the key in the link (no custom password), the link plus its password, or
//     that people open it with their own keys.
//   - Uploads say "Encrypting on this device, then uploading" (the SDK encrypts each block in the
//     browser before it sends it: @protontech/drive-sdk internal/upload/streamUploader.js).
//   - Public link pages (signed out): the host chip beside the name, and a facts line: decrypted in
//     the browser, the part after # never reaches the host (browsers never send a URL's fragment;
//     a custom password is checked by SRP, internal/server/public.go). Proton's sign-up and "save for
//     later" are the cleanup's (minimal.mjs); this only styles what remains.
//   - Error page of a public link (decision 15): what happened, what to do, then Code / Time /
//     Server with "Copy for support".
//   - Times in 24 hours (decision 20) wherever Proton's TimeIntl prints one (file details).
//   - Every Drive page's title in the page size, "My Links" reads "Shared" like its sidebar entry.
//
// No encryption, key, API or data logic changes. Runs after files-look.mjs, phone-layout.mjs and
// ledger.mjs, whose look it builds on.
//
// Usage: node web/scripts/drive-look.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: drive-look.mjs <path-to-WebClients>');
    process.exit(2);
}
const drive = 'applications/drive/src/app';
if (!existsSync(join(root, drive))) {
    console.log('drive-look: no Drive app in this checkout');
    process.exit(0);
}
const here = dirname(fileURLToPath(import.meta.url));
const look = join(here, '../drive-look');

let applied = 0;
let skipped = 0;
const patch = (file, from, to, what, { all = false } = {}) => {
    const path = join(root, file);
    if (!existsSync(path)) {
        console.warn(`drive-look: ${file}: ${what} not patched, the file is gone`);
        skipped++;
        return;
    }
    const text = readFileSync(path, 'utf8');
    if (text.includes(to)) {
        return; // already applied
    }
    if (!text.includes(from)) {
        console.warn(`drive-look: ${file}: ${what} not patched, the code changed`);
        skipped++;
        return;
    }
    writeFileSync(path, all ? text.replaceAll(from, to) : text.replace(from, to));
    applied++;
};

// ---- The pieces ------------------------------------------------------------------------------
mkdirSync(join(root, drive, 'vaultdrive'), { recursive: true });
for (const name of ['VdFileName.tsx', 'VdDriveLook.tsx']) {
    copyFileSync(join(look, name), join(root, drive, 'vaultdrive', name));
}
copyFileSync(join(look, 'drive-look.scss'), join(root, drive, '_vaultdrive-drive-look.scss'));
patch(
    `${drive}/app.scss`,
    "@use '~@proton/styles/scss/ledger';",
    "@use '~@proton/styles/scss/ledger';\n@use './vaultdrive-drive-look';",
    'stylesheet'
);

// ---- File-type icons -------------------------------------------------------------------------
const icons = 'packages/file-icons';
copyFileSync(join(look, 'VdFileIcon.tsx'), join(root, icons, 'VdFileIcon.tsx'));
patch(
    `${icons}/getFileIcon.ts`,
    "import type { MimeIconComponent } from './component';",
    "import type { MimeIconComponent } from './component';\nimport { getVdFileIcon } from './VdFileIcon';",
    'FSS icons import'
);
patch(
    `${icons}/getFileIcon.ts`,
    '/** The inline `Mime*` component for a mime type. Callers in a flex row usually want to pass `shrink-0`. */\nexport const getFileIcon = (mimeType: string): MimeIconComponent => {',
    `/** vaultdrive: the FSS file icon for a mime type (VdFileIcon.tsx), in place of Proton's. */
export const getFileIcon = (mimeType: string): MimeIconComponent => getVdFileIcon(mimeType);

/** The inline \`Mime*\` component for a mime type. Callers in a flex row usually want to pass \`shrink-0\`. */
export const getProtonFileIcon = (mimeType: string): MimeIconComponent => {`,
    'FSS icons'
);
// The Mime* components Drive imports directly (the New menu, the folder tree, albums).
const mimeIcons = {
    MimeFolder: 'Folder',
    MimeAlbum: 'Album',
    MimeDoc: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
    MimeXls: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
    MimePpt: 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
    MimePdf: 'application/pdf',
    MimeZip: 'application/zip',
    MimeImage: 'image/x-image',
    MimeVideo: 'video/x-video',
    MimeSound: 'audio/x-audio',
    MimeText: 'text/plain',
    MimeUnknown: 'application/octet-stream',
};
for (const [name, mime] of Object.entries(mimeIcons)) {
    const file = join(root, icons, 'icons', `${name}.tsx`);
    if (!existsSync(file)) {
        console.warn(`drive-look: ${icons}/icons/${name}.tsx: not replaced, the file is gone`);
        skipped++;
        continue;
    }
    const text = `/*\n * vaultdrive: the FSS icon (web/drive-look/VdFileIcon.tsx, copied by web/scripts/drive-look.mjs).\n */\nimport { getVdFileIcon } from '../VdFileIcon';\n\nexport const ${name} = getVdFileIcon('${mime}');\n`;
    if (readFileSync(file, 'utf8') !== text) {
        writeFileSync(file, text);
        applied++;
    }
}

// ---- File names --------------------------------------------------------------------------------
const nameCell = `${drive}/sections/commonDriveExplorerCells/NameCell.tsx`;
patch(
    nameCell,
    "import { VdFavoriteStar } from '../../vaultdrive/VdFavoriteParts';",
    "import { VdFavoriteStar } from '../../vaultdrive/VdFavoriteParts';\nimport { VdFileName } from '../../vaultdrive/VdFileName';",
    'file name import'
);
patch(
    nameCell,
    `            <MiddleEllipsis
                charsToDisplayEnd={charsToDisplayEnd}
                text={sanitized}
                displayTitle={false}
                displayTooltip
                data-testid={'name-cell'}
                splitOnlyTooLong={!hasExtension}
            />`,
    `            <VdFileName
                name={sanitized}
                extension={hasExtension && charsToDisplayEnd ? \`.\${extension}\` : ''}
                data-testid={'name-cell'}
            />`,
    'file name isolates'
);
patch(
    nameCell,
    "import MiddleEllipsis from '@proton/components/components/ellipsis/MiddleEllipsis';\n",
    '',
    'MiddleEllipsis import'
);
const legacyName = `${drive}/legacy/components/FileName.tsx`;
patch(
    legacyName,
    "import MiddleEllipsis from '@proton/components/components/ellipsis/MiddleEllipsis';",
    "import { VdFileName } from '../../vaultdrive/VdFileName';",
    'details file name import'
);
patch(
    legacyName,
    `        <MiddleEllipsis
            charsToDisplayEnd={charsToDisplayEnd}
            className={className}
            text={sanitized}
            displayTitle={false}
            displayTooltip
            data-testid={testId}
            splitOnlyTooLong
            style={style}
        />`,
    `        <VdFileName
            name={sanitized}
            extension={hasExtension && charsToDisplayEnd ? \`.\${extension}\` : ''}
            className={className}
            data-testid={testId}
            style={style}
        />`,
    'details file name isolates'
);

// ---- Empty states ------------------------------------------------------------------------------
const emptyView = `${drive}/legacy/components/layout/DriveEmptyView.tsx`;
patch(
    emptyView,
    "import EmptyViewContainer from '@proton/components/containers/app/EmptyViewContainer';",
    "import { VdEmptyMark } from '../../../vaultdrive/VdDriveLook';",
    'empty view import'
);
patch(
    emptyView,
    `            <EmptyViewContainer
                imageProps={{
                    src: image,
                    role: 'presentation',
                    'aria-hidden': true,
                    alt: '',
                }}
                data-testid={dataTestId}
            >
                <div className={clsx(!!children && 'mb-8')}>
                    <h3 className="text-bold">{title}</h3>
                    {filterSubtitles(subtitle).map((text) => (
                        <p key={text} className="color-weak m-0 mt-2">
                            {text}
                        </p>
                    ))}
                </div>
                {children}
            </EmptyViewContainer>`,
    `            <div className="vd-empty" data-testid={dataTestId}>
                <VdEmptyMark />
                <h3 className="vd-empty-title">{title}</h3>
                {filterSubtitles(subtitle).map((text) => (
                    <p key={text} className="vd-empty-text">
                        {text}
                    </p>
                ))}
                {children ? <div className="vd-empty-actions">{children}</div> : null}
            </div>`,
    'empty view'
);

const encryptedHere = "c('vd:Drive').t`Upload files or drag them here. They're encrypted on this device before they leave it.`";
// An empty folder.
const emptyFolder = `${drive}/sections/folders/EmptyFolder/EmptyFolder.tsx`;
patch(
    emptyFolder,
    `            title={
                permissions.canCreateNode
                    ? // translator: Shown as a call to action when there are no files in a folder
                      c('Info').t\`Drop files here\`
                    : c('Info').t\`Empty folder\`
            }
            subtitle={
                permissions.canCreateNode
                    ? // translator: Shown as a call to action when there are no files in a folder
                      c('Info').t\`Or use the "+ New" button\`
                    : c('Info').t\`There is nothing to see here\`
            }`,
    `            title={c('vd:Drive').t\`This folder is empty\`}
            subtitle={
                permissions.canCreateNode
                    ? ${encryptedHere}
                    : c('vd:Drive').t\`Nothing has been added here yet.\`
            }`,
    'empty folder text'
);
// My files, empty: the same, and no Proton import buttons (they talk to Proton's import service).
const emptyRoot = `${drive}/sections/folders/EmptyFolder/EmptyRootFolder.tsx`;
patch(
    emptyRoot,
    "import { EmptyFolderIllustration } from './EmptyFolderIllustration';",
    "import { VdEmptyMark } from '../../../vaultdrive/VdDriveLook';",
    'empty My files import'
);
patch(
    emptyRoot,
    `                <div className="w-full max-w-custom" style={{ '--max-w-custom': 'min(379px, 45vh)' }}>
                    <EmptyFolderIllustration />
                </div>
                <div className="flex flex-column gap-3">
                    <h3 className="text-bold">{c('Title').t\`Welcome to \${DRIVE_APP_NAME}\`}</h3>
                    <p className="color-weak m-0">
                        {c('Info').t\`Drag your files and folders here or use the "New" button to upload\`}
                    </p>
                    {!isImportRestricted && <p className="color-weak m-0">{c('Info').t\`Or import your files from\`}</p>}
                </div>
                {!isImportRestricted && (`,
    `                <VdEmptyMark />
                <div className="flex flex-column gap-2">
                    <h3 className="vd-empty-title">{c('vd:Drive').t\`Nothing in My files yet\`}</h3>
                    <p className="vd-empty-text">{${encryptedHere}}</p>
                </div>
                {/* vaultdrive: no imports from other clouds here */ false && !isImportRestricted && (`,
    'empty My files'
);
patch(
    emptyRoot,
    `            <div className="shrink-0 flex items-center gap-2 color-weak text-sm mx-auto my-6">
                <IcLock size={4} />
                <span>{c('Info').t\`End-to-end encrypted\`}</span>
            </div>`,
    '',
    'empty My files padlock line'
);
patch(
    `${drive}/sections/trash/statelessComponents/EmptyTrash.tsx`,
    "c('Info').t`Items moved to the trash will stay here until deleted`",
    "c('vd:Drive').t`Items you move to the trash stay here until you delete them for good.`",
    'empty trash text'
);
const emptyShared = `${drive}/sections/sharedby/EmptySharedByMe.tsx`;
patch(emptyShared, "c('Info').t`Share files with links`", "c('vd:Drive').t`Nothing shared yet`", 'empty shared title');
patch(
    emptyShared,
    "c('Info').t`Create links and share your files with others.`",
    "c('vd:Drive').t`Files and folders you share with people or by link are listed here.`",
    'empty shared text'
);
patch(
    emptyShared,
    `                <Button
                    color="norm"
                    size="large"
                    className="text-bold w-custom"
                    style={{ '--w-custom': '13em' }}`,
    `                <Button
                    color="norm"`,
    'empty shared button'
);
const emptySharedWithMe = `${drive}/sections/sharedWith/EmptySharedWithMe.tsx`;
patch(emptySharedWithMe, "title={c('Info').t`Shared with me`}", "title={c('vd:Drive').t`Nothing shared with you yet`}", 'empty shared with me title');
patch(
    emptySharedWithMe,
    "subtitle={c('Info').t`Files and folders that others shared with you will appear here`}",
    "subtitle={c('vd:Drive').t`Files and folders people share with you show up here.`}",
    'empty shared with me text'
);
const emptyDevices = `${drive}/legacy/components/sections/Devices/EmptyDevices.tsx`;
patch(
    emptyDevices,
    '    const { isLoading, downloads } = useDesktopDownloads();',
    `    // vaultdrive: Proton's desktop apps don't connect to this server, so none are offered.
    const isLoading = true;
    const downloads: ReturnType<typeof useDesktopDownloads>['downloads'] = [];`,
    'no desktop downloads'
);
patch(emptyDevices, "c('Info').t`Want to sync files faster?`", "c('vd:Drive').t`No computers`", 'empty computers title');
patch(
    emptyDevices,
    "c('Info').t`Get the desktop app to sync files from your computer.`",
    "c('vd:Drive').t`This server has no desktop sync app yet. Upload from the browser into My files.`",
    'empty computers text'
);
const emptyPhotos = `${drive}/photos/PhotosWithAlbums/EmptyPhotos.tsx`;
patch(emptyPhotos, "c('Info').t`Ready to add some photos?`", "c('vd:Drive').t`No photos yet`", 'empty photos title');
patch(
    emptyPhotos,
    "c('Info').t`Get the app to backup photos from your phone or upload them here.`",
    "c('vd:Drive').t`Photos and videos you upload here are encrypted on this device first.`",
    'empty photos text'
);
const noResults = `${drive}/sections/search/searchView/NoSearchResultsView.tsx`;
patch(noResults, "c('Title').t`No results found`", "c('vd:Drive').t`No results`", 'search empty title');
patch(
    noResults,
    `        // translator: Shown when searching and no results are found
        c('Info').t\`Try searching by file name, date, or type.\`,
        // translator: Shown when searching and no results are found
        c('Info').t\`Also try looking in Trash.\`,`,
    `        c('vd:Drive').t\`Search looks through file and folder names, on this device. Items in the trash are not searched.\`,`,
    'search empty text'
);
patch(
    `${drive}/sections/publicPage/PublicFolderEmptyView.tsx`,
    "subtitle={uploadEnabled && c('Info').t`Drop files here to upload or click on the upload button`}",
    "subtitle={uploadEnabled && c('vd:Drive').t`Drop files here or upload them. They're encrypted in your browser first.`}",
    'public empty folder text'
);

// ---- Page titles -------------------------------------------------------------------------------
patch(
    `${drive}/sections/sharedby/SharedByMeView.tsx`,
    "<span className=\"text-strong pl-1\">{c('Info').t`My Links`}</span>",
    "<span className=\"text-strong pl-1\">{c('Info').t`Shared`}</span>",
    'Shared title'
);

// ---- Uploads -----------------------------------------------------------------------------------
patch(
    `${drive}/sections/transferManager/connectedComponents/TransferItem.tsx`,
    "[BaseTransferStatus.InProgress]: entry.type === 'download' ? c('Info').t`Downloading` : c('Info').t`Uploading`,",
    "[BaseTransferStatus.InProgress]:\n            entry.type === 'download' ? c('Info').t`Downloading` : c('vd:Drive').t`Encrypting on this device, then uploading`,",
    'upload status'
);

// ---- Share dialog ------------------------------------------------------------------------------
const sharing = 'packages/drive/modals/sharingModal/internal';
const shareView = `${sharing}/SharingModalView.tsx`;
patch(
    shareView,
    `                <div className="flex items-center justify-center gap-2 pt-5 shrink-0">
                    <IcLockFilled color="white" />
                    <span className={isDarkTheme ? 'color-norm' : 'color-invert'}>{c('Action')
                        .t\`Sharing is end-to-end encrypted\`}</span>
                </div>`,
    `                {/* vaultdrive: what is true for this item, in one quiet line at the foot of the sheet. */}
                <p className="vd-share-foot shrink-0" data-testid="vd-share-foot">
                    {!isInvitationWorkflow && publicLink?.url && !publicLink.customPassword
                        ? c('vd:Drive').t\`Encrypted on your device. The key travels inside the link, so share it like a password.\`
                        : !isInvitationWorkflow && publicLink?.url
                          ? c('vd:Drive').t\`Encrypted on your device. The link and its password together open it: send the password another way.\`
                          : c('vd:Drive').t\`Encrypted on your device. People you add open it with their own keys.\`}
                </p>`,
    'share footer'
);
patch(shareView, "import { IcLockFilled } from '@proton/icons/icons/IcLockFilled';\n", '', 'share footer padlock import');
patch(
    shareView,
    "<p className=\"color-weak my-4\">{c('Info').t`Who has access`}</p>",
    "<p className=\"color-weak my-4\">{c('vd:Drive').t`People with access`}</p>",
    'people with access'
);
const publicSharing = `${sharing}/PublicSharing/PublicSharing.tsx`;
patch(
    publicSharing,
    "<span className=\"text-bold\">{c('Title').t`Public link`}</span>",
    "<span className=\"text-bold\">{c('vd:Drive').t`Link access`}</span>",
    'link rung title'
);
patch(
    publicSharing,
    `                            <span className={clsx(!url ? 'color-hint' : undefined, 'text-ellipsis')}>{c('Label')
                                .t\`Anyone on the Internet with the link\`}</span>`,
    `                            <span className={clsx(!url ? 'color-hint' : undefined, 'flex flex-column')}>
                                <span className="flex items-center gap-2">
                                    {c('vd:Drive').t\`Anyone with the link\`}
                                    {url && <span className="vd-tag vd-tag--public">{c('vd:Drive').t\`Public\`}</span>}
                                </span>
                                <span className="color-weak text-sm">{c('vd:Drive')
                                    .t\`Anyone who has the link can open it, inside or outside your organization, unless you require an email code.\`}</span>
                            </span>`,
    'link rung'
);
const roles = `${sharing}/DirectSharing/helpers/DirectSharingTranslations.ts`;
patch(roles, "return c('Label').t`can view`;", "return c('vd:Drive').t`Can view`;", 'role can view');
patch(roles, "return c('Label').t`can edit`;", "return c('vd:Drive').t`Can edit`;", 'role can edit', { all: true });
patch(
    `${sharing}/DirectSharing/DirectSharingListing.tsx`,
    "<div className=\"color-weak shrink-0 mr-2\">{c('Info').t`owner`}</div>",
    "<div className=\"color-weak shrink-0 mr-2\">{c('vd:Drive').t`Owner`}</div>",
    'owner role'
);
const publicRoles = `${sharing}/PublicSharing/PublicRoleDropdownMenu.tsx`;
patch(publicRoles, "[MemberRole.Viewer]: c('Label').t`can view`,", "[MemberRole.Viewer]: c('vd:Drive').t`Can view`,", 'link role can view');
for (const role of ['Editor', 'Admin', 'Inherited']) {
    patch(publicRoles, `[MemberRole.${role}]: c('Label').t\`can edit\`,`, `[MemberRole.${role}]: c('vd:Drive').t\`Can edit\`,`, `link role ${role}`);
}
patch(publicSharing, "<div className=\"hidden sm:block\">{c('Label').t`can view`}</div>", "<div className=\"hidden sm:block\">{c('vd:Drive').t`Can view`}</div>", 'link view only');

// ---- Public link pages -------------------------------------------------------------------------
const pub = `${drive}/sections/publicPage`;
patch(
    `${pub}/PublicHeader.tsx`,
    "import MainLogo from '@proton/components/components/logo/MainLogo';",
    "import MainLogo from '@proton/components/components/logo/MainLogo';\nimport { LedgerHostChip } from '@proton/components/components/ledger/LedgerHostChip';",
    'public header host chip import'
);
patch(
    `${pub}/PublicHeader.tsx`,
    "                                {c('Info').t`End-to-end encrypted`}\n",
    '                                <LedgerHostChip />\n',
    'public header host chip',
    { all: true }
);
patch(
    `${pub}/PublicHeader.tsx`,
    "import { UserInfo } from './UserInfo';",
    "import { UserInfo } from './UserInfo';\nimport { VdPublicFacts } from '../../vaultdrive/VdDriveLook';",
    'public facts import'
);
patch(
    `${pub}/PublicHeader.tsx`,
    `            </div>
        </>
    );
};`,
    `            </div>
            {!isPartialView && <VdPublicFacts withPassword={!!customPassword} />}
        </>
    );
};`,
    'public facts'
);
// The error page: what happened, what to do, and the facts for support.
{
    const file = join(root, pub, 'PublicPageError.tsx');
    const ours = `// vaultdrive: the error page of a public link (Ledger, decision 15), web/scripts/drive-look.mjs.
import { c } from 'ttag';

import { ButtonLike } from '@proton/atoms/Button/ButtonLike';

import { DRIVE_LANDING_PAGE } from '../../utils/driveUrls';
import { VdEmptyMark, VdErrorFacts, vdLastPublicError } from '../../vaultdrive/VdDriveLook';

export const PublicPageError = () => {
    const { code, at } = vdLastPublicError();
    return (
        <div className="h-full flex flex-1 items-center">
            <div className="vd-error" data-testid="vd-public-error">
                <VdEmptyMark size={44} />
                <h1 className="vd-error-title">{c('vd:Drive').t\`This link is no longer available\`}</h1>
                <p className="vd-error-text">
                    {c('vd:Drive')
                        .t\`The link has ended, the person who shared it stopped sharing, or the address is incomplete. Ask the person who sent it for a new link.\`}
                </p>
                <p className="vd-error-hint">{c('vd:Drive').t\`Refreshing this page will not fix it.\`}</p>
                <div className="vd-error-actions">
                    <ButtonLike as="a" color="norm" href={DRIVE_LANDING_PAGE}>
                        {c('vd:Drive').t\`Sign in\`}
                    </ButtonLike>
                </div>
                <VdErrorFacts code={code} at={at} />
            </div>
        </div>
    );
};
`;
    const text = existsSync(file) ? readFileSync(file, 'utf8') : '';
    if (text !== ours) {
        if (text.includes("c('Title').t`Hm, we couldn't find that one`") || text.startsWith('// vaultdrive: the error page')) {
            writeFileSync(file, ours);
            applied++;
        } else {
            console.warn(`drive-look: ${pub}/PublicPageError.tsx: error page not replaced, the code changed`);
            skipped++;
        }
    }
}
patch(
    `${pub}/usePublicLink.ts`,
    "import { API_CUSTOM_ERROR_CODES } from '@proton/shared/lib/errors';",
    "import { API_CUSTOM_ERROR_CODES } from '@proton/shared/lib/errors';\n\nimport { vdNotePublicError } from '../../vaultdrive/VdDriveLook';",
    'public error note import'
);
patch(
    `${pub}/usePublicLink.ts`,
    `                const isNotFound = e instanceof ValidationError && e.code === API_CUSTOM_ERROR_CODES.NOT_FOUND;
                if (!isNotFound) {`,
    `                vdNotePublicError(e);
                const isNotFound = e instanceof ValidationError && e.code === API_CUSTOM_ERROR_CODES.NOT_FOUND;
                if (!isNotFound) {`,
    'public error note'
);

// ---- 24-hour times -----------------------------------------------------------------------------
patch(
    'packages/components/components/time/TimeIntl.tsx',
    '                hour12: is12HourDateFnsFormat(dateLocale.formatLong?.time({})),',
    '                // vaultdrive: 24-hour times in every language (Ledger, decision 20).\n                hour12: false,',
    '24-hour times'
);

console.log(`drive-look: ${applied} patches applied${skipped ? `, ${skipped} skipped` : ''}`);
