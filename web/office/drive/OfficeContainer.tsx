// The office editor page: edits .xlsx, .docx and .pptx files in the browser, end-to-end
// encrypted. A vaultdrive addition, copied into the Drive app by web/scripts/office.mjs.
//
// This page does the Drive side: it downloads and decrypts the file with the Drive SDK, hands
// the plain bytes to the editor (/assets/office/editor.html, ONLYOFFICE running entirely in
// the browser, see web/office/README.md) in a sandboxed frame on its own origin
// (office.<domain>, officeEditorOrigin), and encrypts and uploads what
// the editor hands back as a new revision of the same file. The server only ever sees
// encrypted blocks, as for any other upload.
//
// Co-editing: when the server has the office relay (docs/office-relay.md), the editor also
// exchanges its edits with the other people who have the file open. This page gets the relay's
// token and derives the messages' AES key from the file's content session key, which only the
// people with access to the file can decrypt; the server never has it.
import { useCallback, useEffect, useRef, useState } from 'react';
import { useNavigate, useParams } from 'react-router-dom-v5-compat';

import { c } from 'ttag';

import { useUser } from '@proton/account/user/hooks';
import { useApi } from '@proton/app-context/useApi';
import { Button } from '@proton/atoms/Button/Button';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import { VdEditorBar } from '@proton/components/containers/app/vaultdrive/VdAppFrame';
import useAppTitle from '@proton/components/hooks/useAppTitle';
import { getNodeEffectiveRole, getNodeName } from '@proton/drive/modules/nodes';
import { recentlyAccessed } from '@proton/drive/modules/recentlyAccessed';
import { MemberRole, generateNodeUid, getDrive } from '@proton/drive/sdk';
import { IcArrowLeft } from '@proton/icons/icons/IcArrowLeft';
import { localeCode } from '@proton/shared/lib/i18n';
import { useTheme } from '@proton/theme/ThemeProvider';

import { downloadContent } from '../modals/preview/content';
import { getNodeActiveRevisionUid, getNodeMimeType } from '../modals/preview/nodeUtils';
import { bufferToStream } from '../utils/stream';
import { isOfficeEditable, officeEditorOrigin, officeEditorURL, openOfficeLink } from '../utils/officeFiles';
import { type Watermark, mountViewerWatermark, report, watermarkFor } from '../vaultdrive/watermark/watermark';

type Status = 'loading' | 'ready' | 'saving' | 'saved' | 'unsaved' | 'reconnecting' | 'offline' | 'error';

type Member = { id: number; name: string; write: boolean; me: boolean };

// The AES-GCM key for the co-editing messages, from the file's content session key.
async function relayKey(sessionKey: Uint8Array, volumeId: string, linkId: string) {
    const base = await crypto.subtle.importKey('raw', sessionKey as BufferSource, 'HKDF', false, ['deriveKey']);
    return crypto.subtle.deriveKey(
        {
            name: 'HKDF',
            hash: 'SHA-256',
            salt: new TextEncoder().encode('vaultdrive-office-relay-v1'),
            info: new TextEncoder().encode(`${volumeId}/${linkId}`),
        },
        base,
        { name: 'AES-GCM', length: 256 },
        false,
        ['encrypt', 'decrypt']
    );
}

// The relay's address with a new connection token (valid for 5 minutes).
async function relayURL(api: ReturnType<typeof useApi>, volumeId: string, linkId: string) {
    const r = await api<{ Token: string; Write: boolean; Path: string }>({
        url: `drive/v2/volumes/${volumeId}/links/${linkId}/office/token`,
        method: 'post',
        silence: true,
    });
    // The editor connects from its own origin, whose host forwards the relay (connect-src 'self').
    const origin = officeEditorOrigin().replace(/^http/, 'ws');
    return { url: `${origin}/api${r.Path}?token=${encodeURIComponent(r.Token)}`, write: r.Write };
}

// Connection details for the relay, or undefined when the server has none (then the editor
// works alone, as before).
async function relayFor(api: ReturnType<typeof useApi>, nodeUid: string, volumeId: string, linkId: string) {
    try {
        const { url, write } = await relayURL(api, volumeId, linkId);
        const sessionKey = await getDrive().experimental.getDocsKey(nodeUid);
        const key = await relayKey(sessionKey.data, volumeId, linkId);
        return { url, key, write };
    } catch (e) {
        console.warn('office: no co-editing', e);
        return undefined;
    }
}

export function OfficeContainer() {
    const { volumeId, linkId } = useParams<{ volumeId: string; linkId: string }>();
    const nodeUid = volumeId && linkId ? generateNodeUid(volumeId, linkId) : undefined;
    const navigate = useNavigate();
    const api = useApi();
    const [user] = useUser();
    const [members, setMembers] = useState<Member[]>([]);
    const theme = useTheme();
    const frame = useRef<HTMLIFrameElement>(null);
    const [name, setName] = useState('');
    const [status, setStatus] = useState<Status>('loading');
    const [error, setError] = useState('');
    const [readOnly, setReadOnly] = useState(false);
    const file = useRef<{
        bytes: ArrayBuffer;
        name: string;
        mimeType: string;
        readOnly: boolean;
        rev?: string;
        collab?: { url: string; key: CryptoKey; write: boolean };
        noPrint: boolean;
    }>();
    // The watermark (docs/watermark.md): an overlay over the editor, and no printing from the editor
    // when prints must carry one, since the editor's own print output cannot be stamped.
    const [wm, setWm] = useState<Watermark>();
    const editorArea = useRef<HTMLDivElement>(null);
    const editorLoaded = useRef(false);
    const opened = useRef(false);
    const dirty = useRef(false);
    const saving = useRef(0);
    const closeAfterSave = useRef(false);
    // Opening the file again (the editor asks when it cannot rejoin its co-editing session)
    // starts over with a new frame.
    const [generation, setGeneration] = useState(0);
    const reloads = useRef<number[]>([]);
    const relayAsk = useRef({ busy: false, last: 0 });

    useAppTitle(name || c('vd:Office').t`Editor`);

    const post = useCallback((msg: Record<string, unknown>, transfer: Transferable[] = []) => {
        frame.current?.contentWindow?.postMessage(msg, officeEditorOrigin(), transfer);
    }, []);

    const openInEditor = useCallback(() => {
        if (opened.current || !editorLoaded.current || !file.current) {
            return;
        }
        opened.current = true;
        const { bytes, name, readOnly, rev, collab, noPrint } = file.current;
        post(
            {
                vdOffice: 'open',
                name,
                bytes,
                readOnly,
                rev,
                collab: collab && { url: collab.url, key: collab.key },
                user: { id: user?.ID, name: user?.DisplayName || user?.Name || user?.Email },
                lang: localeCode,
                dark: !!theme.information?.dark,
                noPrint,
            },
            [bytes]
        );
    }, [post, user, theme]);

    const close = useCallback(() => {
        const referer = new URLSearchParams(window.location.search).get('r');
        if (referer && /^\/(?![/\\])/.test(referer)) {
            navigate(referer);
        } else {
            navigate('/');
        }
    }, [navigate]);

    // Download and decrypt the file.
    useEffect(() => {
        if (!nodeUid) {
            return;
        }
        const ac = new AbortController();
        const drive = getDrive();
        void (async () => {
            try {
                const node = await drive.getNode(nodeUid);
                const nodeName = getNodeName(node);
                setName(nodeName);
                const mimeType = getNodeMimeType(node) || 'application/octet-stream';
                const role = await getNodeEffectiveRole(node, drive);
                const ro = role === MemberRole.Viewer || !isOfficeEditable(nodeName);
                setReadOnly(ro);
                const rev = getNodeActiveRevisionUid(node);
                const collab = ro && role === MemberRole.Viewer ? undefined : await relayFor(api, nodeUid, volumeId!, linkId!);
                const watermark = await watermarkFor(nodeUid);
                setWm(watermark);
                const { contents } = await downloadContent(drive, nodeUid, ac.signal, rev);
                const bytes = await new Blob(contents).arrayBuffer();
                file.current = { bytes, name: nodeName, mimeType, readOnly: ro, rev, collab, noPrint: watermark.applies('print') };
                report(nodeUid, 'view', watermark.applies('preview'));
                recentlyAccessed.report(drive, [nodeUid]);
                openInEditor();
            } catch (e) {
                if (!ac.signal.aborted) {
                    console.error(e);
                    setError(c('vd:Office').t`This file could not be opened.`);
                    setStatus('error');
                }
            }
        })();
        return () => ac.abort();
    }, [nodeUid, generation]);

    useEffect(() => {
        const host = editorArea.current;
        if (!wm || !host || status === 'error') {
            return;
        }
        return mountViewerWatermark(host, wm, name);
    }, [wm, name, status === 'error']);

    // Messages from the editor.
    useEffect(() => {
        const onMessage = (ev: MessageEvent) => {
            if (ev.origin !== officeEditorOrigin() || ev.source !== frame.current?.contentWindow) {
                return;
            }
            const msg = ev.data || {};
            switch (msg.vdOffice) {
                case 'loaded':
                    editorLoaded.current = true;
                    openInEditor();
                    break;
                case 'ready':
                    setStatus(file.current?.readOnly ? 'ready' : 'saved');
                    break;
                case 'dirty':
                    dirty.current = !!msg.dirty;
                    if (msg.dirty && !saving.current) {
                        setStatus('unsaved');
                    } else if (!msg.dirty && !saving.current) {
                        // The editor clears this once the stored revision holds every change.
                        setStatus((s) => (s === 'unsaved' ? 'saved' : s));
                    }
                    break;
                case 'error':
                    setError(String(msg.message || ''));
                    break;
                case 'openLink':
                    openOfficeLink(msg.url);
                    break;
                case 'members':
                    setMembers(Array.isArray(msg.members) ? msg.members : []);
                    break;
                case 'offline':
                    setStatus('offline');
                    setError(c('vd:Office').t`The connection to the other editors was lost. Reopen the file to keep editing.`);
                    break;
                case 'connection':
                    // The relay connection dropped (a server restart, a network change); the
                    // editor keeps working and connects again by itself.
                    if (msg.state === 'reconnecting') {
                        setStatus('reconnecting');
                    } else if (msg.state === 'online') {
                        setError('');
                        setStatus(saving.current ? 'saving' : dirty.current ? 'unsaved' : 'saved');
                    }
                    break;
                case 'latestRev': {
                    // Before the editor starts a new co-editing room from its own document: is
                    // that document still built on the file's latest revision?
                    if (!nodeUid) {
                        return;
                    }
                    void getDrive()
                        .getNode(nodeUid)
                        .then(
                            (node) => post({ vdOffice: 'latestRev', rev: getNodeActiveRevisionUid(node) }),
                            () => post({ vdOffice: 'latestRev' })
                        );
                    break;
                }
                case 'relay': {
                    // A new connection token for a reconnect: one request at a time, at most
                    // one a second, for this page's file only.
                    if (!volumeId || !linkId || relayAsk.current.busy) {
                        return;
                    }
                    const wait = Math.max(0, relayAsk.current.last + 1000 - Date.now());
                    relayAsk.current.busy = true;
                    const done = () => {
                        relayAsk.current = { busy: false, last: Date.now() };
                    };
                    void new Promise((r) => setTimeout(r, wait))
                        .then(() => relayURL(api, volumeId, linkId))
                        .finally(done)
                        .then(
                            ({ url, write }) => {
                                if (!write) {
                                    // No longer allowed to edit: open the file again, read only.
                                    post({ vdOffice: 'relay', permanent: true, message: 'read only' });
                                    return;
                                }
                                post({ vdOffice: 'relay', url });
                            },
                            (e: any) => {
                                const status = e?.status ?? e?.response?.status;
                                // Signed out, or no longer allowed to open the file: stop trying.
                                const permanent = status === 401 || status === 403 || status === 404 || status === 422;
                                post({ vdOffice: 'relay', permanent, message: String(e?.message || e) });
                            }
                        );
                    break;
                }
                case 'reload': {
                    // The editor could not rejoin its co-editing session: open the file again,
                    // once any upload still running has finished (else the file would open
                    // without it). Three times in a minute is a fault or an attack: stop.
                    const at = Date.now();
                    reloads.current = reloads.current.filter((t) => at - t < 60_000).concat(at);
                    if (reloads.current.length > 2) {
                        post({ vdOffice: 'close' });
                        setStatus('offline');
                        setError(c('vd:Office').t`The connection to the other editors was lost. Reopen the file to keep editing.`);
                        break;
                    }
                    const lost = !!msg.lost;
                    const reopen = () => {
                        if (saving.current) {
                            setTimeout(reopen, 200);
                            return;
                        }
                        post({ vdOffice: 'close' });
                        opened.current = false;
                        editorLoaded.current = false;
                        file.current = undefined;
                        dirty.current = false;
                        setMembers([]);
                        setStatus('loading');
                        setError(
                            lost
                                ? c('vd:Office').t`The connection was lost and the file was opened again. Changes made in the last seconds before that may be missing.`
                                : ''
                        );
                        setGeneration((g) => g + 1);
                    };
                    reopen();
                    break;
                }
                case 'idle':
                    // Nothing for this editor to store: alone and unchanged, or another editor saves.
                    if (!saving.current) {
                        setStatus(file.current?.readOnly ? 'ready' : 'saved');
                        if (closeAfterSave.current) {
                            close();
                        }
                    }
                    break;
                case 'needRevision': {
                    // The other editors started from another revision: the editor needs that one.
                    if (!nodeUid) {
                        return;
                    }
                    const rev = String(msg.rev);
                    // The revision's name comes from the relay (a checkpoint, which the server or
                    // another editor wrote) by way of the editor, and the SDK downloads whatever
                    // file a revision UID names. Only revisions of the file that is open: the
                    // editor must never be handed, and then save into this file, another one.
                    if (!rev.startsWith(`${nodeUid}~`) || rev.split('~').length !== 3) {
                        post({ vdOffice: 'revisionFailed', rev, message: 'not a version of this file' });
                        return;
                    }
                    void downloadContent(getDrive(), nodeUid, new AbortController().signal, rev)
                        .then(({ contents }) => new Blob(contents).arrayBuffer())
                        .then(
                            (bytes) => post({ vdOffice: 'revision', rev, bytes }, [bytes]),
                            (e) => post({ vdOffice: 'revisionFailed', rev, message: String(e) })
                        );
                    break;
                }
                case 'save': {
                    if (!nodeUid || !file.current || file.current.readOnly) {
                        post({ vdOffice: 'saveFailed', id: msg.id, message: 'read only' });
                        return;
                    }
                    const bytes = new Uint8Array(msg.bytes as ArrayBuffer);
                    const drive = getDrive();
                    saving.current++;
                    setStatus('saving');
                    void (async () => {
                        try {
                            const uploader = await drive.getFileRevisionUploader(nodeUid, {
                                mediaType: file.current!.mimeType,
                                expectedSize: bytes.byteLength,
                                modificationTime: new Date(),
                            });
                            const controller = await uploader.uploadFromStream(bufferToStream([bytes]), []);
                            const { nodeRevisionUid } = await controller.completion();
                            post({ vdOffice: 'saved', id: msg.id, rev: nodeRevisionUid });
                            saving.current--;
                            setError('');
                            setStatus(dirty.current ? 'unsaved' : 'saved');
                            if (closeAfterSave.current && !saving.current && !dirty.current) {
                                close();
                            }
                        } catch (e) {
                            console.error(e);
                            saving.current--;
                            post({ vdOffice: 'saveFailed', id: msg.id, message: String(e) });
                            closeAfterSave.current = false;
                            setError(c('vd:Office').t`Your changes could not be saved. They will be saved again with your next change.`);
                            setStatus('unsaved');
                        }
                    })();
                    break;
                }
            }
        };
        window.addEventListener('message', onMessage);
        return () => window.removeEventListener('message', onMessage);
    }, [nodeUid, volumeId, linkId, api, openInEditor, post, close]);

    // Leave the relay when the page goes away.
    useEffect(() => () => post({ vdOffice: 'close' }), [post]);

    // Warn before leaving with changes that are not stored yet.
    useEffect(() => {
        const onBeforeUnload = (e: BeforeUnloadEvent) => {
            if (dirty.current || saving.current) {
                post({ vdOffice: 'save' });
                e.preventDefault();
                e.returnValue = '';
            }
        };
        window.addEventListener('beforeunload', onBeforeUnload);
        return () => window.removeEventListener('beforeunload', onBeforeUnload);
    }, [post]);

    const onBack = () => {
        if (dirty.current || saving.current) {
            closeAfterSave.current = true;
            post({ vdOffice: 'save' });
            return;
        }
        close();
    };

    const statusText = {
        loading: c('vd:Office').t`Opening…`,
        ready: readOnly ? c('vd:Office').t`Read only` : '',
        saving: c('vd:Office').t`Saving…`,
        saved: c('vd:Office').t`Saved · encrypted on this device`,
        unsaved: c('vd:Office').t`Unsaved changes`,
        reconnecting: c('vd:Office').t`Reconnecting…`,
        offline: c('vd:Office').t`Offline`,
        error: '',
    }[status];

    return (
        <div className="fixed inset-0 flex flex-column flex-nowrap bg-norm" style={{ zIndex: 10 }} data-testid="office-editor">
            <VdEditorBar
                back={
                    <Button icon shape="ghost" size="small" onClick={onBack} title={c('Action').t`Close`} data-testid="office-close">
                        <IcArrowLeft alt={c('Action').t`Close`} className="vd-flip-rtl" />
                    </Button>
                }
                name={name}
                status={
                    <>
                        <span data-testid="office-status" data-status={status}>
                            {statusText}
                        </span>
                        {error && (
                            <span className="color-danger" title={error}>
                                {statusText ? ' · ' : ''}
                                {error}
                            </span>
                        )}
                    </>
                }
                tools={
                    <>
                        {members.length > 1 && (
                            <span className="flex flex-nowrap items-center gap-1" data-testid="office-members" title={members.map((m) => m.name).join(', ')}>
                                {members.map((m) => (
                                    <span key={m.id} className="vd-editor-member">
                                        {m.me ? c('vd:Office').t`You` : m.name}
                                    </span>
                                ))}
                            </span>
                        )}
                        {!readOnly && status !== 'loading' && status !== 'error' && (
                            <Button
                                size="small"
                                shape="outline"
                                onClick={() => post({ vdOffice: 'save' })}
                                disabled={status === 'saving'}
                                data-testid="office-save"
                            >
                                {c('Action').t`Save`}
                            </Button>
                        )}
                    </>
                }
            />
            <div className="relative flex-1" ref={editorArea}>
                {status === 'loading' && <CircleLoader size="medium" className="absolute inset-center" />}
                {status === 'error' ? (
                    <div className="absolute inset-center text-center">
                        <p>{error}</p>
                        <Button onClick={close}>{c('Action').t`Back`}</Button>
                    </div>
                ) : (
                    <iframe
                        key={generation}
                        ref={frame}
                        title={name}
                        src={officeEditorURL()}
                        // No popups, downloads, top navigation or forms; links go through openLink.
                        sandbox="allow-scripts allow-same-origin allow-modals"
                        referrerPolicy="no-referrer"
                        allow="clipboard-write"
                        className="w-full h-full border-none"
                        style={{ display: 'block' }}
                    />
                )}
            </div>
        </div>
    );
}

export default OfficeContainer;
