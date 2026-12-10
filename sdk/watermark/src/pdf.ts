// Stamping PDFs without a PDF library. The watermark is rendered once per
// page size as a transparent image and drawn over every page in an
// incremental update: the original bytes stay as they are, and new versions
// of the page objects are appended with one more content stream each. Text in
// any script works, since the browser renders it into the image.
//
// stampPdf returns null for what it cannot stamp (encrypted or damaged files,
// compression other than Flate in the cross-reference data); the caller then
// falls back to the overlay and records the download as not watermarked.

import type { WatermarkPolicy } from './core.ts';
import { stampScale } from './draw.ts';

/** Renders the watermark as straight RGBA of widthPx × heightPx. */
export type Rasterizer = (widthPx: number, heightPx: number, scale: number) => Uint8ClampedArray | Promise<Uint8ClampedArray>;

export interface StampPdfOptions {
    policy: WatermarkPolicy;
    rasterize: Rasterizer;
    /** Image pixels per PDF point, 1.5 by default. */
    pxPerPt?: number;
}

// ---- Objects ----

interface PdfName {
    k: 'name';
    v: string; // as written after the slash
}
interface PdfRef {
    k: 'ref';
    n: number;
    g: number;
}
interface PdfStr {
    k: 'str';
    raw: string; // as written, with its delimiters
}
interface PdfDict {
    k: 'dict';
    m: Map<string, PdfObj>;
    streamAt?: number; // offset of the stream data
}
type PdfObj = number | boolean | null | PdfName | PdfRef | PdfStr | PdfDict | PdfObj[];

const isDict = (o: unknown): o is PdfDict => !!o && typeof o === 'object' && (o as PdfDict).k === 'dict';
const isRef = (o: unknown): o is PdfRef => !!o && typeof o === 'object' && (o as PdfRef).k === 'ref';
const isName = (o: unknown, v?: string): o is PdfName => !!o && typeof o === 'object' && (o as PdfName).k === 'name' && (v === undefined || (o as PdfName).v === v);
const name = (v: string): PdfName => ({ k: 'name', v });
const ref = (n: number, g = 0): PdfRef => ({ k: 'ref', n, g });

class Unsupported extends Error {}

const WS = new Set([0, 9, 10, 12, 13, 32]);
const DELIM = new Set('()<>[]{}/%'.split('').map((c) => c.charCodeAt(0)));

class Parser {
    b: Uint8Array;
    s: string;
    i = 0;
    constructor(b: Uint8Array, s: string) {
        this.b = b;
        this.s = s;
    }

    ws(): void {
        const b = this.b;
        for (;;) {
            while (this.i < b.length && WS.has(b[this.i])) {
                this.i++;
            }
            if (b[this.i] === 37) {
                // % comment
                while (this.i < b.length && b[this.i] !== 10 && b[this.i] !== 13) {
                    this.i++;
                }
                continue;
            }
            return;
        }
    }

    word(): string {
        const start = this.i;
        while (this.i < this.b.length && !WS.has(this.b[this.i]) && !DELIM.has(this.b[this.i])) {
            this.i++;
        }
        return this.s.slice(start, this.i);
    }

    value(): PdfObj {
        this.ws();
        const s = this.s;
        const c = s[this.i];
        if (c === '<' && s[this.i + 1] === '<') {
            this.i += 2;
            const m = new Map<string, PdfObj>();
            for (;;) {
                this.ws();
                if (s[this.i] === '>' && s[this.i + 1] === '>') {
                    this.i += 2;
                    return { k: 'dict', m };
                }
                if (s[this.i] !== '/') {
                    throw new Unsupported('bad dictionary');
                }
                this.i++;
                const key = this.word();
                m.set(key, this.value());
            }
        }
        if (c === '<') {
            const end = s.indexOf('>', this.i);
            if (end < 0) {
                throw new Unsupported('bad hex string');
            }
            const raw = s.slice(this.i, end + 1);
            this.i = end + 1;
            return { k: 'str', raw };
        }
        if (c === '[') {
            this.i++;
            const out: PdfObj[] = [];
            for (;;) {
                this.ws();
                if (s[this.i] === ']') {
                    this.i++;
                    return out;
                }
                if (this.i >= s.length) {
                    throw new Unsupported('bad array');
                }
                out.push(this.value());
            }
        }
        if (c === '(') {
            const start = this.i;
            let depth = 0;
            for (; this.i < s.length; this.i++) {
                const ch = s[this.i];
                if (ch === '\\') {
                    this.i++;
                } else if (ch === '(') {
                    depth++;
                } else if (ch === ')' && --depth === 0) {
                    this.i++;
                    return { k: 'str', raw: s.slice(start, this.i) };
                }
            }
            throw new Unsupported('bad string');
        }
        if (c === '/') {
            this.i++;
            return name(this.word());
        }
        const w = this.word();
        if (w === '') {
            throw new Unsupported(`unexpected ${JSON.stringify(c)} at ${this.i}`);
        }
        if (w === 'true' || w === 'false') {
            return w === 'true';
        }
        if (w === 'null') {
            return null;
        }
        const n = Number(w);
        if (!Number.isFinite(n)) {
            throw new Unsupported(`bad token ${w}`);
        }
        if (/^\d+$/.test(w)) {
            // Maybe "n g R".
            const save = this.i;
            this.ws();
            const g = this.word();
            if (/^\d+$/.test(g)) {
                this.ws();
                if (s[this.i] === 'R' && (this.i + 1 >= s.length || WS.has(this.b[this.i + 1]) || DELIM.has(this.b[this.i + 1]))) {
                    this.i++;
                    return ref(n, Number(g));
                }
            }
            this.i = save;
        }
        return n;
    }

    /** Reads "n g obj value [stream]" at the current position. */
    indirect(): { n: number; g: number; v: PdfObj } {
        this.ws();
        const n = Number(this.word());
        this.ws();
        const g = Number(this.word());
        this.ws();
        if (this.word() !== 'obj' || !Number.isInteger(n) || !Number.isInteger(g)) {
            throw new Unsupported('bad object header');
        }
        const v = this.value();
        if (isDict(v)) {
            this.ws();
            if (this.s.startsWith('stream', this.i)) {
                let at = this.i + 6;
                if (this.s[at] === '\r') {
                    at++;
                }
                if (this.s[at] === '\n') {
                    at++;
                }
                v.streamAt = at;
            }
        }
        return { n, g, v };
    }
}

// ---- Serialising ----

function fmt(n: number): string {
    if (Number.isInteger(n)) {
        return String(n);
    }
    return n.toFixed(4).replace(/\.?0+$/, '');
}

function ser(o: PdfObj): string {
    if (o === null) {
        return 'null';
    }
    if (typeof o === 'number') {
        return fmt(o);
    }
    if (typeof o === 'boolean') {
        return String(o);
    }
    if (Array.isArray(o)) {
        return '[' + o.map(ser).join(' ') + ']';
    }
    switch (o.k) {
        case 'name':
            return '/' + o.v;
        case 'ref':
            return `${o.n} ${o.g} R`;
        case 'str':
            return o.raw;
        case 'dict':
            return '<<' + [...o.m].map(([k, v]) => `/${k} ${ser(v)}`).join(' ') + '>>';
    }
}

// ---- Streams ----

async function pump(data: Uint8Array, stream: CompressionStream | DecompressionStream): Promise<Uint8Array> {
    const out = new Response(new Blob([data as BlobPart]).stream().pipeThrough(stream));
    return new Uint8Array(await out.arrayBuffer());
}

export const deflate = (data: Uint8Array) => pump(data, new CompressionStream('deflate'));
const inflate = (data: Uint8Array) => pump(data, new DecompressionStream('deflate'));

/** Undoes the PNG predictors (10 to 15) of Flate-compressed data. */
function unpredict(data: Uint8Array, columns: number, colors = 1, bpc = 8): Uint8Array {
    const bpp = Math.max(1, Math.ceil((colors * bpc) / 8));
    const row = Math.ceil((columns * colors * bpc) / 8);
    const rows = Math.floor(data.length / (row + 1));
    const out = new Uint8Array(rows * row);
    for (let r = 0; r < rows; r++) {
        const type = data[r * (row + 1)];
        const src = r * (row + 1) + 1;
        const dst = r * row;
        for (let x = 0; x < row; x++) {
            const raw = data[src + x];
            const left = x >= bpp ? out[dst + x - bpp] : 0;
            const up = r > 0 ? out[dst - row + x] : 0;
            const ul = r > 0 && x >= bpp ? out[dst - row + x - bpp] : 0;
            let v: number;
            switch (type) {
                case 0:
                    v = raw;
                    break;
                case 1:
                    v = raw + left;
                    break;
                case 2:
                    v = raw + up;
                    break;
                case 3:
                    v = raw + ((left + up) >> 1);
                    break;
                case 4: {
                    const p = left + up - ul;
                    const pa = Math.abs(p - left);
                    const pb = Math.abs(p - up);
                    const pc = Math.abs(p - ul);
                    v = raw + (pa <= pb && pa <= pc ? left : pb <= pc ? up : ul);
                    break;
                }
                default:
                    throw new Unsupported('bad predictor');
            }
            out[dst + x] = v & 255;
        }
    }
    return out;
}

// ---- The document ----

type XrefEntry = { t: 1; off: number; g: number } | { t: 2; stm: number; idx: number };

class Doc {
    b: Uint8Array;
    s: string;
    xref = new Map<number, XrefEntry>();
    trailer: PdfDict = { k: 'dict', m: new Map() };
    lastXref = 0;
    usesXrefStream = false;
    cache = new Map<number, PdfObj>();
    objStms = new Map<number, Promise<Map<number, PdfObj>>>();

    constructor(b: Uint8Array) {
        this.b = b;
        let s = '';
        for (let i = 0; i < b.length; i += 0x8000) {
            s += String.fromCharCode.apply(null, b.subarray(i, i + 0x8000) as unknown as number[]);
        }
        this.s = s;
    }

    parserAt(i: number): Parser {
        const p = new Parser(this.b, this.s);
        p.i = i;
        return p;
    }

    async load(): Promise<void> {
        const at = this.s.lastIndexOf('startxref');
        if (at < 0) {
            throw new Unsupported('no startxref');
        }
        const p = this.parserAt(at + 9);
        const off = p.value();
        if (typeof off !== 'number') {
            throw new Unsupported('bad startxref');
        }
        this.lastXref = off;
        const seen = new Set<number>();
        let next: number | null = off;
        let first = true;
        while (next !== null && !seen.has(next)) {
            seen.add(next);
            const trailer = await this.readXref(next, first);
            if (first) {
                this.trailer = trailer;
                first = false;
            }
            const xs = trailer.m.get('XRefStm');
            if (typeof xs === 'number' && !seen.has(xs)) {
                seen.add(xs);
                await this.readXref(xs, false);
            }
            const prev = trailer.m.get('Prev');
            next = typeof prev === 'number' ? prev : null;
        }
    }

    set(n: number, e: XrefEntry): void {
        if (!this.xref.has(n)) {
            this.xref.set(n, e);
        }
    }

    async readXref(off: number, newest: boolean): Promise<PdfDict> {
        const p = this.parserAt(off);
        p.ws();
        if (this.s.startsWith('xref', p.i)) {
            p.i += 4;
            for (;;) {
                p.ws();
                if (this.s.startsWith('trailer', p.i)) {
                    p.i += 7;
                    const t = p.value();
                    if (!isDict(t)) {
                        throw new Unsupported('bad trailer');
                    }
                    return t;
                }
                const start = Number(p.word());
                p.ws();
                const count = Number(p.word());
                if (!Number.isInteger(start) || !Number.isInteger(count)) {
                    throw new Unsupported('bad xref table');
                }
                for (let k = 0; k < count; k++) {
                    p.ws();
                    const o = Number(p.word());
                    p.ws();
                    const g = Number(p.word());
                    p.ws();
                    const t = p.word();
                    if (t === 'n') {
                        this.set(start + k, { t: 1, off: o, g });
                    } else if (t === 'f') {
                        this.set(start + k, { t: 1, off: -1, g });
                    } else {
                        throw new Unsupported('bad xref entry');
                    }
                }
            }
        }
        // A cross-reference stream.
        if (newest) {
            this.usesXrefStream = true;
        }
        const { v } = p.indirect();
        if (!isDict(v) || !isName(v.m.get('Type'), 'XRef')) {
            throw new Unsupported('bad xref stream');
        }
        const data = await this.streamData(v);
        const w = (v.m.get('W') as number[]) ?? [];
        const size = v.m.get('Size') as number;
        const index = (v.m.get('Index') as number[]) ?? [0, size];
        const width = w[0] + w[1] + w[2];
        let pos = 0;
        const field = (len: number, dflt: number) => {
            if (len === 0) {
                return dflt;
            }
            let n = 0;
            for (let k = 0; k < len; k++) {
                n = n * 256 + data[pos++];
            }
            return n;
        };
        for (let s = 0; s + 1 < index.length; s += 2) {
            for (let k = 0; k < index[s + 1]; k++) {
                if (pos + width > data.length) {
                    throw new Unsupported('short xref stream');
                }
                const type = field(w[0], 1);
                const f2 = field(w[1], 0);
                const f3 = field(w[2], 0);
                const num = index[s] + k;
                if (type === 1) {
                    this.set(num, { t: 1, off: f2, g: f3 });
                } else if (type === 2) {
                    this.set(num, { t: 2, stm: f2, idx: f3 });
                } else {
                    this.set(num, { t: 1, off: -1, g: f3 });
                }
            }
        }
        return v;
    }

    async streamData(d: PdfDict): Promise<Uint8Array> {
        if (d.streamAt === undefined) {
            throw new Unsupported('not a stream');
        }
        const len = await this.resolve(d.m.get('Length') ?? null);
        if (typeof len !== 'number') {
            throw new Unsupported('stream without length');
        }
        let data = this.b.subarray(d.streamAt, d.streamAt + len);
        const filter = await this.resolve(d.m.get('Filter') ?? null);
        const filters = filter === null ? [] : Array.isArray(filter) ? filter : [filter];
        if (filters.length > 1 || (filters.length === 1 && !isName(filters[0], 'FlateDecode'))) {
            throw new Unsupported('unsupported filter');
        }
        if (filters.length === 1) {
            data = await inflate(data);
            let parms = await this.resolve(d.m.get('DecodeParms') ?? null);
            if (Array.isArray(parms)) {
                parms = parms[0] ?? null;
            }
            if (isDict(parms)) {
                const pred = (parms.m.get('Predictor') as number) ?? 1;
                if (pred >= 10) {
                    data = unpredict(data, (parms.m.get('Columns') as number) ?? 1, (parms.m.get('Colors') as number) ?? 1,
                        (parms.m.get('BitsPerComponent') as number) ?? 8);
                } else if (pred !== 1) {
                    throw new Unsupported('TIFF predictor');
                }
            }
        }
        return data;
    }

    async resolve(o: PdfObj): Promise<PdfObj> {
        for (let depth = 0; isRef(o) && depth < 32; depth++) {
            o = await this.get(o.n);
        }
        return o;
    }

    async get(n: number): Promise<PdfObj> {
        if (this.cache.has(n)) {
            return this.cache.get(n)!;
        }
        const e = this.xref.get(n);
        let v: PdfObj = null;
        if (e && e.t === 1 && e.off >= 0) {
            v = this.parserAt(e.off).indirect().v;
        } else if (e && e.t === 2) {
            v = (await this.objStm(e.stm)).get(n) ?? null;
        }
        this.cache.set(n, v);
        return v;
    }

    objStm(n: number): Promise<Map<number, PdfObj>> {
        let p = this.objStms.get(n);
        if (!p) {
            p = (async () => {
                const d = await this.get(n);
                if (!isDict(d)) {
                    throw new Unsupported('bad object stream');
                }
                const data = await this.streamData(d);
                let s = '';
                for (let i = 0; i < data.length; i += 0x8000) {
                    s += String.fromCharCode.apply(null, data.subarray(i, i + 0x8000) as unknown as number[]);
                }
                const count = d.m.get('N') as number;
                const first = d.m.get('First') as number;
                const ps = new Parser(data, s);
                const heads: Array<[number, number]> = [];
                for (let k = 0; k < count; k++) {
                    const num = ps.value() as number;
                    const off = ps.value() as number;
                    heads.push([num, off]);
                }
                const out = new Map<number, PdfObj>();
                for (const [num, off] of heads) {
                    ps.i = first + off;
                    out.set(num, ps.value());
                }
                return out;
            })();
            this.objStms.set(n, p);
        }
        return p;
    }
}

interface PageInfo {
    ref: PdfRef;
    dict: PdfDict;
    resources: PdfObj;
    box: number[];
    rotate: number;
}

async function collectPages(doc: Doc): Promise<PageInfo[]> {
    const root = await doc.resolve(doc.trailer.m.get('Root') ?? null);
    if (!isDict(root)) {
        throw new Unsupported('no catalog');
    }
    const out: PageInfo[] = [];
    const seen = new Set<number>();
    const walk = async (node: PdfObj, inh: { res: PdfObj; media: PdfObj; crop: PdfObj; rotate: PdfObj }): Promise<void> => {
        if (!isRef(node) || seen.has(node.n) || seen.size > 100000) {
            return;
        }
        seen.add(node.n);
        const d = await doc.resolve(node);
        if (!isDict(d)) {
            return;
        }
        const next = {
            res: d.m.get('Resources') ?? inh.res,
            media: d.m.get('MediaBox') ?? inh.media,
            crop: d.m.get('CropBox') ?? inh.crop,
            rotate: d.m.get('Rotate') ?? inh.rotate,
        };
        const kids = await doc.resolve(d.m.get('Kids') ?? null);
        if (isName(d.m.get('Type'), 'Pages') || (Array.isArray(kids) && !isName(d.m.get('Type'), 'Page'))) {
            for (const k of Array.isArray(kids) ? kids : []) {
                await walk(k, next);
            }
            return;
        }
        const boxObj = (await doc.resolve(next.crop)) ?? (await doc.resolve(next.media));
        const box = Array.isArray(boxObj) ? await Promise.all(boxObj.map((x) => doc.resolve(x))) : [0, 0, 612, 792];
        const nums = box.map((x) => (typeof x === 'number' ? x : 0));
        const rot = await doc.resolve(next.rotate);
        out.push({
            ref: node,
            dict: d,
            resources: next.res,
            box: [Math.min(nums[0], nums[2]), Math.min(nums[1], nums[3]), Math.max(nums[0], nums[2]), Math.max(nums[1], nums[3])],
            rotate: ((((typeof rot === 'number' ? rot : 0) % 360) + 360) % 360),
        });
        // Fill in inherited boxes on the page itself, since the new page
        // object is written whole.
        if (!d.m.has('MediaBox') && next.media) {
            d.m.set('MediaBox', (await doc.resolve(next.media)) as PdfObj);
        }
        if (!d.m.has('Rotate') && typeof rot === 'number') {
            d.m.set('Rotate', rot);
        }
    };
    await walk(root.m.get('Pages') ?? null, { res: null, media: null, crop: null, rotate: null });
    return out;
}

const enc = new TextEncoder();

/**
 * Stamps a PDF. Returns the new file, or null when it cannot be stamped.
 */
export async function stampPdf(input: Uint8Array, opts: StampPdfOptions): Promise<Uint8Array | null> {
    try {
        return await stamp(input, opts);
    } catch (e) {
        if (e instanceof Unsupported) {
            return null;
        }
        throw e;
    }
}

async function stamp(input: Uint8Array, { policy, rasterize, pxPerPt = 1.5 }: StampPdfOptions): Promise<Uint8Array | null> {
    if (!(input.length > 8 && String.fromCharCode(...input.subarray(0, 5)) === '%PDF-')) {
        throw new Unsupported('not a PDF');
    }
    const doc = new Doc(input);
    await doc.load();
    if (doc.trailer.m.has('Encrypt')) {
        throw new Unsupported('encrypted');
    }
    const pages = await collectPages(doc);
    if (pages.length === 0) {
        throw new Unsupported('no pages');
    }
    let nextNum = Math.max((doc.trailer.m.get('Size') as number) ?? 0, ...[...doc.xref.keys()].map((n) => n + 1));
    const objects: Array<{ n: number; g: number; head: string; data?: Uint8Array }> = [];
    const add = (head: string, data?: Uint8Array, n = nextNum++, g = 0) => {
        objects.push({ n, g, head, data });
        return ref(n, g);
    };

    const [r, gr, bl] = [1, 3, 5].map((i) => parseInt(policy.Color.slice(i, i + 2), 16));
    const images = new Map<string, PdfRef>();
    const imageFor = async (vw: number, vh: number): Promise<PdfRef> => {
        const pxw = Math.max(1, Math.min(3000, Math.round(vw * pxPerPt)));
        const pxh = Math.max(1, Math.min(3000, Math.round(vh * pxPerPt)));
        const key = `${pxw}x${pxh}`;
        const have = images.get(key);
        if (have) {
            return have;
        }
        // The policy's sizes are CSS pixels on an 800-pixel view; a point is
        // close to a CSS pixel, so PDFs use the same rule as images.
        const rgba = await rasterize(pxw, pxh, (pxw / vw) * stampScale(vw, vh));
        const alpha = new Uint8Array(pxw * pxh);
        const color = new Uint8Array(pxw * pxh * 3);
        for (let i = 0, j = 0; i < alpha.length; i++, j += 3) {
            alpha[i] = Math.round(rgba[i * 4 + 3] * policy.Opacity);
            color[j] = r;
            color[j + 1] = gr;
            color[j + 2] = bl;
        }
        const a = await deflate(alpha);
        const smask = add(`<</Type/XObject/Subtype/Image/Width ${pxw}/Height ${pxh}/ColorSpace/DeviceGray/BitsPerComponent 8/Filter/FlateDecode/Length ${a.length}>>`, a);
        const c = await deflate(color);
        const img = add(
            `<</Type/XObject/Subtype/Image/Width ${pxw}/Height ${pxh}/ColorSpace/DeviceRGB/BitsPerComponent 8/Filter/FlateDecode/SMask ${ser(smask)}/Length ${c.length}>>`,
            c
        );
        images.set(key, img);
        return img;
    };

    const open = enc.encode('q\n');
    const openRef = add(`<</Length ${open.length}>>`, open);
    for (const page of pages) {
        const [x0, y0, x1, y1] = page.box;
        const w = x1 - x0;
        const h = y1 - y0;
        if (w <= 0 || h <= 0) {
            continue;
        }
        const sideways = page.rotate === 90 || page.rotate === 270;
        const img = await imageFor(sideways ? h : w, sideways ? w : h);
        // The image is drawn upright as the page is displayed.
        const cm =
            page.rotate === 90 ? [0, h, -w, 0, x0 + w, y0]
            : page.rotate === 180 ? [-w, 0, 0, -h, x0 + w, y0 + h]
            : page.rotate === 270 ? [0, -h, w, 0, x0, y0 + h]
            : [w, 0, 0, h, x0, y0];
        // A resource name not taken by the page.
        const res = await doc.resolve(page.resources);
        const resources: PdfDict = { k: 'dict', m: new Map(isDict(res) ? res.m : []) };
        const xo = await doc.resolve(resources.m.get('XObject') ?? null);
        const xobjects: PdfDict = { k: 'dict', m: new Map(isDict(xo) ? xo.m : []) };
        let tag = 'VDWm';
        for (let k = 1; xobjects.m.has(tag); k++) {
            tag = `VDWm${k}`;
        }
        xobjects.m.set(tag, img);
        resources.m.set('XObject', xobjects);
        const body = enc.encode(`Q\nq ${cm.map(fmt).join(' ')} cm /${tag} Do Q\n`);
        const mine = add(`<</Length ${body.length}>>`, body);
        const old = await doc.resolve(page.dict.m.get('Contents') ?? null);
        const contents: PdfObj[] = [openRef];
        if (Array.isArray(old)) {
            contents.push(...old);
        } else if (isRef(page.dict.m.get('Contents'))) {
            contents.push(page.dict.m.get('Contents')!);
        }
        contents.push(mine);
        const nd: PdfDict = { k: 'dict', m: new Map(page.dict.m) };
        nd.m.set('Resources', resources);
        nd.m.set('Contents', contents);
        add(ser(nd), undefined, page.ref.n, page.ref.g);
    }

    // Write the update.
    const chunks: Uint8Array[] = [input];
    let offset = input.length;
    const push = (u: Uint8Array) => {
        chunks.push(u);
        offset += u.length;
    };
    const offsets = new Map<number, { off: number; g: number }>();
    push(enc.encode('\n'));
    for (const o of objects) {
        offsets.set(o.n, { off: offset, g: o.g });
        push(enc.encode(`${o.n} ${o.g} obj\n${o.head}\n`));
        if (o.data) {
            push(enc.encode('stream\n'));
            push(o.data);
            push(enc.encode('\nendstream'));
        }
        push(enc.encode('\nendobj\n'));
    }
    const keep = ['Root', 'Info', 'ID'].filter((k) => doc.trailer.m.has(k)).map((k) => `/${k} ${ser(doc.trailer.m.get(k)!)}`).join('');
    const xrefAt = offset;
    if (doc.usesXrefStream) {
        const selfNum = nextNum++;
        offsets.set(selfNum, { off: xrefAt, g: 0 });
        const nums = [...offsets.keys()].sort((a, b) => a - b);
        const index: number[] = [];
        const data = new Uint8Array(nums.length * 7);
        nums.forEach((n, i) => {
            const e = offsets.get(n)!;
            if (index.length && index[index.length - 2] + index[index.length - 1] === n) {
                index[index.length - 1]++;
            } else {
                index.push(n, 1);
            }
            data[i * 7] = 1;
            new DataView(data.buffer).setUint32(i * 7 + 1, e.off);
            new DataView(data.buffer).setUint16(i * 7 + 5, e.g);
        });
        push(enc.encode(`${selfNum} 0 obj\n<</Type/XRef/Size ${nextNum}/W[1 4 2]/Index[${index.join(' ')}]${keep}/Prev ${doc.lastXref}/Length ${data.length}>>\nstream\n`));
        push(data);
        push(enc.encode(`\nendstream\nendobj\nstartxref\n${xrefAt}\n%%EOF\n`));
    } else {
        const nums = [...offsets.keys()].sort((a, b) => a - b);
        let table = 'xref\n0 1\n0000000000 65535 f \n';
        for (let i = 0; i < nums.length; ) {
            let j = i;
            while (j + 1 < nums.length && nums[j + 1] === nums[j] + 1) {
                j++;
            }
            table += `${nums[i]} ${j - i + 1}\n`;
            for (let k = i; k <= j; k++) {
                const e = offsets.get(nums[k])!;
                table += `${String(e.off).padStart(10, '0')} ${String(e.g).padStart(5, '0')} n \n`;
            }
            i = j + 1;
        }
        table += `trailer\n<</Size ${nextNum}${keep}/Prev ${doc.lastXref}>>\nstartxref\n${xrefAt}\n%%EOF\n`;
        push(enc.encode(table));
    }
    const out = new Uint8Array(offset);
    let at = 0;
    for (const c of chunks) {
        out.set(c, at);
        at += c.length;
    }
    return out;
}
