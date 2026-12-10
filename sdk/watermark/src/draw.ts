// Drawing a watermark on a 2D canvas: the reference renderer. Images and
// PDFs are stamped with it, and the preview overlay draws the same layout.

import { type WatermarkPolicy, fontFor, layout } from './core.ts';

/** The subset of CanvasRenderingContext2D the renderer uses. */
export interface Canvas2D {
    font: string;
    fillStyle: unknown;
    globalAlpha: number;
    textAlign: string;
    textBaseline: string;
    direction?: string;
    measureText(text: string): { width: number };
    fillText(text: string, x: number, y: number): void;
    save(): void;
    restore(): void;
    translate(x: number, y: number): void;
    rotate(angle: number): void;
}

/** Width of the widest line at a font size. */
export function measureBlock(ctx: Canvas2D, lines: string[], fontPx: number): number {
    ctx.font = fontFor(fontPx);
    return Math.max(1, ...lines.map((l) => ctx.measureText(l).width));
}

/**
 * Draws the repeated text over a width × height area of the context.
 * scale converts the policy's sizes to the context's pixels.
 */
export function drawWatermark(
    ctx: Canvas2D,
    width: number,
    height: number,
    lines: string[],
    policy: WatermarkPolicy,
    scale: number,
    alpha = policy.Opacity
): void {
    if (lines.length === 0 || width <= 0 || height <= 0) {
        return;
    }
    const blockW = measureBlock(ctx, lines, policy.FontSize * scale);
    const place = layout(width, height, policy, scale, blockW, lines.length);
    ctx.save();
    ctx.font = fontFor(place.fontPx);
    ctx.fillStyle = policy.Color;
    ctx.globalAlpha = alpha;
    ctx.textAlign = 'center';
    ctx.textBaseline = 'middle';
    // Each line keeps its own direction: an Arabic name reads right to left.
    ctx.direction = 'inherit';
    const top = -((lines.length - 1) * place.lineHeight) / 2;
    for (const c of place.centers) {
        ctx.save();
        ctx.translate(c.x, c.y);
        ctx.rotate(place.angle);
        lines.forEach((line, i) => ctx.fillText(line, 0, top + i * place.lineHeight));
        ctx.restore();
    }
    ctx.restore();
}

/**
 * Scale for stamping a file: the policy's sizes are for an 800-pixel
 * view (shorter side), so the text keeps the same share of a large photo as of a preview.
 */
export function stampScale(width: number, height: number): number {
    return Math.max(1, Math.min(width, height) / 800);
}
