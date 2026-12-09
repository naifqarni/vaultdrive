// Runs the cases of Drive's own search tests against this package, through a copy of the code
// Drive uses to drive the library: the IndexWriter/IndexReader event loops and
// SearchQueryExecutor's query building (applications/drive/src/app/modules/search/internal at the
// WebClients commit in e2e/webclients.lock). Run with: node --test
import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import init, {
    Cached,
    CleanupEventKind,
    Document,
    Engine,
    ExportEventKind,
    Expression,
    Func,
    ProcessorConfig,
    QueryEventKind,
    SerDes,
    TermValue,
    TextIndex,
    TrigramCache,
    Value,
    WriteEventKind,
} from '../index.js';

// --- Drive's IndexBlobStore, minus the encryption and IndexedDB: a Map of serialized blobs. ---
class BlobStore {
    constructor() {
        this.stored = new Map();
        this.cache = new Map();
        this.loads = 0;
        this.saves = 0;
    }
    loadEvent(event) {
        this.loads++;
        const name = event.id().toString();
        const cached = this.cache.get(name);
        if (cached) {
            event.sendCached(cached);
            return;
        }
        const bytes = this.stored.get(name);
        if (bytes) {
            this.cache.set(name, event.send(SerDes.Cbor, new Uint8Array(bytes)));
        } else {
            event.sendEmpty();
        }
    }
    saveEvent(event) {
        this.saves++;
        const name = event.id().toString();
        const cached = event.recv();
        this.stored.set(name, new Uint8Array(cached.serialize(SerDes.Cbor)).buffer);
        this.cache.get(name)?.free();
        this.cache.set(name, cached);
    }
    dropCache() {
        this.cache = new Map();
    }
}

async function newIndex() {
    await init();
    const engine = Engine.builder()
        .withBuiltinProcessor(new ProcessorConfig().withMaxLength(255).withCaseInsensitive(false))
        .withDefaultIndices()
        .withTextIndex(new TextIndex().withMaximumTokenBucketSize(10_000).withTrigramCache(TrigramCache.Disabled))
        .build();
    return { engine, store: new BlobStore() };
}

function toValue(attr) {
    switch (attr.kind) {
        case 'tag':
            return Value.tag(attr.value);
        case 'text':
            return Value.text(attr.value);
        case 'boolean':
            return Value.bool(attr.value);
        case 'integer':
            return Value.int(attr.value);
    }
}

// IndexWriter.WriteSession
async function write({ engine, store }, entries, removals = []) {
    const writer = engine.write();
    assert.ok(writer, 'write lock');
    for (const e of entries) {
        const doc = new Document(e.documentId);
        for (const a of e.attributes) {
            doc.addAttribute(a.name, toValue(a.value));
        }
        writer.insert(doc);
    }
    for (const id of removals) {
        writer.remove(id);
    }
    const execution = writer.commit();
    let documents;
    try {
        let event;
        while ((event = execution.next()) !== undefined) {
            switch (event.kind()) {
                case WriteEventKind.Load:
                    store.loadEvent(event);
                    break;
                case WriteEventKind.Save:
                    store.saveEvent(event);
                    break;
                case WriteEventKind.Stats: {
                    const stats = event.stats();
                    documents = stats.documents;
                    stats.free();
                    break;
                }
                default:
                    throw new Error('unexpected event');
            }
        }
    } finally {
        execution.free();
    }
    return documents;
}

// IndexReader
function read({ engine, store }, configure) {
    const search = configure(engine.query()).search();
    const out = [];
    try {
        let event;
        while ((event = search.next()) !== undefined) {
            switch (event.kind()) {
                case QueryEventKind.Load:
                    store.loadEvent(event);
                    break;
                case QueryEventKind.Found: {
                    const found = event.found();
                    const score = found.score();
                    out.push({ identifier: found.identifier(), score: score.value() });
                    score.free();
                    found.free();
                    break;
                }
                default:
                    event.free();
            }
        }
    } finally {
        search.free();
    }
    return out;
}

// --- SearchQueryExecutor and indexEntry, as in Drive. ---
const normalizedFilenameForTag = (s) => s.toLowerCase();
const normalizedFilenameForText = (s) => s.replace(/[^\p{L}\p{N}]/gu, '');

function singleWordTypoVariants(word) {
    const chars = [...word];
    if (chars.length < 5 || !/^\p{L}+$/u.test(word)) {
        return [];
    }
    const variants = new Map();
    const add = (segments) => variants.set(segments.join('*'), segments);
    const slice = (start, end) => chars.slice(start, end).join('');
    for (let i = 0; i < chars.length - 1; i++) {
        const swapped = [...chars];
        [swapped[i], swapped[i + 1]] = [swapped[i + 1], swapped[i]];
        add([swapped.join('')]);
    }
    for (let i = 0; i < chars.length; i++) {
        add([slice(0, i) + slice(i + 1)]);
    }
    for (let i = 2; i <= chars.length - 2; i++) {
        add([slice(0, i), slice(i)]);
    }
    for (let i = 2; i < chars.length - 2; i++) {
        add([slice(0, i), slice(i + 1)]);
    }
    variants.delete(word);
    return [...variants.values()];
}

function buildFilenameSearchQuery(filename, q) {
    const trimmed = filename.trim();
    const tagQuery = normalizedFilenameForTag(trimmed);
    const textQuery = normalizedFilenameForText(trimmed);
    if (trimmed.length === 0) {
        return q;
    }
    const exprs = [];
    if (tagQuery.length > 0) {
        const pattern = tagQuery.split(/\s+/).reduce((term, word) => term.then(word).wildcard(), TermValue.wild());
        exprs.push(Expression.attr('filenameTag', Func.Equals, pattern));
        for (const segments of singleWordTypoVariants(tagQuery)) {
            const variant = segments.reduce((term, segment) => term.then(segment).wildcard(), TermValue.wild());
            exprs.push(Expression.attr('filenameTag', Func.Equals, variant));
        }
    }
    if (textQuery.length > 0) {
        exprs.push(Expression.attr('filenameText', Func.Matches, TermValue.text(textQuery)));
    }
    const filenameExpr = exprs.reduce((acc, e) => acc.or(e));
    const trashExclusionExpr = Expression.attr('trashTime', Func.Equals, TermValue.int(0n));
    return q.withStructuredExpression(filenameExpr.and(trashExclusionExpr));
}

const entry = (id, name, trashTime = 0n) => ({
    documentId: id,
    attributes: [
        { name: 'test', value: { kind: 'tag', value: 'test' } },
        { name: 'trashTime', value: { kind: 'integer', value: trashTime } },
        { name: 'filenameTag', value: { kind: 'tag', value: normalizedFilenameForTag(name) } },
        { name: 'filenameText', value: { kind: 'text', value: normalizedFilenameForText(name) } },
    ],
});

async function searchIn(library, query) {
    const index = await newIndex();
    await write(index, Object.entries(library).map(([id, name]) => entry(id, name)));
    return read(index, (q) => buildFilenameSearchQuery(query, q))
        .map((r) => r.identifier)
        .sort();
}

const MIXED_LIBRARY = {
    report: 'Quarterly report.pdf',
    finalReport: 'final_report_v2.docx',
    myFile: 'my_file_name_final.pdf',
    cafe: 'Café menu.txt',
    transfer: 'Überweisung März.pdf',
    tokyo: '東京の写真.jpg',
    longName: 'Projektdokumentation_Wanderung_Ibergflueh.pdf',
    emoji: '🎉 party.png',
    tarball: 'archive.tar.gz',
    invoice: 'Invoice (1).pdf',
    numbers: '12345.txt',
    doubleSpace: 'my  double space.txt',
};
const PHOTO_LIBRARY = {
    target: 'photo_example_1_downloaded.jpg',
    sibling: 'photo_example_2_downloaded.jpg',
    shortName: 'photo_example.jpg',
    otherPhoto: 'photo_2020.jpg',
    archive: 'downloaded_stuff.zip',
    text: 'example.txt',
    camera: 'IMG_1234.jpg',
    folder200905: '2009-05',
    folder200907: '2009-07',
    folder2020: '2020',
    shot: '20260908_1515 02.jpg',
    nextShot: '20260908_1515 03.jpg',
    cameraShot: '20260908_151502.jpg',
};
const PHOTO_NOISE = ['otherPhoto', 'archive', 'text', 'camera', 'folder200905', 'folder200907', 'folder2020'];
const SINGLE_PHOTO_LIBRARY = {
    document: 'photo_example_1_downloaded.jpg',
    otherPhoto: 'photo_20200101.jpg',
    camera: 'IMG_1234.jpg',
};
const DATABASE_LIBRARY = { 'file-1': 'Database Design', 'file-2': 'other.txt' };

const cases = (title, list) => {
    for (const [query, expected] of list) {
        it(`${title} ${JSON.stringify(query)}`, async () => {
            assert.deepEqual(await searchIn(MIXED_LIBRARY, query), [...expected].sort());
        });
    }
};

describe('filename search, cases from Drive SearchQueryExecutor.test.ts', () => {
    it('empty and whitespace queries find nothing', async () => {
        assert.deepEqual(await searchIn(MIXED_LIBRARY, ''), []);
        assert.deepEqual(await searchIn(MIXED_LIBRARY, '   '), []);
    });
    it('basic substring, short query, prefix, case', async () => {
        assert.deepEqual(
            await searchIn({ 'file-1': 'file_1_report.txt', 'file-2': 'file_2_notes.txt', 'folder-1': 'folder_1_report' }, 'report'),
            ['file-1', 'folder-1']
        );
        assert.deepEqual(await searchIn({ 'file-1': 'ab_file_1', 'file-2': 'file_2.txt' }, 'ab'), ['file-1']);
        assert.deepEqual(
            await searchIn({ 'file-1': 'file1.txt', 'file-2': 'file2.txt', 'file-3': 'report.txt' }, 'file'),
            ['file-1', 'file-2']
        );
        for (const q of ['Report', 'report', 'REPORT']) {
            assert.deepEqual(await searchIn({ 'file-1': 'Report.pdf', 'file-2': 'notes.txt' }, q), ['file-1']);
        }
    });
    it('special characters are literal', async () => {
        const lib = { 'file-1': 'My file_name #1.png', 'file-2': 'My file_name 1.png', 'file-3': 'other.txt' };
        assert.deepEqual(await searchIn(lib, '#1'), ['file-1']);
        assert.deepEqual(await searchIn(lib, '#'), ['file-1']);
        assert.deepEqual(await searchIn({ 'file-1': 'a*b.txt', 'file-2': 'axb.txt' }, 'a*b'), ['file-1']);
        assert.ok((await searchIn(lib, 'My file_name #1.png')).includes('file-1'));
        assert.ok(!(await searchIn(lib, 'My file_name #1.png')).includes('file-3'));
        assert.deepEqual(await searchIn({ 'file-1': 'My file_name #1.png', 'file-2': 'other.txt' }, 'My file'), ['file-1']);
    });
    cases('substring', [
        ['report', ['report', 'finalReport']],
        [' report ', ['report', 'finalReport']],
        ['quarterly report', ['report']],
        ['report.pdf', ['report']],
        ['pdf', ['report', 'myFile', 'transfer', 'longName', 'invoice']],
        ['.pdf', ['report', 'myFile', 'transfer', 'longName', 'invoice']],
        ['123', ['numbers']],
        ['2345', ['numbers']],
        ['.tar.gz', ['tarball']],
        ['(1)', ['invoice']],
        ['my  double', ['doubleSpace']],
        ['🎉', ['emoji']],
        ['party', ['emoji']],
        ['café', ['cafe']],
        ['CAFÉ', ['cafe']],
        ['überweisung', ['transfer']],
        ['ÜBERWEISUNG', ['transfer']],
        ['märz', ['transfer']],
        ['東京', ['tokyo']],
        ['写真', ['tokyo']],
        ['Projektdokumentation', ['longName']],
        ['Wanderung', ['longName']],
        ['Ibergflueh', ['longName']],
        ['final-report', []],
        ['my-file', []],
    ]);
    cases('spaces', [
        ['final report', ['finalReport']],
        ['my file name', ['myFile']],
        ['tar gz', ['tarball']],
        ['invoice 1', ['invoice']],
        ['my double', ['doubleSpace']],
        ['report quarterly', []],
    ]);
    it('fuzzy on the whole name', async () => {
        assert.deepEqual(
            await searchIn({ 'file-1': 'My file_name #1.png', 'file-2': 'other.txt' }, 'My file_name #2.png'),
            ['file-1']
        );
        const ids = await searchIn(PHOTO_LIBRARY, 'photo_examlpe_1_downloaded.jpg');
        assert.ok(ids.includes('target'));
        assert.ok(!ids.some((id) => PHOTO_NOISE.includes(id)), ids.join());
        assert.deepEqual(await searchIn(SINGLE_PHOTO_LIBRARY, 'photo_example_2_downloaded.jpg'), ['document']);
    });
    cases('fuzzy', [
        ['Uberweisung Marz.pdf', ['transfer']],
        ['Cafe menu.txt', ['cafe']],
    ]);
    cases('typo', [
        ['reprot', ['report', 'finalReport']],
        ['Quartely', ['report']],
        ['Wandrung', ['longName']],
        ['finalreport', ['finalReport']],
        ['uberweisung', ['transfer']],
        ['cafe', []],
        ['reprto quarterly', []],
    ]);
    it('typos of one word', async () => {
        for (const q of ['database', 'design', 'datbase', 'desing', 'databsae', 'dattabase', 'databese']) {
            assert.deepEqual(await searchIn(DATABASE_LIBRARY, q), ['file-1'], q);
        }
        assert.deepEqual(await searchIn({ 'file-1': 'Data release.csv', 'file-2': 'other.txt' }, 'datbase'), ['file-1']);
    });
    it('precision', async () => {
        assert.deepEqual(await searchIn(PHOTO_LIBRARY, 'photo_example_1_downloaded.jpg'), ['sibling', 'target']);
        assert.deepEqual(await searchIn(PHOTO_LIBRARY, '20260908_1515 02.jpg'), ['cameraShot', 'nextShot', 'shot']);
    });
    it('trashed entries are excluded', async () => {
        const index = await newIndex();
        await write(index, [entry('file-1', 'report.pdf'), entry('file-2', 'report_trashed.pdf', 123n)]);
        assert.deepEqual(
            read(index, (q) => buildFilenameSearchQuery('report', q)).map((r) => r.identifier),
            ['file-1']
        );
    });
});

describe('engine behaviour Drive relies on', () => {
    it('persists through blobs: a new engine over the same store sees the documents', async () => {
        const a = await newIndex();
        assert.equal(await write(a, [entry('d1', 'one.txt'), entry('d2', 'two.txt')]), 2);
        a.store.dropCache();
        const b = { engine: Engine.builder().build(), store: a.store };
        const ids = read(b, (q) => q.withStructuredExpression(Expression.attr('test', Func.Equals, TermValue.text('test'))));
        assert.deepEqual(ids.map((r) => r.identifier).sort(), ['d1', 'd2']);
    });
    it('remove, upsert and stats', async () => {
        const index = await newIndex();
        await write(index, [entry('d1', 'one.txt'), entry('d2', 'two.txt')]);
        assert.equal(await write(index, [entry('d1', 'uno.txt')], ['d2']), 1);
        assert.deepEqual(read(index, (q) => buildFilenameSearchQuery('uno', q)).map((r) => r.identifier), ['d1']);
        assert.deepEqual(read(index, (q) => buildFilenameSearchQuery('two', q)), []);
    });
    it('a second commit loads the existing blobs again', async () => {
        const index = await newIndex();
        await write(index, [entry('d1', 'one.txt')]);
        const before = index.store.loads;
        await write(index, [entry('d2', 'two.txt')]);
        assert.ok(index.store.loads > before);
        assert.ok(index.store.saves > 0);
    });
    it('a bare query matches nothing', async () => {
        const index = await newIndex();
        await write(index, [entry('d1', 'one.txt')]);
        assert.deepEqual(read(index, (q) => q), []);
    });
    it('one writer at a time; free releases the lock', async () => {
        const { engine } = await newIndex();
        const w = engine.write();
        assert.equal(engine.write(), undefined);
        assert.equal(engine.cleanup(), undefined);
        w.free();
        const w2 = engine.write();
        assert.ok(w2);
        const exec = w2.commit();
        assert.equal(engine.write(), undefined, 'the execution holds the lock');
        exec.free();
        assert.ok(engine.write());
    });
    it('path wildcard and LessThan, as in NodeTreeIndexPopulator', async () => {
        const index = await newIndex();
        const doc = (id, path, epoch) => ({
            documentId: id,
            attributes: [
                { name: 'path', value: { kind: 'tag', value: path } },
                { name: 'reindexEpoch', value: { kind: 'integer', value: BigInt(epoch) } },
            ],
        });
        await write(index, [doc('v~a', '/v~root/v~A', 1), doc('v~b', '/v~root/v~A/v~B', 2), doc('v~c', '/v~root/v~C', 1)]);
        const under = (uid) => Expression.attr('path', Func.Equals, TermValue.wild().then('/' + uid).wildcard());
        assert.deepEqual(read(index, (q) => q.withStructuredExpression(under('v~A'))).map((r) => r.identifier).sort(), ['v~a', 'v~b']);
        assert.deepEqual(read(index, (q) => q.withStructuredExpression(under('v~a'))), [], 'Equals is case-exact');
        const stale = under('v~root').and(Expression.attr('reindexEpoch', Func.LessThan, TermValue.int(2n)));
        assert.deepEqual(read(index, (q) => q.withStructuredExpression(stale)).map((r) => r.identifier).sort(), ['v~a', 'v~c']);
    });
    it('export and cleanup', async () => {
        const index = await newIndex();
        await write(index, [entry('d1', 'one.txt', 5n)]);
        const exp = index.engine.export();
        const seen = [];
        for (let ev = exp.next(); ev !== undefined; ev = exp.next()) {
            if (ev.kind() === ExportEventKind.Load) {
                index.store.loadEvent(ev);
            } else {
                const e = ev.entry();
                const trash = e.attribute('trashTime').map((v) => v.value());
                seen.push([e.identifier(), e.attributes().includes('filenameTag'), trash]);
                e.free();
            }
        }
        exp.free();
        assert.deepEqual(seen, [['d1', true, [5]]]);

        // A second write replaces the bucket blob; cleanup releases the old one.
        await write(index, [entry('d1', 'uno.txt')]);
        const storedBefore = index.store.stored.size;
        const cleanup = index.engine.cleanup();
        const tracked = new Set();
        let released = 0;
        for (let ev = cleanup.next(); ev !== undefined; ev = cleanup.next()) {
            switch (ev.kind()) {
                case CleanupEventKind.Load:
                    index.store.loadEvent(ev);
                    break;
                case CleanupEventKind.Save:
                    index.store.saveEvent(ev);
                    break;
                case CleanupEventKind.Release:
                    index.store.stored.delete(ev.id().toString());
                    released++;
                    break;
                case CleanupEventKind.Tracked:
                    tracked.add(ev.id().toString());
                    break;
            }
        }
        cleanup.free();
        assert.equal(released, 1);
        assert.equal(index.store.stored.size, storedBefore - 1);
        assert.deepEqual([...index.store.stored.keys()].sort(), [...tracked].sort());
        assert.ok(index.engine.write(), 'cleanup released the lock');
        assert.deepEqual(read(index, (q) => buildFilenameSearchQuery('uno', q)).map((r) => r.identifier), ['d1']);
    });
    it('stepping on with a Load unanswered panics like the WASM build', async () => {
        const { engine } = await newIndex();
        const w = engine.write();
        w.insert(new Document('d1').addAttribute('name', Value.text('x')));
        const exec = w.commit();
        exec.next();
        assert.throws(() => exec.next(), WebAssembly.RuntimeError);
        assert.ok(engine.write(), 'the failed execution released the lock');
    });
    it('rejects blobs it did not write', async () => {
        const { engine } = await newIndex();
        const search = engine.query().search();
        const ev = search.next();
        assert.throws(() => ev.send(SerDes.Cbor, new Uint8Array([0xa0])));
        assert.ok(new Cached({ docs: new Map() }, undefined).serialize(SerDes.Cbor) instanceof Uint8Array);
    });
});
