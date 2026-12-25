#!/usr/bin/env node
// Ledger in Drive's own pages (web/ledger/drive/README.md): what web/scripts/ledger.mjs (themes,
// fonts, lockup, host chip) leaves as Proton drew it.
//
//   - File-type icons: one sheet per family (doc, sheet, slide, pdf, image, other) with a
//     family-coloured fold and a band carrying the type (PDF, DOCX, XLSX...), instead of Proton's
//     coloured squares. Folders and albums keep their icons. Every app that shows file icons gets
//     them (they come from @proton/file-icons).
//   - Empty views: one template (Proton's DriveEmptyView, replaced): an ink-line sheet with the
//     blue fold, or a quiet line icon for trash, links, photos and search; a clear title; and the
//     empty folder says that what is added is encrypted on this device first.
//   - Page titles: every Drive page's title (Trash, Shared, Shared with me, Shared drives,
//     Activity...) in the 24px page-title style with the ink rule under the head, like My files.
//   - The details dialog: a verified signature is one quiet line with a seal-green dot (only
//     failures carry colour, FINAL.md decision 8).
//
// Presentation only: no data, encryption or API logic changes. Runs after ledger.mjs.
//
// Usage: node web/scripts/ledger-drive.mjs <path-to-WebClients>
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: ledger-drive.mjs <path-to-WebClients>');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));
const src = join(here, '../ledger/drive');

let applied = 0;
let skipped = 0;
const has = (file) => existsSync(join(root, file));
const read = (file) => readFileSync(join(root, file), 'utf8');
const write = (file, text) => writeFileSync(join(root, file), text);
const patch = (file, from, to, what) => {
    if (!has(file)) {
        console.warn(`ledger-drive: ${file}: not found, ${what} not patched`);
        skipped++;
        return;
    }
    const text = read(file);
    if (text.includes(to)) {
        return; // already applied
    }
    const found = from instanceof RegExp ? from.test(text) : text.includes(from);
    if (!found) {
        console.warn(`ledger-drive: ${file}: ${what} not patched, the code changed`);
        skipped++;
        return;
    }
    write(file, text.replace(from, to));
    applied++;
};

const drive = 'applications/drive/src/app';

// ---------------------------------------------------------------------------------------------
// 1. File-type icons (Calm Teal, TEAL-SPEC.md): a quiet page outlined in the icon grey, with a
//    small strip in the family colour; no letters. Folders in the theme's folder teal, two tones.
//    Each generated Mime* component is written anew with the same props and sizes.
const families = {
    MimeDoc: ['doc', 'DOCX'],
    MimePages: ['doc', 'PAGES'],
    MimeProtonDoc: ['doc', 'DOC'],
    MimeText: ['doc', 'TXT'],
    MimeXml: ['other', 'XML'],
    MimeXls: ['sheet', 'XLSX'],
    MimeNumbers: ['sheet', 'NUM'],
    MimeProtonSheet: ['sheet', 'SHEET'],
    MimePpt: ['slide', 'PPTX'],
    MimeKeynote: ['slide', 'KEY'],
    MimePdf: ['pdf', 'PDF'],
    MimeImage: ['image', 'IMG'],
    MimeVideo: ['image', 'VIDEO'],
    MimeSound: ['other', 'AUDIO'],
    MimeZip: ['other', 'ZIP'],
    MimeCalendar: ['other', 'ICS'],
    MimeFont: ['other', 'FONT'],
    MimeKeytrust: ['other', 'KEY'],
    MimeAttachments: ['other', ''],
    MimeUnknown: ['other', ''],
};
const iconFile = (name, [family]) => `/*
 * vaultdrive (web/scripts/ledger-drive.mjs): the Calm Teal file-type icon for this family.
 */

import React from 'react';

import clsx from '@proton/utils/clsx';

import type { MimeIconComponentProps } from '../component';

export const ${name} = ({ alt, title, size = 4, className, ...rest }: MimeIconComponentProps) => (
    <>
        <svg
            role="img"
            viewBox="0 0 24 24"
            focusable="false"
            aria-hidden="true"
            className={clsx(\`icon-size-\${size}\`, 'ledger-ficon', 'ledger-ficon--${family}', className)}
            {...rest}
        >
            {title ? <title>{title}</title> : null}
            <path
                className="ledger-ficon-sheet"
                d="M6 2.8h8l4.2 4.2v13a1.2 1.2 0 0 1-1.2 1.2H6A1.2 1.2 0 0 1 4.8 20V4A1.2 1.2 0 0 1 6 2.8z"
            />
            <path className="ledger-ficon-fold" d="M14 2.8V7h4.2" />
            <rect className="ledger-ficon-strip" x="7.2" y="13" width="9.6" height="4.6" rx="1.2" />
        </svg>
        {alt ? <span className="sr-only">{alt}</span> : null}
    </>
);
`;
const folderFile = `/*
 * vaultdrive (web/scripts/ledger-drive.mjs): the Calm Teal folder, in the theme's folder colours.
 */

import React from 'react';

import clsx from '@proton/utils/clsx';

import type { MimeIconComponentProps } from '../component';

export const MimeFolder = ({ alt, title, size = 4, className, ...rest }: MimeIconComponentProps) => (
    <>
        <svg
            role="img"
            viewBox="0 0 24 24"
            focusable="false"
            aria-hidden="true"
            className={clsx(\`icon-size-\${size}\`, 'ledger-folder', className)}
            {...rest}
        >
            {title ? <title>{title}</title> : null}
            <path className="ledger-folder-back" d="M2.5 6.5a2 2 0 0 1 2-2h4.2l2 2h8.8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2h-15a2 2 0 0 1-2-2z" />
            <path className="ledger-folder-front" d="M2.5 9.5h19v8a2 2 0 0 1-2 2h-15a2 2 0 0 1-2-2z" />
        </svg>
        {alt ? <span className="sr-only">{alt}</span> : null}
    </>
);
`;
{
    const file = 'packages/file-icons/icons/MimeFolder.tsx';
    if (has(file) && !read(file).includes('ledger-drive.mjs')) {
        write(file, folderFile);
        applied++;
    }
}
for (const [name, fam] of Object.entries(families)) {
    const file = `packages/file-icons/icons/${name}.tsx`;
    if (!has(file)) {
        console.warn(`ledger-drive: ${file}: not found, icon not replaced`);
        skipped++;
        continue;
    }
    if (read(file).includes('the Calm Teal file-type icon')) {
        continue;
    }
    if (!read(file).includes(`export const ${name} = (`) && !read(file).includes('ledger-drive.mjs')) {
        console.warn(`ledger-drive: ${file}: icon not replaced, the code changed`);
        skipped++;
        continue;
    }
    write(file, iconFile(name, fam));
    applied++;
}

// ---------------------------------------------------------------------------------------------
// 2. Empty views: Drive's template, replaced (same props, same test ids).
{
    const file = `${drive}/legacy/components/layout/DriveEmptyView.tsx`;
    if (!has(file) || !read(file).includes('export const DriveEmptyView = forwardRef')) {
        console.warn(`ledger-drive: ${file}: empty view not replaced, the code changed`);
        skipped++;
    } else if (!read(file).includes('ledger-drive.mjs')) {
        copyFileSync(join(src, 'DriveEmptyView.tsx'), join(root, file));
        applied++;
    }
}

// The empty folder: what it is, then what to do, and that files are encrypted before they leave
// (true of every upload: the web client encrypts each block before sending it).
patch(
    `${drive}/sections/folders/EmptyFolder/EmptyFolder.tsx`,
    /permissions\.canCreateNode\s*\?\s*\/\/ translator: Shown as a call to action when there are no files in a folder\s*c\('Info'\)\.t`Drop files here`\s*:\s*c\('Info'\)\.t`Empty folder`/,
    "permissions.canCreateNode ? c('vd:LedgerDrive').t`This folder is empty` : c('vd:LedgerDrive').t`This folder is empty`",
    'empty folder title'
);
patch(
    `${drive}/sections/folders/EmptyFolder/EmptyFolder.tsx`,
    /permissions\.canCreateNode\s*\?\s*\/\/ translator: Shown as a call to action when there are no files in a folder\s*c\('Info'\)\.t`Or use the "\+ New" button`\s*:\s*c\('Info'\)\.t`There is nothing to see here`/,
    "permissions.canCreateNode\n                    ? c('vd:LedgerDrive').t`Upload files or drag them here. They're encrypted on this device before they leave it.`\n                    : c('vd:LedgerDrive').t`Nothing has been added here yet.`",
    'empty folder hint'
);

// "My Links" is the page the sidebar calls Shared.
patch(
    `${drive}/sections/sharedby/SharedByMeView.tsx`,
    "c('Info').t`My Links`",
    "c('Title').t`Shared`",
    'Shared page title'
);

// ---------------------------------------------------------------------------------------------
// 3. The sharing dialog: one sheet instead of two floating cards (ledger-drive.scss), "Share" with
//    the file's name under it, and the encryption line inside the dialog, in words that say what
//    it means for a link (Proton's links carry their key after the #, which never reaches the
//    server).
const sharingView = 'packages/drive/modals/sharingModal/internal/SharingModalView.tsx';
// The file's name sits inside the title (which names the dialog for screen readers), on its own line.
patch(
    sharingView,
    /(<span(?: id=\{id\})? className="modal-two-header-title h4 text-bold text-ellipsis">)\{c\('Title'\)\s*\.t`Share "\$\{fileName\}"`\}<\/span>/,
    `$1{c('vd:LedgerDrive').t\`Share\`}
                                    <span className="ledger-share-file text-ellipsis" title={fileName}>
                                        <bdi>{fileName}</bdi>
                                    </span>
                                </span>`,
    'sharing dialog title'
);
patch(
    sharingView,
    `<div className="flex items-center justify-center gap-2 pt-5 shrink-0">
                    <IcLockFilled color="white" />
                    <span className={isDarkTheme ? 'color-norm' : 'color-invert'}>{c('Action')
                        .t\`Sharing is end-to-end encrypted\`}</span>`,
    `<div className="ledger-share-foot flex items-center flex-nowrap gap-2 shrink-0">
                    <IcLockFilled className="shrink-0" />
                    <span data-dark={isDarkTheme ? 1 : 0} data-testid="vd-share-foot">
                        {/* What is true for this item: the key in the link, the link plus its password, or no link. */}
                        {!isInvitationWorkflow && publicLink?.url && !publicLink.customPassword
                            ? c('vd:Drive').t\`Encrypted on your device. The key travels inside the link, so share it like a password.\`
                            : !isInvitationWorkflow && publicLink?.url
                              ? c('vd:Drive').t\`Encrypted on your device. The link and its password together open it: send the password another way.\`
                              : c('vd:Drive').t\`Encrypted on your device. People you add open it with their own keys.\`}
                    </span>`,
    'sharing dialog encryption line'
);

// The shared link's page: what "End-to-end encrypted" means there, and the host to check.
{
    const header = `${drive}/sections/publicPage/PublicHeader.tsx`;
    if (has(header)) {
        copyFileSync(join(src, 'LedgerLinkTrust.tsx'), join(root, `${drive}/sections/publicPage/LedgerLinkTrust.tsx`));
    }
    patch(
        header,
        /\{c\('Info'\)\.t`End-to-end encrypted`\}/g,
        '<LedgerLinkTrust />',
        'shared link encryption line'
    );
    patch(header, /^(import [^\n]*\n)/m, "import { LedgerLinkTrust } from './LedgerLinkTrust';\n$1", 'shared link encryption line import');
}

// The upload panel: an upload in progress says what is happening on this device (FINAL.md
// decision 7). True of every upload here: blocks are encrypted in the browser as they are sent.
patch(
    `${drive}/sections/transferManager/connectedComponents/TransferItem.tsx`,
    "entry.type === 'download' ? c('Info').t`Downloading` : c('Info').t`Uploading`",
    "entry.type === 'download' ? c('Info').t`Downloading` : c('vd:LedgerDrive').t`Encrypting on this device as it uploads`",
    'upload status'
);

// ---------------------------------------------------------------------------------------------
// 5. The details panel beside the file list (VdDetailsPanel.tsx): "Details" on one item opens it on
//    wide screens (Proton's dialog stays for narrow ones, several items, and "All details").
{
    const folderView = `${drive}/sections/folders/FolderView/FolderView.tsx`;
    const actions = `${drive}/sections/folders/useFolderActions.tsx`;
    if (has(folderView) && has(actions)) {
        copyFileSync(join(src, 'VdDetailsPanel.tsx'), join(root, `${drive}/vaultdrive/VdDetailsPanel.tsx`));
    }
    patch(
        actions,
        `            const item = selectedItems[0];
            void showDetailsModal({ nodeUid: item.uid });`,
        `            const item = selectedItems[0];
            if (vdDetailsPanelFits()) {
                openVdDetailsPanel();
            } else {
                void showDetailsModal({ nodeUid: item.uid });
            }`,
        'details opens the panel'
    );
    patch(
        actions,
        "import type { FolderViewItem } from './useFolder.store';\n",
        "import type { FolderViewItem } from './useFolder.store';\nimport { openVdDetailsPanel, vdDetailsPanelFits } from '../../vaultdrive/VdDetailsPanel';\n",
        'details panel import'
    );
    patch(
        folderView,
        `    return (
        <>
            {permissions.canEdit ? (`,
        `    return (
        <div className="vd-details-layout">
          <div className="vd-list-column">
            {permissions.canEdit ? (`,
        'details panel beside the list'
    );
    patch(
        folderView,
        `            ) : (
                folderBrowser
            )}
        </>
    );`,
        `            ) : (
                folderBrowser
            )}
            <VdUploadRows />
            <VdListFooter />
          </div>
            <VdDetailsPanel />
        </div>
    );`,
        'details panel beside the list (end)'
    );
    patch(
        folderView,
        "import { FolderBrowser } from './FolderBrowser';\n",
        "import { FolderBrowser } from './FolderBrowser';\nimport { VdDetailsPanel, VdListFooter, VdUploadRows } from '../../../vaultdrive/VdDetailsPanel';\n",
        'details panel import in the folder view'
    );
}

// ---------------------------------------------------------------------------------------------
// 6. From the parallel Drive pass (branch claude/ledger-drive): roles in sentence case, the link
//    rung says who can open it, and a public link's error page says what happened, what to do,
//    and Code / Time / Server for support (VdDriveLook.tsx; nothing from the file).
{
    if (has(`${drive}/sections/publicPage/PublicHeader.tsx`)) {
        copyFileSync(join(src, 'VdDriveLook.tsx'), join(root, `${drive}/vaultdrive/VdDriveLook.tsx`));
    }
    const sharing = 'packages/drive/modals/sharingModal/internal';
    const roles = `${sharing}/DirectSharing/helpers/DirectSharingTranslations.ts`;
    patch(roles, /return c\('Label'\)\.t`can view`;/g, "return c('vd:Drive').t`Can view`;", 'role can view');
    patch(roles, /return c\('Label'\)\.t`can edit`;/g, "return c('vd:Drive').t`Can edit`;", 'role can edit');
    patch(
        `${sharing}/DirectSharing/DirectSharingListing.tsx`,
        "{c('Info').t`owner`}",
        "{c('vd:Drive').t`Owner`}",
        'owner role'
    );
    const publicRoles = `${sharing}/PublicSharing/PublicRoleDropdownMenu.tsx`;
    patch(publicRoles, "[MemberRole.Viewer]: c('Label').t`can view`,", "[MemberRole.Viewer]: c('vd:Drive').t`Can view`,", 'link role can view');
    for (const role of ['Editor', 'Admin', 'Inherited']) {
        patch(publicRoles, `[MemberRole.${role}]: c('Label').t\`can edit\`,`, `[MemberRole.${role}]: c('vd:Drive').t\`Can edit\`,`, `link role ${role}`);
    }
    const publicSharing = `${sharing}/PublicSharing/PublicSharing.tsx`;
    patch(
        publicSharing,
        "<div className=\"hidden sm:block\">{c('Label').t`can view`}</div>",
        "<div className=\"hidden sm:block\">{c('vd:Drive').t`Can view`}</div>",
        'link view only'
    );
    patch(
        publicSharing,
        /<span className=\{clsx\(!url \? 'color-hint' : undefined, 'text-ellipsis'\)\}>\{c\('Label'\)\s*\.t`Anyone on the Internet with the link`\}<\/span>/,
        `<span className={clsx(!url ? 'color-hint' : undefined, 'flex flex-column')}>
                                <span className="flex items-center gap-2">
                                    {c('vd:Drive').t\`Anyone with the link\`}
                                    {url && <span className="vd-tag vd-tag--public">{c('vd:Drive').t\`Public\`}</span>}
                                </span>
                                <span className="color-weak text-sm">{c('vd:Drive')
                                    .t\`Anyone who has the link, and its password if you set one, can open it, inside or outside your organization, unless you require an email code.\`}</span>
                            </span>`,
        'link rung'
    );

    const pub = `${drive}/sections/publicPage`;
    const errorPage = `${pub}/PublicPageError.tsx`;
    const ours = `// vaultdrive: the error page of a public link (Ledger, decision 15), web/scripts/ledger-drive.mjs.
import { c } from 'ttag';

import { ButtonLike } from '@proton/atoms/Button/ButtonLike';
import { API_CUSTOM_ERROR_CODES } from '@proton/shared/lib/errors';

import { DRIVE_LANDING_PAGE } from '../../utils/driveUrls';
import { VdEmptyMark, VdErrorFacts, vdLastPublicError } from '../../vaultdrive/VdDriveLook';

export const PublicPageError = () => {
    const { code, at } = vdLastPublicError();
    // Only "not found" means the link is gone; a server error, a network failure or a rate limit
    // may pass, so those say to try again (security review).
    const gone = code === API_CUSTOM_ERROR_CODES.NOT_FOUND;
    return (
        <div className="h-full flex flex-1 items-center">
            <div className="vd-error" data-testid="vd-public-error">
                <VdEmptyMark size={44} />
                <h1 className="vd-error-title">
                    {gone
                        ? c('vd:Drive').t\`This link is no longer available\`
                        : c('vd:Drive').t\`This link could not be opened\`}
                </h1>
                <p className="vd-error-text">
                    {gone
                        ? c('vd:Drive')
                              .t\`The link has ended, the person who shared it stopped sharing, or the address is incomplete. Ask the person who sent it for a new link.\`
                        : c('vd:Drive')
                              .t\`Something went wrong while opening the link. Try again in a few minutes. If it keeps happening, ask the person who sent it for a new link.\`}
                </p>
                {gone && <p className="vd-error-hint">{c('vd:Drive').t\`Refreshing this page will not fix it.\`}</p>}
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
    if (has(errorPage)) {
        const text = read(errorPage);
        if (text === ours) {
            // already applied
        } else if (text.includes("c('Title').t`Hm, we couldn't find that one`")) {
            write(errorPage, ours);
            applied++;
        } else {
            console.warn(`ledger-drive: ${errorPage}: error page not replaced, the code changed`);
            skipped++;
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
        `                const isNotFound = e instanceof ValidationError && e.code === API_CUSTOM_ERROR_CODES.NOT_FOUND;`,
        `                vdNotePublicError(e);
                const isNotFound = e instanceof ValidationError && e.code === API_CUSTOM_ERROR_CODES.NOT_FOUND;`,
        'public error note'
    );
}

// ---------------------------------------------------------------------------------------------
// 7. One click opens (naif, 2026-12-25: "when i press a file it first get checked instead of
//    open"). A plain click anywhere on a row opens the file or folder; the checkbox selects
//    (it shows on hover, on keyboard focus, and on every row while anything is selected), and so
//    do Ctrl/Cmd-click, Shift-click and Space. The star, the row's buttons and its menu sit above
//    the row and keep their own clicks; right-click opens the menu, dragging moves, Enter opens.
//    A plain click opens even while items are ticked: the checkbox is how a selection changes.
//    Not in Trash (nothing there opens; a click selects, for Restore and Delete) or inside a
//    dialog (pickers choose with a click). Phones keep their own rule: tap opens, long press
//    selects (phone-layout.mjs).
{
    const interaction = 'packages/drive/components/DriveExplorer/useItemInteraction.ts';
    patch(
        interaction,
        `    const isSelectable = conditions.isSelectable(itemId);
`,
        `    const isSelectable = conditions.isSelectable(itemId);
    // vaultdrive: a plain click opens (web/scripts/ledger-drive.mjs, section 7).
    const vdOpenable = conditions.isDoubleClickable(itemId);
    const vdOpenedAtRef = useRef(0);
    const vdDownSelectedRef = useRef(false);
    const vdClickOpens = (event: React.MouseEvent) =>
        vdOpenable &&
        event.button === 0 &&
        !event.shiftKey &&
        !event.ctrlKey &&
        !event.metaKey &&
        !event.altKey &&
        vdRowOpens(event.currentTarget as Element | null);
`,
        'click opens: helpers'
    );
    // Module level: which rows open on a click, and the pointer and underline over them.
    patch(
        interaction,
        `const TOUCH_DOUBLE_TAP_MS = 500;
`,
        `const TOUCH_DOUBLE_TAP_MS = 500;

// vaultdrive: a row opens on one click, except in Trash and in lists inside a dialog.
const vdRowOpens = (el: Element | null | undefined) => {
    const rowEl = el?.closest?.('[data-testid="drive-explorer-row"], [data-testid="grid-item"]');
    return (
        !!rowEl &&
        !rowEl.closest('.modal-two, [role="dialog"]') &&
        !(typeof window !== 'undefined' && window.location.pathname.includes('/trash'))
    );
};
// Over a row that opens: a pointer, and the row marked so the stylesheet underlines its name.
if (typeof document !== 'undefined' && !(window as any).vdRowHover) {
    (window as any).vdRowHover = true;
    let marked: Element | null = null;
    document.addEventListener(
        'mouseover',
        (e) => {
            const btn = (e.target as HTMLElement | null)?.closest?.('.item-a11y-activator') as HTMLElement | null;
            const rowEl = btn?.closest('[data-testid="drive-explorer-row"]') ?? null;
            if (marked && marked !== rowEl) {
                marked.classList.remove('vd-name-hover');
                marked = null;
            }
            if (btn && vdRowOpens(btn)) {
                btn.style.cursor = 'pointer';
                rowEl?.classList.add('vd-name-hover');
                marked = rowEl;
            }
        },
        { passive: true }
    );
}
`,
        'click opens: row hover'
    );
    patch(
        interaction,
        `            const hasModifier = event.shiftKey || event.ctrlKey || event.metaKey;
            if (!isSelected || hasModifier) {`,
        `            const hasModifier = event.shiftKey || event.ctrlKey || event.metaKey;
            if (vdClickOpens(event)) {
                // Opened on mouse-up (handleClick); dragging selects in handleDragStart.
            } else if (!isSelected || hasModifier) {
                // Mouse-up must not toggle it back (Ctrl/Cmd-click selected nothing).
                vdDownSelectedRef.current = hasModifier;`,
        'click opens: mouse down'
    );
    patch(
        interaction,
        `            performSelection(event);

            events?.onItemClick?.(itemId, event);
        },
        [performSelection, events, itemId]`,
        `            if (vdClickOpens(event)) {
                vdOpenedAtRef.current = Date.now();
                events?.onItemClick?.(itemId, event);
                events?.onItemDoubleClick?.(itemId, event);
                return;
            }

            if (vdDownSelectedRef.current) {
                vdDownSelectedRef.current = false;
                events?.onItemClick?.(itemId, event);
                return;
            }
            performSelection(event);

            events?.onItemClick?.(itemId, event);
        },
        [performSelection, events, itemId, vdOpenable]`,
        'click opens: click'
    );
    patch(
        interaction,
        `            if (openedByTouchRef.current) {
                return;
            }`,
        `            if (openedByTouchRef.current) {
                return;
            }
            // vaultdrive: the first click of this double click already opened it.
            if (Date.now() - vdOpenedAtRef.current < 700) {
                return;
            }`,
        'click opens: no second open'
    );
}

// ---------------------------------------------------------------------------------------------
// 8. Only a real extension is dimmed: "Untitled document 2026-12-11 02.44.02" has none (an
//    extension has a letter in it: .docx, .7z, .mp3, not .02).
patch(
    `${drive}/sections/commonDriveExplorerCells/NameCell.tsx`,
    'const hasExtension = extension.length > 0;',
    'const hasExtension = extension.length > 0 && extension.length <= 10 && /[a-z]/i.test(extension);',
    'real extensions only'
);

// ---------------------------------------------------------------------------------------------
// 9. Sizes as people say them (Calm Teal): "20 KB", "5.7 MB", not "19.53 KB"; folders show none.
{
    const sizeCell = `${drive}/sections/commonDriveExplorerCells/SizeCell.tsx`;
    patch(
        sizeCell,
        "const content = isSizeFieldNotApplicable ? <span className=\"text-pre\">--</span> : humanSize({ bytes: size });",
        `const content = isSizeFieldNotApplicable
        ? null
        : humanSize({
              bytes: size,
              // Bytes and KB whole, MB and up with one decimal under 100.
              fraction: size < 1024 * 1024 || size >= 100 * 1024 ** getSizeLevel(size) ? 0 : 1,
              // toFixed, so 0 digits is "20", not "19.5".
              truncate: true,
          });`,
        'rounded sizes'
    );
    patch(
        sizeCell,
        'export function SizeCell(',
        `const getSizeLevel = (bytes: number) => Math.min(4, Math.floor(Math.log(Math.max(bytes, 1)) / Math.log(1024)));

export function SizeCell(`,
        'rounded sizes helper'
    );
}

// ---------------------------------------------------------------------------------------------
// 10. Upload and New after the page title (Calm Teal): New (outlined) opens the same menu as the
//     sidebar's button did, Upload (filled) picks files. On wide screens the sidebar no longer has
//     its own New (ledger-drive.scss); phones keep their floating button (VdPhoneNav).
{
    const menu = `${drive}/sections/sidebar/ActionMenu/ActionMenuButton.tsx`;
    patch(
        menu,
        `interface ActionMenuButtonProps {
    disabled?: boolean;`,
        `interface ActionMenuButtonProps {
    // vaultdrive: the page header's New and Upload (web/scripts/ledger-drive.mjs, section 10).
    vdHeader?: boolean;
    disabled?: boolean;`,
        'header actions prop'
    );
    patch(
        menu,
        'export const ActionMenuButton = ({ disabled, className, collapsed }: PropsWithChildren<ActionMenuButtonProps>) => {',
        'export const ActionMenuButton = ({ vdHeader, disabled, className, collapsed }: PropsWithChildren<ActionMenuButtonProps>) => {',
        'header actions arg'
    );
    patch(
        menu,
        `        <>
            <SidebarPrimaryButton
                ref={anchorRef}`,
        `        <>
            {vdHeader ? (
                <div className="vd-page-actions">
                    <Button
                        ref={anchorRef}
                        shape="outline"
                        className="vd-page-new"
                        disabled={disabled}
                        onClick={toggle}
                        aria-expanded={isOpen}
                        data-testid="vd-page-new"
                    >
                        <IcPlus className="shrink-0" />
                        <span>{c('Action').t\`New\`}</span>
                    </Button>
                    <Button
                        color="norm"
                        className="vd-page-upload"
                        disabled={disabled}
                        onClick={fileClick}
                        data-testid="vd-page-upload"
                    >
                        <IcArrowUpLine className="shrink-0" />
                        <span>{c('vd:Drive').t\`Upload\`}</span>
                    </Button>
                </div>
            ) : (
            <SidebarPrimaryButton
                ref={anchorRef}`,
        'header actions buttons'
    );
    patch(
        menu,
        `            </SidebarPrimaryButton>
            <input multiple type="file"`,
        `            </SidebarPrimaryButton>
            )}
            <input multiple type="file"`,
        'header actions close'
    );
    patch(
        menu,
        "import { IcPlus } from '@proton/icons/icons/IcPlus';",
        "import { IcPlus } from '@proton/icons/icons/IcPlus';\nimport { IcArrowUpLine } from '@proton/icons/icons/IcArrowUpLine';\nimport { Button } from '@proton/atoms/Button/Button';",
        'header actions imports'
    );
    const browser = `${drive}/sections/folders/FolderView/FolderBrowser.tsx`;
    patch(
        browser,
        /<ToolbarRow titleArea=\{breadcrumbs\} toolbar=\{toolbar\} \/>/g,
        '<ToolbarRow titleArea={<>{breadcrumbs}{permissions.canEdit && <ActionMenuButton vdHeader collapsed={false} />}</>} toolbar={toolbar} />',
        'header actions in the folder view'
    );
    patch(
        browser,
        "import { useFolderActions } from '../useFolderActions';",
        "import { useFolderActions } from '../useFolderActions';\nimport { ActionMenuButton } from '../../sidebar/ActionMenu/ActionMenuButton';",
        'header actions import in the folder view'
    );
}

// ---------------------------------------------------------------------------------------------
// 11. Suggested (Calm Teal): the four most recent files as cards under the title of My files
//     (VdSuggested.tsx, from GET /drive/v2/recent). Wide screens only.
{
    const browser = `${drive}/sections/folders/FolderView/FolderBrowser.tsx`;
    if (has(browser)) {
        copyFileSync(join(src, 'VdSuggested.tsx'), join(root, `${drive}/vaultdrive/VdSuggested.tsx`));
    }
    patch(
        browser,
        /( toolbar=\{toolbar\} \/>\n)(            <FolderContextMenu)/,
        '$1            <VdSuggested />\n$2',
        'suggested row'
    );
    patch(
        browser,
        "import { useFolderActions } from '../useFolderActions';",
        "import { useFolderActions } from '../useFolderActions';\nimport { VdSuggested } from '../../../vaultdrive/VdSuggested';",
        'suggested row import'
    );
}

// ---------------------------------------------------------------------------------------------
// 12. The Sharing column (Calm Teal): an item shared with people shows their faces and who they
//     are (VdSharingFaces.tsx), for items the caller manages. Builds on files-look.mjs's cell.
{
    const cells = `${drive}/sections/folders/FolderDriveExplorerCells.tsx`;
    if (has(cells)) {
        copyFileSync(join(src, 'VdSharingFaces.tsx'), join(root, `${drive}/vaultdrive/VdSharingFaces.tsx`));
    }
    patch(
        cells,
        `                        return { isShared: item?.isShared, isSharedPublicly: item?.isSharedPublicly, trashed: item?.trashed };`,
        `                        return {
                            isShared: item?.isShared,
                            isSharedPublicly: item?.isSharedPublicly,
                            trashed: item?.trashed,
                            vdCanManage: state.role === MemberRole.Admin,
                        };`,
        'sharing faces: role'
    );
    patch(
        cells,
        `                const { isShared, isSharedPublicly, trashed } = useFolderStore(`,
        `                const { isShared, isSharedPublicly, trashed, vdCanManage } = useFolderStore(`,
        'sharing faces: fields'
    );
    patch(
        cells,
        `                return <VdSharingLabel isShared={isShared} isSharedPublicly={isSharedPublicly} />;`,
        `                if (isShared && !isSharedPublicly) {
                    return <VdSharingFaces uid={uid} canManage={!!vdCanManage} />;
                }
                return <VdSharingLabel isShared={isShared} isSharedPublicly={isSharedPublicly} />;`,
        'sharing faces'
    );
    patch(
        cells,
        "import { useFolderStore } from './useFolder.store';",
        "import { useFolderStore } from './useFolder.store';\nimport { VdSharingFaces } from '../../vaultdrive/VdSharingFaces';",
        'sharing faces import'
    );
}

// ---------------------------------------------------------------------------------------------
// 4. The stylesheet: after Ledger's, in the same file every app uses (ledger.mjs copies it).
{
    const file = 'packages/styles/scss/_ledger.scss';
    if (!has(file)) {
        console.warn(`ledger-drive: ${file}: not found (run ledger.mjs first), Drive styles not added`);
        skipped++;
    } else if (!read(file).includes('ledger-drive.scss')) {
        write(file, `${read(file)}\n\n// ---- web/ledger/drive/ledger-drive.scss (web/scripts/ledger-drive.mjs) ----\n${readFileSync(join(src, 'ledger-drive.scss'), 'utf8')}`);
        applied++;
    }
}

console.log(`ledger-drive: ${applied} changes, ${skipped} skipped`);
