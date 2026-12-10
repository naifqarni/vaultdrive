import assert from 'node:assert/strict';
import { test } from 'node:test';

import { nodeRefs, photoLookups } from '../activityNodes.ts';

const uid = (v: string, l: string) => `${v}~${l}`;

test('every mentioned item once, with its parents', () => {
    const refs = nodeRefs(
        [
            { VolumeID: 'v', VolumeType: 1, LinkID: 'a', ParentLinkID: 'root', FromParentLinkID: '' },
            { VolumeID: 'v', VolumeType: 1, LinkID: 'a', ParentLinkID: 'root', FromParentLinkID: 'old' },
        ],
        uid
    );
    assert.deepEqual(refs.uids, ['v~a', 'v~root', 'v~old']);
    assert.equal(refs.photoUids.size, 0);
});

test('a deleted item in the regular volume is not asked about through the photos API', () => {
    const refs = nodeRefs(
        [
            { VolumeID: 'v', VolumeType: 1, LinkID: 'gone', ParentLinkID: 'root' },
            { VolumeID: 'd', VolumeType: 3, LinkID: 'drive-file', ParentLinkID: 'drive-root' },
            { VolumeID: 'p', VolumeType: 2, LinkID: 'pic', ParentLinkID: 'proot' },
            { VolumeID: 'p', VolumeType: 2, LinkID: 'deleted-pic', ParentLinkID: 'proot' },
        ],
        uid
    );
    // The regular client found the root folders and the photos root, nothing else.
    const resolved = new Set(['v~root', 'd~drive-root', 'p~proot']);
    assert.deepEqual(photoLookups(refs, resolved), ['p~pic', 'p~deleted-pic']);
});

test('entries without a volume type (an older server) never reach the photos API', () => {
    const refs = nodeRefs([{ VolumeID: 'v', LinkID: 'gone' }], uid);
    assert.deepEqual(photoLookups(refs, new Set()), []);
});
