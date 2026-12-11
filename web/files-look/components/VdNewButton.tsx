// vaultdrive: "New" next to the folder path, where Nextcloud has it, and "Upload" beside it so
// uploading a file is one click.
import { c } from 'ttag';

import { Button } from '@proton/atoms/Button/Button';
import { uploadManager } from '@proton/drive/modules/upload';
import { generateNodeUid } from '@proton/drive/sdk';
import { IcArrowUpLine } from '@proton/icons/icons/IcArrowUpLine';

import { useActiveShare } from '../legacy/hooks/drive/useActiveShare';
import { useUploadInput } from '../legacy/hooks/drive/useUploadInput';
import { ActionMenuButton } from '../sections/sidebar/ActionMenu/ActionMenuButton';

const VdUploadButton = ({ disabled }: { disabled?: boolean }) => {
    const { activeFolder } = useActiveShare();
    const parentFolderUid = generateNodeUid(activeFolder.volumeId, activeFolder.linkId);
    const { inputRef, handleClick, handleChange } = useUploadInput({
        onUpload: (files) => uploadManager.upload(files, parentFolderUid),
    });
    return (
        <>
            <Button className="vd-upload-button" shape="outline" disabled={disabled} onClick={handleClick} data-testid="vd-upload">
                <IcArrowUpLine />
                {c('vd:Files').t`Upload`}
            </Button>
            <input multiple type="file" ref={inputRef} className="hidden" onChange={handleChange} />
        </>
    );
};

export const VdNewButton = ({ disabled }: { disabled?: boolean }) => (
    <div className="vd-new-button hidden md:flex shrink-0 items-center">
        <ActionMenuButton collapsed={false} disabled={disabled} />
        <VdUploadButton disabled={disabled} />
    </div>
);
