// One call for "give me the file as this viewer may take it away".

import type { Watermark } from './client.ts';
import { canStampImage, rasterizeWatermark, stampImage } from './image.ts';
import { stampPdf } from './pdf.ts';

export interface StampResult {
    data: Blob;
    /** The watermark is in the file. False when the format cannot carry one. */
    watermarked: boolean;
}

export function canStamp(mimeType: string): boolean {
    return canStampImage(mimeType) || mimeType.toLowerCase() === 'application/pdf';
}

/**
 * Stamps a decrypted file for a surface ('download' or 'print'), or returns
 * it unchanged when no watermark applies or the format cannot carry one.
 */
export async function stampFile(
    wm: Watermark,
    surface: 'download' | 'print' | 'preview',
    data: Uint8Array[] | Uint8Array | Blob,
    mimeType: string,
    fileName = ''
): Promise<StampResult> {
    const parts = data instanceof Blob ? [data] : Array.isArray(data) ? data : [data];
    const original = data instanceof Blob ? data : new Blob(parts as BlobPart[], { type: mimeType });
    if (!wm.applies(surface)) {
        return { data: original, watermarked: false };
    }
    const lines = wm.lines(fileName);
    const type = mimeType.toLowerCase();
    try {
        if (canStampImage(type)) {
            return { data: await stampImage(original, type, lines, wm.policy), watermarked: true };
        }
        if (type === 'application/pdf') {
            const bytes = new Uint8Array(await original.arrayBuffer());
            const out = await stampPdf(bytes, {
                policy: wm.policy,
                rasterize: (w, h, scale) => rasterizeWatermark(w, h, lines, wm.policy, scale),
            });
            if (out) {
                return { data: new Blob([out as BlobPart], { type: 'application/pdf' }), watermarked: true };
            }
        }
    } catch (e) {
        console.warn('watermark: could not stamp the file', e);
    }
    return { data: original, watermarked: false };
}
