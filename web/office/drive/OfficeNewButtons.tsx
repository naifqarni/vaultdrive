// "New spreadsheet", "New document" and "New presentation", opened in the office editor.
// A vaultdrive addition, copied into the Drive app by web/scripts/office.mjs.
import { useNotifications } from '@proton/app-context/useNotifications';
import DropdownMenuButton from '@proton/components/components/dropdown/DropdownMenuButton';
import { MimeDoc } from '@proton/file-icons/icons/MimeDoc';
import { MimePpt } from '@proton/file-icons/icons/MimePpt';
import { MimeXls } from '@proton/file-icons/icons/MimeXls';
import { generateNodeUid } from '@proton/drive/sdk';

import { c } from 'ttag';

import { useActiveShare } from '../legacy/hooks/drive/useActiveShare';
import { ContextMenuButton } from '../statelessComponents/ContextMenu';
import { type OfficeKind, createOfficeFile, officeKindName } from '../utils/officeFiles';

const KINDS: { kind: OfficeKind; Icon: typeof MimeXls }[] = [
    { kind: 'spreadsheet', Icon: MimeXls },
    { kind: 'document', Icon: MimeDoc },
    { kind: 'presentation', Icon: MimePpt },
];

const useCreate = () => {
    const { activeFolder } = useActiveShare();
    const { createNotification } = useNotifications();
    return (kind: OfficeKind) => {
        const parentUid = generateNodeUid(activeFolder.volumeId, activeFolder.linkId);
        createOfficeFile(parentUid, kind).catch((e) => {
            console.error(e);
            createNotification({ type: 'error', text: c('vd:Office').t`The file could not be created.` });
        });
    };
};

// Entries for the sidebar's "New" menu.
export const OfficeNewDropdownItems = () => {
    const create = useCreate();
    return (
        <>
            {KINDS.map(({ kind, Icon }) => (
                <DropdownMenuButton
                    key={kind}
                    className="text-left flex items-center justify-space-between"
                    onClick={() => create(kind)}
                    data-testid={`dropdown-office-new-${kind}`}
                >
                    <span className="flex items-center">
                        <Icon className="mr-2" />
                        <span className="mr-2">{officeKindName(kind)}</span>
                    </span>
                </DropdownMenuButton>
            ))}
        </>
    );
};

// Entries for the folder's right-click menu.
export const OfficeNewContextItems = ({ close }: { close: () => void }) => {
    const create = useCreate();
    return (
        <>
            {KINDS.map(({ kind, Icon }) => (
                <ContextMenuButton
                    key={kind}
                    testId={`context-menu-office-new-${kind}`}
                    icon={<Icon />}
                    name={officeKindName(kind)}
                    action={() => create(kind)}
                    close={close}
                />
            ))}
        </>
    );
};
