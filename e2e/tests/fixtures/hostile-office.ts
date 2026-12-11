/**
 * Office files that reach for a web server in every way the formats allow: external images,
 * linked templates, fields, formulas, hyperlinks, linked video. Used by office-isolation.spec.ts.
 */
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { crc32, inflateRawSync } from 'node:zlib';

const templates = join(dirname(fileURLToPath(import.meta.url)), '../../../web/office/templates');

// --- zip files ----------------------------------------------------------------------------------

export const unzip = (buf: Buffer): Map<string, Buffer> => {
    const files = new Map<string, Buffer>();
    let eocd = buf.length - 22;
    while (eocd >= 0 && buf.readUInt32LE(eocd) !== 0x06054b50) {
        eocd--;
    }
    const count = buf.readUInt16LE(eocd + 10);
    let p = buf.readUInt32LE(eocd + 16);
    for (let i = 0; i < count; i++) {
        const method = buf.readUInt16LE(p + 10);
        const size = buf.readUInt32LE(p + 20);
        const nameLen = buf.readUInt16LE(p + 28);
        const local = buf.readUInt32LE(p + 42);
        const name = buf.subarray(p + 46, p + 46 + nameLen).toString();
        const start = local + 30 + buf.readUInt16LE(local + 26) + buf.readUInt16LE(local + 28);
        const data = buf.subarray(start, start + size);
        files.set(name, method === 8 ? inflateRawSync(data) : Buffer.from(data));
        p += 46 + nameLen + buf.readUInt16LE(p + 30) + buf.readUInt16LE(p + 32);
    }
    return files;
};

/** A zip with every entry stored. */
export const zip = (files: Map<string, Buffer>): Buffer => {
    const parts: Buffer[] = [];
    const central: Buffer[] = [];
    let offset = 0;
    for (const [name, data] of files) {
        const n = Buffer.from(name);
        const crc = crc32(data);
        const h = Buffer.alloc(30);
        h.writeUInt32LE(0x04034b50, 0);
        h.writeUInt16LE(20, 4);
        h.writeUInt32LE(crc, 14);
        h.writeUInt32LE(data.length, 18);
        h.writeUInt32LE(data.length, 22);
        h.writeUInt16LE(n.length, 26);
        parts.push(h, n, data);
        const c = Buffer.alloc(46);
        c.writeUInt32LE(0x02014b50, 0);
        c.writeUInt16LE(20, 4);
        c.writeUInt16LE(20, 6);
        c.writeUInt32LE(crc, 16);
        c.writeUInt32LE(data.length, 20);
        c.writeUInt32LE(data.length, 24);
        c.writeUInt16LE(n.length, 28);
        c.writeUInt32LE(offset, 42);
        central.push(c, n);
        offset += h.length + n.length + data.length;
    }
    const size = central.reduce((s, b) => s + b.length, 0);
    const end = Buffer.alloc(22);
    end.writeUInt32LE(0x06054b50, 0);
    end.writeUInt16LE(files.size, 8);
    end.writeUInt16LE(files.size, 10);
    end.writeUInt32LE(size, 12);
    end.writeUInt32LE(offset, 16);
    return Buffer.concat([...parts, ...central, end]);
};

const edit = (files: Map<string, Buffer>, name: string, f: (text: string) => string) => {
    const before = files.get(name)!.toString('utf8');
    const after = f(before);
    if (after === before) {
        throw new Error(`fixture: ${name} unchanged`);
    }
    files.set(name, Buffer.from(after));
};

const rel = (id: string, type: string, target: string) =>
    `<Relationship Id="${id}" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/${type}" Target="${target}" TargetMode="External"/>`;
// The same link spelled the other ways XML allows, which a reader takes for the same thing: single
// quotes, a character reference, an entity, a ">" inside a value, and an address with no
// TargetMode at all.
const relSingleQuotes = (id: string, type: string, target: string) =>
    `<Relationship Id='${id}' Type='http://schemas.openxmlformats.org/officeDocument/2006/relationships/${type}' Target='${target}' TargetMode='External'/>`;
const relCharRef = (id: string, type: string, target: string) =>
    `<Relationship Id="${id}" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/${type}" Target="${target}?a>b" TargetMode="&#69;xternal"/>`;
const relNoMode = (id: string, type: string, target: string) =>
    `<Relationship Id="${id}" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/${type}" Target="${target}"/>`;
const addRels = (text: string, rels: string) => text.replace('</Relationships>', `${rels}</Relationships>`);

// A 1x1 picture whose bytes are not in the file but at an external address (r:link).
const linkedPicture = (relId: string) =>
    `<w:r><w:drawing><wp:inline><wp:extent cx="952500" cy="952500"/><wp:docPr id="501" name="Canary"/>` +
    `<a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture">` +
    `<pic:pic xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"><pic:nvPicPr><pic:cNvPr id="501" name="Canary"/><pic:cNvPicPr/></pic:nvPicPr>` +
    `<pic:blipFill><a:blip r:link="${relId}"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill>` +
    `<pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="952500" cy="952500"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr></pic:pic>` +
    `</a:graphicData></a:graphic></wp:inline></w:drawing></w:r>`;

/** .docx, .xlsx and .pptx files that reach for `canary` in every way the formats allow. */
export const hostileFiles = (canary: string, marker: string) => {
    const docx = unzip(readFileSync(join(templates, 'blank.docx')));
    edit(docx, 'word/_rels/document.xml.rels', (t) =>
        addRels(
            t,
            rel('rIdCanaryImg', 'image', `${canary}/docx-linked-image.png`) +
                relSingleQuotes('rIdCanaryImg2', 'image', `${canary}/docx-linked-image-single-quotes.png`) +
                relCharRef('rIdCanaryImg3', 'image', `${canary}/docx-linked-image-char-ref.png`) +
                relNoMode('rIdCanaryImg4', 'image', `${canary}/docx-linked-image-no-mode.png`) +
                rel('rIdCanaryLink', 'hyperlink', `${canary}/docx-hyperlink`)
        )
    );
    edit(docx, 'word/document.xml', (t) =>
        t.replace(
            '<w:body>',
            '<w:body>' +
                `<w:p><w:r><w:t>${marker}</w:t></w:r></w:p>` +
                `<w:p><w:hyperlink r:id="rIdCanaryLink"><w:r><w:t>a link</w:t></w:r></w:hyperlink></w:p>` +
                `<w:p>${linkedPicture('rIdCanaryImg')}</w:p>` +
                ['rIdCanaryImg2', 'rIdCanaryImg3', 'rIdCanaryImg4'].map((id) => `<w:p>${linkedPicture(id)}</w:p>`).join('') +
                `<w:p><w:fldSimple w:instr=' INCLUDEPICTURE "${canary}/docx-includepicture.png" \\d '><w:r><w:t>picture</w:t></w:r></w:fldSimple></w:p>` +
                `<w:p><w:fldSimple w:instr=' INCLUDETEXT "${canary}/docx-includetext.docx" '><w:r><w:t>text</w:t></w:r></w:fldSimple></w:p>`
        )
    );
    edit(docx, 'word/settings.xml', (t) => t.replace(/(<w:settings\b[^>]*>)/, '$1<w:attachedTemplate r:id="rIdCanaryTemplate"/>'));
    docx.set(
        'word/_rels/settings.xml.rels',
        Buffer.from(
            '<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">' +
                rel('rIdCanaryTemplate', 'attachedTemplate', `${canary}/docx-template.dotx`) +
                '</Relationships>'
        )
    );

    const xlsx = unzip(readFileSync(join(templates, 'blank.xlsx')));
    edit(xlsx, 'xl/worksheets/sheet1.xml', (t) =>
        t.replace(
            /<sheetData\s*\/>|<sheetData>[\s\S]*?<\/sheetData>/,
            '<sheetData>' +
                `<row r="1"><c r="A1" t="inlineStr"><is><t>${marker}</t></is></c></row>` +
                `<row r="2"><c r="A2" t="str"><f>WEBSERVICE("${canary}/xlsx-webservice")</f><v></v></c></row>` +
                `<row r="3"><c r="A3" t="str"><f>HYPERLINK("${canary}/xlsx-hyperlink","link")</f><v>link</v></c></row>` +
                `<row r="4"><c r="A4" t="str"><f>IMAGE("${canary}/xlsx-image.png")</f><v></v></c></row>` +
                `<row r="5"><c r="A5" t="str"><f>'${canary}/[book.xlsx]Sheet1'!A1</f><v></v></c></row>` +
                '</sheetData>'
        )
    );

    const pptx = unzip(readFileSync(join(templates, 'blank.pptx')));
    edit(pptx, 'ppt/slides/_rels/slide1.xml.rels', (t) =>
        addRels(
            t,
            relSingleQuotes('rIdCanaryImg', 'image', `${canary}/pptx-linked-image.png`) +
                rel('rIdCanaryLink', 'hyperlink', `${canary}/pptx-hyperlink`) +
                rel('rIdCanaryVideo', 'video', `${canary}/pptx-video.mp4`)
        )
    );
    edit(pptx, 'ppt/slides/slide1.xml', (t) =>
        t.replace(
            '</p:spTree>',
            `<p:pic><p:nvPicPr><p:cNvPr id="601" name="Canary"><a:hlinkClick r:id="rIdCanaryLink"/></p:cNvPr><p:cNvPicPr/><p:nvPr><a:videoFile r:link="rIdCanaryVideo"/></p:nvPr></p:nvPicPr>` +
                `<p:blipFill><a:blip r:link="rIdCanaryImg"/><a:stretch><a:fillRect/></a:stretch></p:blipFill>` +
                `<p:spPr><a:xfrm><a:off x="914400" y="914400"/><a:ext cx="1828800" cy="1828800"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr></p:pic>` +
                `<p:sp><p:nvSpPr><p:cNvPr id="602" name="Marker"/><p:cNvSpPr txBox="1"/><p:nvPr/></p:nvSpPr><p:spPr><a:xfrm><a:off x="914400" y="3000000"/><a:ext cx="6000000" cy="600000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr>` +
                `<p:txBody><a:bodyPr/><a:lstStyle/><a:p><a:r><a:rPr lang="en-US"><a:hlinkClick r:id="rIdCanaryLink"/></a:rPr><a:t>${marker}</a:t></a:r></a:p></p:txBody></p:sp>` +
                '</p:spTree>'
        )
    );

    return [
        { name: 'hostile.docx', mimeType: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document', buffer: zip(docx) },
        { name: 'hostile.xlsx', mimeType: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet', buffer: zip(xlsx) },
        { name: 'hostile.pptx', mimeType: 'application/vnd.openxmlformats-officedocument.presentationml.presentation', buffer: zip(pptx) },
    ];
};

