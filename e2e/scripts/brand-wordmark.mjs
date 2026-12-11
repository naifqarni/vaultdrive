#!/usr/bin/env node
// Regenerates brand-wordmark.json, the outlined wordmark brand.mjs draws in the logos, so the
// logo looks the same whatever fonts the browser has. Not part of the build:
//
//   cd "$(mktemp -d)" && npm i opentype.js @fontsource/manrope && node <repo>/e2e/scripts/brand-wordmark.mjs [name]
import { createRequire } from 'node:module';
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const require = createRequire(join(process.cwd(), 'noop.js'));
const opentype = require('opentype.js');
const name = process.argv[2] || 'vaultdrive';
const font = (weight) => {
    const buf = readFileSync(require.resolve(`@fontsource/manrope/files/manrope-latin-${weight}-normal.woff`));
    return opentype.parse(buf.buffer.slice(buf.byteOffset, buf.byteOffset + buf.byteLength));
};
// 17 units tall on the logo's 36-unit grid, baseline at 24, tracking -0.03 em.
const outline = (f, text) => {
    const size = 17;
    const tracking = -0.03 * size;
    let x = 0;
    let d = '';
    for (const ch of text) {
        const glyph = f.charToGlyph(ch);
        d += glyph.getPath(x, 24, size).toPathData(2);
        x += (glyph.advanceWidth / f.unitsPerEm) * size + tracking;
    }
    return { width: +(x - tracking).toFixed(2), d };
};
const bold = font(800);
const medium = font(500);
const out = {
    _comment: JSON.parse(readFileSync(new URL('./brand-wordmark.json', import.meta.url), 'utf8'))._comment,
    brand: name,
    name: outline(bold, name),
    suffixes: Object.fromEntries([' Docs', ' Sheets', ' Calendar', ' Account'].map((s) => [s, outline(medium, s)])),
};
writeFileSync(new URL('./brand-wordmark.json', import.meta.url), JSON.stringify(out, null, 1) + '\n');
console.log(`brand-wordmark.json: ${name}, ${out.name.width} units wide`);
