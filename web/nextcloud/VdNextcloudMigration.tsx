// Moving from Nextcloud: a vaultdrive addition, copied into the Drive app by
// web/scripts/nextcloud-migration.mjs. See docs/nextcloud-migration.md.
//
// - VdNextcloudMigrationPrompt asks, the first time someone opens Drive, whether they want to bring
//   their files over from the organization's Nextcloud server (when the server names one).
// - VdNextcloudMigrationSidebarItem is the way back to the page later.
// - The page signs in to Nextcloud, lists the files, downloads each one through the vaultdrive
//   server's relay (GET /drive/v2/migration/nextcloud/file, which keeps nothing) and uploads it
//   with the Drive SDK, which encrypts the file and its name on this device as every upload is.
//   Folders are made as they were, and shares are made again where they can be.
//
// Resuming: what is already in Drive with the same name and size is skipped, so a move that was
// stopped, or a tab that was closed, picks up where it was by starting again. A file that changed
// in Nextcloud since gets a new revision. The Nextcloud sign-in is kept in this tab only
// (sessionStorage) and the app password is deleted in Nextcloud when the move is done.
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Navigate, Route, Routes, useNavigate } from 'react-router-dom-v5-compat';

import { c, msgid } from 'ttag';

import { useUser } from '@proton/account/user/hooks';
import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { Button } from '@proton/atoms/Button/Button';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import Copy from '@proton/components/components/button/Copy';
import SettingsLink from '@proton/components/components/link/SettingsLink';
import ModalTwo from '@proton/components/components/modalTwo/Modal';
import ModalTwoContent from '@proton/components/components/modalTwo/ModalContent';
import ModalTwoFooter from '@proton/components/components/modalTwo/ModalFooter';
import ModalTwoHeader from '@proton/components/components/modalTwo/ModalHeader';
import useAppTitle from '@proton/components/hooks/useAppTitle';
import useAuthentication from '@proton/components/hooks/useAuthentication';
import {
    MemberRole,
    type NodeEntity,
    NodeType,
    NodeWithSameNameExistsValidationError,
    getDrive,
} from '@proton/drive/sdk';
import { IcArrowsSwitch } from '@proton/icons/icons/IcArrowsSwitch';
import { IcKey } from '@proton/icons/icons/IcKey';
import { IcLock } from '@proton/icons/icons/IcLock';
import { IcUsers } from '@proton/icons/icons/IcUsers';
import humanSize from '@proton/shared/lib/helpers/humanSize';
import { MNEMONIC_STATUS } from '@proton/shared/lib/interfaces/User';

import { ToolbarRow } from '../statelessComponents/ToolbarRow/ToolbarRow';

const BASE = 'drive/v2/migration/nextcloud';
const API_PREFIX = '/api/';
const AUTH_KEY = 'vd-nextcloud-auth';
const SERVER_KEY = 'vd-nextcloud-server';
const FILE_CONCURRENCY = 3;
const LIST_CONCURRENCY = 4;
const RETRIES = 3;
// Files from this size on are read in pieces of RANGE_PIECE (see openFile).
const RANGED_FROM = 16 * 1024 * 1024;
const RANGE_PIECE = 8 * 1024 * 1024;
// Sent with the new state whenever it changes, so the sidebar entry can go once the move is done.
const STATE_EVENT = 'vd:migration-state';

type MigrationState = {
    Available: boolean;
    ServerURL: string;
    Prompt: boolean;
    State: '' | 'later' | 'declined' | 'in_progress' | 'done';
    Folders: number;
    Files: number;
    Bytes: number;
    DoneFiles: number;
    DoneBytes: number;
    FailedFiles: number;
    SharesDone: number;
    SharesSkipped: number;
    Finished: number;
    Demo?: { Login: string; Password: string } | null;
};

type NCAuth = {
    server: string;
    login: string;
    password: string;
    user: string;
    displayName: string;
    fromLoginFlow: boolean;
};

type NCItem = {
    Path: string;
    Name: string;
    IsFolder: boolean;
    Size: number;
    ModifyTime: number;
    MIMEType: string;
};

type NCShare = {
    Path: string;
    IsFolder: boolean;
    ShareType: number;
    ShareWith: string;
    DisplayName: string;
    Email: string;
    Permissions: number;
    ExpireTime: number;
    HasPassword: boolean;
};

type Failure = { path: string; error: string };

// A share of the old drive to make again, once the person has said yes.
type PlannedShare = { share: NCShare; uid: string; role: MemberRole; who: string };

const SHARE_USER = 0;
const SHARE_PUBLIC_LINK = 3;
const SHARE_EMAIL = 4;
const PERMISSION_UPDATE = 2;

const serverHeader = (server: string): Record<string, string> => (server ? { 'X-Nextcloud-Server': server } : {});

// onServerHost checks that the sign-in page the old drive named is on the old drive's own host,
// over https (or http when the old drive itself is), so a server talked into naming another site
// can't send the person there.
const onServerHost = (loginURL: string, server: string, operators = false) => {
    try {
        const login = new URL(loginURL);
        const base = new URL(server);
        return (
            (operators || login.host === base.host) &&
            (login.protocol === 'https:' || (login.protocol === 'http:' && base.protocol === 'http:'))
        );
    } catch {
        return false;
    }
};

const authHeader = (a: { server: string; login: string; password: string }) => ({
    ...serverHeader(a.server),
    'X-Nextcloud-Auth': btoa(String.fromCharCode(...new TextEncoder().encode(`${a.login}:${a.password}`))),
});

const loadServer = () => {
    try {
        return localStorage.getItem(SERVER_KEY) || '';
    } catch {
        return '';
    }
};

const loadAuth = (): NCAuth | undefined => {
    try {
        const raw = sessionStorage.getItem(AUTH_KEY);
        return raw ? (JSON.parse(raw) as NCAuth) : undefined;
    } catch {
        return undefined;
    }
};

const saveAuth = (a: NCAuth | undefined) => {
    try {
        if (a) {
            sessionStorage.setItem(AUTH_KEY, JSON.stringify(a));
        } else {
            sessionStorage.removeItem(AUTH_KEY);
        }
    } catch {
        // Private windows may refuse storage; the sign-in then lasts as long as the page.
    }
};

const errorText = (e: unknown): string => {
    const anyE = e as { data?: { Error?: string }; message?: string };
    return anyE?.data?.Error || anyE?.message || String(e);
};

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

// A sign-in to the old drive waiting for the person (Login Flow v2), kept for the tab so that it
// carries on if a phone reloads the page while the person is in the sign-in tab.
const PENDING_KEY = 'vd-nextcloud-login';
const LOGIN_WAIT = 15 * 60 * 1000;
type PendingLogin = { url: string; token: string; server: string; until: number };
const loadPending = (): PendingLogin | undefined => {
    try {
        const p = JSON.parse(sessionStorage.getItem(PENDING_KEY) || 'null') as PendingLogin | null;
        return p && p.until > Date.now() ? p : undefined;
    } catch {
        return undefined;
    }
};
const savePending = (p?: PendingLogin) => {
    try {
        if (p) {
            sessionStorage.setItem(PENDING_KEY, JSON.stringify(p));
        } else {
            sessionStorage.removeItem(PENDING_KEY);
        }
    } catch {
        // kept in memory only
    }
};

// Phones and tablets: their browsers block or lose a window opened after a network round trip,
// so the person taps a link to the sign-in page instead.
const isMobile = () =>
    /iPhone|iPad|iPod|Android/i.test(navigator.userAgent) ||
    (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);

const hostOf = (url: string) => {
    try {
        return new URL(url).host;
    } catch {
        return url;
    }
};

const nodeName = (n: NodeEntity) => (n.name.ok ? n.name.value : undefined);

/** Runs fn over items, at most `limit` at a time, until done or the signal aborts. */
const pool = async <T,>(items: T[], limit: number, signal: AbortSignal, fn: (item: T) => Promise<void>) => {
    let next = 0;
    const worker = async () => {
        while (!signal.aborted && next < items.length) {
            const item = items[next++];
            await fn(item);
        }
    };
    await Promise.all(Array.from({ length: Math.min(limit, items.length) }, worker));
};

const useMigrationApi = () => {
    const api = useApi();
    const getState = useCallback(
        () => api<{ Migration: MigrationState }>({ url: BASE, method: 'get', silence: true }).then((r) => r.Migration),
        [api]
    );
    const putState = useCallback(
        (data: Partial<MigrationState>) =>
            api<{ Migration: MigrationState }>({ url: BASE, method: 'put', data, silence: true }).then((r) => {
                window.dispatchEvent(new CustomEvent(STATE_EVENT, { detail: r.Migration }));
                return r.Migration;
            }),
        [api]
    );
    return { api, getState, putState };
};

// ---- Look ----

// Kept quiet and in the app's own style: theme colours only (var(--primary) and the like), so it
// follows light, dark and the brand's accent; logical properties only, so Arabic mirrors it.
const MIGRATION_CSS = `
.vdm-page{padding:1.5rem;max-width:54rem}
.vdm-head{display:flex;align-items:flex-start;gap:1rem;flex-wrap:wrap}
.vdm-head>.flex-1{flex:1 1 16rem}
.vdm-head h1{font:500 22px/30px var(--font-sans,inherit);margin:0}
.vdm-head p{margin:.1rem 0 0;color:var(--text-weak);font-variant-numeric:tabular-nums}
.vdm-track{height:4px;border-radius:2px;background:var(--line,var(--border-weak));overflow:hidden;margin:1.1rem 0 .5rem}
.vdm-track i{display:block;height:100%;border-radius:2px;background:var(--ink,var(--text-norm));transition:width var(--d-signature,.28s) var(--ease,ease)}
.vdm-note{display:flex;align-items:center;gap:.4rem;color:var(--text-weak);font:400 var(--t-meta,13px/18px) var(--font-sans,inherit)}
.vdm-table{margin-top:1.4rem;list-style:none;padding:0}
.vdm-row{display:grid;grid-template-columns:2.25rem minmax(0,1fr) 11rem 5.5rem;gap:.75rem;align-items:center;min-height:var(--row-h,44px);padding:.4rem .5rem;border-radius:10px;font:400 var(--t-body,14px/20px) var(--font-sans,inherit)}
.vdm-row.vdm-th{font:400 12.5px/18px var(--font-sans,inherit);color:var(--text-weak);min-height:0;padding-block:.5rem;border-radius:0;border-bottom:1px solid var(--line,var(--border-weak))}
.vdm-row:not(.vdm-th):hover{background:var(--sunken,var(--background-weak))}
.vdm-ext{width:26px;height:28px;display:grid;place-items:end center;padding-bottom:5px;border:1.1px solid var(--fam-other-stroke);border-radius:2px;background:var(--fam-other-soft);clip-path:polygon(0 0,62% 0,100% 23%,100% 100%,0 100%);font:500 7px/1 var(--font-mono,monospace);color:var(--fam-other-ink);overflow:hidden}
img.vdm-ext{padding:0;border-radius:var(--r-control,4px);clip-path:none;border:0}
.vdm-f-doc{background:var(--fam-doc-soft);border-color:var(--fam-doc-stroke);color:var(--fam-doc-ink)}
.vdm-f-sheet{background:var(--fam-sheet-soft);border-color:var(--fam-sheet-stroke);color:var(--fam-sheet-ink)}
.vdm-f-slide{background:var(--fam-slide-soft);border-color:var(--fam-slide-stroke);color:var(--fam-slide-ink)}
.vdm-f-pdf{background:var(--fam-pdf-soft);border-color:var(--fam-pdf-stroke);color:var(--fam-pdf-ink)}
.vdm-f-image{background:var(--fam-image-soft);border-color:var(--fam-image-stroke);color:var(--fam-image-ink)}
.vdm-name{white-space:nowrap;overflow:hidden;text-overflow:ellipsis;font-weight:500}.vdm-name small{display:block;color:var(--text-weak);font:400 var(--t-meta,13px/18px) var(--font-sans,inherit);overflow:hidden;text-overflow:ellipsis}
.vdm-st{font:400 var(--t-meta,13px/18px) var(--font-sans,inherit);color:var(--text-weak);display:flex;align-items:center;gap:.35rem}
.vdm-st-enc{color:var(--text-weak)}.vdm-st-ok{color:var(--text-weak)}.vdm-st-ok b{color:var(--seal,var(--signal-success));font-weight:500}
.vdm-mini{height:2px;border-radius:1px;background:var(--sunken,var(--border-weak));margin-top:.3rem;overflow:hidden}.vdm-mini i{display:block;height:100%;background:var(--ink,var(--text-norm));transition:width var(--d-base,.18s) var(--ease,ease)}
.vdm-size{text-align:end;color:var(--text-weak);font:400 var(--t-meta,13px/18px) var(--font-sans,inherit);font-variant-numeric:tabular-nums}
.vdm-more{color:var(--text-weak);font:400 var(--t-meta,13px/18px) var(--font-sans,inherit);padding:.6rem .25rem}
.vdm-sum{display:grid;grid-template-columns:max-content 1fr;gap:.5rem 2rem;margin:1.1rem 0 .75rem;padding:.9rem 0;border-block:1px solid var(--line,var(--border-weak));max-width:28rem}
.vdm-sum>div{display:contents}
.vdm-sum b{order:2;font:500 var(--t-body,14px/20px) var(--font-sans,inherit);font-variant-numeric:tabular-nums}.vdm-sum span{order:1;color:var(--text-weak);font:400 var(--t-meta,13px/18px) var(--font-sans,inherit)}
.vdm-spacer{flex:1}
[data-testid=nextcloud-migration] .text-bold,[data-testid=nextcloud-migration] .text-strong{font-weight:500}
[data-testid=nextcloud-migration] .rounded{border-radius:14px}
.vdm-h{font:500 17px/24px var(--font-sans,inherit);margin:0 0 .5rem}
@media (max-width:40rem){
 .vdm-page{padding:1rem}
 .vdm-row{grid-template-columns:2rem minmax(0,1fr) 7.5rem}.vdm-size{display:none}
}
@media (prefers-reduced-motion:reduce){.vdm-track i,.vdm-mini i{transition:none}}
`;

const MigrationStyle = () => <style>{MIGRATION_CSS}</style>;

// A file's family (Ledger's file-type colours) by its extension.
const EXT_FAMILY: Record<string, string> = {
    pdf: 'pdf', doc: 'doc', docx: 'doc', odt: 'doc', txt: 'doc', md: 'doc', rtf: 'doc',
    xls: 'sheet', xlsx: 'sheet', ods: 'sheet', csv: 'sheet', ppt: 'slide', pptx: 'slide', odp: 'slide', key: 'slide',
    jpg: 'image', jpeg: 'image', png: 'image', gif: 'image', heic: 'image', webp: 'image', svg: 'image',
    mp4: 'image', mov: 'image', mkv: 'image', avi: 'image', webm: 'image',
};
// A file's type, or its thumbnail when one was made on the way.
const FileBadge = ({ name, thumb }: { name: string; thumb?: string }) => {
    if (thumb) {
        return <img className="vdm-ext" src={thumb} alt="" style={{ objectFit: 'cover' }} />;
    }
    const dot = name.lastIndexOf('.');
    const ext = dot > 0 ? name.slice(dot + 1).toLowerCase() : '';
    const family = EXT_FAMILY[ext] || 'other';
    return (
        <span className={`vdm-ext vdm-f-${family}`} aria-hidden>
            {ext.slice(0, 4).toUpperCase()}
        </span>
    );
};

const folderOf = (path: string) => path.slice(1, Math.max(1, path.lastIndexOf('/'))).split('/').join(' / ');

// Thumbnails for photos, made on this device from the bytes on their way (never sent anywhere).
const THUMB_TYPES = /^image\/(jpeg|png|gif|webp)$/;
const THUMB_MAX_BYTES = 25 * 1024 * 1024;
const makeThumb = async (stream: ReadableStream<Uint8Array<ArrayBuffer>>, type: string) => {
    const blob = await new Response(stream).blob();
    const bitmap = await createImageBitmap(new Blob([blob], { type }), { resizeWidth: 64, resizeQuality: 'medium' });
    const canvas = document.createElement('canvas');
    canvas.width = 64;
    canvas.height = 64;
    const ctx = canvas.getContext('2d')!;
    const s = Math.min(bitmap.width, bitmap.height);
    ctx.drawImage(bitmap, (bitmap.width - s) / 2, (bitmap.height - s) / 2, s, s, 0, 0, 64, 64);
    bitmap.close();
    return canvas.toDataURL('image/jpeg', 0.7);
};

// A duration in words, rounded the way a person would say it.
const durationText = (seconds: number) => {
    if (seconds < 60) {
        return c('vd:Migration').t`less than a minute left`;
    }
    const minutes = Math.round(seconds / 60);
    if (minutes < 60) {
        return c('vd:Migration').ngettext(msgid`about ${minutes} minute left`, `about ${minutes} minutes left`, minutes);
    }
    const hours = Math.floor(minutes / 60);
    const rest = minutes % 60;
    return c('vd:Migration').t`about ${hours} h ${rest} min left`;
};

// ---- First sign-in prompt ----

// Sent to open the welcome again, from the migration page.
const WELCOME_EVENT = 'vd:migration-welcome';
const showWelcome = () => window.dispatchEvent(new Event(WELCOME_EVENT));

export const VdNextcloudMigrationPrompt = () => {
    const { getState, putState } = useMigrationApi();
    const navigate = useNavigate();
    const [state, setState] = useState<MigrationState>();
    const [open, setOpen] = useState(false);

    useEffect(() => {
        const reopen = () => {
            void getState()
                .then((s) => {
                    // Shown as the welcome, whatever was answered before.
                    setState({ ...s, State: s.State === 'in_progress' ? s.State : '' });
                    setOpen(true);
                })
                .catch(() => undefined);
        };
        window.addEventListener(WELCOME_EVENT, reopen);
        return () => window.removeEventListener(WELCOME_EVENT, reopen);
    }, [getState]);

    useEffect(() => {
        if (window.location.pathname.includes('/migrate-nextcloud')) {
            return;
        }
        let cancelled = false;
        let timer: ReturnType<typeof setTimeout>;
        // Once the app is up and no other dialog (such as Drive's welcome) is open, so the question
        // doesn't fight them for attention.
        const ask = () => {
            if (cancelled) {
                return;
            }
            if (document.querySelector('.modal-two')) {
                timer = setTimeout(ask, 1500);
                return;
            }
            void getState()
                .then((s) => {
                    if (!cancelled && s.Prompt) {
                        setState(s);
                        setOpen(true);
                    }
                })
                .catch(() => undefined);
        };
        timer = setTimeout(ask, 1500);
        return () => {
            cancelled = true;
            clearTimeout(timer);
        };
    }, [getState]);

    if (!state || !open) {
        return null;
    }
    const host = hostOf(state.ServerURL || loadServer());
    const resuming = state.State === 'in_progress';
    const answer = (s: MigrationState['State']) => {
        setOpen(false);
        void putState({ State: s }).catch(() => undefined);
    };

    return (
        <ModalTwo open={open} onClose={() => answer('later')} size="medium" data-testid="nextcloud-prompt">
            <ModalTwoHeader
                title={
                    resuming
                        ? c('vd:Migration').t`Finish moving your files from your old drive?`
                        : c('vd:Migration').t`Your drive is now end-to-end encrypted`
                }
            />
            <ModalTwoContent>
                {resuming ? (
                    <p className="mt-0">
                        {c('vd:Migration')
                            .t`You started moving your files from your old drive and the move did not finish. Continue where it stopped: what is already here is skipped.`}
                    </p>
                ) : (
                    <>
                        <p className="mt-0">
                            {c('vd:Migration')
                                .t`Welcome to the new drive. Everything you keep here is encrypted on your device before it is uploaded.`}
                        </p>
                        <ul className="unstyled my-4 flex flex-column gap-3">
                            <li className="flex flex-nowrap gap-3">
                                <IcLock className="shrink-0 mt-0.5 color-weak" />
                                <span>
                                    {c('vd:Migration')
                                        .t`Files and their names are encrypted on your device before they are stored.`}
                                </span>
                            </li>
                            <li className="flex flex-nowrap gap-3">
                                <IcUsers className="shrink-0 mt-0.5 color-weak" />
                                <span>
                                    {c('vd:Migration')
                                        .t`Only you and the people you share with can open them. If your organization manages your keys, its owner can sign in to your account and open them too. Each time is recorded in the organization's audit log.`}
                                </span>
                            </li>
                            <li className="flex flex-nowrap gap-3">
                                <IcKey className="shrink-0 mt-0.5 color-weak" />
                                <span>
                                    {c('vd:Migration')
                                        .t`If you forget your password, your recovery phrase gets you back in. You'll be asked to save it.`}
                                </span>
                            </li>
                        </ul>
                        <h3 className="text-rg text-bold mb-1">{c('vd:Migration').t`Bring your files with you`}</h3>
                        <p className="mt-0">
                            {host
                                ? c('vd:Migration')
                                      .t`Copy your files, folders and shares from your old drive at ${host}. Nothing is deleted there.`
                                : c('vd:Migration')
                                      .t`Copy your files, folders and shares from your old drive. Nothing is deleted there.`}
                        </p>
                        {state.Demo && <DemoAccount demo={state.Demo} />}
                    </>
                )}
            </ModalTwoContent>
            <ModalTwoFooter>
                {resuming ? (
                    <Button onClick={() => answer('in_progress')}>{c('vd:Migration').t`Later`}</Button>
                ) : (
                    <div className="flex gap-2">
                        <Button onClick={() => answer('declined')} data-testid="nextcloud-prompt-never">
                            {c('vd:Migration').t`I had no old drive`}
                        </Button>
                        <Button onClick={() => answer('later')}>{c('vd:Migration').t`Not now`}</Button>
                    </div>
                )}
                <Button
                    color="norm"
                    data-testid="nextcloud-prompt-yes"
                    onClick={() => {
                        setOpen(false);
                        navigate('/migrate-nextcloud');
                    }}
                >
                    {resuming ? c('vd:Migration').t`Continue` : c('vd:Migration').t`Move my files`}
                </Button>
            </ModalTwoFooter>
        </ModalTwo>
    );
};

// DemoAccount shows the demo account of the old drive, for people trying the move out.
const DemoAccount = ({ demo }: { demo: { Login: string; Password: string } }) => {
    const { createNotification } = useNotifications();
    const copied = () => createNotification({ text: c('vd:Migration').t`Copied` });
    const row = (label: string, value: string, testId: string) => (
        <div className="flex flex-nowrap items-center gap-2">
            <span className="color-weak" style={{ minWidth: '7rem' }}>
                {label}
            </span>
            <code className="flex-1 text-ellipsis" data-testid={testId}>
                {value}
            </code>
            <Copy size="small" shape="ghost" value={value} onCopy={copied} tooltipText={c('vd:Migration').t`Copy`} />
        </div>
    );
    return (
        <div className="rounded border p-3 bg-weak" data-testid="nextcloud-demo">
            <p className="mt-0 mb-2 text-bold">{c('vd:Migration').t`Trying it out? Use the demo account`}</p>
            {row(c('vd:Migration').t`User name`, demo.Login, 'nextcloud-demo-login')}
            {row(c('vd:Migration').t`Password`, demo.Password, 'nextcloud-demo-password')}
        </div>
    );
};

// ---- Sidebar entry ----

export const VdNextcloudMigrationSidebarItem = ({
    render,
}: {
    render: (label: string) => JSX.Element;
}) => {
    const { getState } = useMigrationApi();
    const [show, setShow] = useState(false);
    useEffect(() => {
        // Only until the move is set up: once it is done, or the person had no old drive, the
        // entry goes. The page itself stays at /migrate-nextcloud for "Copy again".
        const update = (s: MigrationState) => setShow(s.Available && s.State !== 'done' && s.State !== 'declined');
        void getState()
            .then(update)
            .catch(() => undefined);
        const onChange = (e: Event) => update((e as CustomEvent<MigrationState>).detail);
        window.addEventListener(STATE_EVENT, onChange);
        return () => window.removeEventListener(STATE_EVENT, onChange);
    }, [getState]);
    return show ? render(c('vd:Migration').t`Move from old cloud`) : null;
};

export const VdNextcloudMigrationIcon = IcArrowsSwitch;

// ---- The page ----

type Phase = 'intro' | 'connect' | 'scan' | 'ready' | 'moving' | 'paused' | 'shares' | 'confirmShares' | 'done';

type Progress = {
    folders: number;
    files: number;
    bytes: number;
    doneFiles: number;
    doneBytes: number;
    skippedFiles: number;
    sharesDone: number;
    sharesSkipped: number;
    // Bytes actually sent this run (not counting files skipped as already here): the speed.
    sentBytes: number;
    // The files on their way, and the last ones done.
    current: ActiveFile[];
    recent: { path: string; name: string; size: number; skipped: boolean; thumb?: string }[];
    startedAt: number;
    finishedAt: number;
};

type ActiveFile = { path: string; name: string; size: number; uploaded: number; started: boolean; thumb?: string };
const RECENT_FILES = 5;

const emptyProgress = (): Progress => ({
    folders: 0,
    files: 0,
    bytes: 0,
    doneFiles: 0,
    doneBytes: 0,
    skippedFiles: 0,
    sharesDone: 0,
    sharesSkipped: 0,
    sentBytes: 0,
    current: [],
    recent: [],
    startedAt: 0,
    finishedAt: 0,
});

const MigrationView = () => {
    useAppTitle(c('vd:Migration').t`Move from old cloud`);
    const { api, getState, putState } = useMigrationApi();
    const authentication = useAuthentication();
    const [user] = useUser();
    const navigate = useNavigate();

    const [server, setServer] = useState<MigrationState>();
    const [phase, setPhase] = useState<Phase>('intro');
    const [auth, setAuth] = useState<NCAuth | undefined>(loadAuth);
    const [ncServer, setNcServer] = useState(loadServer);
    const [error, setError] = useState<string>();
    const [busy, setBusy] = useState(false);
    const [manual, setManual] = useState(false);
    const [pending, setPending] = useState<PendingLogin | undefined>(loadPending);
    const [otherServer, setOtherServer] = useState(false);
    const pollGen = useRef(0);
    const [login, setLogin] = useState('');
    const [password, setPassword] = useState('');
    const [recoveryAck, setRecoveryAck] = useState(false);
    const [progress, setProgress] = useState<Progress>(emptyProgress);
    const [failures, setFailures] = useState<Failure[]>([]);
    const [skippedShares, setSkippedShares] = useState<{ path: string; reason: string }[]>([]);
    const [noEmailShares, setNoEmailShares] = useState<{ path: string; name: string }[]>([]);
    const [plannedShares, setPlannedShares] = useState<PlannedShare[]>([]);

    const items = useRef<NCItem[]>([]);
    const nodeByPath = useRef(new Map<string, string>()); // Nextcloud path -> Drive node UID
    // Drive nodes this page made (folders created, files uploaded): only these are shared again, so a
    // share in the old drive never opens up something that was already in Drive before the move,
    // such as a folder of the same name it was merged into.
    const made = useRef(new Set<string>());
    const childrenCache = useRef(new Map<string, Map<string, NodeEntity>>()); // folder UID -> name -> node
    const abort = useRef<AbortController>();
    const prog = useRef<Progress>(emptyProgress());
    const lastReport = useRef(0);
    const thumbs = useRef(new Map<string, string>());

    const hasRecoveryPhrase = user?.MnemonicStatus === MNEMONIC_STATUS.SET;

    useEffect(() => {
        void getState()
            .then((s) => {
                setServer(s);
                // The operator's address is the default, over one remembered on this device.
                setNcServer((v) => s.ServerURL || v);
                if (s.State === 'done') {
                    setPhase('done');
                    setProgress((p) => ({ ...p, folders: s.Folders, files: s.Files, doneFiles: s.DoneFiles, doneBytes: s.DoneBytes, bytes: s.Bytes, sharesDone: s.SharesDone, sharesSkipped: s.SharesSkipped }));
                }
            })
            .catch((e) => setError(errorText(e)));
        return () => abort.current?.abort();
    }, [getState]);

    const bump = useCallback((change: (p: Progress) => void) => {
        change(prog.current);
        setProgress({ ...prog.current, current: prog.current.current.map((a) => ({ ...a })), recent: [...prog.current.recent] });
    }, []);

    const report = useCallback(
        async (force = false, extra: Partial<MigrationState> = {}) => {
            const now = Date.now();
            if (!force && now - lastReport.current < 5000) {
                return;
            }
            lastReport.current = now;
            const p = prog.current;
            await putState({
                Folders: p.folders,
                Files: p.files,
                Bytes: p.bytes,
                DoneFiles: p.doneFiles,
                DoneBytes: p.doneBytes,
                SharesDone: p.sharesDone,
                SharesSkipped: p.sharesSkipped,
                ...extra,
            })
                .then(setServer)
                .catch(() => undefined);
        },
        [putState]
    );

    const relay = useCallback(
        <T,>(path: string, data: object = {}) =>
            api<T>({ url: `${BASE}/${path}`, method: 'post', data, headers: auth ? authHeader(auth) : {}, silence: true }),
        [api, auth]
    );

    // ---- Connecting ----

    // checkServer makes sure a Nextcloud answers at the address typed in, and keeps its tidy form.
    const checkServer = async () => {
        const r = await api<{ Server: { URL: string } }>({
            url: `${BASE}/server`,
            method: 'post',
            data: {},
            headers: serverHeader(ncServer.trim()),
            silence: true,
        });
        setNcServer(r.Server.URL);
        try {
            localStorage.setItem(SERVER_KEY, r.Server.URL);
        } catch {
            // remembered for this page only
        }
        return r.Server.URL;
    };

    const connected = async (a: Omit<NCAuth, 'user' | 'displayName'>) => {
        const r = await api<{ User: { ID: string; DisplayName: string } }>({
            url: `${BASE}/connect`,
            method: 'post',
            data: {},
            headers: authHeader(a),
            silence: true,
        });
        const full = { ...a, user: r.User.ID, displayName: r.User.DisplayName };
        saveAuth(full);
        setAuth(full);
        return full;
    };

    const endPending = () => {
        savePending(undefined);
        setPending(undefined);
    };

    // pollLogin waits for the person to finish signing in to the old drive in the other tab.
    const pollLogin = async (p: PendingLogin, popup: Window | null) => {
        const gen = ++pollGen.current;
        setBusy(true);
        let failures = 0;
        try {
            while (Date.now() < p.until) {
                await sleep(2000);
                if (gen !== pollGen.current) {
                    return;
                }
                let r: { Done: boolean; LoginName?: string; AppPassword?: string };
                try {
                    r = await api({
                        url: `${BASE}/login/poll`,
                        method: 'post',
                        data: { Token: p.token },
                        headers: serverHeader(p.server),
                        silence: true,
                    });
                    failures = 0;
                } catch (e) {
                    // A phone may drop a request while this tab is in the background: try again a few times.
                    if (++failures >= 5) {
                        throw e;
                    }
                    continue;
                }
                if (gen !== pollGen.current) {
                    return;
                }
                if (r.Done && r.LoginName && r.AppPassword) {
                    popup?.close();
                    endPending();
                    await connected({ server: p.server, login: r.LoginName, password: r.AppPassword, fromLoginFlow: true });
                    setPhase('scan');
                    return;
                }
            }
            setError(c('vd:Migration').t`Signing in to your old drive took too long. Try again.`);
        } catch (e) {
            if (gen === pollGen.current) {
                setError(errorText(e));
            }
        } finally {
            if (gen === pollGen.current) {
                endPending();
                setBusy(false);
            }
        }
    };

    const cancelSignIn = () => {
        pollGen.current++;
        endPending();
        setBusy(false);
    };

    // A sign-in that was waiting when the page reloaded carries on.
    useEffect(() => {
        const p = loadPending();
        if (p) {
            setPhase('connect');
            void pollLogin(p, null);
        }
        return () => {
            pollGen.current++;
        };
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);

    const signInWithNextcloud = async () => {
        setError(undefined);
        setBusy(true);
        // On a computer, open the window now, in the click, so the browser doesn't block it. On a phone
        // the person taps the link shown below once the sign-in page is known.
        const popup = isMobile() ? null : window.open('about:blank', '_blank');
        if (popup) {
            // The sign-in page must not reach back into this tab (reverse tabnabbing).
            popup.opener = null;
        }
        try {
            const srv = await checkServer();
            const start = await api<{ LoginURL: string; Token: string }>({
                url: `${BASE}/login`,
                method: 'post',
                data: {},
                headers: serverHeader(srv),
                silence: true,
            });
            // The operator's own server may be reached at an inside address and name its public one;
            // the server checks the host for any other address.
            const operators = !!server?.ServerURL && srv.replace(/\/+$/, '') === server.ServerURL.replace(/\/+$/, '');
            if (!onServerHost(start.LoginURL, srv, operators)) {
                throw new Error(c('vd:Migration').t`Your old drive named a sign-in page on another site`);
            }
            const p = { url: start.LoginURL, token: start.Token, server: srv, until: Date.now() + LOGIN_WAIT };
            savePending(p);
            setPending(p);
            if (popup && !popup.closed) {
                popup.location.href = p.url;
            }
            void pollLogin(p, popup);
        } catch (e) {
            popup?.close();
            setError(errorText(e));
            setBusy(false);
        }
    };

    const signInWithAppPassword = async () => {
        setError(undefined);
        setBusy(true);
        try {
            const srv = await checkServer();
            await connected({ server: srv, login: login.trim(), password: password.trim(), fromLoginFlow: false });
            setPassword('');
            setPhase('scan');
        } catch (e) {
            setError(errorText(e));
        } finally {
            setBusy(false);
        }
    };

    // ---- Scanning ----

    const scan = useCallback(async () => {
        if (!auth) {
            setPhase('connect');
            return;
        }
        setError(undefined);
        const ac = new AbortController();
        abort.current = ac;
        prog.current = emptyProgress();
        bump(() => undefined);
        const found: NCItem[] = [];
        let queue = ['/'];
        try {
            while (queue.length && !ac.signal.aborted) {
                const next: string[] = [];
                await pool(queue, LIST_CONCURRENCY, ac.signal, async (folder) => {
                    const r = await relay<{ Items: NCItem[] }>('list', { User: auth.user, Path: folder });
                    for (const it of r.Items) {
                        found.push(it);
                        if (it.IsFolder) {
                            next.push(it.Path);
                        }
                    }
                    bump((p) => {
                        for (const it of r.Items) {
                            if (it.IsFolder) {
                                p.folders++;
                            } else {
                                p.files++;
                                p.bytes += it.Size;
                            }
                        }
                    });
                });
                queue = next;
            }
            // Parents before children, so every folder exists before what goes in it.
            found.sort((a, b) => a.Path.split('/').length - b.Path.split('/').length || a.Path.localeCompare(b.Path));
            items.current = found;
            if (!ac.signal.aborted) {
                setPhase('ready');
            }
        } catch (e) {
            const msg = errorText(e);
            setError(msg);
            if ((e as { data?: { Code?: number } })?.data?.Code === 8002) {
                saveAuth(undefined);
                setAuth(undefined);
                setPhase('connect');
            }
        }
    }, [auth, bump, relay]);

    useEffect(() => {
        if (phase === 'scan') {
            void scan();
        }
    }, [phase, scan]);

    // ---- Moving ----

    const children = async (folderUid: string) => {
        let m = childrenCache.current.get(folderUid);
        if (!m) {
            m = new Map();
            for await (const n of getDrive().iterateFolderChildren(folderUid)) {
                const name = nodeName(n);
                if (name !== undefined && !n.trashTime) {
                    m.set(name, n);
                }
            }
            childrenCache.current.set(folderUid, m);
        }
        return m;
    };

    const ensureFolder = async (parentUid: string, name: string) => {
        const kids = await children(parentUid);
        const existing = kids.get(name);
        if (existing && existing.type === NodeType.Folder) {
            return existing.uid;
        }
        let folderName = name;
        if (existing) {
            // A file of that name is in the way: keep both.
            folderName = await getDrive().getAvailableName(parentUid, name, NodeType.Folder);
        }
        const node = await getDrive().createFolder(parentUid, folderName);
        kids.set(folderName, node);
        made.current.add(node.uid);
        return node.uid;
    };

    // fetchFile gets one file from Nextcloud through the relay, refreshing the session once if it expired.
    const fetchFile = async (item: NCItem, signal: AbortSignal, range?: string) => {
        const url = `${API_PREFIX}${BASE}/file?User=${encodeURIComponent(auth!.user)}&Path=${encodeURIComponent(item.Path)}`;
        const go = () =>
            fetch(url, {
                headers: { 'x-pm-uid': authentication.UID, ...authHeader(auth!), ...(range ? { Range: range } : {}) },
                credentials: 'include',
                signal,
            });
        let resp = await go();
        if (resp.status === 401) {
            await getState(); // lets the app refresh its access token
            resp = await go();
        }
        if (!resp.ok || !resp.body) {
            let msg = `${resp.status}`;
            try {
                msg = (await resp.json()).Error || msg;
            } catch {
                // not JSON
            }
            throw new Error(msg);
        }
        return resp;
    };

    // openFile reads one file from the old drive. A large file is read a piece at a time, each piece
    // asked for only when the upload is ready for it: a download left waiting on a slow upload
    // stalls (the browser stops reading it) and the proxies in between end it, so no download is
    // ever left open and idle.
    const openFile = async (item: NCItem, signal: AbortSignal): Promise<ReadableStream<Uint8Array<ArrayBuffer>>> => {
        if (item.Size < RANGED_FROM) {
            return (await fetchFile(item, signal)).body as ReadableStream<Uint8Array<ArrayBuffer>>;
        }
        const piece = async (offset: number) => {
            const end = Math.min(item.Size, offset + RANGE_PIECE) - 1;
            for (let attempt = 1; ; attempt++) {
                try {
                    const resp = await fetchFile(item, signal, `bytes=${offset}-${end}`);
                    if (resp.status !== 206) {
                        return { whole: resp };
                    }
                    const buf = new Uint8Array(await resp.arrayBuffer());
                    if (buf.length !== end - offset + 1) {
                        throw new Error(c('vd:Migration').t`The old drive sent less than asked for`);
                    }
                    return { buf };
                } catch (e) {
                    if (signal.aborted || attempt >= RETRIES) {
                        throw e;
                    }
                    await sleep(1000 * attempt);
                }
            }
        };
        const first = await piece(0);
        if (first.whole) {
            // No ranges there: the whole file in one go.
            return first.whole.body as ReadableStream<Uint8Array<ArrayBuffer>>;
        }
        let offset = 0;
        let pending: Uint8Array<ArrayBuffer> | undefined = first.buf;
        return new ReadableStream<Uint8Array<ArrayBuffer>>(
            {
                pull: async (controller) => {
                    if (!pending) {
                        if (offset >= item.Size) {
                            controller.close();
                            return;
                        }
                        const next = await piece(offset);
                        if (!next.buf) {
                            throw new Error(c('vd:Migration').t`The old drive stopped answering in pieces`);
                        }
                        pending = next.buf;
                    }
                    offset += pending.length;
                    controller.enqueue(pending);
                    pending = undefined;
                },
            },
            { highWaterMark: 0 }
        );
    };

    const uploadOne = async (item: NCItem, parentUid: string, signal: AbortSignal) => {
        const kids = await children(parentUid);
        const existing = kids.get(item.Name);
        if (existing && existing.type === NodeType.File && existing.activeRevision?.claimedSize === item.Size) {
            nodeByPath.current.set(item.Path, existing.uid);
            return 'skipped' as const;
        }
        const metadata = {
            mediaType: item.MIMEType || 'application/octet-stream',
            expectedSize: item.Size,
            modificationTime: new Date((item.ModifyTime || Date.now() / 1000) * 1000),
        };
        let started = 0;
        const run = async (overrideDraft: boolean) => {
            let body = await openFile(item, signal);
            const drive = getDrive();
            const uploader =
                existing && existing.type === NodeType.File
                    ? await drive.getFileRevisionUploader(existing.uid, metadata, signal)
                    : await drive.getFileUploader(
                          parentUid,
                          existing ? await drive.getAvailableName(parentUid, item.Name, NodeType.File) : item.Name,
                          { ...metadata, overrideExistingDraftByOtherClient: overrideDraft },
                          signal
                      );
            bump((p) => {
                const a = p.current.find((x) => x.path === item.Path);
                if (a) {
                    a.started = true;
                }
            });
            if (THUMB_TYPES.test(item.MIMEType) && item.Size <= THUMB_MAX_BYTES && typeof createImageBitmap === 'function') {
                const [up, look] = body.tee();
                body = up;
                void makeThumb(look, item.MIMEType)
                    .then((thumb) =>
                        bump((p) => {
                            thumbs.current.set(item.Path, thumb);
                            const a = p.current.find((x) => x.path === item.Path);
                            if (a) {
                                a.thumb = thumb;
                            }
                            const r = p.recent.find((x) => x.path === item.Path);
                            if (r) {
                                r.thumb = thumb;
                            }
                        })
                    )
                    .catch(() => undefined);
            }
            const controller = await uploader.uploadFromStream(body, [], (uploaded) => {
                bump((p) => {
                    p.doneBytes += uploaded - started;
                    p.sentBytes += uploaded - started;
                    const a = p.current.find((x) => x.path === item.Path);
                    if (a) {
                        a.uploaded = uploaded;
                    }
                });
                started = uploaded;
            });
            return controller.completion();
        };
        try {
            const { nodeUid } = await run(false).catch(async (e) => {
                // An upload of this file that a closed tab left unfinished: replace it.
                if (e instanceof NodeWithSameNameExistsValidationError && e.isUnfinishedUpload) {
                    bump((p) => {
                        p.doneBytes -= started;
                    });
                    started = 0;
                    return run(true);
                }
                throw e;
            });
            nodeByPath.current.set(item.Path, nodeUid);
            // A new revision of a file that was already here is not this move's to share.
            if (!(existing && existing.type === NodeType.File)) {
                made.current.add(nodeUid);
            }
            return 'uploaded' as const;
        } catch (e) {
            bump((p) => {
                p.doneBytes -= started;
            });
            throw e;
        }
    };

    // The files go straight into My files, laid out as they were: a folder already there of the
    // same name is merged into, a file already there of the same name and size is skipped.
    const destination = async () => (await getDrive().getMyFilesRootFolder()).uid;

    const move = async (only?: Set<string>) => {
        if (!auth) {
            setPhase('connect');
            return;
        }
        setError(undefined);
        setPhase('moving');
        const ac = new AbortController();
        abort.current = ac;
        childrenCache.current.clear();
        const all = items.current;
        const p = prog.current;
        p.files = all.filter((i) => !i.IsFolder).length;
        p.folders = all.length - p.files;
        p.bytes = all.reduce((n, i) => n + (i.IsFolder ? 0 : i.Size), 0);
        if (!only) {
            p.doneFiles = 0;
            p.doneBytes = 0;
            p.skippedFiles = 0;
            p.sharesDone = 0;
            p.sharesSkipped = 0;
        }
        bump((q) => {
            q.sentBytes = 0;
            q.startedAt = q.startedAt && only ? q.startedAt : Date.now();
            q.finishedAt = 0;
        });
        await report(true, { State: 'in_progress' });
        const failed: Failure[] = only ? failures.filter((f) => !only.has(f.path)) : [];
        try {
            const dest = await destination();
            nodeByPath.current.set('', dest);
            // Folders first, level by level.
            for (const folder of all.filter((i) => i.IsFolder)) {
                if (ac.signal.aborted) {
                    break;
                }
                const parent = nodeByPath.current.get(folder.Path.slice(0, folder.Path.lastIndexOf('/')));
                if (!parent) {
                    failed.push({ path: folder.Path, error: c('vd:Migration').t`Its folder could not be made` });
                    continue;
                }
                try {
                    nodeByPath.current.set(folder.Path, await ensureFolder(parent, folder.Name));
                } catch (e) {
                    failed.push({ path: folder.Path, error: errorText(e) });
                }
            }
            const files = all.filter((i) => !i.IsFolder && (!only || only.has(i.Path)));
            await pool(files, FILE_CONCURRENCY, ac.signal, async (item) => {
                const parent = nodeByPath.current.get(item.Path.slice(0, item.Path.lastIndexOf('/')));
                if (!parent) {
                    failed.push({ path: item.Path, error: c('vd:Migration').t`Its folder could not be made` });
                    return;
                }
                bump((q) => q.current.push({ path: item.Path, name: item.Name, size: item.Size, uploaded: 0, started: false }));
                try {
                    for (let attempt = 1; ; attempt++) {
                        try {
                            const result = await uploadOne(item, parent, ac.signal);
                            bump((q) => {
                                q.doneFiles++;
                                q.recent = [
                                    { path: item.Path, name: item.Name, size: item.Size, skipped: result === 'skipped', thumb: thumbs.current.get(item.Path) },
                                    ...q.recent,
                                ].slice(0, RECENT_FILES);
                                if (result === 'skipped') {
                                    q.skippedFiles++;
                                    q.doneBytes += item.Size;
                                }
                            });
                            break;
                        } catch (e) {
                            if (ac.signal.aborted) {
                                return;
                            }
                            if (attempt >= RETRIES) {
                                failed.push({ path: item.Path, error: errorText(e) });
                                break;
                            }
                            await sleep(1000 * 2 ** attempt);
                        }
                    }
                } finally {
                    bump((q) => {
                        q.current = q.current.filter((x) => x.path !== item.Path);
                    });
                    void report();
                }
            });
        } catch (e) {
            setError(errorText(e));
        }
        setFailures(failed);
        await report(true, { FailedFiles: failed.length });
        if (ac.signal.aborted) {
            setPhase('paused');
            return;
        }
        await recreateShares();
    };

    // ---- Shares ----

// The longest a public link may last here (the server's limit, less an hour of slack).
const MAX_LINK_LIFETIME = 90 * 24 * 60 * 60 * 1000 - 60 * 60 * 1000;

    // recreateShares reads what was shared in the old drive and sorts it: what can be made again
    // here, on items this move made, is shown to the person first (applyShares); the rest is listed.
    const recreateShares = async () => {
        if (!auth) {
            return;
        }
        setPhase('shares');
        const skipped: { path: string; reason: string }[] = [];
        const noEmail: { path: string; name: string }[] = [];
        const plan: PlannedShare[] = [];
        let shares: NCShare[] = [];
        try {
            shares = (await relay<{ Shares: NCShare[] }>('shares')).Shares || [];
        } catch (e) {
            const why = errorText(e);
            skipped.push({ path: '', reason: c('vd:Migration').t`The list of shares could not be read: ${why}` });
        }
        const skip = (sh: NCShare, reason: string) => {
            const who = sh.ShareType === SHARE_USER || sh.ShareType === SHARE_EMAIL ? sh.Email || sh.ShareWith : '';
            skipped.push({ path: sh.Path, reason: who ? `${who}: ${reason}` : reason });
            bump((p) => p.sharesSkipped++);
        };
        for (const sh of shares) {
            const path = (sh.Path || '').replace(/\/+$/, '');
            const uid = path ? nodeByPath.current.get(path) : undefined;
            const role = sh.Permissions & PERMISSION_UPDATE ? MemberRole.Editor : MemberRole.Viewer;
            if (!path) {
                // The whole old drive: never shared as a whole here.
                skip(sh, c('vd:Migration').t`Your whole drive was shared: share folders one by one instead`);
            } else if (!uid) {
                skip(sh, c('vd:Migration').t`Not moved`);
            } else if (!made.current.has(uid)) {
                skip(sh, c('vd:Migration').t`Already in your drive before the move: share it again by hand if you want`);
            } else if ((sh.ShareType === SHARE_USER || sh.ShareType === SHARE_EMAIL) && sh.Email) {
                if (sh.Email.toLowerCase() === (user?.Email || '').toLowerCase()) {
                    skip(sh, c('vd:Migration').t`Shared with yourself`);
                } else {
                    plan.push({ share: sh, uid, role, who: sh.Email });
                }
            } else if (sh.ShareType === SHARE_USER) {
                // No email address in the old drive: nobody here to share with.
                noEmail.push({ path: sh.Path, name: sh.DisplayName || sh.ShareWith });
                bump((p) => p.sharesSkipped++);
            } else if (sh.ShareType === SHARE_PUBLIC_LINK) {
                if (sh.HasPassword) {
                    // Nextcloud keeps only a hash of the password: it can't be carried over, and
                    // the link must not become open to anyone.
                    skip(sh, c('vd:Migration').t`Public link with a password: make it again by hand`);
                } else {
                    plan.push({ share: sh, uid, role: MemberRole.Viewer, who: '' });
                }
            } else {
                skip(sh, c('vd:Migration').t`Group and other shares are not moved: share with a team instead`);
            }
        }
        setSkippedShares(skipped);
        setNoEmailShares(noEmail);
        if (plan.length === 0) {
            await applyShares([], skipped);
            return;
        }
        // Nothing is shared before the person has seen the list and said yes.
        setPlannedShares(plan);
        setPhase('confirmShares');
    };

    // applyShares makes the planned shares again (none when the person chose to skip them) and ends
    // the move.
    const applyShares = async (plan: PlannedShare[], skippedSoFar: { path: string; reason: string }[], declined: PlannedShare[] = []) => {
        if (!auth) {
            return;
        }
        setPhase('shares');
        setPlannedShares([]);
        const skipped = [...skippedSoFar];
        for (const d of declined) {
            skipped.push({ path: d.share.Path, reason: c('vd:Migration').t`You chose not to share it again` });
            bump((p) => p.sharesSkipped++);
        }
        const drive = getDrive();
        for (const { share: sh, uid, role } of plan) {
            let reason: string | undefined;
            try {
                if (sh.ShareType === SHARE_PUBLIC_LINK) {
                    await drive.shareNode(uid, {
                        urlAccess: {
                            role: MemberRole.Viewer,
                            // Links here last at most 90 days: a later expiry is brought forward.
                            expiration: sh.ExpireTime
                                ? new Date(Math.min(sh.ExpireTime * 1000, Date.now() + MAX_LINK_LIFETIME))
                                : undefined,
                        },
                    });
                } else {
                    await drive.shareNode(uid, { users: [{ email: sh.Email, role }] });
                }
            } catch (e) {
                reason = errorText(e);
            }
            if (reason) {
                const who = sh.ShareType === SHARE_USER || sh.ShareType === SHARE_EMAIL ? sh.Email || sh.ShareWith : '';
                skipped.push({ path: sh.Path, reason: who ? `${who}: ${reason}` : reason });
                bump((p) => p.sharesSkipped++);
            } else {
                bump((p) => p.sharesDone++);
            }
        }
        setSkippedShares(skipped);
        await report(true, { State: 'done' });
        // The sidebar entry goes now, even if that report did not get through.
        window.dispatchEvent(new CustomEvent(STATE_EVENT, { detail: { ...server, Available: true, State: 'done' } }));
        // Leave no access to Nextcloud behind.
        if (auth.fromLoginFlow) {
            await relay('disconnect').catch(() => undefined);
        }
        saveAuth(undefined);
        setAuth(undefined);
        bump((q) => {
            q.finishedAt = Date.now();
        });
        setPhase('done');
    };

    const stop = () => abort.current?.abort();

    // The speed, over the last 20 seconds of bytes actually sent, for the time left.
    const [rate, setRate] = useState(0);
    const samples = useRef<{ t: number; b: number }[]>([]);
    useEffect(() => {
        samples.current = [];
        setRate(0);
        if (phase !== 'moving') {
            return;
        }
        const id = setInterval(() => {
            const now = Date.now();
            const b = prog.current.sentBytes;
            samples.current = [...samples.current, { t: now, b }].filter((x) => now - x.t <= 20_000);
            const first = samples.current[0];
            if (first && now - first.t >= 3000) {
                setRate(Math.max(0, (b - first.b) / ((now - first.t) / 1000)));
            }
        }, 1000);
        return () => clearInterval(id);
    }, [phase]);

    // Closing the tab stops the move (it carries on at the next visit): the browser asks first.
    useEffect(() => {
        if (phase !== 'moving' && phase !== 'shares' && phase !== 'scan') {
            return;
        }
        const warn = (e: BeforeUnloadEvent) => {
            e.preventDefault();
            e.returnValue = '';
        };
        window.addEventListener('beforeunload', warn);
        return () => window.removeEventListener('beforeunload', warn);
    }, [phase]);

    const pct = progress.bytes ? Math.min(100, Math.round((progress.doneBytes / progress.bytes) * 100)) : 0;
    const failedPaths = useMemo(() => new Set(failures.map((f) => f.path)), [failures]);

    if (!server) {
        return (
            <div className="flex justify-center py-8">
                {error ? <p className="color-danger">{error}</p> : <CircleLoader />}
            </div>
        );
    }
    if (!server.Available) {
        return <Navigate to="/" replace />;
    }

    const folderCount = progress.folders;
    const fileCount = progress.files;
    const doneCount = progress.doneFiles;
    const skippedCount = progress.skippedFiles;
    const sharesDone = progress.sharesDone;
    const totalSize = humanSize({ bytes: progress.bytes });
    const doneSize = humanSize({ bytes: progress.doneBytes });
    const lastDone = server.DoneFiles;
    const lastTotal = server.Files;
    const ncName = auth?.displayName || auth?.login || '';
    const etaSeconds = rate > 0 ? Math.max(0, (progress.bytes - progress.doneBytes) / rate) : undefined;
    const olderDone = Math.max(0, progress.doneFiles - progress.recent.length);
    const copiedText = c('vd:Migration').ngettext(
        msgid`${doneCount} of ${fileCount} file copied (${doneSize}).`,
        `${doneCount} of ${fileCount} files copied (${doneSize}).`,
        fileCount
    );
    const sharesText = c('vd:Migration').ngettext(
        msgid`${sharesDone} share made again.`,
        `${sharesDone} shares made again.`,
        sharesDone
    );
    const doneText = c('vd:Migration').ngettext(
        msgid`${doneCount} of ${fileCount} file`,
        `${doneCount} of ${fileCount} files`,
        fileCount
    );

    return (
        <>
            <ToolbarRow titleArea={<span className="text-strong pl-1">{c('vd:Migration').t`Move from old cloud`}</span>} toolbar={null} />
            <div className="flex-1 overflow-auto px-4 pb-4" data-testid="nextcloud-migration">
                <MigrationStyle />
                <div style={{ maxWidth: '54rem' }}>
                    {error && (
                        <p className="color-danger" role="alert" data-testid="nextcloud-error">
                            {error}
                        </p>
                    )}

                    {phase === 'intro' && (
                        <section>
                            <p>
                                {c('vd:Migration')
                                    .t`Copy your files and folders from your old drive into My files, in the same folders as before. Each file is encrypted on this device before it is stored. Nothing is changed or deleted in your old drive.`}
                            </p>
                            <p className="color-weak">
                                {c('vd:Migration')
                                    .t`Keep this tab open while it runs. You can stop at any time and continue later: what was already copied is skipped.`}
                            </p>
                            <p>
                                <Button shape="underline" color="norm" onClick={showWelcome} data-testid="nextcloud-welcome-again">
                                    {c('vd:Migration').t`See the welcome again`}
                                </Button>
                            </p>
                            {!hasRecoveryPhrase && (
                                <div className="border border-warning rounded p-3 my-4" data-testid="nextcloud-recovery">
                                    <p className="text-bold mt-0">{c('vd:Migration').t`First, save your recovery phrase`}</p>
                                    <p>
                                        {c('vd:Migration')
                                            .t`Your files are encrypted on your devices. If you forget your password and have no recovery phrase, they cannot be recovered, unless your organization manages your keys.`}
                                    </p>
                                    <div className="flex gap-2 items-center">
                                        <SettingsLink path="/recovery" className="button button-medium button-solid-norm">
                                            {c('vd:Migration').t`Set up the recovery phrase`}
                                        </SettingsLink>
                                        <label className="flex items-center gap-2">
                                            <input
                                                type="checkbox"
                                                checked={recoveryAck}
                                                onChange={(e) => setRecoveryAck(e.target.checked)}
                                                data-testid="nextcloud-recovery-ack"
                                            />
                                            {c('vd:Migration').t`I'll do it later`}
                                        </label>
                                    </div>
                                </div>
                            )}
                            {server.State === 'in_progress' && server.Files > 0 && (
                                <p data-testid="nextcloud-resume-note">
                                    {c('vd:Migration')
                                        .t`Last time, ${lastDone} of ${lastTotal} files were copied. Continue to copy the rest.`}
                                </p>
                            )}
                            <Button
                                color="norm"
                                disabled={!hasRecoveryPhrase && !recoveryAck}
                                onClick={() => setPhase(auth ? 'scan' : 'connect')}
                                data-testid="nextcloud-start"
                            >
                                {server.State === 'in_progress' ? c('vd:Migration').t`Continue` : c('vd:Migration').t`Start`}
                            </Button>
                        </section>
                    )}

                    {phase === 'connect' && (
                        <section>
                            <h2 className="vdm-h">{c('vd:Migration').t`Sign in to your old drive`}</h2>
                            {server?.ServerURL && !otherServer ? (
                                <p className="mb-4">
                                    {c('vd:Migration').t`Your old drive's address`}
                                    <br />
                                    <span className="text-bold" data-testid="nextcloud-server-default">
                                        {hostOf(server.ServerURL)}
                                    </span>{' '}
                                    {!pending && (
                                        <Button
                                            shape="underline"
                                            color="norm"
                                            size="small"
                                            onClick={() => {
                                                setOtherServer(true);
                                                setNcServer('');
                                            }}
                                            data-testid="nextcloud-server-other"
                                        >
                                            {c('vd:Migration').t`Use another address`}
                                        </Button>
                                    )}
                                </p>
                            ) : (
                            <label className="flex flex-column gap-1 mb-4" style={{ maxWidth: '24rem' }}>
                                {c('vd:Migration').t`Your old drive's address`}
                                <input
                                    className="w-full"
                                    type="url"
                                    inputMode="url"
                                    placeholder="https://cloud.example.com"
                                    value={ncServer}
                                    onChange={(e) => setNcServer(e.target.value)}
                                    autoComplete="url"
                                    data-testid="nextcloud-server"
                                />
                                <span className="color-weak text-sm">
                                    {c('vd:Migration').t`The address you open your old drive at in your browser.`}
                                </span>
                            </label>
                            )}
                            {server.Demo && (
                                <div className="mb-4" style={{ maxWidth: '28rem' }}>
                                    <DemoAccount demo={server.Demo} />
                                </div>
                            )}
                            <p>
                                {c('vd:Migration')
                                    .t`A window of your old drive opens: sign in there as you always do and grant access. This page then carries on by itself.`}
                            </p>
                            {pending ? (
                                <div className="border rounded p-3" style={{ maxWidth: '32rem' }} data-testid="nextcloud-signin-pending">
                                    <p className="mt-0">
                                        {c('vd:Migration')
                                            .t`Waiting for you to sign in to your old drive and grant access. If no window opened, open the sign-in page here, then come back to this page.`}
                                    </p>
                                    <div className="flex gap-2">
                                        <a
                                            className="button button-medium button-solid-norm"
                                            href={pending.url}
                                            target="_blank"
                                            rel="noopener noreferrer"
                                            data-testid="nextcloud-signin-link"
                                        >
                                            {c('vd:Migration').t`Open the sign-in page`}
                                        </a>
                                        <Button onClick={cancelSignIn} data-testid="nextcloud-signin-cancel">
                                            {c('vd:Migration').t`Cancel`}
                                        </Button>
                                    </div>
                                </div>
                            ) : (
                                <Button
                                    color="norm"
                                    loading={busy && !manual}
                                    disabled={busy || !ncServer.trim()}
                                    onClick={() => void signInWithNextcloud()}
                                    data-testid="nextcloud-signin"
                                >
                                    {c('vd:Migration').t`Sign in to your old drive`}
                                </Button>
                            )}
                            <p className="mt-6">
                                <Button shape="underline" color="norm" onClick={() => setManual((m) => !m)} data-testid="nextcloud-manual">
                                    {c('vd:Migration').t`Use an app password instead`}
                                </Button>
                            </p>
                            {manual && (
                                <form
                                    className="flex flex-column gap-2"
                                    style={{ maxWidth: '24rem' }}
                                    onSubmit={(e) => {
                                        e.preventDefault();
                                        void signInWithAppPassword();
                                    }}
                                >
                                    <p className="color-weak m-0">
                                        {c('vd:Migration')
                                            .t`In your old drive, open Personal settings, Security, and create an app password under "Devices & sessions".`}
                                    </p>
                                    <label>
                                        {c('vd:Migration').t`User name`}
                                        <input
                                            className="w-full"
                                            value={login}
                                            onChange={(e) => setLogin(e.target.value)}
                                            autoComplete="off"
                                            data-testid="nextcloud-login"
                                        />
                                    </label>
                                    <label>
                                        {c('vd:Migration').t`App password`}
                                        <input
                                            className="w-full"
                                            type="password"
                                            value={password}
                                            onChange={(e) => setPassword(e.target.value)}
                                            autoComplete="off"
                                            data-testid="nextcloud-password"
                                        />
                                    </label>
                                    <Button type="submit" color="norm" loading={busy && manual} disabled={!login || !password || !ncServer.trim()} data-testid="nextcloud-connect">
                                        {c('vd:Migration').t`Connect`}
                                    </Button>
                                </form>
                            )}
                        </section>
                    )}

                    {phase === 'scan' && (
                        <section data-testid="nextcloud-scanning">
                            <h2 className="vdm-h">{c('vd:Migration').t`Looking through your old drive`}</h2>
                            <div className="flex items-center gap-2">
                                <CircleLoader />
                                <span>
                                    {c('vd:Migration')
                                        .t`${folderCount} folders and ${fileCount} files found so far (${totalSize})`}
                                </span>
                            </div>
                            <Button className="mt-4" onClick={stop}>{c('vd:Migration').t`Stop`}</Button>
                        </section>
                    )}

                    {phase === 'ready' && (
                        <section>
                            <h2 className="vdm-h">{c('vd:Migration').t`Ready to copy`}</h2>
                            <p data-testid="nextcloud-found">
                                {c('vd:Migration')
                                    .t`${folderCount} folders and ${fileCount} files, ${totalSize} in all, signed in as ${ncName}.`}
                            </p>
                            <Button color="norm" onClick={() => void move()} data-testid="nextcloud-move">
                                {c('vd:Migration').t`Copy everything`}
                            </Button>
                        </section>
                    )}

                    {phase === 'confirmShares' && (
                        <section className="pt-2" data-testid="nextcloud-shares-plan">
                            <h1 className="vdm-h">{c('vd:Migration').t`Share these again?`}</h1>
                            <p className="color-weak">
                                {c('vd:Migration')
                                    .t`Your files are copied. In your old drive these were shared. Check the list: nothing is shared here until you say so.`}
                            </p>
                            <ul className="text-sm">
                                {plannedShares.map((p, i) => (
                                    <li key={`${p.share.Path}-${i}`}>
                                        <span className="text-bold">{p.share.Path}</span>:{' '}
                                        <span className="color-weak">
                                            {p.share.ShareType === SHARE_PUBLIC_LINK
                                                ? c('vd:Migration').t`a new public link, view only`
                                                : p.role === MemberRole.Editor
                                                  ? c('vd:Migration').t`${p.who} can edit`
                                                  : c('vd:Migration').t`${p.who} can view`}
                                        </span>
                                    </li>
                                ))}
                            </ul>
                            <div className="flex gap-2 mt-4">
                                <Button
                                    color="norm"
                                    onClick={() => void applyShares(plannedShares, skippedShares)}
                                    data-testid="nextcloud-shares-confirm"
                                >
                                    {c('vd:Migration').t`Share again`}
                                </Button>
                                <Button
                                    onClick={() => void applyShares([], skippedShares, plannedShares)}
                                    data-testid="nextcloud-shares-skip"
                                >
                                    {c('vd:Migration').t`Skip sharing`}
                                </Button>
                            </div>
                        </section>
                    )}

                    {(phase === 'moving' || phase === 'paused' || phase === 'shares') && (
                        <section className="pt-2" data-testid="nextcloud-progress">
                            <div className="vdm-head">
                                <div className="flex-1">
                                    <h1>
                                        {phase === 'paused'
                                            ? c('vd:Migration').t`Move paused`
                                            : phase === 'shares'
                                              ? c('vd:Migration').t`Sharing as in your old drive`
                                              : c('vd:Migration').t`Moving files from your old drive`}
                                    </h1>
                                    <p>
                                        {doneText} · {doneSize} / {totalSize}
                                        {phase === 'moving' && etaSeconds !== undefined && ` · ${durationText(etaSeconds)}`}
                                    </p>
                                </div>
                                {phase === 'moving' && (
                                    <Button onClick={stop} data-testid="nextcloud-stop">
                                        {c('vd:Migration').t`Pause`}
                                    </Button>
                                )}
                                {phase === 'paused' && (
                                    <Button color="norm" onClick={() => void move()} data-testid="nextcloud-continue">
                                        {c('vd:Migration').t`Continue`}
                                    </Button>
                                )}
                            </div>
                            <div
                                className="vdm-track"
                                role="progressbar"
                                aria-valuemin={0}
                                aria-valuemax={100}
                                aria-valuenow={pct}
                                aria-label={c('vd:Migration').t`Progress`}
                            >
                                <i style={{ width: `${pct}%` }} />
                            </div>
                            <p className="vdm-note m-0" data-testid="nextcloud-keep-open">
                                {phase === 'paused'
                                    ? c('vd:Migration').t`Files are encrypted on this device. What was already moved is kept: continue at any time.`
                                    : c('vd:Migration').t`Files are encrypted on this device. Keep this tab open until the move is complete.`}
                            </p>
                            {(progress.current.length > 0 || progress.recent.length > 0) && (
                                <ul className="vdm-table" data-testid="nextcloud-current">
                                    <li className="vdm-row vdm-th" aria-hidden>
                                        <span />
                                        <span>{c('vd:Migration').t`Name`}</span>
                                        <span>{c('vd:Migration').t`Status`}</span>
                                        <span className="vdm-size">{c('vd:Migration').t`Size`}</span>
                                    </li>
                                    {progress.current.map((a) => {
                                        const filePct = a.size ? Math.min(100, Math.round((a.uploaded / a.size) * 100)) : 0;
                                        return (
                                            <li key={a.path} className="vdm-row">
                                                <FileBadge name={a.name} thumb={a.thumb} />
                                                <div className="vdm-name">
                                                    {a.name}
                                                    <small>{folderOf(a.path)}</small>
                                                </div>
                                                {a.started ? (
                                                    <div>
                                                        <div className="vdm-st vdm-st-enc">
                                                            {filePct > 0
                                                                ? c('vd:Migration').t`Encrypting ${filePct}%`
                                                                : c('vd:Migration').t`Encrypting`}
                                                        </div>
                                                        <div className="vdm-mini">
                                                            <i style={{ width: `${filePct}%` }} />
                                                        </div>
                                                    </div>
                                                ) : (
                                                    <div className="vdm-st">{c('vd:Migration').t`Waiting`}</div>
                                                )}
                                                <div className="vdm-size">{humanSize({ bytes: a.size })}</div>
                                            </li>
                                        );
                                    })}
                                    {progress.recent.map((r) => (
                                        <li key={r.path} className="vdm-row">
                                            <FileBadge name={r.name} thumb={r.thumb} />
                                            <div className="vdm-name">
                                                {r.name}
                                                <small>{folderOf(r.path)}</small>
                                            </div>
                                            <div className="vdm-st vdm-st-ok">
                                                <b aria-hidden>✓</b> {r.skipped ? c('vd:Migration').t`Already here` : c('vd:Migration').t`Done`}
                                            </div>
                                            <div className="vdm-size">{humanSize({ bytes: r.size })}</div>
                                        </li>
                                    ))}
                                </ul>
                            )}
                            {olderDone > 0 && (
                                <p className="vdm-more m-0">{c('vd:Migration').t`and ${olderDone} more done`}</p>
                            )}
                        </section>
                    )}

                    {phase === 'done' && (
                        <section className="pt-2" data-testid="nextcloud-done">
                            <div className="vdm-head">
                                <div className="flex-1">
                                    <h1>{c('vd:Migration').t`Move complete`}</h1>
                                    <p>{c('vd:Migration').t`Your files are in My files, in the same folders as in your old drive.`}</p>
                                </div>
                                <Button onClick={() => setPhase(auth ? 'scan' : 'connect')} data-testid="nextcloud-again">
                                    {c('vd:Migration').t`Copy again`}
                                </Button>
                                <Button color="norm" onClick={() => navigate('/')} data-testid="nextcloud-open">
                                    {c('vd:Migration').t`Open My files`}
                                </Button>
                            </div>
                            <div className="vdm-sum">
                                <div>
                                    <b>{fileCount}</b>
                                    <span>{c('vd:Migration').t`Files`}</span>
                                </div>
                                <div>
                                    <b>{folderCount}</b>
                                    <span>{c('vd:Migration').t`Folders`}</span>
                                </div>
                                <div>
                                    <b>{totalSize}</b>
                                    <span>{c('vd:Migration').t`Total size`}</span>
                                </div>
                                <div>
                                    <b>{sharesDone}</b>
                                    <span>{c('vd:Migration').t`Shares made again`}</span>
                                </div>
                            </div>
                            <p className="color-weak">
                                {copiedText} {sharesDone > 0 && sharesText}{' '}
                                {progress.skippedFiles > 0 &&
                                    c('vd:Migration').t`${skippedCount} files were already here and were skipped.`}
                            </p>
                            <p className="vdm-note">
                                {c('vd:Migration')
                                    .t`All files were encrypted on this device. The access to your old drive was removed.`}
                            </p>
                        </section>
                    )}

                    {failures.length > 0 && phase !== 'moving' && (
                        <section className="mt-6" data-testid="nextcloud-failures">
                            <h3 className="text-rg text-bold">{c('vd:Migration').t`Not copied`}</h3>
                            <ul className="text-sm">
                                {failures.map((f) => (
                                    <li key={f.path}>
                                        {f.path}: <span className="color-weak">{f.error}</span>
                                    </li>
                                ))}
                            </ul>
                            {auth && (
                                <Button onClick={() => void move(failedPaths)} data-testid="nextcloud-retry">
                                    {c('vd:Migration').t`Try these again`}
                                </Button>
                            )}
                        </section>
                    )}

                    {noEmailShares.length > 0 && (
                        <section className="mt-6" data-testid="nextcloud-no-email-shares">
                            <h3 className="text-rg text-bold">{c('vd:Migration').t`People to share with again`}</h3>
                            <p className="mt-0 color-weak">
                                {c('vd:Migration')
                                    .t`These people had no email address in your old drive, so they could not be found here. Share with them again once they have an account.`}
                            </p>
                            <ul className="text-sm">
                                {noEmailShares.map((s, i) => (
                                    <li key={`${s.path}-${i}`}>
                                        <span className="text-bold">{s.name}</span>: {s.path}
                                    </li>
                                ))}
                            </ul>
                        </section>
                    )}

                    {skippedShares.length > 0 && (
                        <section className="mt-6" data-testid="nextcloud-skipped-shares">
                            <h3 className="text-rg text-bold">{c('vd:Migration').t`Shares to make again by hand`}</h3>
                            <ul className="text-sm">
                                {skippedShares.map((s, i) => (
                                    <li key={`${s.path}-${i}`}>
                                        {s.path}: <span className="color-weak">{s.reason}</span>
                                    </li>
                                ))}
                            </ul>
                        </section>
                    )}
                </div>
            </div>
        </>
    );
};

const VdNextcloudMigration = () => (
    <Routes>
        <Route path="" element={<MigrationView />} />
        <Route path="*" element={<Navigate to="/migrate-nextcloud" replace />} />
    </Routes>
);

export default VdNextcloudMigration;
