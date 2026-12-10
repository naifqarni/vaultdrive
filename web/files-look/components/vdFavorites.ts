// The person's favorites (GET/PUT/DELETE /drive/v2/favorites, internal/server/favorites.go),
// shared by the Favorites view, the context menu and the star in the file list. Node uids
// stand for the items, as everywhere in the Drive SDK.
import { useEffect, useSyncExternalStore } from 'react';

import { useApi } from '@proton/app-context/useApi';
import { generateNodeUid, splitNodeUid } from '@proton/drive/sdk';

export type VdListed = { VolumeID: string; LinkID: string; Time: number };
type Api = ReturnType<typeof useApi>;

let favorites: Map<string, number> | undefined; // uid -> time starred
let loading: Promise<void> | undefined;
const listeners = new Set<() => void>();
const emit = () => listeners.forEach((l) => l());

const load = (api: Api, force = false) => {
    if (!loading || force) {
        loading = api<{ Favorites: VdListed[] }>({ url: 'drive/v2/favorites', method: 'get', silence: true })
            .then((r) => {
                favorites = new Map(r.Favorites.map((f) => [generateNodeUid(f.VolumeID, f.LinkID), f.Time]));
                emit();
            })
            .catch(() => {
                loading = undefined;
            });
    }
    return loading;
};

const subscribe = (l: () => void) => {
    listeners.add(l);
    return () => listeners.delete(l);
};

const path = (uid: string) => {
    const { volumeId, nodeId } = splitNodeUid(uid);
    return `drive/v2/favorites/${volumeId}/${nodeId}`;
};

export const setFavorite = async (api: Api, uids: string[], on: boolean) => {
    for (const uid of uids) {
        await api({ url: path(uid), method: on ? 'put' : 'delete' });
        favorites = new Map(favorites);
        if (on) {
            favorites.set(uid, Math.floor(Date.now() / 1000));
        } else {
            favorites.delete(uid);
        }
        emit();
    }
};

// The favorites as a map of uid to the time they were starred, undefined until loaded.
export const useVdFavorites = (refresh = false) => {
    const api = useApi();
    useEffect(() => {
        void load(api, refresh);
    }, [api, refresh]);
    return useSyncExternalStore(subscribe, () => favorites);
};
