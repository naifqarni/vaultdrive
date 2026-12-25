/**
 * vaultdrive (web/scripts/ledger-drive.mjs): the details panel beside the file list (FINAL.md,
 * drive.html). "Details" on one selected item opens it on wide screens instead of Proton's
 * dialog; it then follows the selection until closed, like the info panel of other file apps.
 * It shows who can open the item, the file's facts and its proof lines, all from the same
 * Drive SDK calls the details and sharing dialogs make (getNode, getSharingInfo). Read only:
 * "Manage sharing" opens Proton's sharing dialog, "All details" Proton's details dialog.
 */
import { useEffect, useState, useSyncExternalStore } from 'react';

import { c, msgid } from 'ttag';
import { useShallow } from 'zustand/react/shallow';

import { Button } from '@proton/atoms/Button/Button';
import { useSharingModal } from '@proton/drive/modals/sharingModal';
import { getFormattedNodeLocation, getNodeName } from '@proton/drive/modules/nodes';
import { UploadStatus, uploadManager, useUploadQueueStore } from '@proton/drive/modules/upload';
import type { NodeEntity, ShareResult } from '@proton/drive/sdk';
import { MemberRole, NodeType, getDrive } from '@proton/drive/sdk';
import { getFileIcon } from '@proton/file-icons/getFileIcon';
import { IcCross } from '@proton/icons/icons/IcCross';
import { IcGlobe } from '@proton/icons/icons/IcGlobe';
import { IcLink } from '@proton/icons/icons/IcLink';
import humanSize from '@proton/shared/lib/helpers/humanSize';

import { getMimeTypeDescription } from '../legacy/components/sections/helpers';
import { useDetailsModal } from '../modals/DetailsModal';
import { getAuthorshipStatus } from '../modals/DetailsModal/authorship';
import { useSelectionStore } from '../modules/selection';
import { useFolderStore } from '../sections/folders/useFolder.store';
import { vdFriendlyDate } from './vdDate';

// ---- Open or closed, kept for the session (the panel follows the selection while open). -------
const KEY = 'vd-details-panel';
const listeners = new Set<() => void>();
let open = typeof sessionStorage !== 'undefined' && sessionStorage.getItem(KEY) === '1';
const setOpen = (value: boolean) => {
    open = value;
    try {
        sessionStorage.setItem(KEY, value ? '1' : '0');
    } catch {
        // private mode: the panel just forgets
    }
    listeners.forEach((l) => l());
};
const subscribe = (l: () => void) => {
    listeners.add(l);
    return () => listeners.delete(l);
};
export const useVdDetailsPanelOpen = () => useSyncExternalStore(subscribe, () => open);
/** The panel needs room beside the list: below this width Proton's dialog is used. */
export const vdDetailsPanelFits = () => typeof window !== 'undefined' && window.innerWidth >= 1100;
export const openVdDetailsPanel = () => setOpen(true);

// ---- Data ------------------------------------------------------------------------------------
type Loaded = {
    node: NodeEntity;
    location: string;
    sharing?: ShareResult;
    /** getSharingInfo failed: say so, rather than an empty list that reads as "nobody else". */
    sharingFailed?: boolean;
};

const authorName = (a: NodeEntity['keyAuthor'] | undefined) => {
    if (!a) {
        return c('Title').t`Unknown user`;
    }
    if (a.ok) {
        return a.value ?? c('Title').t`Anonymous user`;
    }
    return a.error?.claimedAuthor ?? c('Title').t`Unknown user`;
};

const roleLabel = (role: MemberRole) => {
    if (role === MemberRole.Admin) {
        return c('vd:LedgerDrive').t`Can manage`;
    }
    if (role === MemberRole.Editor) {
        return c('vd:LedgerDrive').t`Can edit`;
    }
    return c('vd:LedgerDrive').t`Can view`;
};

const Initial = ({ text }: { text: string }) => (
    <span className="vd-dp-avatar" aria-hidden="true">
        {(text.trim()[0] || '?').toUpperCase()}
    </span>
);

const Row = ({ label, children }: { label: string; children: React.ReactNode }) => (
    <div className="vd-dp-row">
        <dt>{label}</dt>
        <dd>{children}</dd>
    </div>
);

export const VdDetailsPanel = () => {
    const isOpen = useVdDetailsPanelOpen();
    const selectedIds = useSelectionStore(useShallow((s) => Array.from(s.selectedItemIds)));
    const uid = selectedIds.length === 1 ? selectedIds[0] : undefined;
    const item = useFolderStore(useShallow((s) => (uid ? s.items.get(uid) : undefined)));
    const [loaded, setLoaded] = useState<Loaded | undefined>();
    const [failed, setFailed] = useState(false);
    const [refresh, setRefresh] = useState(0);
    const { sharingModal, showSharingModal } = useSharingModal();
    const { detailsModal, showDetailsModal } = useDetailsModal();

    useEffect(() => {
        if (!isOpen || !uid) {
            setLoaded(undefined);
            return;
        }
        let cancelled = false;
        setFailed(false);
        const drive = getDrive();
        (async () => {
            const node = await drive.getNode(uid);
            const location = await getFormattedNodeLocation(drive, node);
            // Only the item's managers can read who it is shared with (as in the sharing dialog).
            let sharing: ShareResult | undefined;
            let sharingFailed = false;
            if (node.directRole === MemberRole.Admin && node.isShared) {
                sharing = await drive.getSharingInfo(uid).catch(() => {
                    sharingFailed = true;
                    return undefined;
                });
            }
            if (!cancelled) {
                setLoaded({ node, location, sharing, sharingFailed });
            }
        })().catch(() => {
            if (!cancelled) {
                setFailed(true);
            }
        });
        return () => {
            cancelled = true;
        };
        // isShared and the modify time: refresh after sharing changes or a new version; refresh:
        // after any dialog closes (the sharing dialog can change the people without isShared).
    }, [isOpen, uid, item?.isShared, item?.isSharedPublicly, item?.fileModifyTime?.valueOf(), refresh]);

    useEffect(() => {
        if (!isOpen) {
            setFailed(false);
            return;
        }
        let dialogs = document.querySelectorAll('.modal-two').length;
        const observer = new MutationObserver(() => {
            const now = document.querySelectorAll('.modal-two').length;
            if (now < dialogs) {
                setRefresh((n) => n + 1);
            }
            dialogs = now;
        });
        observer.observe(document.body, { childList: true, subtree: true });
        return () => observer.disconnect();
    }, [isOpen]);

    if (!isOpen || !vdDetailsPanelFits()) {
        return null;
    }

    const close = (
        <Button
            icon
            shape="ghost"
            size="small"
            className="vd-dp-close"
            onClick={() => setOpen(false)}
            title={c('Action').t`Close`}
            data-testid="vd-details-panel:close"
        >
            <IcCross alt={c('Action').t`Close`} />
        </Button>
    );

    if (!uid || !item) {
        return (
            <aside className="vd-details-panel" aria-label={c('Action').t`Details`} data-testid="vd-details-panel">
                <div className="vd-dp-head">
                    <div className="vd-dp-title">{c('Action').t`Details`}</div>
                    {close}
                </div>
                <p className="vd-dp-hint">
                    {selectedIds.length > 1
                        ? c('vd:LedgerDrive').t`Select one item to see its details.`
                        : c('vd:LedgerDrive').t`Select a file or folder to see who can open it and its details.`}
                </p>
            </aside>
        );
    }

    const node = loaded?.node.uid === uid ? loaded.node : undefined;
    const Icon = getFileIcon(item.isFile ? item.mimeType : 'Folder');
    const name = node ? getNodeName(node) : item.name;
    const proof = node && node.type === NodeType.File ? getAuthorshipStatus(node) : undefined;
    const sharing = loaded?.node.uid === uid ? loaded.sharing : undefined;
    const isManager = node?.directRole === MemberRole.Admin;
    // The same figure as the list's Size column.
    const size = humanSize({ bytes: item.size });
    const h = (
        <bdi key="h" dir="ltr" className="ledger-v">
            {window.location.host}
        </bdi>
    );
    const author = node?.activeRevision?.contentAuthor ?? node?.keyAuthor;
    const anonymous = !!author && author.ok && author.value === null;
    const people = sharing
        ? [
              ...sharing.members.map((m) => ({ key: m.uid, email: m.inviteeEmail, role: m.role, pending: false })),
              ...sharing.protonInvitations.map((m) => ({ key: m.uid, email: m.inviteeEmail, role: m.role, pending: true })),
              ...sharing.nonProtonInvitations.map((m) => ({ key: m.uid, email: m.inviteeEmail, role: m.role, pending: true })),
          ]
        : [];

    return (
        <aside className="vd-details-panel" aria-label={c('Action').t`Details`} data-testid="vd-details-panel">
            <div className="vd-dp-head">
                <Icon size={8} className="vd-dp-icon" alt="" />
                <div className="vd-dp-name">
                    <div className="vd-dp-title text-ellipsis" title={name}>
                        <bdi>{name}</bdi>
                    </div>
                    <div className="vd-dp-sub">
                        {item.isFile
                            ? [getMimeTypeDescription(node?.mediaType ?? item.mimeType), item.size ? size : '']
                                  .filter(Boolean)
                                  .join(' · ')
                            : c('vd:LedgerDrive').t`Folder`}
                    </div>
                </div>
                {close}
            </div>

            {failed ? (
                <p className="vd-dp-hint">{c('vd:LedgerDrive').t`The details could not be loaded. Try again.`}</p>
            ) : (
                <>
                    <section className="vd-dp-section" data-testid="vd-details-panel:access">
                        <h3>{c('vd:LedgerDrive').t`Who can open this`}</h3>
                        {node && isManager ? (
                            <ul className="vd-dp-people">
                                <li>
                                    <Initial text={c('vd:LedgerDrive').t`You`} />
                                    <span className="vd-dp-person">{c('vd:LedgerDrive').t`You`}</span>
                                    <span className="vd-dp-role">{roleLabel(MemberRole.Admin)}</span>
                                </li>
                                {people.map((p) => (
                                    <li key={p.key}>
                                        <Initial text={p.email} />
                                        <span className="vd-dp-person">
                                            <bdi className="email">{p.email}</bdi>
                                            {p.pending ? <small>{c('vd:LedgerDrive').t`Invited`}</small> : null}
                                        </span>
                                        <span className="vd-dp-role">{roleLabel(p.role)}</span>
                                    </li>
                                ))}
                                {sharing?.urlAccess ? (
                                    <li>
                                        <span className="vd-dp-avatar is-link" aria-hidden="true">
                                            {sharing.urlAccess.customPassword ? <IcLink /> : <IcGlobe />}
                                        </span>
                                        <span className="vd-dp-person">
                                            {c('vd:LedgerDrive').t`Anyone with the link`}
                                            <small>
                                                {sharing.urlAccess.expirationTime
                                                    ? (() => {
                                                          const date = vdFriendlyDate(sharing.urlAccess.expirationTime);
                                                          return c('vd:LedgerDrive').t`Ends ${date}`;
                                                      })()
                                                    : c('vd:LedgerDrive').t`No end date`}
                                                {sharing.urlAccess.customPassword
                                                    ? ` · ${c('vd:LedgerDrive').t`Password set`}`
                                                    : ''}
                                            </small>
                                        </span>
                                        <span className="vd-dp-role">{roleLabel(sharing.urlAccess.role)}</span>
                                    </li>
                                ) : null}
                                {loaded?.sharingFailed ? (
                                    <li className="vd-dp-only">{c('vd:LedgerDrive').t`Couldn't load who has access.`}</li>
                                ) : null}
                                {!node.isShared ? (
                                    <li className="vd-dp-only">
                                        {c('vd:LedgerDrive')
                                            .t`Not shared directly. People with access to a folder above it can also open it.`}
                                    </li>
                                ) : null}
                            </ul>
                        ) : node ? (
                            <p className="vd-dp-hint">
                                {c('vd:LedgerDrive').t`Shared with you. Its owner decides who else can open it.`}
                            </p>
                        ) : (
                            <p className="vd-dp-hint">{c('Info').t`Loading`}</p>
                        )}
                        {node && isManager ? (
                            <Button
                                size="small"
                                shape="outline"
                                className="vd-dp-manage"
                                onClick={() => showSharingModal({ nodeUid: uid, drive: getDrive() })}
                                data-testid="vd-details-panel:manage-sharing"
                            >
                                {c('vd:LedgerDrive').t`Manage sharing`}
                            </Button>
                        ) : null}
                    </section>

                    <section className="vd-dp-section">
                        <h3>{item.isFile ? c('vd:LedgerDrive').t`File` : c('vd:LedgerDrive').t`Folder`}</h3>
                        <dl className="vd-dp-facts">
                            {loaded?.location ? (
                                <Row label={c('Title').t`Location`}>
                                    <bdi>{loaded.location}</bdi>
                                </Row>
                            ) : null}
                            {node ? (
                                <Row label={c('vd:LedgerDrive').t`Created by`}>
                                    <bdi className="email">{authorName(node.keyAuthor)}</bdi>
                                </Row>
                            ) : null}
                            <Row label={c('Title').t`Modified`}>{vdFriendlyDate(item.fileModifyTime)}</Row>
                            {node ? <Row label={c('vd:LedgerDrive').t`Created`}>{vdFriendlyDate(node.creationTime)}</Row> : null}
                            {item.isFile && item.size ? (
                                <Row label={c('Title').t`Size`}>{size}</Row>
                            ) : null}
                        </dl>
                        <Button
                            size="small"
                            shape="ghost"
                            className="vd-dp-more"
                            onClick={() => showDetailsModal({ nodeUid: uid })}
                            data-testid="vd-details-panel:all-details"
                        >
                            {c('vd:LedgerDrive').t`All details`}
                        </Button>
                    </section>

                    <section className="vd-dp-section" data-testid="vd-details-panel:proof">
                        <h3>{c('vd:LedgerDrive').t`Proof`}</h3>
                        {proof && anonymous ? (
                            <p className="vd-dp-proof">
                                <span className="dot is-quiet" aria-hidden="true" />
                                <span>
                                    <strong>{c('vd:LedgerDrive').t`No signature`}</strong>
                                    <span className="why">
                                        {c('vd:LedgerDrive').t`Uploaded anonymously, so there is no signature to check.`}
                                    </span>
                                </span>
                            </p>
                        ) : proof ? (
                            <p className={proof.ok ? 'vd-dp-proof is-ok' : 'vd-dp-proof is-bad'}>
                                <span className="dot" aria-hidden="true" />
                                <span>
                                    <strong>
                                        {proof.ok
                                            ? c('vd:LedgerDrive').t`Signature verified`
                                            : c('vd:LedgerDrive').t`Signature problem`}
                                    </strong>
                                    <span className="why">{proof.message}</span>
                                </span>
                            </p>
                        ) : null}
                        <p className="vd-dp-proof">
                            <span className="dot is-quiet" aria-hidden="true" />
                            <span>
                                <strong>{c('vd:LedgerDrive').t`End-to-end encrypted`}</strong>
                                <span className="why">
                                    {c('vd:LedgerDrive').jt`${h} stores it but can't read its contents or name.`}
                                </span>
                            </span>
                        </p>
                    </section>
                </>
            )}
            {sharingModal}
            {detailsModal}
        </aside>
    );
};

/**
 * Under the list: how many folders and files this folder holds and their size (FINAL.md,
 * drive.html). Counted from the items the list already has; nothing is fetched.
 */
export const VdListFooter = () => {
    const items = useFolderStore(useShallow((s) => Array.from(s.items.values())));
    const visible = items.filter((i) => !i.trashed);
    if (!visible.length) {
        return null;
    }
    const folders = visible.filter((i) => !i.isFile).length;
    const files = visible.length - folders;
    const bytes = visible.reduce((sum, i) => sum + (i.isFile ? i.size || 0 : 0), 0);
    const size = humanSize({ bytes });
    return (
        <div className="vd-list-footer" data-testid="vd-list-footer">
            <span>{c('vd:LedgerDrive').ngettext(msgid`${folders} folder`, `${folders} folders`, folders)}</span>
            <span>{c('vd:LedgerDrive').ngettext(msgid`${files} file`, `${files} files`, files)}</span>
            {files ? <span>{c('vd:LedgerDrive').t`${size} in this folder`}</span> : null}
        </div>
    );
};

/**
 * Uploads into this folder, as rows under the list while they run (FINAL.md, drive.html): the
 * name, "Encrypting on this device as it uploads", the share sent so far, and Cancel. Read from
 * the upload queue the transfer panel uses; Cancel is the upload manager's own.
 */
const RUNNING = new Set<UploadStatus>([
    UploadStatus.Pending,
    UploadStatus.Preparing,
    UploadStatus.Waiting,
    UploadStatus.InProgress,
    UploadStatus.PausedServer,
]);

export const VdUploadRows = () => {
    const folderUid = useFolderStore((s) => s.folder?.uid);
    const rows = useUploadQueueStore(
        useShallow((s) =>
            Array.from(s.queue.values()).filter(
                (e) =>
                    e.type === NodeType.File &&
                    'parentUid' in e &&
                    e.parentUid === folderUid &&
                    RUNNING.has(e.status)
            )
        )
    );
    if (!folderUid || !rows.length) {
        return null;
    }
    return (
        <div className="vd-upload-rows" data-testid="vd-upload-rows">
            {rows.map((e) => {
                const total = 'clearTextExpectedSize' in e ? e.clearTextExpectedSize : 0;
                const sent = 'uploadedBytes' in e ? e.uploadedBytes : 0;
                const pct = total ? Math.min(100, Math.round((sent / total) * 100)) : 0;
                const mime = 'file' in e ? e.file.type : '';
                const Icon = getFileIcon(mime);
                return (
                    <div className="vd-upload-row" key={e.uploadId}>
                        <Icon className="vd-upload-icon" alt="" />
                        <span className="vd-upload-text">
                            <span className="vd-upload-name text-ellipsis" title={e.name}>
                                <bdi>{e.name}</bdi>
                            </span>
                            <span className="vd-upload-what text-ellipsis">
                                {c('vd:LedgerDrive').t`Encrypting on this device as it uploads`}
                            </span>
                        </span>
                        <progress className="vd-upload-bar" value={pct} max={100} aria-label={e.name} />
                        <span className="vd-upload-pct">{`${pct}%`}</span>
                        <Button
                            icon
                            shape="ghost"
                            size="small"
                            onClick={() => uploadManager.cancel([e.uploadId])}
                            title={c('Action').t`Cancel`}
                        >
                            <IcCross alt={c('Action').t`Cancel`} />
                        </Button>
                    </div>
                );
            })}
        </div>
    );
};
