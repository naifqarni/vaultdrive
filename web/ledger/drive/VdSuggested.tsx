// vaultdrive (web/scripts/ledger-drive.mjs, section 11): Calm Teal's "Suggested" row above the
// file list of My files: the four files most recently opened or changed (GET /drive/v2/recent,
// the same list as the Recent page), decrypted here with the Drive SDK. A click opens the file.
import { useEffect, useState } from 'react';

import { c } from 'ttag';

import { useApi } from '@proton/app-context/useApi';
import { getNodeName, isMissingNode } from '@proton/drive/modules/nodes';
import { NodeType, generateNodeUid, getDrive } from '@proton/drive/sdk';
import { getFileIcon } from '@proton/file-icons/getFileIcon';

import useDriveNavigation from '../legacy/hooks/drive/useNavigate';
import { useFolderStore } from '../sections/folders/useFolder.store';
import { vdFriendlyDate } from './vdDate';

type Listed = { VolumeID: string; LinkID: string; Time: number };
type Card = { uid: string; name: string; mediaType?: string; time: Date };

const SHOWN = 4;

const load = async (items: Listed[]): Promise<Card[]> => {
    const times = new Map(items.map((i) => [generateNodeUid(i.VolumeID, i.LinkID), i.Time]));
    const out: Card[] = [];
    try {
        for await (const node of getDrive().iterateNodes([...times.keys()])) {
            if (isMissingNode(node) || node.trashTime || node.type === NodeType.Folder || node.type === NodeType.Album) {
                continue;
            }
            out.push({
                uid: node.uid,
                name: getNodeName(node),
                mediaType: node.mediaType,
                time: new Date((times.get(node.uid) || 0) * 1000),
            });
        }
    } catch {
        // Files this client can't reach are left out.
    }
    return out.sort((a, b) => b.time.getTime() - a.time.getTime()).slice(0, SHOWN);
};

export const VdSuggested = () => {
    const api = useApi();
    const isRoot = useFolderStore((s) => !!s.folder?.isRoot);
    const { navigateToNodeUid } = useDriveNavigation();
    const [cards, setCards] = useState<Card[]>([]);
    useEffect(() => {
        if (!isRoot) {
            return;
        }
        let live = true;
        void api<{ Items: Listed[] }>({ url: 'drive/v2/recent', method: 'get', silence: true })
            .then((r) => load(r.Items || []))
            .then((out) => live && setCards(out))
            .catch(() => live && setCards([]));
        return () => {
            live = false;
        };
    }, [api, isRoot]);
    if (!isRoot || cards.length === 0) {
        return null;
    }
    return (
        <section className="vd-suggested" aria-label={c('vd:Drive').t`Suggested`} data-testid="vd-suggested">
            <h2 className="vd-suggested-title">{c('vd:Drive').t`Suggested`}</h2>
            <div className="vd-suggested-cards">
                {cards.map((card) => {
                    const Icon = getFileIcon(card.mediaType || '');
                    const when = vdFriendlyDate(card.time);
                    return (
                        <button
                            type="button"
                            key={card.uid}
                            className="vd-suggested-card"
                            onClick={() => void navigateToNodeUid(card.uid, getDrive()).catch(() => undefined)}
                            data-testid="vd-suggested-card"
                        >
                            <span className="vd-suggested-preview" aria-hidden="true">
                                <Icon size={10} alt="" />
                            </span>
                            <span className="vd-suggested-name text-ellipsis" title={card.name}>
                                <bdi>{card.name}</bdi>
                            </span>
                            <span className="vd-suggested-when">{c('vd:Drive').t`Recent · ${when}`}</span>
                        </button>
                    );
                })}
            </div>
        </section>
    );
};
