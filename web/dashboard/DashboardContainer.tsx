// The Dashboard: the first screen after sign-in, modelled on Nextcloud's. A greeting and four
// cards: upcoming Calendar events, Conversations, recent files and recent activity, each with a
// way into the full app. A vaultdrive addition, copied into the Drive app by
// web/scripts/dashboard.mjs.
//
// Everything on it is end-to-end encrypted, so it is decrypted here in the browser the way each
// app does it: file names with the Drive SDK (the Recent page's code), activity with the Activity
// page's code, calendar events with the calendar keys (below), and conversations come from the
// chat frame Drive already runs (web/chat/ChatContainer.tsx), which reads them from Element.
import type { ReactNode } from 'react';
import { useEffect, useMemo, useState } from 'react';
import { useNavigate } from 'react-router-dom-v5-compat';

import { c } from 'ttag';

import { useGetAddressKeys } from '@proton/account/addressKeys/hooks';
import { useGetAddresses } from '@proton/account/addresses/hooks';
import { useUser } from '@proton/account/user/hooks';
import { useApi } from '@proton/app-context/useApi';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import useAppTitle from '@proton/components/hooks/useAppTitle';
import { NodeType, generateNodeUid, getDrive } from '@proton/drive/sdk';
import { getFileIcon } from '@proton/file-icons/getFileIcon';
import { IcBolt } from '@proton/icons/icons/IcBolt';
import { IcCalendarGrid } from '@proton/icons/icons/IcCalendarGrid';
import { IcFolder } from '@proton/icons/icons/IcFolder';
import { IcSpeechBubble } from '@proton/icons/icons/IcSpeechBubble';
import { decryptPassphrase, getDecryptedCalendarKeys } from '@proton/shared/lib/calendar/crypto/keys/calendarKeys';
import { splitExtension } from '@proton/shared/lib/helpers/file';
import { dateLocale } from '@proton/shared/lib/i18n';
import { CryptoProxy, type PrivateKeyReference, type SessionKey } from '@protontech/crypto';

import { useActiveShare } from '../legacy/hooks/drive/useActiveShare';
import useDriveNavigation from '../legacy/hooks/drive/useNavigate';
import { vdDecryptListed, vdFriendlyDate, type VdRow } from '../vaultdrive/VdNodeList';
import { ActivityRow, type Activity, type NodeInfo, resolveNodes } from './ActivityContainer';
import { nodeRefs } from './activityNodes';
import { calendarOrigin } from './CalendarPageContainer';

const LIMIT = 6;

const Card = ({
    icon,
    title,
    badge,
    footer,
    onFooter,
    testId,
    children,
}: {
    icon: ReactNode;
    title: string;
    badge?: number;
    footer: string;
    onFooter: () => void;
    testId: string;
    children: ReactNode;
}) => (
    <section className="vd-dash-card" data-testid={testId}>
        <header className="vd-dash-card-head">
            <span className="vd-dash-card-icon">{icon}</span>
            <h2 className="vd-dash-card-title">{title}</h2>
            {badge ? <span className="vd-dash-badge">{badge > 99 ? '99+' : badge}</span> : null}
        </header>
        <div className="vd-dash-card-body">{children}</div>
        <footer className="vd-dash-card-foot">
            <button type="button" className="vd-dash-open" onClick={onFooter}>
                {footer}
            </button>
        </footer>
    </section>
);

const Loading = () => (
    <div className="flex justify-center py-6">
        <CircleLoader />
    </div>
);

const Empty = ({ children }: { children: ReactNode }) => <p className="vd-dash-empty">{children}</p>;

// ---- Recent files -----------------------------------------------------------------------

const RecentFiles = () => {
    const api = useApi();
    const navigate = useNavigate();
    const { navigateToNodeUid } = useDriveNavigation();
    const { defaultShareRoot } = useActiveShare();
    const [rows, setRows] = useState<VdRow[]>();
    useEffect(() => {
        let live = true;
        void api<{ Items: { VolumeID: string; LinkID: string; Time: number }[] }>({ url: 'drive/v2/recent', method: 'get', silence: true })
            .then((r) => vdDecryptListed(r.Items.slice(0, LIMIT * 2)))
            .then((out) => live && setRows(out.slice(0, LIMIT)))
            .catch(() => live && setRows([]));
        return () => {
            live = false;
        };
    }, [api]);
    return (
        <Card
            icon={<IcFolder />}
            title={c('vd:Dashboard').t`Recent files`}
            footer={c('vd:Dashboard').t`Open Files`}
            onFooter={() => navigate(`/${defaultShareRoot.shareId}/folder/${defaultShareRoot.linkId}`)}
            testId="vd-dash-files"
        >
            {!rows && <Loading />}
            {rows?.length === 0 && <Empty>{c('vd:Dashboard').t`Files you upload, change or open show up here.`}</Empty>}
            {rows?.map((r) => {
                const isFile = r.type !== NodeType.Folder;
                const Icon = getFileIcon(isFile ? r.mediaType || '' : 'Folder');
                const [base, ext] = isFile ? splitExtension(r.name) : [r.name, ''];
                return (
                    <button
                        key={r.uid}
                        type="button"
                        className="vd-dash-item"
                        onClick={() => void navigateToNodeUid(r.uid, getDrive()).catch(() => undefined)}
                        data-testid="vd-dash-file"
                    >
                        <Icon className="vd-dash-file-icon shrink-0" alt="" />
                        <span className="vd-dash-text">
                            <span className="vd-dash-main" title={r.name}>
                                <bdi>
                                    {base}
                                    {ext && <span className="vd-ext">.{ext}</span>}
                                </bdi>
                            </span>
                            <span className="vd-dash-sub">{vdFriendlyDate(r.modified)}</span>
                        </span>
                    </button>
                );
            })}
        </Card>
    );
};

// ---- Recent activity --------------------------------------------------------------------

const RecentActivity = () => {
    const api = useApi();
    const navigate = useNavigate();
    const [entries, setEntries] = useState<Activity[]>();
    const [nodes, setNodes] = useState(new Map<string, NodeInfo>());
    useEffect(() => {
        let live = true;
        void (async () => {
            try {
                const r = await api<{ Activities: Activity[] }>({
                    url: 'drive/v2/activity',
                    method: 'get',
                    params: { Filter: 'all', PageSize: LIMIT },
                    silence: true,
                });
                const resolved = await resolveNodes(nodeRefs(r.Activities, generateNodeUid));
                if (live) {
                    setNodes(resolved);
                    setEntries(r.Activities);
                }
            } catch {
                if (live) {
                    setEntries([]);
                }
            }
        })();
        return () => {
            live = false;
        };
    }, [api]);
    return (
        <Card
            icon={<IcBolt />}
            title={c('vd:Dashboard').t`Recent activity`}
            footer={c('vd:Dashboard').t`See all activity`}
            onFooter={() => navigate('/activity')}
            testId="vd-dash-activity"
        >
            {!entries && <Loading />}
            {entries?.length === 0 && <Empty>{c('vd:Dashboard').t`When you or people you share with change files, it shows up here.`}</Empty>}
            {entries && entries.length > 0 && (
                <ul className="unstyled m-0 vd-dash-activity">
                    {entries.map((a) => (
                        <ActivityRow key={a.ID} activity={a} nodes={nodes} relative />
                    ))}
                </ul>
            )}
        </Card>
    );
};

// ---- Conversations ----------------------------------------------------------------------

/** What the chat frame reports (web/chat/ChatContainer.tsx, deploy/chat/element/vaultdrive). */
type ChatRoom = { id: string; name: string; last: string; ts: number; unread: number };

const useChatRooms = () => {
    const [rooms, setRooms] = useState<ChatRoom[] | undefined>(() => (window as any).vdChatRooms);
    const [unread, setUnread] = useState<number>(() => (window as any).vdChatUnread || 0);
    useEffect(() => {
        const onRooms = (e: Event) => setRooms((e as CustomEvent).detail);
        const onUnread = (e: Event) => setUnread(Number((e as CustomEvent).detail) || 0);
        window.addEventListener('vd-chat-rooms', onRooms);
        window.addEventListener('vd-chat-unread', onUnread);
        return () => {
            window.removeEventListener('vd-chat-rooms', onRooms);
            window.removeEventListener('vd-chat-unread', onUnread);
        };
    }, []);
    return { rooms, unread };
};

const roomColors = ['#3B7BF0', '#E8772E', '#1F9D5C', '#8E5CE6', '#D6457A', '#0E9AA7', '#596273'];
const colorFor = (id: string) => roomColors[[...id].reduce((n, ch) => n + ch.charCodeAt(0), 0) % roomColors.length];

const timeShort = (ts: number) => {
    if (!ts) {
        return '';
    }
    const d = new Date(ts);
    if (d.toDateString() === new Date().toDateString()) {
        return new Intl.DateTimeFormat(dateLocale.code, { hour: 'numeric', minute: '2-digit' }).format(d);
    }
    return new Intl.DateTimeFormat(dateLocale.code, { month: 'short', day: 'numeric' }).format(d);
};

const Conversations = () => {
    const navigate = useNavigate();
    const { rooms, unread } = useChatRooms();
    const used = localStorage.getItem('vd-chat-used') === '1';
    const open = (id?: string) => {
        if (id) {
            window.dispatchEvent(new CustomEvent('vd-chat-open-room', { detail: id }));
        }
        navigate('/chat');
    };
    return (
        <Card
            icon={<IcSpeechBubble />}
            title={c('vd:Chat').t`Conversations`}
            badge={unread > 0 ? unread : undefined}
            footer={c('vd:Dashboard').t`Open Conversations`}
            onFooter={() => open()}
            testId="vd-dash-chat"
        >
            {!used && <Empty>{c('vd:Dashboard').t`Talk with the people you work with, end-to-end encrypted. Open Conversations to start.`}</Empty>}
            {used && !rooms && <Loading />}
            {used && rooms?.length === 0 && <Empty>{c('vd:Dashboard').t`No conversations yet.`}</Empty>}
            {used &&
                rooms?.slice(0, LIMIT).map((r) => (
                    <button key={r.id} type="button" className="vd-dash-item" onClick={() => open(r.id)} data-testid="vd-dash-room">
                        <span className="vd-dash-room" style={{ background: colorFor(r.id) }} aria-hidden="true">
                            {[...r.name.replace(/^[#@!]/, '')][0]?.toUpperCase() || '#'}
                        </span>
                        <span className="vd-dash-text">
                            <span className={r.unread ? 'vd-dash-main text-bold' : 'vd-dash-main'}>{r.name}</span>
                            <span className="vd-dash-sub">{r.last}</span>
                        </span>
                        <span className="vd-dash-meta">
                            <span>{timeShort(r.ts)}</span>
                            {r.unread > 0 && <span className="vd-dash-dot" aria-label={c('vd:Chat').t`Unread`} />}
                        </span>
                    </button>
                ))}
        </Card>
    );
};

// ---- Calendar -------------------------------------------------------------------------

type CalMember = { ID: string; AddressID: string; Color: string; Display: number; Name: string };
type CalKeyPacketEvent = {
    ID: string;
    CalendarID: string;
    StartTime: number;
    EndTime: number;
    FullDay: number;
    RRule: string | null;
    RecurrenceID: number | null;
    Exdates: number[];
    Color: string | null;
    SharedKeyPacket: string | null;
    AddressKeyPacket: string | null;
    AddressID?: string | null;
    SharedEvents: { Type: number; Data: string }[];
};
type Upcoming = { id: string; title: string; location: string; start: Date; end: Date; allDay: boolean; color: string; calendarID: string };

const WINDOW_DAYS = 14;

// The few ICS properties the card shows, from a decrypted VEVENT.
const icsField = (text: string, name: string) => {
    const unfolded = text.replace(/\r?\n[ \t]/g, '');
    const m = new RegExp(`^${name}(?:;[^:\\r\\n]*)?:(.*)$`, 'm').exec(unfolded);
    return m ? m[1].replace(/\\n/gi, ' ').replace(/\\([,;\\])/g, '$1').trim() : '';
};

// Occurrences of a recurring event inside [from, to): the common rules (DAILY, WEEKLY with
// BYDAY, MONTHLY and YEARLY on the start date, INTERVAL, COUNT, UNTIL). Anything rarer shows
// its first occurrence only, in the Calendar app it is complete.
const DAY = 86400;
const weekdays = ['SU', 'MO', 'TU', 'WE', 'TH', 'FR', 'SA'];
const occurrences = (e: CalKeyPacketEvent, from: number, to: number): number[] => {
    if (!e.RRule) {
        return e.StartTime < to && (e.EndTime > from || e.StartTime >= from) ? [e.StartTime] : [];
    }
    const rule = Object.fromEntries(e.RRule.replace(/^RRULE:/, '').split(';').map((p) => p.split('=') as [string, string]));
    const interval = Math.max(1, Number(rule.INTERVAL) || 1);
    const count = rule.COUNT ? Number(rule.COUNT) : Infinity;
    const until = rule.UNTIL ? Date.UTC(+rule.UNTIL.slice(0, 4), +rule.UNTIL.slice(4, 6) - 1, +rule.UNTIL.slice(6, 8), +(rule.UNTIL.slice(9, 11) || 23), +(rule.UNTIL.slice(11, 13) || 59), +(rule.UNTIL.slice(13, 15) || 59)) / 1000 : Infinity;
    const duration = e.EndTime - e.StartTime;
    const exdates = new Set(e.Exdates || []);
    const out: number[] = [];
    const start = new Date(e.StartTime * 1000);
    let n = 0;
    const push = (t: number) => {
        n++;
        if (t > until || n > count) {
            return false;
        }
        if (t + duration > from && t < to && !exdates.has(t)) {
            out.push(t);
        }
        return t < to;
    };
    if (rule.FREQ === 'DAILY' || (rule.FREQ === 'WEEKLY' && !rule.BYDAY)) {
        const step = (rule.FREQ === 'DAILY' ? 1 : 7) * interval * DAY;
        for (let t = e.StartTime; n < 5000 && push(t); t += step) {
            // walking
        }
    } else if (rule.FREQ === 'WEEKLY') {
        const days = new Set(String(rule.BYDAY).split(',').map((d) => weekdays.indexOf(d.slice(-2))));
        const weekStart = e.StartTime - start.getUTCDay() * DAY;
        for (let w = 0; n < 5000; w += interval) {
            let more = true;
            for (let d = 0; d < 7 && more; d++) {
                const t = weekStart + (w * 7 + d) * DAY;
                if (t >= e.StartTime && days.has(d)) {
                    more = push(t);
                }
            }
            if (!more || weekStart + w * 7 * DAY > to) {
                break;
            }
        }
    } else if (rule.FREQ === 'MONTHLY' || rule.FREQ === 'YEARLY') {
        for (let i = 0; n < 2000; i += interval) {
            const d = new Date(start);
            if (rule.FREQ === 'MONTHLY') {
                d.setUTCMonth(start.getUTCMonth() + i);
            } else {
                d.setUTCFullYear(start.getUTCFullYear() + i);
            }
            if (d.getUTCDate() !== start.getUTCDate()) {
                continue; // no 31st this month
            }
            if (!push(d.getTime() / 1000)) {
                break;
            }
        }
    } else {
        push(e.StartTime);
    }
    return out;
};

const useUpcoming = () => {
    const api = useApi();
    const getAddresses = useGetAddresses();
    const getAddressKeys = useGetAddressKeys();
    const [events, setEvents] = useState<Upcoming[]>();
    useEffect(() => {
        let live = true;
        void (async () => {
            const from = Math.floor(Date.now() / 1000);
            const to = from + WINDOW_DAYS * DAY;
            const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
            const addresses = await getAddresses();
            const own = new Set(addresses.map((a) => a.ID));
            const { Calendars = [] } = await api<{ Calendars: { ID: string; Members: CalMember[] }[] }>({
                url: 'calendar/v1',
                method: 'get',
                silence: true,
            });
            const out: Upcoming[] = [];
            await Promise.all(
                Calendars.map(async (cal) => {
                    const member = cal.Members.find((m) => own.has(m.AddressID));
                    if (!member || member.Display === 0) {
                        return;
                    }
                    try {
                        const boot = await api<{
                            Keys: { ID: string; PrivateKey: string; PassphraseID: string }[];
                            Passphrase: { ID: string; MemberPassphrases: { MemberID: string; Passphrase: string }[] };
                        }>({ url: `calendar/v2/${cal.ID}/bootstrap`, method: 'get', silence: true });
                        const memberPassphrase = boot.Passphrase.MemberPassphrases.find((p) => p.MemberID === member.ID);
                        if (!memberPassphrase) {
                            return;
                        }
                        const addressKeys = (await getAddressKeys(member.AddressID)).map((k) => k.privateKey);
                        const passphrase = await decryptPassphrase({ armoredPassphrase: memberPassphrase.Passphrase, privateKeys: addressKeys });
                        const calendarKeys = (await getDecryptedCalendarKeys(boot.Keys, { [boot.Passphrase.ID]: passphrase })).map((k) => k.privateKey);
                        const listed: CalKeyPacketEvent[] = [];
                        // Inside the window, and recurring or long events that began before it.
                        for (const Type of [0, 1, 2, 3]) {
                            const r = await api<{ Events: CalKeyPacketEvent[] }>({
                                url: `calendar/v1/${cal.ID}/events`,
                                method: 'get',
                                params: { Start: from, End: to, Timezone: timezone, Type, Page: 0, PageSize: 100 },
                                silence: true,
                            });
                            listed.push(...r.Events);
                        }
                        const seen = new Set<string>();
                        for (const e of listed) {
                            if (seen.has(e.ID) || e.RecurrenceID) {
                                continue;
                            }
                            seen.add(e.ID);
                            const starts = occurrences(e, from, to);
                            if (!starts.length) {
                                continue;
                            }
                            const { title, location } = await readEvent(e, calendarKeys, e.AddressKeyPacket && e.AddressID ? (await getAddressKeys(e.AddressID)).map((k) => k.privateKey) : []);
                            for (const s of starts) {
                                out.push({
                                    id: `${e.ID}:${s}`,
                                    title: title || c('vd:Dashboard').t`(no title)`,
                                    location,
                                    start: new Date(s * 1000),
                                    end: new Date((s + e.EndTime - e.StartTime) * 1000),
                                    allDay: !!e.FullDay,
                                    color: e.Color || member.Color || '#3B7BF0',
                                    calendarID: cal.ID,
                                });
                            }
                        }
                    } catch {
                        // A calendar this account can't read is left out.
                    }
                })
            );
            if (live) {
                setEvents(out.sort((a, b) => a.start.getTime() - b.start.getTime()).slice(0, LIMIT));
            }
        })().catch(() => live && setEvents([]));
        return () => {
            live = false;
        };
    }, [api]);
    return events;
};

// The event's title and location: the shared, encrypted part of the event, opened with its
// session key (from the calendar's key, or an invitation's address key).
const readEvent = async (e: CalKeyPacketEvent, calendarKeys: PrivateKeyReference[], addressKeys: PrivateKeyReference[]) => {
    const packet = e.AddressKeyPacket || e.SharedKeyPacket;
    let sessionKey: SessionKey | undefined;
    if (packet) {
        sessionKey = await CryptoProxy.decryptSessionKey({
            binaryMessage: Uint8Array.fromBase64(packet),
            decryptionKeys: e.AddressKeyPacket ? addressKeys : calendarKeys,
        });
    }
    let text = '';
    for (const card of e.SharedEvents || []) {
        if ((card.Type === 1 || card.Type === 3) && sessionKey) {
            const { data } = await CryptoProxy.decryptMessage({
                binaryMessage: Uint8Array.fromBase64(card.Data),
                sessionKeys: [sessionKey],
                format: 'binary',
            });
            text += new TextDecoder().decode(data);
        } else if (card.Type === 0 || card.Type === 2) {
            text += card.Data;
        }
        text += '\n';
    }
    return { title: icsField(text, 'SUMMARY'), location: icsField(text, 'LOCATION') };
};

const Calendar = () => {
    const events = useUpcoming();
    const navigate = useNavigate();
    const month = new Intl.DateTimeFormat(dateLocale.code, { month: 'short' });
    const time = new Intl.DateTimeFormat(dateLocale.code, { hour: 'numeric', minute: '2-digit' });
    const openEvent = () => navigate('/cal');
    return (
        <Card
            icon={<IcCalendarGrid />}
            title={c('vd:Dashboard').t`Upcoming events`}
            footer={c('vd:Dashboard').t`Open Calendar`}
            onFooter={() => navigate('/cal')}
            testId="vd-dash-calendar"
        >
            {!events && <Loading />}
            {events?.length === 0 && <Empty>{c('vd:Dashboard').t`Nothing planned for the next two weeks.`}</Empty>}
            {events?.map((e) => (
                <button key={e.id} type="button" className="vd-dash-item" onClick={openEvent} data-testid="vd-dash-event">
                    <span className="vd-dash-date" aria-hidden="true">
                        <span>{month.format(e.start)}</span>
                        <strong>{e.start.getDate()}</strong>
                    </span>
                    <span className="vd-dash-bar" style={{ background: e.color }} aria-hidden="true" />
                    <span className="vd-dash-text">
                        <span className="vd-dash-main">{e.title}</span>
                        <span className="vd-dash-sub">
                            {e.allDay ? c('vd:Dashboard').t`All day` : `${time.format(e.start)} – ${time.format(e.end)}`}
                            {e.location ? ` · ${e.location}` : ''}
                        </span>
                    </span>
                </button>
            ))}
        </Card>
    );
};

// ---- The page ---------------------------------------------------------------------------

const greeting = (name: string) => {
    const hour = new Date().getHours();
    if (hour < 5 || hour >= 18) {
        return name ? c('vd:Dashboard').t`Good evening, ${name}` : c('vd:Dashboard').t`Good evening`;
    }
    if (hour < 12) {
        return name ? c('vd:Dashboard').t`Good morning, ${name}` : c('vd:Dashboard').t`Good morning`;
    }
    return name ? c('vd:Dashboard').t`Good afternoon, ${name}` : c('vd:Dashboard').t`Good afternoon`;
};

const DashboardContainer = () => {
    useAppTitle(c('vd:Dashboard').t`Dashboard`);
    const [user] = useUser();
    const first = (user?.DisplayName || user?.Name || '').trim().split(/\s+/)[0] || '';
    const today = useMemo(
        () => new Intl.DateTimeFormat(dateLocale.code, { weekday: 'long', day: 'numeric', month: 'long' }).format(new Date()),
        []
    );
    // Calendar keeps its own sign-in: warm it up so "Open Calendar" is quick.
    useEffect(() => {
        const link = document.createElement('link');
        link.rel = 'preconnect';
        link.href = calendarOrigin();
        document.head.appendChild(link);
        return () => link.remove();
    }, []);
    return (
        <div className="vd-dashboard flex-1 overflow-auto" data-testid="vd-dashboard">
            <div className="vd-dash-hello">
                <h1>{greeting(first)}</h1>
                <p>{today}</p>
            </div>
            <div className="vd-dash-grid">
                <Calendar />
                <Conversations />
                <RecentFiles />
                <RecentActivity />
            </div>
        </div>
    );
};

export default DashboardContainer;
