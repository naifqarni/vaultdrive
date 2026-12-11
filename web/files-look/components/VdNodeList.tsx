// The Recent and Favorites views of the Files page. The server lists ids (GET /drive/v2/recent,
// GET /drive/v2/favorites, internal/server/favorites.go); names, types and sizes are decrypted
// here with the Drive SDK, as every other view does. Clicking a row opens the item.
import type { ReactNode } from 'react';
import { useEffect, useMemo, useState } from 'react';

import { c } from 'ttag';

import { useApi } from '@proton/app-context/useApi';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import useAppTitle from '@proton/components/hooks/useAppTitle';
import { getNodeName, isMissingNode } from '@proton/drive/modules/nodes';
import { NodeType, generateNodeUid, getDrive, splitNodeUid } from '@proton/drive/sdk';
import { getFileIcon } from '@proton/file-icons/getFileIcon';
import { IcClock } from '@proton/icons/icons/IcClock';
import { IcStar } from '@proton/icons/icons/IcStar';
import { IcStarFilled } from '@proton/icons/icons/IcStarFilled';
import { splitExtension } from '@proton/shared/lib/helpers/file';
import humanSize from '@proton/shared/lib/helpers/humanSize';
import { dateLocale } from '@proton/shared/lib/i18n';

import useDriveNavigation from '../legacy/hooks/drive/useNavigate';
import { ToolbarRow } from '../statelessComponents/ToolbarRow/ToolbarRow';
import { type VdListed, setFavorite, useVdFavorites } from './vdFavorites';

export type VdRow = Row;
type Row = { uid: string; time: number; name: string; type: NodeType; mediaType?: string; size?: number; modified: Date };

export const vdFriendlyDate = (date: Date) => {
    const locale = dateLocale.code || 'en-US';
    const seconds = (date.getTime() - Date.now()) / 1000;
    const abs = Math.abs(seconds);
    const relative = new Intl.RelativeTimeFormat(locale, { numeric: 'auto' });
    const steps: [number, number, Intl.RelativeTimeFormatUnit][] = [
        [60, 1, 'second'],
        [3600, 60, 'minute'],
        [86400, 3600, 'hour'],
        [7 * 86400, 86400, 'day'],
        [30 * 86400, 7 * 86400, 'week'],
    ];
    for (const [limit, unit, name] of steps) {
        if (abs < limit) {
            return relative.format(name === 'second' ? 0 : Math.round(seconds / unit), name);
        }
    }
    const sameYear = date.getFullYear() === new Date().getFullYear();
    return date.toLocaleDateString(locale, { month: 'long', day: 'numeric', ...(sameYear ? {} : { year: 'numeric' }) });
};

const decrypt = async (items: VdListed[]): Promise<Row[]> => {
    const times = new Map(items.map((i) => [generateNodeUid(i.VolumeID, i.LinkID), i.Time]));
    const rows: Row[] = [];
    try {
        for await (const node of getDrive().iterateNodes([...times.keys()])) {
            if (isMissingNode(node) || node.trashTime) {
                continue;
            }
            rows.push({
                uid: node.uid,
                time: times.get(node.uid) || 0,
                name: getNodeName(node),
                type: node.type,
                mediaType: node.mediaType,
                size: node.type === NodeType.Folder ? undefined : node.activeRevision?.claimedSize ?? node.totalStorageSize,
                modified: node.activeRevision?.claimedModificationTime ?? node.modificationTime,
            });
        }
    } catch {
        // Items this client can't reach are left out.
    }
    return rows.sort((a, b) => b.time - a.time);
};

export const VdEmptyState = ({ icon, title, text, testId }: { icon: ReactNode; title: string; text: string; testId: string }) => (
    <div className="vd-empty-state" data-testid={testId}>
        <div className="vd-empty-state-icon">{icon}</div>
        <h2 className="vd-empty-state-title">{title}</h2>
        <p className="vd-empty-state-text">{text}</p>
    </div>
);

const NodeTable = ({ rows, starred }: { rows: Row[]; starred?: boolean }) => {
    const api = useApi();
    const { navigateToNodeUid } = useDriveNavigation();
    return (
        <table className="vd-node-table w-full" data-testid="vd-node-table">
            <thead>
                <tr>
                    <th className="vd-node-name">{c('Label').t`Name`}</th>
                    {starred && <th className="vd-node-action" aria-hidden="true" />}
                    <th className="vd-node-size">{c('Label').t`Size`}</th>
                    <th className="vd-node-modified">{c('Label').t`Modified`}</th>
                </tr>
            </thead>
            <tbody>
                {rows.map((r) => {
                    const isFile = r.type !== NodeType.Folder;
                    const Icon = getFileIcon(isFile ? r.mediaType || '' : 'Folder');
                    const [base, ext] = isFile ? splitExtension(r.name) : [r.name, ''];
                    const open = () => void navigateToNodeUid(r.uid, getDrive()).catch(() => undefined);
                    return (
                        <tr
                            key={r.uid}
                            tabIndex={0}
                            onClick={open}
                            onKeyDown={(e) => e.key === 'Enter' && open()}
                            data-testid="vd-node-row"
                        >
                            <td className="vd-node-name">
                                <span className="flex flex-nowrap items-center min-w-0">
                                    <Icon className="file-browser-list-item--icon shrink-0" alt="" />
                                    <span className="text-ellipsis" title={r.name}>
                                        {base}
                                        {ext && <span className="vd-ext">.{ext}</span>}
                                    </span>
                                </span>
                            </td>
                            {starred && (
                                <td className="vd-node-action">
                                    <button
                                        type="button"
                                        className="vd-star-button"
                                        title={c('vd:Files').t`Remove from favorites`}
                                        onClick={(e) => {
                                            e.stopPropagation();
                                            void setFavorite(api, [r.uid], false);
                                        }}
                                    >
                                        <IcStarFilled alt={c('vd:Files').t`Remove from favorites`} />
                                    </button>
                                </td>
                            )}
                            <td className="vd-node-size">{r.size !== undefined ? humanSize({ bytes: r.size }) : ''}</td>
                            <td className="vd-node-modified">
                                <time dateTime={r.modified.toISOString()} title={r.modified.toLocaleString(dateLocale.code)}>
                                    {vdFriendlyDate(r.modified)}
                                </time>
                            </td>
                        </tr>
                    );
                })}
            </tbody>
        </table>
    );
};

const View = ({ title, icon, children }: { title: string; icon: ReactNode; children: ReactNode }) => {
    useAppTitle(title);
    return (
        <>
            <ToolbarRow
                titleArea={
                    <span className="vd-view-title text-strong pl-1">
                        {icon}
                        {title}
                    </span>
                }
                toolbar={null}
            />
            <div className="drive-explorer vd-node-view flex-1 overflow-auto">{children}</div>
        </>
    );
};

const Loading = () => (
    <div className="flex justify-center py-8">
        <CircleLoader size="medium" />
    </div>
);

export const VdRecentView = () => {
    const api = useApi();
    const [rows, setRows] = useState<Row[]>();
    useEffect(() => {
        let live = true;
        void api<{ Items: VdListed[] }>({ url: 'drive/v2/recent', method: 'get' })
            .then((r) => decrypt(r.Items))
            .then((out) => live && setRows(out))
            .catch(() => live && setRows([]));
        return () => {
            live = false;
        };
    }, [api]);
    const title = c('vd:Files').t`Recent`;
    return (
        <View title={title} icon={<IcClock />}>
            {!rows && <Loading />}
            {rows && rows.length > 0 && <NodeTable rows={rows} />}
            {rows?.length === 0 && (
                <VdEmptyState
                    testId="recent-empty"
                    icon={<IcClock size={8} />}
                    title={c('vd:Files').t`No recent files`}
                    text={c('vd:Files').t`Files you upload, change or open show up here.`}
                />
            )}
        </View>
    );
};

export const VdFavoritesView = () => {
    const favorites = useVdFavorites(true);
    const [rows, setRows] = useState<Row[]>();
    const key = useMemo(() => (favorites ? [...favorites.keys()].sort().join(',') : undefined), [favorites]);
    useEffect(() => {
        if (!favorites) {
            return;
        }
        let live = true;
        const items = [...favorites].map(([uid, time]) => {
            const { volumeId, nodeId } = splitNodeUid(uid);
            return { VolumeID: volumeId, LinkID: nodeId, Time: time };
        });
        void decrypt(items).then((out) => live && setRows(out));
        return () => {
            live = false;
        };
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [key]);
    const title = c('vd:Files').t`Favorites`;
    const shown = rows?.filter((r) => favorites?.has(r.uid));
    return (
        <View title={title} icon={<IcStar />}>
            {!shown && <Loading />}
            {shown && shown.length > 0 && <NodeTable rows={shown} starred />}
            {shown?.length === 0 && (
                <VdEmptyState
                    testId="favorites-empty"
                    icon={<IcStar size={8} />}
                    title={c('vd:Files').t`No favorites yet`}
                    text={c('vd:Files').t`Files and folders you mark as favorite show up here. Right-click an item and choose Add to favorites.`}
                />
            )}
        </View>
    );
};

/** Decrypts listed ids (recent, favorites) into rows, newest first: the Dashboard's Recent files. */
export const vdDecryptListed = decrypt;
