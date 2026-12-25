// vaultdrive: the parts of a row in the file list: the Sharing column ("Only you", "Link" or
// "Shared", from what the list already knows about each item) and the download button that shows
// with Share and the item menu when the row is hovered.
import type { MouseEvent } from 'react';

import { c } from 'ttag';

import { Button } from '@proton/atoms/Button/Button';
import { Tooltip } from '@proton/atoms/Tooltip/Tooltip';
import { IcArrowDownLine } from '@proton/icons/icons/IcArrowDownLine';
import { IcLink } from '@proton/icons/icons/IcLink';
import { IcUsers } from '@proton/icons/icons/IcUsers';

import { useDownloadActions } from '../sections/folders/useDownloadActions';

export const VdSharingLabel = ({ isShared, isSharedPublicly }: { isShared?: boolean; isSharedPublicly?: boolean }) => {
    if (isShared && !isSharedPublicly) {
        return (
            <span className="vd-sharing is-shared" data-testid="vd-sharing">
                <IcUsers className="shrink-0" />
                <span className="text-ellipsis">{c('vd:Files').t`Shared`}</span>
            </span>
        );
    }
    if (isSharedPublicly) {
        return (
            <span className="vd-sharing is-link" data-testid="vd-sharing">
                <IcLink className="shrink-0" />
                <span className="text-ellipsis">{c('vd:Drive').t`Anyone with the link`}</span>
            </span>
        );
    }
    return (
        // Private: nothing to read in the column (Calm Teal); screen readers still hear it.
        <span className="vd-sharing" data-testid="vd-sharing">
            <span className="sr-only">{c('vd:Files').t`Only you`}</span>
        </span>
    );
};

export const VdRowDownload = ({ uid, mimeType }: { uid: string; mimeType?: string }) => {
    const { downloadItems } = useDownloadActions({ selectedItems: [{ uid, mimeType: mimeType ?? '' }] });
    const label = c('Action').t`Download`;
    return (
        <Tooltip title={label}>
            <Button
                icon
                shape="ghost"
                size="small"
                className="vd-row-action"
                data-testid="vd-row-download"
                onClick={(e: MouseEvent) => {
                    e.stopPropagation();
                    void downloadItems();
                }}
                onDoubleClick={(e: MouseEvent) => e.stopPropagation()}
            >
                <IcArrowDownLine alt={label} />
            </Button>
        </Tooltip>
    );
};
