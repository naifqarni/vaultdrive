// The Shared drives page: the drives that belong to the organization and not to one person.
// A vaultdrive addition, copied into the Drive app by web/scripts/shared-drives.mjs.
//
// The server keeps the list (GET /drive/organization/volumes, internal/server/org_volumes.go).
// A drive is a volume like "My files", so opening one is Drive's own folder view; this page
// only lists them and, for an organization's administrators, makes, renames and deletes them. The
// keys of a new drive are made here in the browser, exactly as Drive makes the keys of "My files";
// a new name for a drive is encrypted here too, to the drive's share key, as Drive encrypts the
// name of any folder at the top of a share.
import type { CSSProperties, FormEvent } from 'react';
import { useCallback, useEffect, useState } from 'react';
import { Navigate, Route, Routes } from 'react-router-dom-v5-compat';

import { c } from 'ttag';

import { useUser } from '@proton/account/user/hooks';
import { useApi } from '@proton/app-context/useApi';
import { CryptoProxy } from '@protontech/crypto';
import { useNotifications } from '@proton/app-context/useNotifications';
import { Button } from '@proton/atoms/Button/Button';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import ModalTwo from '@proton/components/components/modalTwo/Modal';
import ModalTwoContent from '@proton/components/components/modalTwo/ModalContent';
import ModalTwoFooter from '@proton/components/components/modalTwo/ModalFooter';
import ModalTwoHeader from '@proton/components/components/modalTwo/ModalHeader';
import useModalState from '@proton/components/components/modalTwo/useModalState';
import { InputField } from '@proton/components/components/v2/field/InputField';
import useAppTitle from '@proton/components/hooks/useAppTitle';
import { IcFolders } from '@proton/icons/icons/IcFolders';
import { IcPen } from '@proton/icons/icons/IcPen';
import { IcPlus } from '@proton/icons/icons/IcPlus';
import { IcTrash } from '@proton/icons/icons/IcTrash';
import { IcTrashClock } from '@proton/icons/icons/IcTrashClock';
import { useSharingModal } from '@proton/drive/modals/sharingModal';
import { getNodeName, isMissingNode } from '@proton/drive/modules/nodes';
import { NodeType, generateNodeUid, getDrive, getDrivePerNodeType } from '@proton/drive/sdk';
import { IcUserPlus } from '@proton/icons/icons/IcUserPlus';
import {
    encryptName,
    encryptPassphrase,
    generateNodeHashKey,
    generateNodeKeys,
    generateShareKeys,
} from '@proton/shared/lib/keys/driveKeys';

import useDriveNavigation from '../legacy/hooks/drive/useNavigate';
import { useDriveCrypto } from '../legacy/store/_crypto';
import { ToolbarRow } from '../statelessComponents/ToolbarRow/ToolbarRow';
import { VdEmptyMark } from '../vaultdrive/VdDriveLook';

type SharedDrive = { VolumeID: string; Name: string; ShareID?: string; LinkID?: string; Holder?: boolean; Manager?: boolean };

const GiB = 1024 ** 3;

const NewDriveModal = ({ onCreated, ...modalProps }: { onCreated: () => void; onClose?: () => void; open?: boolean }) => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const { getPrimaryAddressKey } = useDriveCrypto();
    const [name, setName] = useState('');
    const [size, setSize] = useState('10');
    const [busy, setBusy] = useState(false);

    const submit = async (e: FormEvent) => {
        e.preventDefault();
        const gb = Number(size);
        if (!name.trim() || !Number.isFinite(gb) || gb <= 0) {
            return;
        }
        setBusy(true);
        try {
            const { address, privateKey, addressKeyID } = await getPrimaryAddressKey();
            // Like the volume bootstrap the apps do for "My files", with two
            // differences: the root folder carries the drive's name, and the
            // share passphrase is also encrypted to the root folder's key, as
            // it is for any shared folder. That second one is what lets the
            // Share dialog, and later other administrators, manage the drive.
            // The folder's key comes first, since the share passphrase is
            // encrypted to it; its own passphrase is then encrypted to the share.
            const folder = await generateNodeKeys(privateKey);
            const folderPrivateKey = folder.privateKey;
            const FolderKey = folder.NodeKey;
            const {
                privateKey: sharePrivateKey,
                NodeKey: ShareKey,
                NodePassphrase: SharePassphrase,
                NodePassphraseSignature: SharePassphraseSignature,
            } = await generateShareKeys(folderPrivateKey, privateKey);
            const { data: folderPassphrase } = await CryptoProxy.decryptMessage({
                armoredMessage: folder.NodePassphrase,
                decryptionKeys: privateKey,
            });
            const { NodePassphrase: FolderPassphrase, NodePassphraseSignature: FolderPassphraseSignature } =
                await encryptPassphrase(sharePrivateKey, privateKey, folderPassphrase);
            const FolderName = await encryptName(name.trim(), sharePrivateKey, privateKey);
            const { NodeHashKey: FolderHashKey } = await generateNodeHashKey(folderPrivateKey, folderPrivateKey);
            await api({
                url: 'drive/organization/volumes',
                method: 'post',
                data: {
                    AddressID: address.ID,
                    AddressKeyID: addressKeyID,
                    FolderHashKey,
                    ShareKey,
                    SharePassphrase,
                    SharePassphraseSignature,
                    FolderName,
                    FolderKey,
                    FolderPassphrase,
                    FolderPassphraseSignature,
                    VolumeName: name.trim(),
                    MaxSpace: Math.round(gb * GiB),
                },
            });
            createNotification({ text: c('vd:SharedDrives').t`Shared drive created` });
            onCreated();
            modalProps.onClose?.();
        } finally {
            setBusy(false);
        }
    };

    return (
        <ModalTwo as="form" size="small" onSubmit={submit} {...modalProps}>
            <ModalTwoHeader title={c('vd:SharedDrives').t`New shared drive`} />
            <ModalTwoContent>
                <InputField
                    autoFocus
                    label={c('vd:SharedDrives').t`Name`}
                    value={name}
                    maxLength={255}
                    onValue={setName}
                    data-testid="shared-drive-name"
                />
                <InputField
                    label={c('vd:SharedDrives').t`Storage (GB)`}
                    type="number"
                    min={1}
                    value={size}
                    onValue={setSize}
                    assistiveText={c('vd:SharedDrives').t`Taken from your organization's storage.`}
                    data-testid="shared-drive-size"
                />
            </ModalTwoContent>
            <ModalTwoFooter>
                <Button onClick={modalProps.onClose}>{c('vd:SharedDrives').t`Cancel`}</Button>
                <Button color="norm" type="submit" loading={busy} data-testid="shared-drive-create">
                    {c('vd:SharedDrives').t`Create`}
                </Button>
            </ModalTwoFooter>
        </ModalTwo>
    );
};

// The modals' props, as useModalState hands them over.
type ModalProps = { onClose?: () => void; open?: boolean };

const RenameDriveModal = ({ drive, onDone, ...modalProps }: { drive: SharedDrive; onDone: () => void } & ModalProps) => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const { getPrivateAddressKeys, getOwnAddressAndPrimaryKeys } = useDriveCrypto();
    const [name, setName] = useState(drive.Name);
    const [busy, setBusy] = useState(false);

    const submit = async (e: FormEvent) => {
        e.preventDefault();
        const newName = name.trim();
        if (!newName || newName === drive.Name) {
            modalProps.onClose?.();
            return;
        }
        setBusy(true);
        try {
            // The drive's root folder is the top of its share, so its name is encrypted to the
            // share key, which the caller's address key opens.
            const share = await api<{ Key: string; Passphrase: string; AddressID: string }>({
                url: `drive/shares/${drive.ShareID}`,
                method: 'get',
            });
            const { data: passphrase } = await CryptoProxy.decryptMessage({
                armoredMessage: share.Passphrase,
                decryptionKeys: await getPrivateAddressKeys(share.AddressID),
            });
            const shareKey = await CryptoProxy.importPrivateKey({ armoredKey: share.Key, passphrase });
            const { address, privateKey } = await getOwnAddressAndPrimaryKeys(share.AddressID);
            await api({
                url: `drive/organization/volumes/${drive.VolumeID}`,
                method: 'put',
                data: {
                    VolumeName: newName,
                    Name: await encryptName(newName, shareKey, privateKey),
                    NameSignatureEmail: address.Email,
                },
            });
            createNotification({ text: c('vd:SharedDrives').t`Shared drive renamed` });
            onDone();
            modalProps.onClose?.();
        } finally {
            setBusy(false);
        }
    };

    return (
        <ModalTwo as="form" size="small" onSubmit={submit} {...modalProps}>
            <ModalTwoHeader title={c('vd:SharedDrives').t`Rename shared drive`} />
            <ModalTwoContent>
                <InputField
                    autoFocus
                    label={c('vd:SharedDrives').t`Name`}
                    value={name}
                    maxLength={255}
                    onValue={setName}
                    data-testid="shared-drive-rename-name"
                />
            </ModalTwoContent>
            <ModalTwoFooter>
                <Button onClick={modalProps.onClose}>{c('vd:SharedDrives').t`Cancel`}</Button>
                <Button color="norm" type="submit" loading={busy} data-testid="shared-drive-rename-save">
                    {c('vd:SharedDrives').t`Rename`}
                </Button>
            </ModalTwoFooter>
        </ModalTwo>
    );
};

const DeleteDriveModal = ({ drive, onDone, ...modalProps }: { drive: SharedDrive; onDone: () => void } & ModalProps) => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [busy, setBusy] = useState(false);
    const name = drive.Name;

    const remove = async () => {
        setBusy(true);
        try {
            await api({ url: `drive/organization/volumes/${drive.VolumeID}`, method: 'delete' });
            createNotification({ text: c('vd:SharedDrives').t`Shared drive deleted` });
            onDone();
            modalProps.onClose?.();
        } finally {
            setBusy(false);
        }
    };

    return (
        <ModalTwo size="small" {...modalProps}>
            <ModalTwoHeader title={c('vd:SharedDrives').t`Delete shared drive`} />
            <ModalTwoContent>
                <p className="m-0">
                    {c('vd:SharedDrives')
                        .t`Delete “${name}” and everything in it? Its members lose access and its storage goes back to your organization. This can't be undone.`}
                </p>
            </ModalTwoContent>
            <ModalTwoFooter>
                <Button onClick={modalProps.onClose}>{c('vd:SharedDrives').t`Cancel`}</Button>
                <Button color="danger" loading={busy} onClick={() => void remove()} data-testid="shared-drive-delete-confirm">
                    {c('vd:SharedDrives').t`Delete`}
                </Button>
            </ModalTwoFooter>
        </ModalTwo>
    );
};

// A drive's deleted files. Drive's own Deleted files page lists "My files" only (the SDK reads the
// trash of one volume, the user's own), so what is moved to the trash inside a shared drive is
// listed here, for the administrator who holds the drive, to restore or delete for good.
const DriveTrashModal = ({ drive, ...modalProps }: { drive: SharedDrive } & ModalProps) => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [items, setItems] = useState<{ uid: string; name: string }[]>();
    const [reload, setReload] = useState(0);
    const [busy, setBusy] = useState(false);

    useEffect(() => {
        const ac = new AbortController();
        const load = async () => {
            const uids: string[] = [];
            for (let page = 0; ; page++) {
                const r = await api<{ Trash: { LinkIDs: string[] }[] }>({
                    url: `drive/volumes/${drive.VolumeID}/trash`,
                    method: 'get',
                    params: { Page: page, PageSize: 150 },
                    signal: ac.signal,
                });
                const ids = r.Trash.flatMap((t) => t.LinkIDs);
                uids.push(...ids.map((id) => generateNodeUid(drive.VolumeID, id)));
                if (!ids.length || ids.length < 150) {
                    break;
                }
            }
            const out: { uid: string; name: string }[] = [];
            if (uids.length) {
                for await (const node of getDrive().iterateNodes(uids, ac.signal)) {
                    if (!isMissingNode(node)) {
                        out.push({ uid: node.uid, name: getNodeName(node) });
                    }
                }
            }
            setItems(out.sort((a, b) => a.name.localeCompare(b.name)));
        };
        void load().catch(() => setItems([]));
        return () => ac.abort();
    }, [api, drive.VolumeID, reload]);

    const act = async (uid: string, restore: boolean) => {
        setBusy(true);
        try {
            const results = restore ? getDrive().restoreNodes([uid]) : getDrive().deleteNodes([uid]);
            for await (const r of results) {
                if (!r.ok) {
                    throw r.error;
                }
            }
            createNotification({
                text: restore ? c('vd:SharedDrives').t`Restored` : c('vd:SharedDrives').t`Deleted permanently`,
            });
        } catch (e) {
            createNotification({ type: 'error', text: e instanceof Error ? e.message : String(e) });
        } finally {
            setBusy(false);
            setReload((n) => n + 1);
        }
    };

    const name = drive.Name;
    return (
        <ModalTwo size="medium" {...modalProps}>
            <ModalTwoHeader title={c('vd:SharedDrives').t`Deleted files in ${name}`} />
            <ModalTwoContent>
                {!items ? (
                    <CircleLoader />
                ) : !items.length ? (
                    <p className="color-weak m-0" data-testid="shared-drive-trash-empty">
                        {c('vd:SharedDrives').t`Nothing in the trash of this drive.`}
                    </p>
                ) : (
                    <ul className="unstyled m-0">
                        {items.map((item) => (
                            <li
                                key={item.uid}
                                className="flex flex-nowrap items-center gap-2 py-2 border-bottom border-weak"
                                data-testid="shared-drive-trash-item"
                            >
                                <span className="flex-1 text-ellipsis">{item.name}</span>
                                <Button size="small" disabled={busy} onClick={() => void act(item.uid, true)}>
                                    {c('vd:SharedDrives').t`Restore`}
                                </Button>
                                <Button size="small" color="danger" shape="ghost" disabled={busy} onClick={() => void act(item.uid, false)}>
                                    {c('vd:SharedDrives').t`Delete permanently`}
                                </Button>
                            </li>
                        ))}
                    </ul>
                )}
            </ModalTwoContent>
            <ModalTwoFooter>
                <span />
                <Button onClick={modalProps.onClose}>{c('Action').t`Close`}</Button>
            </ModalTwoFooter>
        </ModalTwo>
    );
};

type OrphanCandidate = { MemberID: string; Email: string; Permissions: number };
type OrphanedShare = {
    ShareID: string;
    Kind: 'drive' | 'share';
    DriveName: string;
    HolderEmail: string;
    HolderState: 'suspended' | 'disabled' | 'removed';
    Candidates: OrphanCandidate[];
};

// Asks before making someone the manager of a share; the server then asks for the password.
const HandOverModal = ({
    share,
    heir,
    onConfirm,
    ...modalProps
}: {
    share: OrphanedShare;
    heir: OrphanCandidate;
    onConfirm: () => Promise<void>;
    onClose?: () => void;
    open?: boolean;
}) => {
    const [busy, setBusy] = useState(false);
    const email = heir.Email;
    const what = share.Kind === 'drive' ? share.DriveName : share.HolderEmail;
    return (
        <ModalTwo size="small" {...modalProps}>
            <ModalTwoHeader title={c('vd:SharedDrives').t`Make ${email} the manager?`} />
            <ModalTwoContent>
                <p className="m-0">
                    {share.Kind === 'drive'
                        ? c('vd:SharedDrives')
                              .t`${email} will be able to share ${what} with anyone and change or remove anyone's access. This is recorded in your organization's audit log.`
                        : c('vd:SharedDrives')
                              .t`${email} will be able to share what ${what} shared with them, and change or remove anyone's access. This is recorded in your organization's audit log.`}
                </p>
            </ModalTwoContent>
            <ModalTwoFooter>
                <Button onClick={modalProps.onClose}>{c('Action').t`Cancel`}</Button>
                <Button
                    color="norm"
                    loading={busy}
                    data-testid="orphaned-share-confirm"
                    onClick={async () => {
                        setBusy(true);
                        try {
                            await onConfirm();
                            modalProps.onClose?.();
                        } catch {
                            // The API layer already showed the error.
                        } finally {
                            setBusy(false);
                        }
                    }}
                >
                    {c('vd:SharedDrives').t`Make manager`}
                </Button>
            </ModalTwoFooter>
        </ModalTwo>
    );
};

// Shares and drives nobody can manage any more, because their owner was suspended, disabled or
// removed (internal/server/share_succession.go). An administrator names one of the remaining
// editors as the new manager. No key moves: that member already has access, and the server
// cannot give access to anyone who does not.
const OrphanedShares = () => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [shares, setShares] = useState<OrphanedShare[]>([]);
    const [choice, setChoice] = useState<Record<string, string>>({});
    const [reload, setReload] = useState(0);
    const [confirmProps, setConfirmOpen, renderConfirm] = useModalState();
    const [pending, setPending] = useState<{ share: OrphanedShare; heir: OrphanCandidate }>();

    useEffect(() => {
        const ac = new AbortController();
        api<{ Shares: OrphanedShare[] }>({
            url: 'drive/v2/organization/orphaned-shares',
            method: 'get',
            signal: ac.signal,
            silence: true,
        })
            .then((r) => setShares(r.Shares))
            .catch(() => undefined);
        return () => ac.abort();
    }, [api, reload]);

    if (!shares.length) {
        return null;
    }
    const state = (s: OrphanedShare) =>
        s.HolderState === 'removed'
            ? c('vd:SharedDrives').t`removed`
            : s.HolderState === 'disabled'
              ? c('vd:SharedDrives').t`disabled`
              : c('vd:SharedDrives').t`suspended`;
    const ask = (s: OrphanedShare) => {
        const memberID = choice[s.ShareID] || s.Candidates[0]?.MemberID;
        const heir = s.Candidates.find((m) => m.MemberID === memberID);
        if (heir) {
            setPending({ share: s, heir });
            setConfirmOpen(true);
        }
    };
    const handOver = async () => {
        if (!pending) {
            return;
        }
        await api({
            url: `drive/v2/shares/${pending.share.ShareID}/members/${pending.heir.MemberID}/succession`,
            method: 'post',
        });
        createNotification({ text: c('vd:SharedDrives').t`The new manager can now share it and change who has access.` });
        setReload((n) => n + 1);
    };

    return (
        <section className="mt-8" data-testid="orphaned-shares">
            <h2 className="text-lg text-semibold mb-1">{c('vd:SharedDrives').t`Needs a new manager`}</h2>
            <p className="color-weak mt-0 mb-2">
                {c('vd:SharedDrives')
                    .t`Nobody can share these or change who has access, because their owner's account was suspended, disabled or removed. Choose a member who already has access to manage them.`}
            </p>
            <ul className="unstyled m-0">
                {shares.map((s) => {
                    const owner = s.HolderEmail;
                    const st = state(s);
                    const what = s.Kind === 'drive' ? s.DriveName : c('vd:SharedDrives').t`A folder or file shared by ${owner}`;
                    return (
                        <li
                            key={s.ShareID}
                            className="flex flex-nowrap items-center gap-2 py-3 border-bottom border-weak"
                            data-testid="orphaned-share"
                        >
                            <IcFolders className="shrink-0 color-weak" />
                            <span className="flex-1 min-w-0">
                                <span className="block text-ellipsis">{what}</span>
                                <span className="block color-weak text-sm text-ellipsis">
                                    {c('vd:SharedDrives').t`Owner ${owner}, ${st}`}
                                </span>
                            </span>
                            {s.Candidates.length ? (
                                <>
                                    <select
                                        className="field w-custom"
                                        style={{ '--w-custom': '16em' } as CSSProperties}
                                        aria-label={c('vd:SharedDrives').t`New manager`}
                                        data-testid="orphaned-share-heir"
                                        value={choice[s.ShareID] || s.Candidates[0].MemberID}
                                        onChange={(e) => setChoice({ ...choice, [s.ShareID]: e.target.value })}
                                    >
                                        {s.Candidates.map((m) => (
                                            <option key={m.MemberID} value={m.MemberID}>
                                                {m.Email}
                                            </option>
                                        ))}
                                    </select>
                                    <Button
                                        size="small"
                                        color="norm"
                                        data-testid="orphaned-share-hand-over"
                                        onClick={() => ask(s)}
                                    >
                                        {c('vd:SharedDrives').t`Make manager`}
                                    </Button>
                                </>
                            ) : (
                                <span className="color-weak text-sm">
                                    {c('vd:SharedDrives').t`Nobody else in your organization has access`}
                                </span>
                            )}
                        </li>
                    );
                })}
            </ul>
            {renderConfirm && pending && (
                <HandOverModal
                    key={pending.share.ShareID}
                    share={pending.share}
                    heir={pending.heir}
                    onConfirm={handOver}
                    {...confirmProps}
                />
            )}
        </section>
    );
};

const SharedDrivesView = () => {
    useAppTitle(c('vd:SharedDrives').t`Shared drives`);
    const api = useApi();
    const [user] = useUser();
    const { navigateToLink } = useDriveNavigation();
    const [drives, setDrives] = useState<SharedDrive[]>([]);
    const [loading, setLoading] = useState(true);
    const [reload, setReload] = useState(0);
    const [newProps, setNewOpen, renderNew] = useModalState();
    const [renameProps, setRenameOpen, renderRename] = useModalState();
    const [deleteProps, setDeleteOpen, renderDelete] = useModalState();
    const [trashProps, setTrashOpen, renderTrash] = useModalState();
    const [target, setTarget] = useState<SharedDrive>();

    const load = useCallback(
        async (signal: AbortSignal) => {
            setLoading(true);
            try {
                const mine = await api<{ Volumes: SharedDrive[] }>({ url: 'drive/organization/volumes', method: 'get', signal });
                const byID = new Map(mine.Volumes.map((d) => [d.VolumeID, d]));
                if (user.isAdmin) {
                    // Administrators also see, by name, the drives they are not a member of.
                    const all = await api<{ Volumes: SharedDrive[] }>({
                        url: 'drive/organization/volumes/admin',
                        method: 'get',
                        signal,
                        silence: true,
                    }).catch(() => ({ Volumes: [] }));
                    for (const d of all.Volumes) {
                        if (!byID.has(d.VolumeID)) {
                            byID.set(d.VolumeID, d);
                        }
                    }
                }
                setDrives([...byID.values()].sort((a, b) => a.Name.localeCompare(b.Name)));
            } finally {
                setLoading(false);
            }
        },
        [api, user.isAdmin]
    );

    useEffect(() => {
        const ac = new AbortController();
        void load(ac.signal).catch(() => undefined);
        return () => ac.abort();
    }, [load, reload]);

    const { sharingModal, showSharingModal } = useSharingModal();

    const open = (drive: SharedDrive) => {
        if (drive.ShareID && drive.LinkID) {
            navigateToLink(drive.ShareID, drive.LinkID, false, '/shared-drives');
        }
    };

    return (
        <>
            <ToolbarRow
                titleArea={<span className="text-strong pl-1">{c('vd:SharedDrives').t`Shared drives`}</span>}
                toolbar={
                    user.isAdmin ? (
                        <Button shape="ghost" size="small" onClick={() => setNewOpen(true)} data-testid="shared-drive-new">
                            <IcPlus className="mr-2" />
                            {c('vd:SharedDrives').t`New shared drive`}
                        </Button>
                    ) : undefined
                }
            />
            <div className="flex-1 overflow-auto px-4 pb-4">
                <ul className="unstyled m-0" data-testid="shared-drives">
                    {drives.map((d) => (
                        <li key={d.VolumeID} className="border-bottom border-weak">
                            <div className="flex items-center gap-2">
                                <button
                                    type="button"
                                    className="flex flex-1 items-center gap-3 py-3 px-2 text-left interactive-pseudo-inset relative"
                                    disabled={!d.ShareID}
                                    onClick={() => open(d)}
                                >
                                    <IcFolders className="shrink-0 color-weak" />
                                    <span className="flex-1 text-ellipsis">{d.Name}</span>
                                    {!d.ShareID && (
                                        <span className="color-weak text-sm">{c('vd:SharedDrives')
                                            .t`You are not a member`}</span>
                                    )}
                                </button>
                                {(d.Holder || d.Manager) && d.LinkID && (
                                    <Button
                                        shape="ghost"
                                        size="small"
                                        data-testid="shared-drive-share"
                                        onClick={() =>
                                            showSharingModal({
                                                nodeUid: generateNodeUid(d.VolumeID, d.LinkID!),
                                                drive: getDrivePerNodeType(NodeType.Folder),
                                            })
                                        }
                                    >
                                        <IcUserPlus className="mr-2" />
                                        {c('vd:SharedDrives').t`Share`}
                                    </Button>
                                )}
                                {d.Holder && (
                                    <Button
                                        shape="ghost"
                                        size="small"
                                        icon
                                        title={c('vd:SharedDrives').t`Deleted files`}
                                        data-testid="shared-drive-trash"
                                        onClick={() => {
                                            setTarget(d);
                                            setTrashOpen(true);
                                        }}
                                    >
                                        <IcTrashClock alt={c('vd:SharedDrives').t`Deleted files`} />
                                    </Button>
                                )}
                                {d.Holder && user.isAdmin && (
                                    <>
                                        <Button
                                            shape="ghost"
                                            size="small"
                                            icon
                                            title={c('vd:SharedDrives').t`Rename`}
                                            data-testid="shared-drive-rename"
                                            onClick={() => {
                                                setTarget(d);
                                                setRenameOpen(true);
                                            }}
                                        >
                                            <IcPen alt={c('vd:SharedDrives').t`Rename`} />
                                        </Button>
                                        <Button
                                            shape="ghost"
                                            size="small"
                                            icon
                                            title={c('vd:SharedDrives').t`Delete`}
                                            data-testid="shared-drive-delete"
                                            onClick={() => {
                                                setTarget(d);
                                                setDeleteOpen(true);
                                            }}
                                        >
                                            <IcTrash alt={c('vd:SharedDrives').t`Delete`} />
                                        </Button>
                                    </>
                                )}
                            </div>
                        </li>
                    ))}
                </ul>
                {loading && (
                    <div className="flex justify-center py-4">
                        <CircleLoader />
                    </div>
                )}
                {!loading && !drives.length && (
                    <div className="vd-empty" data-testid="shared-drives-empty">
                        <VdEmptyMark />
                        <h3 className="vd-empty-title">{c('vd:SharedDrives').t`No shared drives yet`}</h3>
                        <p className="vd-empty-text">
                            {user.isAdmin
                                ? c('vd:SharedDrives')
                                      .t`A shared drive belongs to your organization, not to one person. Create one, open it, and share it with the people who need it.`
                                : c('vd:SharedDrives').t`Drives your organization shares with you show up here.`}
                        </p>
                    </div>
                )}
                {user.isAdmin && <OrphanedShares />}
            </div>
            {sharingModal}
            {renderNew && <NewDriveModal {...newProps} onCreated={() => setReload((n) => n + 1)} />}
            {renderRename && target && (
                <RenameDriveModal key={target.VolumeID} drive={target} {...renameProps} onDone={() => setReload((n) => n + 1)} />
            )}
            {renderTrash && target && <DriveTrashModal key={target.VolumeID} drive={target} {...trashProps} />}
            {renderDelete && target && (
                <DeleteDriveModal key={target.VolumeID} drive={target} {...deleteProps} onDone={() => setReload((n) => n + 1)} />
            )}
        </>
    );
};

const SharedDrivesContainer = () => (
    <Routes>
        <Route path="" element={<SharedDrivesView />} />
        <Route path="*" element={<Navigate to="/shared-drives" replace />} />
    </Routes>
);

export default SharedDrivesContainer;
