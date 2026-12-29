#!/usr/bin/env node
// Adds watermarks (docs/watermark.md) to Proton's web apps, with the SDK in sdk/watermark:
//  - Drive's file preview draws the watermark (images and PDFs stamped, everything else overlaid),
//    and reports views and prints (web/watermark/drive/usePreviewWatermark.ts).
//  - Drive's download manager stamps images and PDFs it saves and reports every download
//    (web/watermark/drive/watermark.ts).
//  - The sharing settings dialog gets a Watermark section for the shared item
//    (web/watermark/components/ShareWatermarkSection.tsx).
//  - The Account app's organization page gets the organization's watermark
//    (web/watermark/components/OrgWatermarkSection.tsx).
// The SDK and the components are copied into packages/components/containers/vdWatermark; the
// changes to Proton's own files are a few lines each.
//
// Usage: node web/scripts/watermark.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: watermark.mjs <path-to-WebClients>');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));
const repo = join(here, '../..');

const copyDir = (from, to, filter) => {
    mkdirSync(to, { recursive: true });
    for (const f of readdirSync(from)) {
        if (filter(f)) {
            copyFileSync(join(from, f), join(to, f));
        }
    }
};

const components = join(root, 'packages/components/containers/vdWatermark');
copyDir(join(repo, 'sdk/watermark/src'), join(components, 'sdk'), (f) => f.endsWith('.ts'));
copyDir(join(repo, 'web/watermark/components'), components, (f) => f.endsWith('.tsx'));

// packages/components lists every importable path in its package.json "exports".
const pkgPath = join(root, 'packages/components/package.json');
const pkg = JSON.parse(readFileSync(pkgPath, 'utf8'));
if (pkg.exports && typeof pkg.exports === 'object') {
    Object.assign(pkg.exports, {
        './containers/vdWatermark/sdk': './containers/vdWatermark/sdk/index.ts',
        './containers/vdWatermark/ShareWatermarkSection': './containers/vdWatermark/ShareWatermarkSection.tsx',
        './containers/vdWatermark/OrgWatermarkSection': './containers/vdWatermark/OrgWatermarkSection.tsx',
        './containers/vdWatermark/WatermarkEditor': './containers/vdWatermark/WatermarkEditor.tsx',
    });
    writeFileSync(pkgPath, JSON.stringify(pkg, null, 4) + '\n');
}

let applied = 0;
let skipped = 0;
const patch = (file, from, to, what) => {
    const path = join(root, file);
    if (!existsSync(path)) {
        console.warn(`watermark: ${file} is not in this checkout, ${what} not patched`);
        skipped++;
        return;
    }
    const text = readFileSync(path, 'utf8');
    if (text.includes(to)) {
        return; // already applied
    }
    if (!text.includes(from)) {
        console.warn(`watermark: ${file}: ${what} not patched, the code changed`);
        skipped++;
        return;
    }
    writeFileSync(path, text.replace(from, to));
    applied++;
};

// ---- Drive ----
const drive = join(root, 'applications/drive/src/app');
if (existsSync(drive)) {
    copyDir(join(repo, 'web/watermark/drive'), join(drive, 'vaultdrive/watermark'), (f) => f.endsWith('.ts'));

    const preview = 'applications/drive/src/app/modals/preview/Preview.tsx';
    patch(
        preview,
        "import { usePreviewState } from './usePreviewState';",
        "import { usePreviewState } from './usePreviewState';\nimport { usePreviewWatermark } from '../../vaultdrive/watermark/usePreviewWatermark';",
        'preview import'
    );
    patch(
        preview,
        '    const { sharingModal, showSharingModal } = useSharingModal();\n',
        `    const { sharingModal, showSharingModal } = useSharingModal();
    const vdWatermark = usePreviewWatermark({
        nodeUid: preview.node.nodeUid || nodeUid,
        fileName: preview.node.name,
        mimeType: preview.content.mimeType || preview.node.mediaType,
        contents: preview.content.data,
        rootRef: preview.rootRef,
        streaming: !!preview.content.videoStreaming,
    });
`,
        'preview hook'
    );
    patch(
        preview,
        '                isLoading={preview.isContentLoading}\n',
        '                isLoading={preview.isContentLoading || (!!preview.content.data && vdWatermark.stamping)}\n',
        'preview loading'
    );
    patch(preview, '                contents={preview.content.data}\n', '                contents={vdWatermark.contents}\n', 'preview contents');

    // The public link page of a single file shows it in PartialPreview, not the modal Preview.
    const partial = 'applications/drive/src/app/modals/preview/PartialPreview.tsx';
    patch(
        partial,
        "import { usePreviewState } from './usePreviewState';",
        "import { usePreviewState } from './usePreviewState';\nimport { usePreviewWatermark } from '../../vaultdrive/watermark/usePreviewWatermark';",
        'public file preview import'
    );
    patch(
        partial,
        '    const sheetsEnabled = useFlagsDriveSheet();\n',
        `    const sheetsEnabled = useFlagsDriveSheet();
    const vdWatermark = usePreviewWatermark({
        nodeUid: preview.node.nodeUid || nodeUid,
        fileName: preview.node.name,
        mimeType: preview.content.mimeType || preview.node.mediaType,
        contents: preview.content.data,
        rootRef: preview.rootRef,
        streaming: !!preview.content.videoStreaming,
    });
`,
        'public file preview hook'
    );
    patch(
        partial,
        '                isLoading={preview.isContentLoading}\n',
        '                isLoading={preview.isContentLoading || (!!preview.content.data && vdWatermark.stamping)}\n',
        'public file preview loading'
    );
    patch(partial, '                contents={preview.content.data}\n', '                contents={vdWatermark.contents}\n', 'public file preview contents');

    const dm = 'applications/drive/src/app/modules/download/DownloadManager.ts';
    patch(
        dm,
        "import { fileSaver } from '../../modules/fileSaver/fileSaver';",
        "import { fileSaver } from '../../modules/fileSaver/fileSaver';\nimport { mayStamp, stampDownload } from '../../vaultdrive/watermark/watermark';",
        'download import'
    );
    patch(
        dm,
        `        const stream = bufferToStream(buffer);
        const storageSize = getNodeStorageSize(node);
`,
        `        const vdStamped = await stampDownload(node, getNodeName(node), bufferToStream(buffer), getNodeStorageSize(node));
        const stream = vdStamped.stream;
        const storageSize = vdStamped.size;
`,
        'download from preview'
    );
    patch(
        dm,
        `                .then((streamForSaver) =>
                    fileSaver.saveAsFile(streamForSaver, {
                        downloadId,
                        filename: getNodeName(node),
                        mimeType: DEFAULT_MIME_TYPE,
                        size: storageSize,
                    })
                )`,
        `                .then((streamForSaver) => stampDownload(node, getNodeName(node), streamForSaver, storageSize))
                .then((vdStamped) =>
                    fileSaver.saveAsFile(vdStamped.stream, {
                        downloadId,
                        filename: getNodeName(node),
                        mimeType: DEFAULT_MIME_TYPE,
                        size: vdStamped.size,
                    })
                )`,
        'single file download'
    );
    // A ZIP's length is predicted from the files' sizes (iOS); a stamped file's size changes.
    patch(
        dm,
        `                                  size: node.activeRevision?.claimedSize,`,
        `                                  size: mayStamp(node) ? undefined : node.activeRevision?.claimedSize,`,
        'archive size'
    );
    // Each file inside a ZIP or folder download is stamped and reported like a single download.
    const asg = 'applications/drive/src/app/modules/download/ArchiveStreamGenerator.ts';
    patch(
        asg,
        "import { waitForUnsupportedFileDecision } from './utils/waitForUserDecision';",
        "import { waitForUnsupportedFileDecision } from './utils/waitForUserDecision';\nimport { stampArchiveStream } from '../../vaultdrive/watermark/watermark';",
        'archive import'
    );
    patch(
        asg,
        `            parentPath,
            stream,
            fileModifyTime: getNodeModifiedTime(node),`,
        `            parentPath,
            stream: stampArchiveStream(node, getNodeName(node), stream, claimedSize),
            fileModifyTime: getNodeModifiedTime(node),`,
        'archive stream'
    );
}

// ---- Sharing settings (packages/drive, used by Drive) ----
const settingsModal = 'packages/drive/modals/sharingModal/internal/SharingSettingsModal.tsx';
patch(
    settingsModal,
    "import { useEditorsManageAccessContext } from './useEditorsManageAccess';",
    "import { ShareWatermarkSection } from '@proton/components/containers/vdWatermark/ShareWatermarkSection';\n\nimport { useEditorsManageAccessContext } from './useEditorsManageAccess';",
    'settings import'
);
patch(settingsModal, '    stopSharing: () => Promise<void>;\n}', '    stopSharing: () => Promise<void>;\n    nodeUid?: string;\n}', 'settings prop');
patch(settingsModal, '    stopSharing,\n    onClose,', '    stopSharing,\n    nodeUid,\n    onClose,', 'settings prop use');
patch(
    settingsModal,
    `                    <div
                        className="flex flex-nowrap justify-space-between items-center"
                        data-testid="share-modal-settings-deleteShareSection"`,
    `                    {nodeUid && (
                        <>
                            <ShareWatermarkSection nodeUid={nodeUid} />
                            <hr className="my-5 bg-weak" />
                        </>
                    )}

                    <div
                        className="flex flex-nowrap justify-space-between items-center"
                        data-testid="share-modal-settings-deleteShareSection"`,
    'settings section'
);
patch(
    'packages/drive/modals/sharingModal/internal/SharingModalView.tsx',
    `                showSettingsModal({
                    sharedFileName: fileName,`,
    `                showSettingsModal({
                    nodeUid,
                    sharedFileName: fileName,`,
    'settings node'
);
// A labelled "Watermark" button beside the gear, so the setting is visible from the Share dialog.
patch(
    'packages/drive/modals/sharingModal/internal/SharingModalView.tsx',
    `                        {isSettingsVisible && (
                            <Tooltip title={c('Tooltip').t\`Change shared item settings\`}>{settingsButton}</Tooltip>
                        )}`,
    `                        {isSettingsVisible && (
                            <Button
                                shape="ghost"
                                size="small"
                                className="mr-1"
                                onClick={settingsButton.props.onClick}
                                data-testid="share-modal-watermark"
                            >
                                {c('vd:Watermark').t\`Watermark\`}
                            </Button>
                        )}
                        {isSettingsVisible && (
                            <Tooltip title={c('Tooltip').t\`Change shared item settings\`}>{settingsButton}</Tooltip>
                        )}`,
    'share dialog button'
);

// ---- Organization settings (Account) ----
// A page of its own in the organization part of the settings sidebar, right after
// "Multi-user support", so admins find it by name.
const orgRoutes = 'packages/settings/src/containers/organization/routes.ts';
patch(
    orgRoutes,
    "import { IcBuildings } from '@proton/icons/icons/IcBuildings';",
    "import { IcBuildings } from '@proton/icons/icons/IcBuildings';\nimport { IcFileLines } from '@proton/icons/icons/IcFileLines';",
    'organization icon'
);
patch(
    orgRoutes,
    `                        c('Action').t\`Change password\`,
                    ],
                },
            ],
        },
`,
    `                        c('Action').t\`Change password\`,
                    ],
                },
            ],
        },
        vdWatermark: {
            id: 'vd-watermark-page',
            text: c('vd:Watermark').t\`Watermark\`,
            to: '/watermark',
            icon: IcFileLines,
            available: organizationKeysPageAvailability.organizationKeys,
            subsections: [
                {
                    text: c('vd:Watermark').t\`Watermark\`,
                    id: 'vd-watermark',
                    keywords: [c('vd:Watermark').t\`Watermark\`, c('vd:Watermark').t\`Audit log\`],
                },
            ],
        },
`,
    'organization page'
);
const orgRouter = 'packages/settings/src/containers/organization/OrganizationSettingsRouter.tsx';
patch(orgRouter, `            orgKeys,
            users,`, `            orgKeys,
            vdWatermark,
            users,`, 'organization page name');
patch(
    orgRouter,
    `            {getIsSectionAvailable(users) && (`,
    `            {getIsSectionAvailable(vdWatermark) && (
                <Route path={getSectionPath(path, vdWatermark)}>
                    <PrivateMainSettingsArea config={vdWatermark}>
                        <OrgWatermarkSection />
                    </PrivateMainSettingsArea>
                </Route>
            )}
            {getIsSectionAvailable(users) && (`,
    'organization page route'
);
patch(
    orgRouter,
    "import OrganizationAccountRecoverySection from '@proton/account-recovery/organization/OrganizationAccountRecoverySection';",
    "import OrganizationAccountRecoverySection from '@proton/account-recovery/organization/OrganizationAccountRecoverySection';\nimport OrgWatermarkSection from '@proton/components/containers/vdWatermark/OrgWatermarkSection';",
    'organization import'
);

console.log(`watermark: SDK copied, ${applied} patches applied${skipped ? `, ${skipped} skipped` : ''}`);
if (skipped && process.env.WATERMARK_STRICT === '1') {
    process.exit(1);
}
