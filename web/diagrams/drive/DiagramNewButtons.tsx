// "New diagram", opened in the diagram editor. A vaultdrive addition, copied into the Drive app by
// web/scripts/diagrams.mjs.
import { useNotifications } from '@proton/app-context/useNotifications';
import DropdownMenuButton from '@proton/components/components/dropdown/DropdownMenuButton';
import { generateNodeUid } from '@proton/drive/sdk';
import { IcFileShapes } from '@proton/icons/icons/IcFileShapes';

import { c } from 'ttag';

import { useActiveShare } from '../legacy/hooks/drive/useActiveShare';
import { ContextMenuButton } from '../statelessComponents/ContextMenu';
import { createDiagramFile, diagramsAvailable, newDiagramName } from '../utils/diagramFiles';

const useCreate = () => {
    const { activeFolder } = useActiveShare();
    const { createNotification } = useNotifications();
    return () => {
        const parentUid = generateNodeUid(activeFolder.volumeId, activeFolder.linkId);
        createDiagramFile(parentUid).catch((e) => {
            console.error(e);
            createNotification({ type: 'error', text: c('vd:Diagram').t`The diagram could not be created.` });
        });
    };
};

// The entry for the sidebar's "New" menu.
export const DiagramNewDropdownItem = () => {
    const create = useCreate();
    if (!diagramsAvailable()) {
        return null;
    }
    return (
        <DropdownMenuButton
            className="text-left flex items-center justify-space-between"
            onClick={create}
            data-testid="dropdown-diagram-new"
        >
            <span className="flex items-center">
                <IcFileShapes className="mr-2" />
                <span className="mr-2">{newDiagramName()}</span>
            </span>
        </DropdownMenuButton>
    );
};

// The entry for the folder's right-click menu.
export const DiagramNewContextItem = ({ close }: { close: () => void }) => {
    const create = useCreate();
    if (!diagramsAvailable()) {
        return null;
    }
    return (
        <ContextMenuButton
            testId="context-menu-diagram-new"
            icon={<IcFileShapes />}
            name={newDiagramName()}
            action={create}
            close={close}
        />
    );
};
