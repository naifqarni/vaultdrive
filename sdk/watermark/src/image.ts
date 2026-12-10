// Stamping images: the watermark is burnt into the pixels, so it survives
// "Save image as", a screenshot of the full image and a download.

import type { WatermarkPolicy } from './core.ts';
import { type Canvas2D, drawWatermark, stampScale } from './draw.ts';

/** Image types the web SDK can stamp. Others are left to the overlay. */
export const STAMPABLE_IMAGES = ['image/jpeg', 'image/png', 'image/webp', 'image/bmp'];

export function canStampImage(mimeType: string): boolean {
    return STAMPABLE_IMAGES.includes(mimeType.toLowerCase());
}

/** Largest side the stamped image keeps; bigger images are scaled down. */
const MAX_SIDE = 8192;

function makeCanvas(w: number, h: number): { ctx: Canvas2D; toBlob: (type: string) => Promise<Blob> } {
    if (typeof OffscreenCanvas !== 'undefined') {
        const c = new OffscreenCanvas(w, h);
        const ctx = c.getContext('2d') as unknown as Canvas2D | null;
        if (!ctx) {
            throw new Error('watermark: no 2D canvas');
        }
        return { ctx, toBlob: (type) => c.convertToBlob({ type, quality: 0.92 }) };
    }
    const c = document.createElement('canvas');
    c.width = w;
    c.height = h;
    const ctx = c.getContext('2d') as unknown as Canvas2D | null;
    if (!ctx) {
        throw new Error('watermark: no 2D canvas');
    }
    return {
        ctx,
        toBlob: (type) =>
            new Promise((resolve, reject) =>
                c.toBlob((b) => (b ? resolve(b) : reject(new Error('watermark: encoding failed'))), type, 0.92)
            ),
    };
}

/**
 * Returns the image with the watermark drawn on it, in the same format where
 * the browser can write it (JPEG, PNG, WebP), else PNG. Animated images keep
 * only their first frame, so callers should not stamp GIFs.
 */
export async function stampImage(data: Blob | Uint8Array | Uint8Array[], mimeType: string, lines: string[], policy: WatermarkPolicy): Promise<Blob> {
    const blob = data instanceof Blob ? data : new Blob(Array.isArray(data) ? (data as BlobPart[]) : [data as BlobPart], { type: mimeType });
    const bitmap = await createImageBitmap(blob);
    try {
        const shrink = Math.min(1, MAX_SIDE / Math.max(bitmap.width, bitmap.height));
        const w = Math.max(1, Math.round(bitmap.width * shrink));
        const h = Math.max(1, Math.round(bitmap.height * shrink));
        const { ctx, toBlob } = makeCanvas(w, h);
        (ctx as unknown as CanvasRenderingContext2D).drawImage(bitmap, 0, 0, w, h);
        drawWatermark(ctx, w, h, lines, policy, stampScale(w, h));
        const type = ['image/jpeg', 'image/png', 'image/webp'].includes(mimeType) ? mimeType : 'image/png';
        return await toBlob(type);
    } finally {
        bitmap.close();
    }
}

/**
 * Renders just the watermark, as straight (not premultiplied) RGBA, for
 * formats that take it as a layer: the PDF stamper uses it.
 */
export function rasterizeWatermark(width: number, height: number, lines: string[], policy: WatermarkPolicy, scale: number): Uint8ClampedArray {
    const { ctx } = makeCanvas(width, height);
    drawWatermark(ctx, width, height, lines, policy, scale, 1);
    return (ctx as unknown as CanvasRenderingContext2D).getImageData(0, 0, width, height).data;
}
