// The office editor page: edits .xlsx, .docx and .pptx files in the browser, end-to-end
// encrypted. A vaultdrive addition, copied into the Drive app by web/scripts/office.mjs.
//
// This page does the Drive side: it downloads and decrypts the file with the Drive SDK, hands
// the plain bytes to the editor (/assets/office/editor.html, ONLYOFFICE running entirely in
// the browser, see web/office/README.md) in a same-origin frame, and encrypts and uploads what
// the editor hands back as a new revision of the same file. The server only ever sees
// encrypted blocks, as for any other upload.
import { useCallback, useEffect, useRef, useState } from 'react';
import { useNavigate, useParams } from 'react-router-dom-v5-compat';

import { c } from 'ttag';

import { useUser } from '@proton/account/user/hooks';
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
import { getNodeMimeType } from '../modals/preview/nodeUtils';
import { bufferToStream } from '../utils/stream';
import { OFFICE_EDITOR_URL, isOfficeEditable } from '../utils/officeFiles';

type Status = 'loading' | 'ready' | 'saving' | 'saved' | 'unsaved' | 'error';

export function OfficeContainer() {
    const { volumeId, linkId } = useParams<{ volumeId: string; linkId: string }>();
    const nodeUid = volumeId && linkId ? generateNodeUid(volumeId, linkId) : undefined;
    const navigate = useNavigate();
    const [user] = useUser();
    const theme = useTheme();
    const frame = useRef<HTMLIFrameElement>(null);
    const [name, setName] = useState('');
    const [status, setStatus] = useState<Status>('loading');
    const [error, setError] = useState('');
    const [readOnly, setReadOnly] = useState(false);
    const file = useRef<{ bytes: ArrayBuffer; name: string; mimeType: string; readOnly: boolean }>();
    const editorLoaded = useRef(false);
    const opened = useRef(false);
    const dirty = useRef(false);
    const saving = useRef(0);
    const closeAfterSave = useRef(false);

    useAppTitle(name || c('vd:Office').t`Editor`);

    const post = useCallback((msg: Record<string, unknown>, transfer: Transferable[] = []) => {
        frame.current?.contentWindow?.postMessage(msg, window.location.origin, transfer);
    }, []);

    const openInEditor = useCallback(() => {
        if (opened.current || !editorLoaded.current || !file.current) {
            return;
        }
        opened.current = true;
        const { bytes, name, readOnly } = file.current;
        post(
            {
                vdOffice: 'open',
                name,
                bytes,
                readOnly,
                user: { id: user?.ID, name: user?.DisplayName || user?.Name || user?.Email },
                lang: localeCode,
                dark: !!theme.information?.dark,
            },
            [bytes]
        );
    }, [post, user, theme]);

    const close = useCallback(() => {
        const referer = new URLSearchParams(window.location.search).get('r');
        if (referer && referer.startsWith('/')) {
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
                const { contents } = await downloadContent(drive, nodeUid, ac.signal);
                const bytes = await new Blob(contents).arrayBuffer();
                file.current = { bytes, name: nodeName, mimeType, readOnly: ro };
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
    }, [nodeUid]);

    // Messages from the editor.
    useEffect(() => {
        const onMessage = (ev: MessageEvent) => {
            if (ev.origin !== window.location.origin || ev.source !== frame.current?.contentWindow) {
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
                    }
                    break;
                case 'error':
                    setError(String(msg.message || ''));
                    break;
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
                            await controller.completion();
                            post({ vdOffice: 'saved', id: msg.id });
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
    }, [nodeUid, openInEditor, post, close]);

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
        saved: c('vd:Office').t`Saved, end-to-end encrypted`,
        unsaved: c('vd:Office').t`Unsaved changes`,
        error: '',
    }[status];

    return (
        <div className="fixed inset-0 flex flex-column flex-nowrap bg-norm" style={{ zIndex: 10 }} data-testid="office-editor">
            <div className="flex flex-nowrap items-center gap-2 px-3 py-1 border-bottom border-weak shrink-0">
                <Button icon shape="ghost" size="small" onClick={onBack} title={c('Action').t`Close`} data-testid="office-close">
                    <IcArrowLeft alt={c('Action').t`Close`} />
                </Button>
                <span className="text-ellipsis text-semibold" title={name}>
                    {name}
                </span>
                <span className="color-weak text-sm text-ellipsis" data-testid="office-status" data-status={status}>
                    {statusText}
                </span>
                {error && (
                    <span className="color-danger text-sm text-ellipsis" title={error}>
                        {error}
                    </span>
                )}
                <span className="flex-1" />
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
            </div>
            <div className="relative flex-1">
                {status === 'loading' && <CircleLoader size="medium" className="absolute inset-center" />}
                {status === 'error' ? (
                    <div className="absolute inset-center text-center">
                        <p>{error}</p>
                        <Button onClick={close}>{c('Action').t`Back`}</Button>
                    </div>
                ) : (
                    <iframe
                        ref={frame}
                        title={name}
                        src={OFFICE_EDITOR_URL}
                        className="w-full h-full border-none"
                        style={{ display: 'block' }}
                    />
                )}
            </div>
        </div>
    );
}

export default OfficeContainer;
