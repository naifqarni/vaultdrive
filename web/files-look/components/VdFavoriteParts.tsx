// The star of the Files page: "Add to favorites" in the context menu of the file list, and a
// small star after the name of an item that is a favorite (vdFavorites.ts).
import { c } from 'ttag';

import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { IcStar } from '@proton/icons/icons/IcStar';
import { IcStarFilled } from '@proton/icons/icons/IcStarFilled';
import { IcStarSlash } from '@proton/icons/icons/IcStarSlash';

import { ContextMenuButton } from '../statelessComponents/ContextMenu';
import { setFavorite, useVdFavorites } from './vdFavorites';

export const VdFavoriteButton = ({ selectedItems, close }: { selectedItems: { uid: string }[]; close: () => void }) => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const favorites = useVdFavorites();
    if (!selectedItems.length || !favorites) {
        return null;
    }
    const uids = selectedItems.map((i) => i.uid);
    const allStarred = uids.every((uid) => favorites.has(uid));
    const name = allStarred ? c('vd:Files').t`Remove from favorites` : c('vd:Files').t`Add to favorites`;
    return (
        <ContextMenuButton
            name={name}
            icon={allStarred ? <IcStarSlash /> : <IcStar />}
            testId="context-menu-favorite"
            action={async () => {
                try {
                    await setFavorite(api, uids, !allStarred);
                } catch {
                    createNotification({ type: 'error', text: c('vd:Files').t`Could not change favorites` });
                }
            }}
            close={close}
        />
    );
};

export const VdFavoriteStar = ({ uid }: { uid: string }) => {
    const favorites = useVdFavorites();
    if (!favorites?.has(uid)) {
        return null;
    }
    return (
        <IcStarFilled
            className="vd-favorite-star shrink-0 ml-2"
            alt={c('vd:Files').t`Favorite`}
            data-testid="favorite-star"
        />
    );
};
