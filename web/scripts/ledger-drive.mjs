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
// 1. File-type icons. Each generated Mime* component is written anew with the same props and
//    sizes: a 26x28 sheet (centred in Proton's square box), the family's fold, and a band with
//    the type. At 16px (Proton's size 4, unless a page draws it larger) the band carries no
//    letters, which would be under 5px tall (ledger-drive.scss).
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
const iconFile = (name, [family, label]) => `/*
 * vaultdrive (web/scripts/ledger-drive.mjs): the Ledger file-type icon for this family.
 */

import React from 'react';

import clsx from '@proton/utils/clsx';

import type { MimeIconComponentProps } from '../component';

export const ${name} = ({ alt, title, size = 4, className, ...rest }: MimeIconComponentProps) => {
    const label = ${JSON.stringify(label)};
    // Long labels are set a little narrower; where the icon is too small to read them, the
    // stylesheet hides them (ledger-drive.scss).
    const showLabel = !!label;
    return (
        <>
            <svg
                role="img"
                viewBox="-1 0 28 28"
                focusable="false"
                aria-hidden="true"
                className={clsx(\`icon-size-\${size}\`, 'ledger-ficon', 'ledger-ficon--${family}', className)}
                {...rest}
            >
                {title ? <title>{title}</title> : null}
                <path className="ledger-ficon-sheet" d="M4.5 1.5h10.5L21.5 8v18.5h-17z" />
                <path className="ledger-ficon-fold" d="M15 1.5V8h6.5z" />
                {label ? <rect className="ledger-ficon-band" x="1" y="14" width="24" height="9.5" rx="1.5" /> : null}
                {showLabel ? (
                    <text
                        className="ledger-ficon-label"
                        x="13"
                        y="21.4"
                        textAnchor="middle"
                        {...(label.length > 4 ? { textLength: 22, lengthAdjust: 'spacingAndGlyphs' } : {})}
                    >
                        {label}
                    </text>
                ) : null}
            </svg>
            {alt ? <span className="sr-only">{alt}</span> : null}
        </>
    );
};
`;
for (const [name, fam] of Object.entries(families)) {
    const file = `packages/file-icons/icons/${name}.tsx`;
    if (!has(file)) {
        console.warn(`ledger-drive: ${file}: not found, icon not replaced`);
        skipped++;
        continue;
    }
    if (read(file).includes('ledger-drive.mjs')) {
        continue;
    }
    if (!read(file).includes(`export const ${name} = (`)) {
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
                    <span data-dark={isDarkTheme ? 1 : 0}>{c('vd:LedgerDrive')
                        .t\`Encrypted on your device. Unless you add a password, the link carries its key, so share it like a password.\`}</span>`,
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
