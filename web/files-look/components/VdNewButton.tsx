// vaultdrive: Drive's "New" menu next to the folder path, where Nextcloud has it.
import { ActionMenuButton } from '../sections/sidebar/ActionMenu/ActionMenuButton';

export const VdNewButton = ({ disabled }: { disabled?: boolean }) => (
    <div className="vd-new-button hidden md:flex shrink-0">
        <ActionMenuButton collapsed={false} disabled={disabled} />
    </div>
);
