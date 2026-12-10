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
    stampFile,
} from '@proton/components/containers/vdWatermark/sdk';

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
        return await c.get(item);
    } catch {
        return NO_WATERMARK;
    }
}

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

/** Records the files of a ZIP download. Files inside a ZIP are not stamped (docs/watermark.md). */
export function reportArchive(nodes: Array<{ uid: string }>): void {
    for (const n of nodes) {
        report(n.uid, 'download', false);
    }
}
