// vaultdrive: the Drive app's side of the watermark standard (docs/watermark.md). It reads the
// policy for an item, stamps downloads and reports views, downloads and prints, with the SDK in
// @proton/components/containers/vdWatermark/sdk. Copied in by web/scripts/watermark.mjs.
import {
    type AccessAction,
    type ItemRef,
    NO_WATERMARK,
    type Watermark,
    WatermarkClient,
    canStamp,
    mountOverlay,
    stampFile,
} from '@proton/components/containers/vdWatermark/sdk';
import { c } from 'ttag';

import { extraThunkArguments } from '../../redux-store/thunk';

let client: WatermarkClient | undefined;

function getClient(): WatermarkClient | undefined {
    const api = extraThunkArguments.api;
    if (!api) {
        return undefined;
    }
    client ??= new WatermarkClient(({ method, path, body }) => {
        const [url, query] = path.split('?');
        return api({
            url,
            method: method.toLowerCase(),
            params: query ? Object.fromEntries(new URLSearchParams(query)) : undefined,
            data: body,
            silence: true,
        });
    });
    return client;
}

/** The token of the public link this page shows, if it is one. */
function publicToken(): string | undefined {
    const m = /^\/urls\/([^/?#]+)/.exec(window.location.pathname);
    return m?.[1];
}

/** An SDK item for a Drive node UID ("volumeId~linkId"). */
export function itemFor(nodeUid: string): ItemRef | undefined {
    const [volumeId, linkId] = nodeUid.split('~');
    if (!linkId) {
        return undefined;
    }
    const token = publicToken();
    return token ? { token, linkId } : { volumeId, linkId };
}

/** The watermark for a node; none when it cannot be read. */
export async function watermarkFor(nodeUid: string): Promise<Watermark> {
    const item = itemFor(nodeUid);
    const c = getClient();
    if (!item || !c) {
        return NO_WATERMARK;
    }
    try {
        const wm = await c.get(item);
        stampsDownloads.set(nodeUid, wm.applies('download'));
        return wm;
    } catch {
        return NO_WATERMARK;
    }
}

/** What watermarkFor last learned, for callers that cannot wait. */
const stampsDownloads = new Map<string, boolean>();

export function report(nodeUid: string, action: AccessAction, watermarked: boolean): void {
    const item = itemFor(nodeUid);
    const c = getClient();
    if (item && c) {
        void c.report(item, action, watermarked);
    }
}

/** Largest file stamped on download; bigger ones are saved as they are, and reported so. */
const STAMP_MAX = 200 * 1024 * 1024;

async function readAll(stream: ReadableStream<Uint8Array>): Promise<Uint8Array[]> {
    const parts: Uint8Array[] = [];
    const reader = stream.getReader();
    for (;;) {
        const { done, value } = await reader.read();
        if (done) {
            return parts;
        }
        parts.push(value);
    }
}

/**
 * Called by the download manager before it saves one file: returns the stream to save and its
 * size, stamped when the policy asks for it and the format can carry a watermark.
 */
export async function stampDownload(
    node: { uid: string; mediaType?: string; name?: unknown },
    fileName: string,
    stream: ReadableStream<Uint8Array>,
    size: number
): Promise<{ stream: ReadableStream<Uint8Array>; size: number }> {
    const wm = await watermarkFor(node.uid);
    const type = (node.mediaType || '').toLowerCase();
    if (!wm.applies('download') || !canStamp(type) || size > STAMP_MAX) {
        report(node.uid, 'download', false);
        return { stream, size };
    }
    const parts = await readAll(stream);
    const out = await stampFile(wm, 'download', parts, type, fileName);
    report(node.uid, 'download', out.watermarked);
    return { stream: out.data.stream() as ReadableStream<Uint8Array>, size: out.data.size };
}

/**
 * Wraps one file's stream inside a ZIP or folder download: the file is stamped like a single
 * download (and reported), without holding up the archive's other files. The stream starts when
 * the archive writer first reads it.
 */
export function stampArchiveStream<T extends Uint8Array>(
    node: { uid: string; mediaType?: string },
    fileName: string,
    stream: ReadableStream<T>,
    size: number | undefined
): ReadableStream<T> {
    let reader: ReadableStreamDefaultReader<Uint8Array> | undefined;
    return new ReadableStream<T>({
        async start() {
            const out = await stampDownload(node, fileName, stream as ReadableStream<Uint8Array>, size ?? 0);
            reader = out.stream.getReader();
        },
        async pull(controller) {
            const { done, value } = await reader!.read();
            if (done) {
                controller.close();
            } else {
                controller.enqueue(value as T);
            }
        },
        cancel(reason) {
            return reader ? reader.cancel(reason) : stream.cancel(reason);
        },
    });
}

/**
 * Whether a file in an archive might be stamped, so its size may change: true unless the policy is
 * known not to stamp downloads, or the format cannot carry a watermark.
 */
export function mayStamp(node: { uid: string; mediaType?: string }): boolean {
    return canStamp((node.mediaType || '').toLowerCase()) && stampsDownloads.get(node.uid) !== false;
}

/**
 * The on-screen sample an exempt owner sees: the overlay others would get, with a label saying
 * so. Never printed (docs/watermark.md, "Owner sample").
 */
export function mountOwnerSample(host: HTMLElement, sample: Watermark, fileName: string): () => void {
    const layer = mountOverlay(host, sample.lines(fileName), sample.policy, { screen: true, print: false });
    const note = host.ownerDocument.createElement('div');
    note.className = 'vd-watermark-sample-note';
    note.dataset.testid = 'watermark-owner-sample';
    note.textContent = c('vd:Watermark')
        .t`Watermark sample: people you share with see this, with their own details. You don't, as the owner.`;
    Object.assign(note.style, {
        position: 'absolute',
        insetBlockStart: '0.75rem',
        insetInlineStart: '50%',
        transform: 'translateX(-50%)',
        zIndex: '3',
        padding: '0.375rem 0.75rem',
        borderRadius: '999px',
        background: 'rgba(0, 0, 0, 0.72)',
        color: '#fff',
        fontSize: '0.8125rem',
        pointerEvents: 'none',
        maxInlineSize: '90%',
        textAlign: 'center',
    });
    host.appendChild(note);
    return () => {
        layer.destroy();
        note.remove();
    };
}

/**
 * The watermark for a page that shows a file in its own viewer (the office editor): an overlay
 * on the host, or the owner sample. Returns how to remove it.
 */
export function mountViewerWatermark(host: HTMLElement, wm: Watermark, fileName: string): () => void {
    if (wm.applies('preview') || wm.applies('print')) {
        const layer = mountOverlay(host, wm.lines(fileName), wm.policy, { screen: wm.applies('preview'), print: wm.applies('print') });
        return () => layer.destroy();
    }
    if (wm.ownerSample?.applies('preview')) {
        return mountOwnerSample(host, wm.ownerSample, fileName);
    }
    return () => {};
}
