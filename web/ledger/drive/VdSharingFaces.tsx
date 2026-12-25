// vaultdrive (web/scripts/ledger-drive.mjs, section 12): Calm Teal's Sharing column for an item
// shared with people: up to three faces (initials) and who it is, from the item's sharing
// (getSharingInfo, the same call the share dialog makes). Only for items the caller manages
// (others can't read the member list); otherwise, or while loading, it reads "Shared".
import { useEffect, useState } from 'react';

import { c, msgid } from 'ttag';

import { getDrive } from '@proton/drive/sdk';
import { IcUsers } from '@proton/icons/icons/IcUsers';

type People = string[];
const cache = new Map<string, Promise<People | undefined>>();

const loadPeople = (uid: string) => {
    let p = cache.get(uid);
    if (!p) {
        p = getDrive()
            .getSharingInfo(uid)
            .then((s) =>
                s
                    ? [
                          ...s.members.map((m) => m.inviteeEmail),
                          ...s.protonInvitations.map((m) => m.inviteeEmail),
                          ...s.nonProtonInvitations.map((m) => m.inviteeEmail),
                      ].filter(Boolean)
                    : undefined
            )
            .catch(() => undefined);
        cache.set(uid, p);
        // Forget it after a while, so a change made elsewhere shows on the next render.
        setTimeout(() => cache.delete(uid), 60_000);
    }
    return p;
};

const initial = (email: string) => (email.trim()[0] || '?').toUpperCase();
const shortName = (email: string) => email.split('@')[0];

export const VdSharingFaces = ({ uid, canManage }: { uid: string; canManage: boolean }) => {
    const [people, setPeople] = useState<People>();
    useEffect(() => {
        if (!canManage) {
            return;
        }
        let live = true;
        void loadPeople(uid).then((p) => live && setPeople(p));
        return () => {
            live = false;
        };
    }, [uid, canManage]);

    if (!people || people.length === 0) {
        return (
            <span className="vd-sharing is-shared" data-testid="vd-sharing">
                <IcUsers className="shrink-0" />
                <span className="text-ellipsis">{c('vd:Files').t`Shared`}</span>
            </span>
        );
    }
    const n = people.length;
    const label =
        n === 1 ? shortName(people[0]) : c('vd:Drive').ngettext(msgid`${n} person`, `${n} people`, n);
    return (
        <span className="vd-sharing is-shared" data-testid="vd-sharing" title={people.join(', ')}>
            <span className="vd-faces" aria-hidden="true">
                {people.slice(0, 3).map((email) => (
                    <span className="vd-face" key={email}>
                        {initial(email)}
                    </span>
                ))}
            </span>
            <span className="sr-only">{c('vd:Files').t`Shared`}</span>
            <span className="text-ellipsis">
                <bdi>{label}</bdi>
            </span>
        </span>
    );
};
