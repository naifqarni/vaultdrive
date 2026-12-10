// The PDF stamper against PDFs written both ways: a classic cross-reference
// table, and a cross-reference stream with the pages in an object stream.
import assert from 'node:assert/strict';
import { writeFileSync } from 'node:fs';
import { test } from 'node:test';

import { normalizePolicy } from '../src/core.ts';
import { deflate, stampPdf } from '../src/pdf.ts';

const enc = new TextEncoder();
const latin1 = (b: Uint8Array) => Array.from(b, (c) => String.fromCharCode(c)).join('');
const policy = normalizePolicy({ Enabled: true, Template: 'x', Opacity: 0.5 });

// A raster with one opaque pixel in the middle, so the mask is not empty.
const raster = (w: number, h: number) => {
    const out = new Uint8ClampedArray(w * h * 4);
    out[(Math.floor(h / 2) * w + Math.floor(w / 2)) * 4 + 3] = 255;
    return out;
};

function concat(parts: Uint8Array[]): Uint8Array {
    const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
    let at = 0;
    for (const p of parts) {
        out.set(p, at);
        at += p.length;
    }
    return out;
}

/** A two-page PDF with a classic xref table; page 2 inherits a rotated MediaBox. */
function classicPdf(): Uint8Array {
    const content = 'BT /F1 24 Tf 72 700 Td (Hello) Tj ET';
    const objs = [
        '<< /Type /Catalog /Pages 2 0 R >>',
        '<< /Type /Pages /Kids [3 0 R 6 0 R] /Count 2 /MediaBox [0 0 612 792] /Resources << /Font << /F1 5 0 R >> >> >>',
        '<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>',
        `<< /Length ${content.length} >>\nstream\n${content}\nendstream`,
        '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>',
        '<< /Type /Page /Parent 2 0 R /Rotate 90 /Contents [4 0 R] /Resources << /XObject << /VDWm 7 0 R >> >> >>',
        '<< /Length 0 >>\nstream\n\nendstream',
    ];
    let s = '%PDF-1.4\n%\xe2\xe3\xcf\xd3\n';
    const offs: number[] = [];
    objs.forEach((o, i) => {
        offs.push(s.length);
        s += `${i + 1} 0 obj\n${o}\nendobj\n`;
    });
    const xref = s.length;
    s += `xref\n0 ${objs.length + 1}\n0000000000 65535 f \n` + offs.map((o) => `${String(o).padStart(10, '0')} 00000 n \n`).join('');
    s += `trailer\n<< /Size ${objs.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`;
    return Uint8Array.from(s, (c) => c.charCodeAt(0));
}

/** A PDF 1.5 file: xref stream with a PNG predictor, pages inside an object stream. */
async function modernPdf(): Promise<Uint8Array> {
    const content = enc.encode('0 0 1 rg 100 100 200 200 re f');
    const inner = ['<< /Type /Pages /Kids [3 0 R] /Count 1 >>', '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 400] /Contents 4 0 R >>'];
    let body = '';
    const heads: string[] = [];
    inner.forEach((o, i) => {
        heads.push(`${i + 2} ${body.length}`);
        body += o + '\n';
    });
    const head = heads.join(' ') + '\n';
    const stmData = await deflate(enc.encode(head + body));
    const parts: Uint8Array[] = [];
    let len = 0;
    const offs = new Map<number, number>();
    const push = (u: Uint8Array) => {
        parts.push(u);
        len += u.length;
    };
    push(enc.encode('%PDF-1.5\n'));
    offs.set(1, len);
    push(enc.encode('1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n'));
    offs.set(4, len);
    push(enc.encode(`4 0 obj\n<< /Length ${content.length} >>\nstream\n`));
    push(content);
    push(enc.encode('\nendstream\nendobj\n'));
    offs.set(5, len);
    push(enc.encode(`5 0 obj\n<< /Type /ObjStm /N 2 /First ${head.length} /Filter /FlateDecode /Length ${stmData.length} >>\nstream\n`));
    push(stmData);
    push(enc.encode('\nendstream\nendobj\n'));
    // xref stream, object 6: W [1 2 1], PNG Up predictor, 5 columns.
    const xrefAt = len;
    const rows: number[][] = [
        [0, 0, 0, 0],
        [1, offs.get(1)! >> 8, offs.get(1)! & 255, 0],
        [2, 0, 5, 0],
        [2, 0, 5, 1],
        [1, offs.get(4)! >> 8, offs.get(4)! & 255, 0],
        [1, offs.get(5)! >> 8, offs.get(5)! & 255, 0],
        [1, xrefAt >> 8, xrefAt & 255, 0],
    ];
    const raw: number[] = [];
    let prev = [0, 0, 0, 0];
    for (const r of rows) {
        raw.push(2, ...r.map((v, i) => (v - prev[i] + 256) & 255));
        prev = r;
    }
    const xdata = await deflate(Uint8Array.from(raw));
    push(enc.encode(`6 0 obj\n<< /Type /XRef /Size 7 /W [1 2 1] /Root 1 0 R /Filter /FlateDecode /DecodeParms << /Columns 4 /Predictor 12 >> /Length ${xdata.length} >>\nstream\n`));
    push(xdata);
    push(enc.encode(`\nendstream\nendobj\nstartxref\n${xrefAt}\n%%EOF\n`));
    return concat(parts);
}

const sizes: string[] = [];
const rasterize = (w: number, h: number) => {
    sizes.push(`${w}x${h}`);
    return raster(w, h);
};

test('classic xref table', async () => {
    sizes.length = 0;
    const input = classicPdf();
    const out = await stampPdf(input, { policy, rasterize });
    assert.ok(out);
    if (process.env.WM_PDF_OUT) {
        writeFileSync(process.env.WM_PDF_OUT + '/classic.pdf', out);
    }
    assert.deepEqual(out.subarray(0, input.length), input, 'an incremental update keeps the original bytes');
    const tail = latin1(out.subarray(input.length));
    // Two page sizes: upright, and the rotated page drawn sideways.
    assert.deepEqual(sizes, ['918x1188', '1188x918']);
    assert.match(tail, /\n3 0 obj\n<<[^]*\/Contents \[\d+ 0 R 4 0 R \d+ 0 R\]/);
    assert.match(tail, /\/MediaBox \[0 0 612 792\]/, 'the inherited MediaBox is written on the page');
    assert.match(tail, /\/Font <<\/F1 5 0 R>>/, 'inherited resources are kept');
    // Page 2 has a VDWm of its own already: the stamp takes another name.
    assert.match(tail, /\/VDWm1 \d+ 0 R/);
    assert.match(tail, /cm \/VDWm1 Do Q/);
    assert.match(tail, /q 0 792 -612 0 612 0 cm/, 'rotated page');
    assert.match(tail, /\/SMask \d+ 0 R/);
    assert.match(tail, /trailer\n<<\/Size \d+\/Root 1 0 R\/Prev \d+>>\nstartxref\n\d+\n%%EOF\n$/);
    // The result can be stamped again: its xref chain reads.
    assert.ok(await stampPdf(out, { policy, rasterize }));
});

test('xref stream and object stream', async () => {
    sizes.length = 0;
    const input = await modernPdf();
    const out = await stampPdf(input, { policy, rasterize });
    assert.ok(out);
    if (process.env.WM_PDF_OUT) {
        writeFileSync(process.env.WM_PDF_OUT + '/modern.pdf', out);
    }
    const tail = latin1(out.subarray(input.length));
    assert.deepEqual(sizes, ['450x600']);
    assert.match(tail, /\n3 0 obj\n<</);
    assert.match(tail, /\/Type\/XRef\/Size \d+\/W\[1 4 2\]\/Index\[[\d ]+\]\/Root 1 0 R\/Prev \d+/);
    assert.ok(await stampPdf(out, { policy, rasterize }));
});

test('what it cannot stamp', async () => {
    assert.equal(await stampPdf(enc.encode('not a pdf at all'), { policy, rasterize }), null);
    const encrypted = latin1(classicPdf()).replace('/Root 1 0 R >>', '/Root 1 0 R /Encrypt 3 0 R >>');
    assert.equal(await stampPdf(Uint8Array.from(encrypted, (c) => c.charCodeAt(0)), { policy, rasterize }), null);
    const truncated = classicPdf().subarray(0, 200);
    assert.equal(await stampPdf(truncated, { policy, rasterize }), null);
});
