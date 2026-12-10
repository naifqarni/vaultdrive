// Which items an Activity page of entries mentions, and which of them to look up through the
// photos API. A vaultdrive addition, copied into the Drive app with ActivityContainer.tsx by
// web/scripts/activity.mjs. It imports nothing so that `node --test` runs it as it is.
//
// The server tells each entry's volume type (GET /drive/v2/activity, VolumeType). Items in a
// photos volume are read through the photos client; the photos API refuses every other volume
// (422, "not photo volume"). So an item the regular client could not find, because it was
// deleted since, is not asked about there again.

export const VOLUME_TYPE_PHOTOS = 2;

export type ActivityRef = {
    VolumeID: string;
    VolumeType?: number;
    LinkID: string;
    ParentLinkID?: string;
    FromParentLinkID?: string;
};

export type NodeRefs = {
    // Every item the entries mention, once.
    uids: string[];
    // The ones in a photos volume.
    photoUids: Set<string>;
};

export const nodeRefs = (entries: ActivityRef[], makeUid: (volumeID: string, linkID: string) => string): NodeRefs => {
    const uids = new Set<string>();
    const photoUids = new Set<string>();
    for (const a of entries) {
        for (const id of [a.LinkID, a.ParentLinkID, a.FromParentLinkID]) {
            if (!id) {
                continue;
            }
            const uid = makeUid(a.VolumeID, id);
            uids.add(uid);
            if (a.VolumeType === VOLUME_TYPE_PHOTOS) {
                photoUids.add(uid);
            }
        }
    }
    return { uids: [...uids], photoUids };
};

// photoLookups is what is left to ask the photos client: the items in a photos volume that the
// regular client did not resolve.
export const photoLookups = (refs: NodeRefs, resolved: { has(uid: string): boolean }): string[] =>
    refs.uids.filter((uid) => refs.photoUids.has(uid) && !resolved.has(uid));
