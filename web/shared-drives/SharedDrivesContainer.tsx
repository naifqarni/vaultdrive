// The Shared drives page: the drives that belong to the organization and not to one person.
// A vaultdrive addition, copied into the Drive app by web/scripts/shared-drives.mjs.
//
// The server keeps the list (GET /drive/organization/volumes, internal/server/org_volumes.go).
// A drive is a volume like "My files", so opening one is Drive's own folder view; this page
// only lists them and, for an organization's administrators, makes new ones. The keys of a new
// drive are made here in the browser, exactly as Drive makes the keys of "My files".
import type { FormEvent } from 'react';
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
import { IcPlus } from '@proton/icons/icons/IcPlus';
import { useSharingModal } from '@proton/drive/modals/sharingModal';
import { NodeType, generateNodeUid, getDrivePerNodeType } from '@proton/drive/sdk';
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

type SharedDrive = { VolumeID: string; Name: string; ShareID?: string; LinkID?: string; Holder?: boolean };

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

const SharedDrivesView = () => {
    useAppTitle(c('vd:SharedDrives').t`Shared drives`);
    const api = useApi();
    const [user] = useUser();
    const { navigateToLink } = useDriveNavigation();
    const [drives, setDrives] = useState<SharedDrive[]>([]);
    const [loading, setLoading] = useState(true);
    const [reload, setReload] = useState(0);
    const [newProps, setNewOpen, renderNew] = useModalState();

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
                                {d.Holder && d.LinkID && (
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
                    <p className="text-center color-weak py-8" data-testid="shared-drives-empty">
                        {user.isAdmin
                            ? c('vd:SharedDrives')
                                  .t`No shared drives yet. A shared drive belongs to your organization, not to one person. Create one, open it, and share it with the people who need it.`
                            : c('vd:SharedDrives')
                                  .t`No shared drives yet. Drives your organization shares with you show up here.`}
                    </p>
                )}
            </div>
            {sharingModal}
            {renderNew && <NewDriveModal {...newProps} onCreated={() => setReload((n) => n + 1)} />}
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
