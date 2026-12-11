// The preview overlay for web clients: a layer of repeated text over any
// element (an image, a PDF viewer, a text or video preview), drawn as SVG so
// that it stays sharp at any zoom and prints with the page.

import { type WatermarkPolicy, fontFor, layout } from './core.ts';

export interface Overlay {
    /** Redraws after the element changed size (also done on resize). */
    refresh(): void;
    /** Removes the overlay and stops watching. */
    destroy(): void;
}

export interface OverlayOptions {
    /** Show on screen. */
    screen: boolean;
    /** Show when printed. */
    print: boolean;
}

const STYLE_ID = 'vd-watermark-style';
const CLASS = 'vd-watermark';

function ensureStyle(doc: Document): void {
    if (doc.getElementById(STYLE_ID)) {
        return;
    }
    const style = doc.createElement('style');
    style.id = STYLE_ID;
    style.textContent = `
.${CLASS}{position:absolute;inset:0;pointer-events:none;user-select:none;overflow:hidden;z-index:2147483000;
  -webkit-print-color-adjust:exact;print-color-adjust:exact}
.${CLASS}>svg{display:block;width:100%;height:100%}
.${CLASS}[data-screen="0"]{display:none}
@media print{.${CLASS}[data-print="1"]{display:block!important;position:fixed}.${CLASS}[data-print="0"]{display:none!important}}`;
    doc.head.appendChild(style);
}

let measurer: CanvasRenderingContext2D | null = null;
function measure(lines: string[], px: number): number {
    measurer ??= document.createElement('canvas').getContext('2d');
    if (!measurer) {
        return Math.max(...lines.map((l) => l.length)) * px * 0.6;
    }
    measurer.font = fontFor(px);
    return Math.max(1, ...lines.map((l) => measurer!.measureText(l).width));
}

const SVG = 'http://www.w3.org/2000/svg';

function render(svg: SVGSVGElement, width: number, height: number, lines: string[], policy: WatermarkPolicy): void {
    svg.replaceChildren();
    svg.setAttribute('viewBox', `0 0 ${width} ${height}`);
    const place = layout(width, height, policy, 1, measure(lines, policy.FontSize), lines.length);
    const g = document.createElementNS(SVG, 'g');
    g.setAttribute('fill', policy.Color);
    g.setAttribute('fill-opacity', String(policy.Opacity));
    g.setAttribute('style', `font:${fontFor(place.fontPx)}`);
    g.setAttribute('text-anchor', 'middle');
    g.setAttribute('dominant-baseline', 'central');
    const deg = (place.angle * 180) / Math.PI;
    const top = -((lines.length - 1) * place.lineHeight) / 2;
    for (const c of place.centers) {
        const t = document.createElementNS(SVG, 'text');
        t.setAttribute('transform', `translate(${c.x.toFixed(1)} ${c.y.toFixed(1)}) rotate(${deg})`);
        lines.forEach((line, i) => {
            const span = document.createElementNS(SVG, 'tspan');
            span.setAttribute('x', '0');
            span.setAttribute('y', (top + i * place.lineHeight).toFixed(1));
            span.setAttribute('unicode-bidi', 'plaintext');
            span.textContent = line;
            t.appendChild(span);
        });
        g.appendChild(t);
    }
    svg.appendChild(g);
}

/**
 * Lays the watermark over an element. The element is made a positioning
 * context if it is not one. If the overlay is removed or hidden from the DOM
 * (by a script or the developer tools), it is put back: a deterrent, not a
 * protection.
 */
export function mountOverlay(host: HTMLElement, lines: string[], policy: WatermarkPolicy, opts: OverlayOptions): Overlay {
    const doc = host.ownerDocument;
    ensureStyle(doc);
    if (getComputedStyle(host).position === 'static') {
        host.style.position = 'relative';
    }
    const layer = doc.createElement('div');
    layer.className = CLASS;
    layer.setAttribute('aria-hidden', 'true');
    layer.dataset.screen = opts.screen ? '1' : '0';
    layer.dataset.print = opts.print ? '1' : '0';
    const svg = doc.createElementNS(SVG, 'svg') as SVGSVGElement;
    svg.setAttribute('preserveAspectRatio', 'xMidYMid slice');
    layer.appendChild(svg);
    host.appendChild(layer);
    const styleText = layer.getAttribute('style') ?? '';

    let w = 0;
    let h = 0;
    const refresh = () => {
        // Printing uses the page size; draw for the larger of the two.
        const nw = Math.max(host.clientWidth, 1);
        const nh = Math.max(host.clientHeight, 1);
        if (nw !== w || nh !== h) {
            w = nw;
            h = nh;
            render(svg, w, h, lines, policy);
        }
    };
    refresh();
    const resize = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(refresh) : null;
    resize?.observe(host);
    let destroyed = false;
    const guard = new MutationObserver(() => {
        if (destroyed) {
            return;
        }
        if (layer.parentNode !== host) {
            host.appendChild(layer);
        }
        if ((layer.getAttribute('style') ?? '') !== styleText) {
            layer.setAttribute('style', styleText);
        }
        if (layer.className !== CLASS) {
            layer.className = CLASS;
        }
        if (svg.parentNode !== layer) {
            layer.appendChild(svg);
            w = 0;
            refresh();
        }
    });
    guard.observe(host, { childList: true });
    guard.observe(layer, { attributes: true, childList: true });
    return {
        refresh,
        destroy() {
            destroyed = true;
            guard.disconnect();
            resize?.disconnect();
            layer.remove();
        },
    };
}

/**
 * The owner sample (docs/watermark.md, "Owner sample"): the overlay others would see, on screen
 * only, with a visible label saying it is a sample. The label is the client's own, translated text.
 */
export function mountSample(host: HTMLElement, lines: string[], policy: WatermarkPolicy, label: string): Overlay {
    const layer = mountOverlay(host, lines, policy, { screen: true, print: false });
    const note = host.ownerDocument.createElement('div');
    note.className = 'vd-watermark-sample-note';
    note.dataset.testid = 'watermark-owner-sample';
    note.textContent = label;
    Object.assign(note.style, {
        position: 'absolute',
        insetBlockStart: '0.75rem',
        insetInlineStart: '50%',
        transform: 'translateX(-50%)',
        zIndex: '2147483001',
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
    return {
        refresh: layer.refresh,
        destroy() {
            layer.destroy();
            note.remove();
        },
    };
}
