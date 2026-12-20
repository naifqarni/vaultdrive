// The diagram editor page: edits .drawio files in the browser with draw.io, end-to-end encrypted.
// A vaultdrive addition, copied into the Drive app by web/scripts/diagrams.mjs.
//
// This page does the Drive side: it downloads and decrypts the file with the Drive SDK, hands the
// diagram to draw.io (/assets/office/drawio/editor.html, web/diagrams) in a sandboxed frame on the
// editors' own origin (office.<domain>), and encrypts and uploads what draw.io hands back as a new
// revision of the same file. The server only ever sees encrypted blocks.
//
// Co-editing (web/diagrams/README.md, "Co-editing"): everyone who has the file open exchanges
// draw.io's changes (its "diff sync" patches) through the server's relay, encrypted with a key
// derived from the file's content key (diagramRelay.ts). The relay orders them; every editor
// applies them in that order, its own included, so all of them end with the same diagram. One
// editor, the writer with the lowest connection number, saves for everyone and tells the relay
// which changes the saved revision holds.
import { useCallback, useEffect, useRef, useState } from 'react';
import { useNavigate, useParams } from 'react-router-dom-v5-compat';

import { c } from 'ttag';

import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { Button } from '@proton/atoms/Button/Button';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import useAppTitle from '@proton/components/hooks/useAppTitle';
import { getNodeEffectiveRole, getNodeName } from '@proton/drive/modules/nodes';
import { recentlyAccessed } from '@proton/drive/modules/recentlyAccessed';
import { MemberRole, generateNodeUid, getDrive } from '@proton/drive/sdk';
import { IcArrowLeft } from '@proton/icons/icons/IcArrowLeft';
import { localeCode } from '@proton/shared/lib/i18n';
import { useTheme } from '@proton/theme/ThemeProvider';

import { downloadContent } from '../modals/preview/content';
import { getNodeActiveRevisionUid } from '../modals/preview/nodeUtils';
import { DIAGRAM_MIME_TYPE, diagramEditorOrigin, diagramEditorURL, diagramsAvailable } from '../utils/diagramFiles';
import { DiagramRelay, type RelayFrame, type RelayMember, diagramRelayKey, seal, unseal } from '../utils/diagramRelay';
import { openOfficeLink } from '../utils/officeFiles';
import { bufferToStream } from '../utils/stream';
import { type Watermark, mountViewerWatermark, report, watermarkFor } from '../vaultdrive/watermark/watermark';

type Status = 'loading' | 'ready' | 'saving' | 'saved' | 'unsaved' | 'reconnecting' | 'offline' | 'error';

// Largest diagram this page opens and saves: draw.io holds it in memory, and each change goes to
// every editor of the file.
const MAX_BYTES = 32 * 1024 * 1024;
// A save starts this long after the last change, and at the latest this long after the first.
const SAVE_DELAY_MS = 2000;
const SAVE_MAX_WAIT_MS = 10_000;
// This editor's changes the relay has not echoed back: past either limit the relay is not doing
// its job (or is withholding them on purpose), and the editor goes on alone so its work is saved.
const MAX_PENDING = 500;
const PENDING_TIMEOUT_MS = 30_000;
// Changes that arrive before the diagram is loaded (the relay's log holds at most 20000).
const MAX_EARLY = 25_000;

// Exports draw.io may hand over for a download, with the type they are downloaded as. SVG and
// HTML are downloaded as plain bytes, never as something a browser would render from Drive.
const EXPORTS: Record<string, { ext: string; type: string }> = {
    png: { ext: 'png', type: 'image/png' },
    xmlpng: { ext: 'png', type: 'image/png' },
    jpg: { ext: 'jpg', type: 'image/jpeg' },
    jpeg: { ext: 'jpg', type: 'image/jpeg' },
    webp: { ext: 'webp', type: 'image/webp' },
    svg: { ext: 'svg', type: 'application/octet-stream' },
    xmlsvg: { ext: 'svg', type: 'application/octet-stream' },
    html: { ext: 'html', type: 'application/octet-stream' },
    html2: { ext: 'html', type: 'application/octet-stream' },
    xml: { ext: 'drawio', type: DIAGRAM_MIME_TYPE },
    drawio: { ext: 'drawio', type: DIAGRAM_MIME_TYPE },
    pdf: { ext: 'pdf', type: 'application/pdf' },
    vsdx: { ext: 'vsdx', type: 'application/octet-stream' },
    csv: { ext: 'csv', type: 'text/csv' },
};

type Pending = { id: string; patch: unknown; at: number };

type Session = {
    nodeUid: string;
    volumeId: string;
    linkId: string;
    title: string;
    canWrite: boolean;
    latestRev?: string;
    latestSize?: number;
    // The revision the diagram in the editor is built on: the one it was opened from, the last
    // one saved here, or the last checkpoint of the room.
    baseRev?: string;
    ownRevs: Set<string>;
    xml?: string;
    frameReady: boolean;
    loadSent: boolean;
    loaded: boolean;
    // Co-editing.
    relay?: DiagramRelay;
    key?: CryptoKey;
    room?: string;
    you?: number;
    members: RelayMember[];
    lastSeq: number;
    cpSeq: number;
    // This editor's changes the relay has not echoed back yet, oldest first.
    pending: Pending[];
    // Relay frames that arrived before the diagram was loaded, and the decryption queue.
    early: RelayFrame[];
    chain: Promise<void>;
    // Saving.
    changed: boolean;
    firstChange: number;
    saving: boolean;
    saveTimer?: ReturnType<typeof setTimeout>;
    exports: Map<string, (xml: string) => void>;
    closing: boolean;
    disposed: boolean;
};

const randomId = () => {
    const b = crypto.getRandomValues(new Uint8Array(12));
    return Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
};

// A revision of this file and no other: <volume ID>~<link ID>~<revision ID>.
const isRevisionOf = (rev: string, nodeUid: string) => rev.startsWith(`${nodeUid}~`) && rev.split('~').length === 3;

// The bytes of an export from draw.io (a data: URL or plain text), for a download of the given
// type (never the one the frame names).
const exportBlob = (data: string, type: string) => {
    const m = /^data:([^;,]*)(;base64)?,/.exec(data);
    if (m) {
        const body = data.slice(m[0].length);
        if (m[2]) {
            const s = atob(body);
            const bytes = new Uint8Array(s.length);
            for (let i = 0; i < s.length; i++) {
                bytes[i] = s.charCodeAt(i);
            }
            return new Blob([bytes], { type });
        }
        return new Blob([decodeURIComponent(body)], { type });
    }
    return new Blob([data], { type });
};

// The diagram's name without its extension, for exports.
const baseName = (name: string) => name.replace(/\.(drawio|dio|xml)$/i, '') || 'diagram';

export function DiagramContainer() {
    const { volumeId, linkId } = useParams<{ volumeId: string; linkId: string }>();
    const nodeUid = volumeId && linkId ? generateNodeUid(volumeId, linkId) : undefined;
    const navigate = useNavigate();
    const api = useApi();
    const theme = useTheme();
    const { createNotification } = useNotifications();
    const frame = useRef<HTMLIFrameElement>(null);
    const editorArea = useRef<HTMLDivElement>(null);
    const [name, setName] = useState('');
    const [status, setStatus] = useState<Status>('loading');
    const [error, setError] = useState('');
    const [readOnly, setReadOnly] = useState(false);
    const [members, setMembers] = useState<RelayMember[]>([]);
    const [you, setYou] = useState<number>();
    const [wm, setWm] = useState<Watermark>();
    // Opening the file again (the editor could not rejoin its co-editing session) starts over.
    const [generation, setGeneration] = useState(0);
    const session = useRef<Session>();

    useAppTitle(name || c('vd:Diagram').t`Diagram`);

    const post = useCallback((msg: Record<string, unknown>) => {
        frame.current?.contentWindow?.postMessage(JSON.stringify(msg), diagramEditorOrigin());
    }, []);

    const close = useCallback(() => {
        // Back where the editor was opened from: a path of this app, never another site.
        const referer = new URLSearchParams(window.location.search).get('r') || '/';
        let back = '/';
        try {
            const u = new URL(referer, window.location.origin);
            if (u.origin === window.location.origin && referer.startsWith('/')) {
                back = u.pathname + u.search;
            }
        } catch {
            /* not a path */
        }
        navigate(back);
    }, [navigate]);

    useEffect(() => {
        if (!nodeUid || !volumeId || !linkId) {
            return;
        }
        const ac = new AbortController();
        const drive = getDrive();
        const s: Session = {
            nodeUid,
            volumeId,
            linkId,
            title: '',
            canWrite: false,
            ownRevs: new Set(),
            frameReady: false,
            loadSent: false,
            loaded: false,
            members: [],
            lastSeq: 0,
            cpSeq: 0,
            pending: [],
            early: [],
            chain: Promise.resolve(),
            changed: false,
            firstChange: 0,
            saving: false,
            exports: new Map(),
            closing: false,
            disposed: false,
        };
        session.current = s;
        const live = () => !s.disposed && session.current === s;

        const fail = (e: unknown, text = c('vd:Diagram').t`This diagram could not be opened.`) => {
            if (!live()) {
                return;
            }
            console.error(e);
            s.relay?.close();
            setError(text);
            setStatus('error');
        };

        const download = async (rev?: string) => {
            if (!rev || rev === s.latestRev) {
                // The stored (encrypted) size of the latest revision, before downloading it.
                const size = s.latestSize ?? 0;
                if (size > MAX_BYTES * 1.1 + 1024 * 1024) {
                    throw new Error('too large');
                }
            }
            const { contents } = await downloadContent(drive, nodeUid, ac.signal, rev);
            const blob = new Blob(contents);
            if (blob.size > MAX_BYTES) {
                throw new Error('too large');
            }
            return new TextDecoder().decode(await blob.arrayBuffer());
        };

        const sendLoad = () => {
            if (!s.frameReady || s.loadSent || s.xml === undefined) {
                return;
            }
            s.loadSent = true;
            post({
                action: 'load',
                xml: s.xml,
                title: s.title,
                autosave: 1,
                diffSync: true,
                exportProtocol: true,
                readOnly: !s.canWrite,
                noSaveBtn: !s.canWrite,
            });
        };

        // Co-editing --------------------------------------------------------------------------

        const isSaver = () => {
            if (!s.canWrite) {
                return false;
            }
            if (!s.relay) {
                return true;
            }
            if (!s.relay.open || s.you === undefined) {
                return false;
            }
            const writers = s.members.filter((m) => m.write).map((m) => m.id);
            return writers.length === 0 || Math.min(...writers) === s.you;
        };

        const sendEdit = async (p: Pending) => {
            if (!s.relay || !s.key) {
                return;
            }
            const d = await seal(s.key, { id: p.id, room: s.room, patch: p.patch });
            s.relay.send({ t: 'm', d });
        };

        // A change from the relay, in its order.
        const applyEdit = async (seq: number, d: string) => {
            if (seq <= s.lastSeq) {
                return;
            }
            if (seq !== s.lastSeq + 1) {
                // The relay numbers every change: one is missing, so this diagram would differ
                // from the others' from now on.
                reopen(c('vd:Diagram').t`The connection was lost and the diagram was opened again. Changes made in the last seconds before that may be missing.`);
                return;
            }
            const msg = s.key && (await unseal(s.key, d));
            s.lastSeq = seq;
            if (
                !msg ||
                typeof msg.id !== 'string' ||
                typeof msg.patch !== 'object' ||
                !msg.patch ||
                msg.room !== s.room
            ) {
                // Not from someone with the file's key, or sent in another session of the room:
                // the relay or a bug.
                return;
            }
            const mine = s.pending.findIndex((p) => p.id === msg.id);
            if (mine !== -1) {
                // Our own change, now in the order: everything before it is in the order too.
                s.pending.splice(0, mine + 1);
            } else {
                // Another editor's change comes before ours that are not in the order yet: apply it,
                // then ours again on top, as every other editor will.
                post({ action: 'patch', patch: msg.patch });
                for (const p of s.pending) {
                    post({ action: 'patch', patch: p.patch });
                }
                markChanged();
            }
            updateStatus();
        };

        const onFrame = (f: RelayFrame) => {
            if (!live()) {
                return;
            }
            if (f.t === 'welcome') {
                s.chain = s.chain.then(() => onWelcome(f)).catch((e) => fail(e));
                return;
            }
            if (!s.loaded && f.t !== 'join' && f.t !== 'leave') {
                if (s.early.length >= MAX_EARLY) {
                    fail(new Error('too many changes before the diagram opened'));
                    return;
                }
                s.early.push(f);
                return;
            }
            handle(f);
        };

        const handle = (f: RelayFrame) => {
            switch (f.t) {
                case 'm':
                    s.chain = s.chain.then(() => applyEdit(f.seq, f.d)).catch((e) => console.warn('diagram: edit', e));
                    break;
                case 'cp':
                    s.chain = s.chain.then(() => {
                        // A checkpoint can only hold changes this editor has applied too.
                        if (f.seq > s.cpSeq && f.seq <= s.lastSeq && isRevisionOf(f.rev, nodeUid)) {
                            s.cpSeq = f.seq;
                            s.baseRev = f.rev;
                            if (s.cpSeq >= s.lastSeq && !s.pending.length && !s.saving) {
                                s.changed = false;
                            }
                            updateStatus();
                        }
                    });
                    break;
                case 'join':
                    s.members = [...s.members.filter((m) => m.id !== f.member.id), f.member];
                    setMembers(s.members);
                    break;
                case 'leave':
                    s.members = s.members.filter((m) => m.id !== f.id);
                    setMembers(s.members);
                    // The editor that saved may have left: maybe this one saves now.
                    if (s.lastSeq > s.cpSeq || s.changed) {
                        scheduleSave();
                    }
                    break;
                case 'error':
                    console.warn('diagram: relay refused a frame:', f.code);
                    if (f.code === 'log-full' && isSaver()) {
                        void save();
                    }
                    break;
            }
        };

        const onWelcome = async (w: Extract<RelayFrame, { t: 'welcome' }>) => {
            s.members = w.members;
            setMembers(w.members);
            s.you = w.you;
            setYou(w.you);
            const first = s.room === undefined;
            if (first) {
                s.room = w.room;
                // Start from the checkpoint's revision, or the latest one when there is none. The
                // checkpoint comes from the relay: only a revision of this very file is taken.
                const node = await drive.getNode(nodeUid);
                const latest = getNodeActiveRevisionUid(node);
                s.latestRev = latest;
                s.latestSize = (node as any).activeRevision?.storageSize;
                const rev = w.cp.rev && isRevisionOf(w.cp.rev, nodeUid) ? w.cp.rev : latest;
                s.xml = await download(rev);
                s.baseRev = rev;
                s.lastSeq = w.cp.seq;
                s.cpSeq = w.cp.seq;
                s.early = [...w.log.map((e) => ({ t: 'm' as const, ...e })), ...s.early];
                sendLoad();
                return;
            }
            if (w.room === s.room && w.cp.seq <= s.lastSeq) {
                // The same room: catch up, then send again what did not get into the order.
                for (const e of w.log) {
                    await applyEdit(e.seq, e.d);
                }
                for (const p of s.pending) {
                    await sendEdit(p);
                }
                updateStatus();
                return;
            }
            if (!w.log.length && w.members.length === 1 && s.canWrite) {
                // The server restarted and nobody else is here: the diagram in this editor holds
                // every change, ours included. Save it, and the new room starts from it.
                s.room = w.room;
                s.lastSeq = w.seq;
                s.cpSeq = w.cp.seq;
                s.pending = [];
                s.changed = true;
                void save();
                return;
            }
            // Others went on without this editor: open the file again from what they saved.
            reopen(c('vd:Diagram').t`The connection was lost and the diagram was opened again. Changes made in the last seconds before that may be missing.`);
        };

        const reopen = (message: string) => {
            if (!live()) {
                return;
            }
            const go = () => {
                if (s.saving) {
                    setTimeout(go, 200);
                    return;
                }
                s.disposed = true;
                s.relay?.close();
                setError(message);
                setStatus('loading');
                setGeneration((g) => g + 1);
            };
            go();
        };

        // The relay does not echo this editor's changes back: stop co-editing and keep the
        // diagram as it is here, saved by this editor alone.
        const goAlone = () => {
            console.warn('diagram: the relay does not order our changes; editing alone');
            s.relay?.close();
            s.relay = undefined;
            s.pending = [];
            s.members = [];
            setMembers([]);
            s.changed = true;
            setError(c('vd:Diagram').t`Live editing with others stopped. Your changes are saved, but others no longer see them live.`);
        };

        // Saving ------------------------------------------------------------------------------

        const updateStatus = () => {
            if (!live() || !s.loaded) {
                return;
            }
            if (!s.canWrite) {
                setStatus('ready');
                return;
            }
            if (s.relay && !s.relay.open) {
                setStatus('reconnecting');
                return;
            }
            if (s.saving) {
                setStatus('saving');
            } else if (s.changed || s.pending.length || s.lastSeq > s.cpSeq) {
                setStatus('unsaved');
            } else {
                setStatus('saved');
            }
            if (s.closing && !s.saving && !s.pending.length && (!isSaver() || (!s.changed && s.lastSeq <= s.cpSeq))) {
                close();
            }
        };

        // Non-saving editors check too: their changes must reach the one that saves.
        const pendingCheck = setInterval(() => {
            if (s.relay && s.pending.length && Date.now() - s.pending[0].at > PENDING_TIMEOUT_MS) {
                goAlone();
                scheduleSave();
                updateStatus();
            }
        }, 5000);

        const markChanged = () => {
            if (!s.changed) {
                s.firstChange = Date.now();
            }
            s.changed = true;
            scheduleSave();
        };

        const scheduleSave = () => {
            clearTimeout(s.saveTimer);
            if (!isSaver()) {
                return;
            }
            const wait = Math.max(0, Math.min(SAVE_DELAY_MS, s.firstChange + SAVE_MAX_WAIT_MS - Date.now()));
            s.saveTimer = setTimeout(() => void save(), wait);
        };

        // The diagram as it is in the editor now, every change sent to it so far included.
        const currentXml = () =>
            new Promise<string>((resolve, reject) => {
                const id = randomId();
                const timer = setTimeout(() => {
                    s.exports.delete(id);
                    reject(new Error('the editor did not answer'));
                }, 30_000);
                s.exports.set(id, (xml) => {
                    clearTimeout(timer);
                    resolve(xml);
                });
                post({ action: 'export', format: 'xml', vdReq: id });
            });

        const save = async (): Promise<void> => {
            clearTimeout(s.saveTimer);
            if (!live() || !s.loaded || s.saving || !isSaver()) {
                return;
            }
            if (s.pending.length) {
                if (s.pending.length > MAX_PENDING || Date.now() - s.pending[0].at > PENDING_TIMEOUT_MS) {
                    goAlone();
                } else {
                    // Our own changes are not in the order yet: what we would save is not what
                    // the relay's sequence numbers describe.
                    s.saveTimer = setTimeout(() => void save(), 300);
                    return;
                }
            }
            s.saving = true;
            updateStatus();
            const seqAt = s.lastSeq;
            s.changed = false;
            try {
                const xml = await currentXml();
                const bytes = new TextEncoder().encode(xml);
                if (bytes.byteLength > MAX_BYTES) {
                    throw new Error('too large');
                }
                // Someone stored a revision this editor knows nothing of (another app, or an editor
                // that could not reach the relay): merge it in rather than overwrite it.
                const node = await drive.getNode(nodeUid);
                const latest = getNodeActiveRevisionUid(node);
                s.latestRev = latest;
                s.latestSize = (node as any).activeRevision?.storageSize;
                if (latest && s.baseRev && latest !== s.baseRev && !s.ownRevs.has(latest)) {
                    const theirs = await download(latest);
                    s.baseRev = latest;
                    s.saving = false;
                    s.changed = true;
                    post({ action: 'merge', xml: theirs });
                    return;
                }
                const uploader = await drive.getFileRevisionUploader(nodeUid, {
                    mediaType: DIAGRAM_MIME_TYPE,
                    expectedSize: bytes.byteLength,
                    modificationTime: new Date(),
                });
                const controller = await uploader.uploadFromStream(bufferToStream([bytes]), []);
                const { nodeRevisionUid } = await controller.completion();
                s.ownRevs.add(nodeRevisionUid);
                s.baseRev = nodeRevisionUid;
                if (s.relay && seqAt > s.cpSeq) {
                    s.relay.send({ t: 'cp', rev: nodeRevisionUid, seq: seqAt });
                    s.cpSeq = seqAt;
                } else if (!s.relay) {
                    s.cpSeq = seqAt;
                }
                post({ action: 'status', modified: false });
                if (live()) {
                    setError('');
                }
            } catch (e) {
                console.error(e);
                s.changed = true;
                s.closing = false;
                if (live()) {
                    setError(c('vd:Diagram').t`Your changes could not be saved. They will be saved again with your next change.`);
                }
            } finally {
                s.saving = false;
            }
            if (s.changed || s.lastSeq > s.cpSeq) {
                if (s.lastSeq > seqAt) {
                    s.changed = true;
                }
                scheduleSave();
            }
            updateStatus();
        };

        // Messages from the editor ------------------------------------------------------------

        const onMessage = (ev: MessageEvent) => {
            if (!live() || ev.origin !== diagramEditorOrigin() || ev.source !== frame.current?.contentWindow) {
                return;
            }
            let msg: any;
            try {
                msg = typeof ev.data === 'string' ? JSON.parse(ev.data) : undefined;
            } catch {
                return;
            }
            if (!msg || typeof msg !== 'object') {
                return;
            }
            switch (msg.event) {
                case 'init':
                    s.frameReady = true;
                    sendLoad();
                    break;
                case 'load':
                    if (s.loaded) {
                        break;
                    }
                    s.loaded = true;
                    for (const f of s.early.splice(0)) {
                        handle(f);
                    }
                    s.chain = s.chain.then(updateStatus);
                    break;
                case 'autosave':
                    // A change made in this editor.
                    if (!s.canWrite || !s.loaded) {
                        break;
                    }
                    if (s.relay && msg.patch && typeof msg.patch === 'object') {
                        const p = { id: randomId(), patch: msg.patch, at: Date.now() };
                        s.pending.push(p);
                        void sendEdit(p);
                        if (s.pending.length > MAX_PENDING) {
                            goAlone();
                        }
                    }
                    markChanged();
                    updateStatus();
                    break;
                case 'save':
                    // draw.io's Save button or Ctrl+S.
                    if (s.canWrite) {
                        s.changed = true;
                        if (isSaver()) {
                            void save();
                        }
                    }
                    break;
                case 'merge':
                    if (msg.error) {
                        console.warn('diagram: merge', msg.error);
                    }
                    markChanged();
                    break;
                case 'export': {
                    const id = msg.message?.vdReq;
                    if (typeof id === 'string') {
                        const done = s.exports.get(id);
                        s.exports.delete(id);
                        if (done && typeof msg.xml === 'string') {
                            done(msg.xml);
                        }
                        break;
                    }
                    // File > Export as: a download from this page, as for any download from Drive.
                    void (async () => {
                        const watermark = await watermarkFor(nodeUid);
                        if (watermark.applies('download')) {
                            createNotification({
                                type: 'error',
                                text: c('vd:Diagram').t`Exports of this diagram are not allowed: downloads of it must carry a watermark.`,
                            });
                            return;
                        }
                        const kind = EXPORTS[String(msg.format)];
                        if (typeof msg.data !== 'string' || !kind) {
                            return;
                        }
                        report(nodeUid, 'download', false);
                        // The name comes from the file, not from the frame.
                        const fileName = `${baseName(s.title)}.${kind.ext}`;
                        const url = URL.createObjectURL(exportBlob(msg.data, kind.type));
                        const a = document.createElement('a');
                        a.href = url;
                        a.download = fileName;
                        a.rel = 'noopener';
                        document.body.appendChild(a);
                        a.click();
                        a.remove();
                        setTimeout(() => URL.revokeObjectURL(url), 60_000);
                    })();
                    break;
                }
                case 'vdOpenLink':
                    openOfficeLink(msg.url);
                    break;
            }
        };
        window.addEventListener('message', onMessage);

        // Open the file ------------------------------------------------------------------------

        void (async () => {
            try {
                if (!diagramsAvailable()) {
                    fail(new Error('no editor host'), c('vd:Diagram').t`Diagrams can be edited only where the editors have a host of their own.`);
                    return;
                }
                const node = await drive.getNode(nodeUid);
                const nodeName = getNodeName(node);
                setName(nodeName);
                s.title = nodeName;
                const role = await getNodeEffectiveRole(node, drive);
                s.canWrite = role !== MemberRole.Viewer;
                setReadOnly(!s.canWrite);
                const watermark = await watermarkFor(nodeUid);
                setWm(watermark);
                report(nodeUid, 'view', watermark.applies('preview'));
                recentlyAccessed.report(drive, [nodeUid]);
                let relayed = false;
                try {
                    s.key = await diagramRelayKey(nodeUid, volumeId, linkId);
                    const address = async () => {
                        const r = await api<{ Token: string; Write: boolean; Path: string }>({
                            url: `drive/v2/volumes/${volumeId}/links/${linkId}/office/token`,
                            method: 'post',
                            silence: true,
                        });
                        const origin = window.location.origin.replace(/^http/, 'ws');
                        return { url: `${origin}/api${r.Path}?token=${encodeURIComponent(r.Token)}`, write: r.Write };
                    };
                    // One token up front: a server without the relay answers it with an error, and
                    // the editor then works alone.
                    const first = await address();
                    if (!first.write) {
                        s.canWrite = false;
                        setReadOnly(true);
                    }
                    let used = false;
                    s.relay = new DiagramRelay(
                        () => {
                            if (!used) {
                                used = true;
                                return Promise.resolve(first);
                            }
                            return address();
                        },
                        {
                            frame: onFrame,
                            state: (state, reason) => {
                                if (!live()) {
                                    return;
                                }
                                if (state === 'gone') {
                                    if (!s.loaded) {
                                        // Could not join at all: open the file alone.
                                        s.relay = undefined;
                                        void openAlone();
                                        return;
                                    }
                                    console.warn('diagram: relay closed:', reason);
                                    reopen(c('vd:Diagram').t`Access to this diagram changed, so it was opened again.`);
                                    return;
                                }
                                if (state === 'online') {
                                    setError('');
                                }
                                updateStatus();
                            },
                        }
                    );
                    relayed = true;
                    void s.relay.connect();
                } catch (e) {
                    console.warn('diagram: no co-editing', e);
                    s.relay = undefined;
                }
                if (!relayed) {
                    await openAlone();
                }
            } catch (e) {
                fail(e);
            }
        })();

        const openAlone = async () => {
            try {
                const node = await drive.getNode(nodeUid);
                const rev = getNodeActiveRevisionUid(node);
                s.latestRev = rev;
                s.latestSize = (node as any).activeRevision?.storageSize;
                s.xml = await download(rev);
                s.baseRev = rev;
                sendLoad();
            } catch (e) {
                fail(e);
            }
        };

        // Close ---------------------------------------------------------------------------------

        const onBeforeUnload = (e: BeforeUnloadEvent) => {
            if (s.saving || s.pending.length || (isSaver() && (s.changed || s.lastSeq > s.cpSeq))) {
                void save();
                e.preventDefault();
                e.returnValue = '';
            }
        };
        window.addEventListener('beforeunload', onBeforeUnload);

        (s as any).requestClose = () => {
            if (!s.loaded || !s.canWrite) {
                close();
                return;
            }
            s.closing = true;
            if (isSaver() && (s.changed || s.lastSeq > s.cpSeq)) {
                void save();
            }
            updateStatus();
        };
        (s as any).saveNow = () => {
            s.changed = true;
            if (isSaver()) {
                void save();
            }
        };

        return () => {
            s.disposed = true;
            ac.abort();
            clearTimeout(s.saveTimer);
            clearInterval(pendingCheck);
            s.relay?.close();
            window.removeEventListener('message', onMessage);
            window.removeEventListener('beforeunload', onBeforeUnload);
        };
    }, [nodeUid, volumeId, linkId, generation]);

    useEffect(() => {
        const host = editorArea.current;
        if (!wm || !host || status === 'error') {
            return;
        }
        return mountViewerWatermark(host, wm, name);
    }, [wm, name, status === 'error']);

    const onBack = () => {
        const s = session.current as any;
        if (s?.requestClose) {
            s.requestClose();
        } else {
            close();
        }
    };

    const statusText = {
        loading: c('vd:Diagram').t`Opening…`,
        ready: readOnly ? c('vd:Diagram').t`Read only` : '',
        saving: c('vd:Diagram').t`Saving…`,
        saved: c('vd:Diagram').t`Saved, end-to-end encrypted`,
        unsaved: c('vd:Diagram').t`Unsaved changes`,
        reconnecting: c('vd:Diagram').t`Reconnecting…`,
        offline: c('vd:Diagram').t`Offline`,
        error: '',
    }[status];

    // A watermark on downloads covers what can be taken out of the editor too: exports, copying
    // as an image, the diagram's source (docs/watermark.md).
    const noDownload = !!wm?.applies('download');
    const editorURL = diagramEditorURL({
        lang: localeCode,
        dark: !!theme.information?.dark,
        noPrint: !!wm?.applies('print'),
        noDownload,
    });

    return (
        <div className="fixed inset-0 flex flex-column flex-nowrap bg-norm" style={{ zIndex: 10 }} data-testid="diagram-editor">
            <div className="flex flex-nowrap items-center gap-2 px-3 py-1 border-bottom border-weak shrink-0">
                <Button icon shape="ghost" size="small" onClick={onBack} title={c('Action').t`Close`} data-testid="diagram-close">
                    <IcArrowLeft alt={c('Action').t`Close`} />
                </Button>
                <span className="text-ellipsis text-semibold" title={name}>
                    {name}
                </span>
                <span className="color-weak text-sm text-ellipsis" data-testid="diagram-status" data-status={status}>
                    {statusText}
                </span>
                {error && (
                    <span className="color-danger text-sm text-ellipsis" title={error} data-testid="diagram-error">
                        {error}
                    </span>
                )}
                <span className="flex-1" />
                {members.length > 1 && (
                    <span
                        className="flex flex-nowrap items-center gap-1"
                        data-testid="diagram-members"
                        title={members.map((m) => m.name).join(', ')}
                    >
                        {members.map((m) => (
                            <span key={m.id} className="rounded-full bg-weak text-xs px-2 py-0.5 text-ellipsis" style={{ maxWidth: '8rem' }}>
                                {m.id === you ? c('vd:Diagram').t`You` : m.name}
                            </span>
                        ))}
                    </span>
                )}
                {!readOnly && status !== 'loading' && status !== 'error' && (
                    <Button
                        size="small"
                        shape="outline"
                        onClick={() => (session.current as any)?.saveNow?.()}
                        disabled={status === 'saving'}
                        data-testid="diagram-save"
                    >
                        {c('Action').t`Save`}
                    </Button>
                )}
            </div>
            <div className="relative flex-1" ref={editorArea}>
                {status === 'loading' && <CircleLoader size="medium" className="absolute inset-center" />}
                {status === 'error' ? (
                    <div className="absolute inset-center text-center">
                        <p>{error}</p>
                        <Button onClick={close}>{c('Action').t`Back`}</Button>
                    </div>
                ) : (
                    wm && (
                        <iframe
                            key={generation}
                            ref={frame}
                            title={name}
                            src={editorURL}
                            // No popups, downloads, top navigation or forms; links and exports go
                            // through this page.
                            sandbox="allow-scripts allow-same-origin allow-modals"
                            referrerPolicy="no-referrer"
                            allow={noDownload ? '' : 'clipboard-write'}
                            className="w-full h-full border-none"
                            style={{ display: 'block' }}
                        />
                    )
                )}
            </div>
        </div>
    );
}

export default DiagramContainer;
