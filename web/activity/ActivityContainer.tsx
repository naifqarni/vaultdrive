// The Activity page: who did what to which file or folder, and when, modelled on Nextcloud's
// Activity app. A vaultdrive addition, copied into the Drive app by web/scripts/activity.mjs.
//
// The server (GET /drive/v2/activity) knows IDs only: names are end-to-end encrypted, so this
// page decrypts them with the Drive SDK, as every other view does. An item that was deleted
// since can't be decrypted any more and is shown as "a deleted file".
import type { ReactNode } from 'react';
import { useCallback, useEffect, useMemo, useState } from 'react';
import { Navigate, Route, Routes, useNavigate } from 'react-router-dom-v5-compat';

import { c } from 'ttag';

import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { Button } from '@proton/atoms/Button/Button';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import { UserAvatar, UserAvatarSizeEnum } from '@proton/atoms/UserAvatar/UserAvatar';
import ModalTwo from '@proton/components/components/modalTwo/Modal';
import ModalTwoContent from '@proton/components/components/modalTwo/ModalContent';
import ModalTwoFooter from '@proton/components/components/modalTwo/ModalFooter';
import ModalTwoHeader from '@proton/components/components/modalTwo/ModalHeader';
import useModalState from '@proton/components/components/modalTwo/useModalState';
import Option from '@proton/components/components/option/Option';
import SelectTwo from '@proton/components/components/selectTwo/SelectTwo';
import Toggle from '@proton/components/components/toggle/Toggle';
import useAppTitle from '@proton/components/hooks/useAppTitle';
import { getNodeName, isMissingNode } from '@proton/drive/modules/nodes';
import { generateNodeUid, getDrive, getDriveForPhotos } from '@proton/drive/sdk';
import { IcCogWheel } from '@proton/icons/icons/IcCogWheel';
import { dateLocale } from '@proton/shared/lib/i18n';

import useDriveNavigation from '../legacy/hooks/drive/useNavigate';
import { type NodeRefs, nodeRefs, photoLookups } from './activityNodes';
import { ToolbarRow } from '../statelessComponents/ToolbarRow/ToolbarRow';

type Actor = { DisplayName: string; Email: string } | null;

export type Activity = {
    ID: string;
    Time: number;
    Action: string;
    Type: string;
    VolumeID: string;
    VolumeType?: number;
    LinkID: string;
    LinkType: number;
    ParentLinkID: string;
    FromParentLinkID: string;
    Actor: Actor;
    IsSelf: boolean;
    IsTarget: boolean;
    Detail: string;
};

type TypeSetting = { Type: string; Stream: boolean; Email: boolean };

type Settings = {
    Types: TypeSetting[];
    EmailBatch: number;
    Self: boolean;
    SelfEmail: boolean;
    EmailAvailable: boolean;
    EmailAddress: string;
};

// A decrypted node: its name, and whether it is the root of the owner's files.
export type NodeInfo = { uid: string; name: string; isRoot: boolean };

const FOLDER = 1;

const filters = () => [
    { id: 'all', label: c('vd:Activity').t`All activities` },
    { id: 'self', label: c('vd:Activity').t`By you` },
    { id: 'others', label: c('vd:Activity').t`By others` },
    { id: 'file_changed', label: c('vd:Activity').t`File changes` },
    { id: 'shared', label: c('vd:Activity').t`Sharing` },
    { id: 'public_links', label: c('vd:Activity').t`Public links` },
];

const typeNames = (): Record<string, string> => ({
    file_changed: c('vd:Activity').t`A file or folder was added, changed, moved or deleted`,
    shared: c('vd:Activity').t`A file or folder was shared, or someone joined or left`,
    public_links: c('vd:Activity').t`A public link was created or deleted`,
});

const actorName = (a: Activity) => {
    if (!a.Actor) {
        return c('vd:Activity').t`Someone with a public link`;
    }
    return a.Actor.DisplayName || a.Actor.Email || c('vd:Activity').t`A deleted account`;
};

// Decrypts the names of the items the entries mention, a batch at a time. Photos are asked
// about through the photos client too, but only items in a photos volume: the photos API refuses
// any other volume, so a deleted item elsewhere would only make it log an error.
export const resolveNodes = async (refs: NodeRefs): Promise<Map<string, NodeInfo>> => {
    const out = new Map<string, NodeInfo>();
    const lookups: [ReturnType<typeof getDrive> | ReturnType<typeof getDriveForPhotos>, () => string[]][] = [
        [getDrive(), () => refs.uids],
        [getDriveForPhotos(), () => photoLookups(refs, out)],
    ];
    for (const [drive, pending] of lookups) {
        const missing = pending();
        if (!missing.length) {
            continue;
        }
        try {
            for await (const node of drive.iterateNodes(missing)) {
                if (isMissingNode(node)) {
                    continue;
                }
                out.set(node.uid, { uid: node.uid, name: getNodeName(node), isRoot: !node.parentUid && !node.membership });
            }
        } catch {
            // Not reachable through this client (or at all): left unnamed.
        }
    }
    return out;
};

const dayLabel = (time: number) => {
    const d = new Date(time * 1000);
    const today = new Date();
    const yesterday = new Date();
    yesterday.setDate(today.getDate() - 1);
    if (d.toDateString() === today.toDateString()) {
        return c('vd:Activity').t`Today`;
    }
    if (d.toDateString() === yesterday.toDateString()) {
        return c('vd:Activity').t`Yesterday`;
    }
    return new Intl.DateTimeFormat(dateLocale.code, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' }).format(d);
};

const timeLabel = (time: number) =>
    new Intl.DateTimeFormat(dateLocale.code, { hour: 'numeric', minute: '2-digit' }).format(new Date(time * 1000));

const relativeLabel = (time: number) => {
    const seconds = time - Date.now() / 1000;
    const rtf = new Intl.RelativeTimeFormat(dateLocale.code, { numeric: 'auto' });
    const abs = Math.abs(seconds);
    if (abs < 3600) {
        return rtf.format(Math.round(seconds / 60), 'minute');
    }
    if (abs < 86400) {
        return rtf.format(Math.round(seconds / 3600), 'hour');
    }
    return rtf.format(Math.round(seconds / 86400), 'day');
};

/** One entry. relative: show "2 hours ago" instead of the time of day (the Dashboard has no day headings). */
export const ActivityRow = ({ activity: a, nodes, relative }: { activity: Activity; nodes: Map<string, NodeInfo>; relative?: boolean }) => {
    const { navigateToNodeUid } = useDriveNavigation();
    const navigate = useNavigate();

    const isFolder = a.LinkType === FOLDER;
    const node = nodes.get(generateNodeUid(a.VolumeID, a.LinkID));

    const open = (uid: string) => {
        void navigateToNodeUid(uid, getDrive()).catch(() => undefined);
    };
    const link = (info: NodeInfo | undefined, fallback: string, key: string): ReactNode => {
        if (!info) {
            return <em key={key}>{fallback}</em>;
        }
        const label = info.isRoot ? c('vd:Activity').t`My files` : info.name;
        return (
            <button key={key} type="button" className="link text-bold text-break" onClick={() => open(info.uid)}>
                {label}
            </button>
        );
    };

    let item: ReactNode;
    if (a.IsTarget && !node) {
        // Shared with the reader but not accepted (or since removed): nothing to decrypt with.
        item = (
            <button key="item" type="button" className="link" onClick={() => navigate('/shared-with-me')}>
                {isFolder ? c('vd:Activity').t`a folder` : c('vd:Activity').t`a file`}
            </button>
        );
    } else {
        item = link(node, isFolder ? c('vd:Activity').t`a deleted folder` : c('vd:Activity').t`a deleted file`, 'item');
    }
    const folder = link(nodes.get(generateNodeUid(a.VolumeID, a.ParentLinkID)), c('vd:Activity').t`a folder`, 'folder');
    const from = link(nodes.get(generateNodeUid(a.VolumeID, a.FromParentLinkID)), c('vd:Activity').t`a folder`, 'from');
    const who = <strong key="who">{actorName(a)}</strong>;
    const person = <strong key="person">{a.Detail}</strong>;
    const left = a.Action === 'share.remove_member' && !!a.Actor && a.Actor.Email.toLowerCase() === a.Detail.toLowerCase();

    let sentence: ReactNode;
    switch (a.Action) {
        case 'folder.create':
            sentence = a.IsSelf ? c('vd:Activity').jt`You created ${item} in ${folder}` : c('vd:Activity').jt`${who} created ${item} in ${folder}`;
            break;
        case 'file.upload':
            sentence = a.IsSelf ? c('vd:Activity').jt`You uploaded ${item} to ${folder}` : c('vd:Activity').jt`${who} uploaded ${item} to ${folder}`;
            break;
        case 'file.edit':
            sentence = a.IsSelf ? c('vd:Activity').jt`You changed ${item}` : c('vd:Activity').jt`${who} changed ${item}`;
            break;
        case 'file.revision_restore':
            sentence = a.IsSelf
                ? c('vd:Activity').jt`You restored an earlier version of ${item}`
                : c('vd:Activity').jt`${who} restored an earlier version of ${item}`;
            break;
        case 'rename':
            sentence = a.IsSelf ? c('vd:Activity').jt`You renamed ${item}` : c('vd:Activity').jt`${who} renamed ${item}`;
            break;
        case 'move':
            sentence = a.IsSelf
                ? c('vd:Activity').jt`You moved ${item} from ${from} to ${folder}`
                : c('vd:Activity').jt`${who} moved ${item} from ${from} to ${folder}`;
            break;
        case 'copy':
            sentence = a.IsSelf ? c('vd:Activity').jt`You copied ${item} to ${folder}` : c('vd:Activity').jt`${who} copied ${item} to ${folder}`;
            break;
        case 'trash':
            sentence = a.IsSelf ? c('vd:Activity').jt`You moved ${item} to the trash` : c('vd:Activity').jt`${who} moved ${item} to the trash`;
            break;
        case 'restore':
            sentence = a.IsSelf
                ? c('vd:Activity').jt`You restored ${item} from the trash`
                : c('vd:Activity').jt`${who} restored ${item} from the trash`;
            break;
        case 'delete':
            sentence = a.IsSelf
                ? c('vd:Activity').jt`You deleted ${item} permanently`
                : c('vd:Activity').jt`${who} deleted ${item} permanently`;
            break;
        case 'share.invite':
            if (a.IsTarget) {
                sentence = c('vd:Activity').jt`${who} shared ${item} with you`;
            } else {
                sentence = a.IsSelf
                    ? c('vd:Activity').jt`You shared ${item} with ${person}`
                    : c('vd:Activity').jt`${who} shared ${item} with ${person}`;
            }
            break;
        case 'share.join':
            sentence = a.IsSelf ? c('vd:Activity').jt`You joined ${item}` : c('vd:Activity').jt`${who} joined ${item}`;
            break;
        case 'share.remove_member':
            if (left) {
                sentence = a.IsSelf ? c('vd:Activity').jt`You left ${item}` : c('vd:Activity').jt`${who} left ${item}`;
            } else if (a.IsTarget) {
                sentence = c('vd:Activity').jt`${who} removed you from ${item}`;
            } else {
                sentence = a.IsSelf
                    ? c('vd:Activity').jt`You removed ${person} from ${item}`
                    : c('vd:Activity').jt`${who} removed ${person} from ${item}`;
            }
            break;
        case 'share.stop':
            sentence = a.IsSelf ? c('vd:Activity').jt`You stopped sharing ${item}` : c('vd:Activity').jt`${who} stopped sharing ${item}`;
            break;
        case 'public_link.create':
            sentence = a.IsSelf
                ? c('vd:Activity').jt`You created a public link to ${item}`
                : c('vd:Activity').jt`${who} created a public link to ${item}`;
            break;
        case 'public_link.delete':
            sentence = a.IsSelf
                ? c('vd:Activity').jt`You deleted the public link to ${item}`
                : c('vd:Activity').jt`${who} deleted the public link to ${item}`;
            break;
        default:
            sentence = c('vd:Activity').jt`${who} changed ${item}`;
    }

    return (
        <li className="flex flex-nowrap items-start gap-3 py-3 border-bottom border-weak" data-testid="activity-entry">
            <UserAvatar name={actorName(a)} size={UserAvatarSizeEnum.Small} className="shrink-0" />
            <div className="flex-1 min-w-0 pt-1">{sentence}</div>
            <time className="shrink-0 color-weak text-sm pt-1" dateTime={new Date(a.Time * 1000).toISOString()}>
                {relative ? relativeLabel(a.Time) : timeLabel(a.Time)}
            </time>
        </li>
    );
};

const ActivitySettingsModal = ({ onSaved, ...modalProps }: { onSaved: () => void } & ReturnType<typeof useModalState>[0]) => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [settings, setSettings] = useState<Settings>();

    useEffect(() => {
        void api<{ Settings: Settings }>({ url: 'drive/v2/activity/settings', method: 'get' }).then((r) => setSettings(r.Settings));
    }, [api]);

    const save = async (change: Partial<Settings>) => {
        const r = await api<{ Settings: Settings }>({ url: 'drive/v2/activity/settings', method: 'put', data: change });
        setSettings(r.Settings);
        createNotification({ text: c('vd:Activity').t`Activity settings saved` });
        onSaved();
    };
    const setType = (type: TypeSetting, change: Partial<TypeSetting>) => save({ Types: [{ ...type, ...change }] });

    const names = typeNames();
    const emailOff = !settings?.EmailAvailable;
    const address = settings?.EmailAddress;
    return (
        <ModalTwo size="large" {...modalProps}>
            <ModalTwoHeader title={c('vd:Activity').t`Activity settings`} />
            <ModalTwoContent>
                {!settings ? (
                    <CircleLoader />
                ) : (
                    <>
                        <table className="w-full mb-4" data-testid="activity-settings">
                            <thead>
                                <tr>
                                    <th className="text-left">{c('vd:Activity').t`Show when`}</th>
                                    <th className="text-center w-1/6">{c('vd:Activity').t`Stream`}</th>
                                    <th className="text-center w-1/6">{c('vd:Activity').t`Email`}</th>
                                </tr>
                            </thead>
                            <tbody>
                                {settings.Types.map((t) => (
                                    <tr key={t.Type}>
                                        <td className="py-2">{names[t.Type] || t.Type}</td>
                                        <td className="text-center">
                                            <Toggle
                                                id={`stream-${t.Type}`}
                                                checked={t.Stream}
                                                onChange={() => setType(t, { Stream: !t.Stream })}
                                            />
                                        </td>
                                        <td className="text-center">
                                            <Toggle
                                                id={`email-${t.Type}`}
                                                checked={t.Email}
                                                disabled={emailOff}
                                                onChange={() => setType(t, { Email: !t.Email })}
                                            />
                                        </td>
                                    </tr>
                                ))}
                            </tbody>
                        </table>
                        <div className="flex flex-nowrap items-center gap-2 mb-3">
                            <label htmlFor="activity-batch" className="flex-1">{c('vd:Activity').t`Send activity emails`}</label>
                            <SelectTwo
                                id="activity-batch"
                                className="w-auto"
                                value={settings.EmailBatch}
                                disabled={emailOff}
                                onChange={({ value }) => save({ EmailBatch: value as number })}
                            >
                                <Option value={3} title={c('vd:Activity').t`As soon as possible`} />
                                <Option value={0} title={c('vd:Activity').t`Hourly`} />
                                <Option value={1} title={c('vd:Activity').t`Daily`} />
                                <Option value={2} title={c('vd:Activity').t`Weekly`} />
                            </SelectTwo>
                        </div>
                        <div className="flex flex-nowrap items-center gap-2 mb-3">
                            <label htmlFor="activity-self" className="flex-1">{c('vd:Activity').t`List your own actions in the stream`}</label>
                            <Toggle id="activity-self" checked={settings.Self} onChange={() => save({ Self: !settings.Self })} />
                        </div>
                        <div className="flex flex-nowrap items-center gap-2 mb-3">
                            <label htmlFor="activity-self-email" className="flex-1">{c('vd:Activity').t`Email about your own actions`}</label>
                            <Toggle
                                id="activity-self-email"
                                checked={settings.SelfEmail}
                                disabled={emailOff}
                                onChange={() => save({ SelfEmail: !settings.SelfEmail })}
                            />
                        </div>
                        <p className="color-weak text-sm m-0">
                            {emailOff
                                ? c('vd:Activity').t`This server does not send email.`
                                : address
                                  ? c('vd:Activity').t`Emails go to ${address}. File and folder names are end-to-end encrypted, so emails say who did what and link here, without names.`
                                  : c('vd:Activity').t`Add a recovery email in your account settings to receive activity emails.`}
                        </p>
                    </>
                )}
            </ModalTwoContent>
            <ModalTwoFooter>
                <span />
                <Button onClick={modalProps.onClose}>{c('Action').t`Close`}</Button>
            </ModalTwoFooter>
        </ModalTwo>
    );
};

const PAGE_SIZE = 50;

const ActivityView = () => {
    useAppTitle(c('vd:Activity').t`Activity`);
    const api = useApi();
    const [filter, setFilter] = useState('all');
    const [entries, setEntries] = useState<Activity[]>([]);
    const [anchor, setAnchor] = useState<string>();
    const [loading, setLoading] = useState(true);
    const [nodes, setNodes] = useState(new Map<string, NodeInfo>());
    const [reload, setReload] = useState(0);
    const [settingsProps, setSettingsOpen, renderSettings] = useModalState();

    const load = useCallback(
        async (after: string | undefined, signal?: AbortSignal) => {
            setLoading(true);
            try {
                const r = await api<{ Activities: Activity[]; More: boolean; AnchorID?: string }>({
                    url: 'drive/v2/activity',
                    method: 'get',
                    params: { Filter: filter, PageSize: PAGE_SIZE, ...(after ? { AnchorID: after } : {}) },
                    signal,
                });
                setEntries((old) => (after ? [...old, ...r.Activities] : r.Activities));
                setAnchor(r.More ? r.AnchorID : undefined);
                const resolved = await resolveNodes(nodeRefs(r.Activities, generateNodeUid));
                setNodes((old) => new Map([...old, ...resolved]));
            } finally {
                setLoading(false);
            }
        },
        [api, filter]
    );

    useEffect(() => {
        const ac = new AbortController();
        setEntries([]);
        void load(undefined, ac.signal).catch(() => undefined);
        return () => ac.abort();
    }, [load, reload]);

    const days = useMemo(() => {
        const out: { label: string; entries: Activity[] }[] = [];
        for (const a of entries) {
            const label = dayLabel(a.Time);
            if (out.at(-1)?.label !== label) {
                out.push({ label, entries: [] });
            }
            out.at(-1)!.entries.push(a);
        }
        return out;
    }, [entries]);

    return (
        <>
            <ToolbarRow
                titleArea={<span className="text-strong pl-1">{c('vd:Activity').t`Activity`}</span>}
                toolbar={
                    <Button shape="ghost" size="small" icon onClick={() => setSettingsOpen(true)} title={c('vd:Activity').t`Activity settings`}>
                        <IcCogWheel alt={c('vd:Activity').t`Activity settings`} />
                    </Button>
                }
            />
            <div className="flex-1 overflow-auto px-4 pb-4">
                <div className="flex gap-2 py-3" role="tablist">
                    {filters().map((f) => (
                        <Button
                            key={f.id}
                            role="tab"
                            aria-selected={filter === f.id}
                            size="small"
                            shape={filter === f.id ? 'solid' : 'ghost'}
                            color={filter === f.id ? 'norm' : 'weak'}
                            onClick={() => setFilter(f.id)}
                        >
                            {f.label}
                        </Button>
                    ))}
                </div>
                {days.map((day) => (
                    <section key={day.label} className="mb-2">
                        <h2 className="text-rg text-semibold color-weak mt-4 mb-0">{day.label}</h2>
                        <ul className="unstyled m-0">
                            {day.entries.map((a) => (
                                <ActivityRow key={a.ID} activity={a} nodes={nodes} />
                            ))}
                        </ul>
                    </section>
                ))}
                {loading && (
                    <div className="flex justify-center py-4">
                        <CircleLoader />
                    </div>
                )}
                {!loading && !entries.length && (
                    <p className="text-center color-weak py-8" data-testid="activity-empty">
                        {c('vd:Activity').t`No activity yet. When you or people you share with add, change or share files, it shows up here.`}
                    </p>
                )}
                {!loading && anchor && (
                    <div className="flex justify-center py-4">
                        <Button onClick={() => void load(anchor)}>{c('vd:Activity').t`Show more`}</Button>
                    </div>
                )}
            </div>
            {renderSettings && <ActivitySettingsModal {...settingsProps} onSaved={() => setReload((n) => n + 1)} />}
        </>
    );
};

const ActivityContainer = () => (
    <Routes>
        <Route path="" element={<ActivityView />} />
        <Route path="*" element={<Navigate to="/activity" replace />} />
    </Routes>
);

export default ActivityContainer;
