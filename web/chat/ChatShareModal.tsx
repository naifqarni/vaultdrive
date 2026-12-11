// Share from Drive, in Conversations: pick a Drive file or folder, see who gets access, then
// share it the Drive way and post a link to it in the room. A vaultdrive addition, copied into
// the Drive app by web/scripts/chat.mjs and opened by ChatHost (ChatContainer.tsx) when the
// chat composer's Drive button asks (vd-chat-share).
//
// Nothing is copied into chat. The room's people are invited to the item as viewers with the
// Drive SDK, the same end-to-end encrypted invitation as Drive's own Share dialog; the server
// applies the organization's sharing rules to each invitation and audits it
// (drive.share_invite). People who already have access keep the access they have. The room's
// chat accounts become Drive people through POST /drive/v2/chat/recipients, which leaves out
// anyone the person may not share with; posting the link is audited too
// (POST /drive/v2/chat/shares/{volumeID}/{linkID}, chat.file_share). docs/chat.md.
import { useCallback, useEffect, useState } from 'react';

import { c, msgid } from 'ttag';

import { useApi } from '@proton/app-context/useApi';
import { Button } from '@proton/atoms/Button/Button';
import Alert from '@proton/components/components/alert/Alert';
import ModalTwo from '@proton/components/components/modalTwo/Modal';
import ModalTwoContent from '@proton/components/components/modalTwo/ModalContent';
import ModalTwoFooter from '@proton/components/components/modalTwo/ModalFooter';
import ModalTwoHeader from '@proton/components/components/modalTwo/ModalHeader';
import type { DirectoryTreeItem } from '@proton/drive/components/DirectoryTree/DirectoryTree';
import { DirectoryTreeRoot } from '@proton/drive/components/DirectoryTree/DirectoryTree';
import { handleSdkError } from '@proton/drive/legacy/errorHandling';
import ModalContentLoader from '@proton/drive/modals/modalUtils/ModalContentLoader';
import { directoryTreeFactory } from '@proton/drive/modules/directoryTree';
import { MemberRole, getDrive, splitNodeUid } from '@proton/drive/sdk';

const NOT_ITEMS = new Set(['files-root', 'devices-root', 'shares-root', 'device']);
const useChatShareTree = directoryTreeFactory();

type Recipient = { UserID: string; Email: string; Name: string };

export type ChatShareRequest = { roomId: string; roomName: string; members: string[] };
export type ChatShared = { name: string; url: string; folder: boolean };

export const ChatShareModal = ({
    request,
    onClose,
    onShared,
}: {
    request: ChatShareRequest;
    onClose: () => void;
    onShared: (shared: ChatShared) => void;
}) => {
    const api = useApi();
    const { initializeTree, toggleExpand, treeRoots } = useChatShareTree('vdChatShare', { hideSharedWithMe: true });
    const [treeLoaded, setTreeLoaded] = useState(false);
    const [people, setPeople] = useState<{ recipients: Recipient[]; left: number } | null>(null);
    const [selected, setSelected] = useState<DirectoryTreeItem | null>(null);
    const [step, setStep] = useState<'pick' | 'confirm'>('pick');
    const [busy, setBusy] = useState(false);

    useEffect(() => {
        initializeTree()
            .then(() => setTreeLoaded(true))
            .catch(handleSdkError);
    }, [initializeTree]);

    useEffect(() => {
        api<{ Recipients: Recipient[]; Unknown: string[] }>({
            url: 'drive/v2/chat/recipients',
            method: 'post',
            data: { UserIDs: request.members },
        })
            .then((res) => setPeople({ recipients: res.Recipients || [], left: (res.Unknown || []).length }))
            .catch(() => setPeople({ recipients: [], left: request.members.length }));
    }, [request]);

    const onSelect = useCallback((_: string, item: DirectoryTreeItem) => {
        if (!NOT_ITEMS.has(item.type)) {
            setSelected(item);
        }
    }, []);

    const share = async () => {
        if (!selected || !people || !people.recipients.length) {
            return;
        }
        setBusy(true);
        try {
            const drive = getDrive();
            const nodeUid = selected.nodeUid;
            // Whoever already has access keeps it as it is (an editor stays an editor).
            const info = await drive.getSharingInfo(nodeUid).catch(() => undefined);
            const has = new Set<string>();
            for (const m of [
                ...(info?.members || []),
                ...(info?.protonInvitations || []),
                ...(info?.nonProtonInvitations || []),
            ]) {
                has.add(String(m.inviteeEmail).toLowerCase());
            }
            const invite = people.recipients.filter((r) => !has.has(r.Email.toLowerCase()));
            if (invite.length) {
                await drive.shareNode(nodeUid, {
                    users: invite.map((r) => ({ email: r.Email, role: MemberRole.Viewer })),
                });
            }
            const { volumeId, nodeId } = splitNodeUid(nodeUid);
            await api({
                url: `drive/v2/chat/shares/${volumeId}/${nodeId}`,
                method: 'post',
                data: { RoomID: request.roomId, Recipients: people.recipients.length },
            });
            onShared({
                name: selected.name,
                // Accepts the person's invitation to it on the way (web/scripts/chat.mjs).
                url: `${window.location.origin}/${volumeId}/${nodeId}?invitation=chat`,
                folder: selected.type === 'folder' || selected.expandable,
            });
            onClose();
        } catch (e) {
            handleSdkError(e, { fallbackMessage: c('vd:Chat').t`Could not share this item`, showNotification: true });
        } finally {
            setBusy(false);
        }
    };

    const name = selected?.name || '';
    const room = request.roomName;
    const n = people?.recipients.length || 0;
    const left = people?.left || 0;

    return (
        <ModalTwo open onClose={onClose} size="large">
            <ModalTwoHeader
                title={step === 'pick' ? c('vd:Chat').t`Share from Drive` : c('vd:Chat').t`Share "${name}"?`}
                closeButtonProps={{ disabled: busy }}
            />
            <ModalTwoContent>
                {step === 'pick' &&
                    (treeLoaded ? (
                        <>
                            <Alert className="mb-4">
                                {c('vd:Chat')
                                    .t`Pick a file or folder. The people in ${room} get access to it in Drive, and a link to it is posted in the conversation.`}
                            </Alert>
                            <DirectoryTreeRoot
                                roots={treeRoots}
                                toggleExpand={toggleExpand}
                                selectedTreeId={selected?.treeItemId}
                                onSelect={onSelect}
                            />
                        </>
                    ) : (
                        <ModalContentLoader>{c('vd:Chat').t`Loading your files`}</ModalContentLoader>
                    ))}
                {step === 'confirm' && (
                    <>
                        {n > 0 ? (
                            <p className="mt-0">
                                {c('vd:Chat').ngettext(
                                    msgid`${n} person in ${room} will be able to view "${name}" in Drive:`,
                                    `${n} people in ${room} will be able to view "${name}" in Drive:`,
                                    n
                                )}
                            </p>
                        ) : (
                            <Alert type="warning">
                                {c('vd:Chat').t`No one in ${room} can be given access to this item.`}
                            </Alert>
                        )}
                        <ul className="unstyled my-2" data-testid="vd-chat-share-people">
                            {people?.recipients.map((r) => (
                                <li key={r.UserID} className="py-1">
                                    <strong>{r.Name}</strong> <span className="color-weak">{r.Email}</span>
                                </li>
                            ))}
                        </ul>
                        {left > 0 && (
                            <p className="color-weak">
                                {c('vd:Chat').ngettext(
                                    msgid`${left} person is left out: not on Drive, or outside who your organization lets you share with.`,
                                    `${left} people are left out: not on Drive, or outside who your organization lets you share with.`,
                                    left
                                )}
                            </p>
                        )}
                        <p className="color-weak mb-0">
                            {c('vd:Chat')
                                .t`They can view it, not change it. You can change or remove their access any time from Share in Drive.`}
                        </p>
                    </>
                )}
            </ModalTwoContent>
            <ModalTwoFooter>
                {step === 'pick' ? (
                    <>
                        <Button onClick={onClose}>{c('Action').t`Cancel`}</Button>
                        <Button color="norm" disabled={!selected || !people} onClick={() => setStep('confirm')}>
                            {c('Action').t`Next`}
                        </Button>
                    </>
                ) : (
                    <>
                        <Button disabled={busy} onClick={() => setStep('pick')}>
                            {c('Action').t`Back`}
                        </Button>
                        <Button color="norm" loading={busy} disabled={!n} onClick={share} data-testid="vd-chat-share-confirm">
                            {c('vd:Chat').t`Share and post`}
                        </Button>
                    </>
                )}
            </ModalTwoFooter>
        </ModalTwo>
    );
};
