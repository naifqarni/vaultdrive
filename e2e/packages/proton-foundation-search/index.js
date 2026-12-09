// A drop-in replacement for @proton/proton-foundation-search, written in plain JavaScript.
//
// Proton Drive's web client does its file search in the browser: a SharedWorker indexes the
// decrypted names of the user's files with Proton's search library (Rust compiled to WASM) and
// keeps the index in IndexedDB, encrypted with a key wrapped by the user's own OpenPGP key. The
// server never sees a name or a query. That library is published only on pkg.protontech.ch, so
// this package implements the part of its API that Drive uses, with the same semantics, so that
// search keeps working (and keeps being end to end) without it.
//
// The API mirrors the wasm-bindgen classes the Drive code calls (see README.md for the list).
// Like the real engine, an Engine holds no documents of its own. Every operation asks the caller
// for the index blobs it needs through Load events, and a write hands back new blobs through Save
// events; Drive's IndexBlobStore encrypts those and keeps them in IndexedDB.
//
// Blob layout. Blob 0 is the manifest. Documents are spread over BUCKETS buckets by a hash of their
// id, and each non-empty bucket is one blob. Blobs are never overwritten, except the manifest: a
// write saves the buckets it changed under new blob ids, then a new manifest pointing at them. The
// ids they replace are listed in the manifest as obsolete until a cleanup releases them. So a
// write that fails half way leaves the previous index intact, and a query that is still reading
// the previous blobs is never pulled out from under.
//
// Blob encoding: UTF-8 JSON tagged with FORMAT. Blobs written by Proton's real library are in
// another format; loading one fails, which Drive treats as a broken index and rebuilds.

const FORMAT = 'vaultdrive-search/1';
const BUCKETS = 8;
const MANIFEST_ID = 0;

// Fuzzy (Func.Matches on a text attribute) cutoff: Dice coefficient over the padded character
// trigrams of the two strings, after accents are removed. Tuned on the cases of Drive's own search
// tests (test/drive.test.mjs): a one-character change in a full name passes, a name that is only
// a prefix of a longer one does not.
const MIN_SIMILARITY = 0.75;

// ---------------------------------------------------------------------------------------------
// Enums

export const SerDes = Object.freeze({ Cbor: 0, Json: 1 });
export const TrigramCache = Object.freeze({ Disabled: 0, Enabled: 1 });
export const Func = Object.freeze({
    Equals: 0,
    Matches: 1,
    LessThan: 2,
    LessThanOrEqual: 3,
    GreaterThan: 4,
    GreaterThanOrEqual: 5,
});
export const WriteEventKind = Object.freeze({ Load: 0, Save: 1, Stats: 2 });
export const QueryEventKind = Object.freeze({ Load: 0, Found: 1, Stats: 2 });
export const ExportEventKind = Object.freeze({ Load: 0, Entry: 1 });
export const CleanupEventKind = Object.freeze({ Load: 0, Save: 1, Release: 2, Tracked: 3 });

// ---------------------------------------------------------------------------------------------
// Module set-up. There is no WASM to load; these exist so the caller's start-up path is unchanged.

// Drive reports memory.buffer.byteLength in its search diagnostics. There is no WASM memory here;
// one nominal 64 KiB page stands in for it.
const initOutput = Object.freeze({ memory: { buffer: new ArrayBuffer(65536) } });

export default async function init() {
    return initOutput;
}
export function initSync() {
    return initOutput;
}
export function setPanicHook() {
    panicHook = true;
}

// ---------------------------------------------------------------------------------------------
// Values, documents, terms and expressions

const kinds = { tag: 't', text: 'x', bool: 'b', int: 'i' };

export class Value {
    constructor(kind, value) {
        this.kind = kind;
        this.value = value;
    }
    static tag(s) {
        return new Value(kinds.tag, String(s));
    }
    static text(s) {
        return new Value(kinds.text, String(s));
    }
    static bool(b) {
        return new Value(kinds.bool, Boolean(b));
    }
    static int(n) {
        return new Value(kinds.int, BigInt(n));
    }
    free() {}
}

export class Document {
    constructor(identifier) {
        this.id = String(identifier);
        this.attrs = [];
    }
    addAttribute(name, value) {
        if (!(value instanceof Value)) {
            throw new TypeError(`Document.addAttribute: <${name}> is not a Value`);
        }
        this.attrs.push({ name: String(name), kind: value.kind, value: value.value });
        return this;
    }
    free() {}
}

const WILD = Symbol('wild');

export class TermValue {
    constructor(kind, value) {
        this.kind = kind; // 'text' | 'int' | 'bool' | 'pattern'
        this.value = value; // for 'pattern': an array of strings and WILD
    }
    static text(s) {
        return new TermValue('text', String(s));
    }
    static int(n) {
        return new TermValue('int', BigInt(n));
    }
    static bool(b) {
        return new TermValue('bool', Boolean(b));
    }
    static wild() {
        return new TermValue('pattern', [WILD]);
    }
    /** Appends a literal. Taken verbatim: a '*' in it is a '*', not a wildcard. */
    then(s) {
        return new TermValue('pattern', [...this.segments(), String(s)]);
    }
    wildcard() {
        return new TermValue('pattern', [...this.segments(), WILD]);
    }
    segments() {
        if (this.kind === 'pattern') {
            return this.value;
        }
        if (this.kind === 'text') {
            return [this.value];
        }
        throw new TypeError(`TermValue: a ${this.kind} term cannot be part of a pattern`);
    }
    free() {}
}

export class Expression {
    constructor(node) {
        this.node = node;
    }
    static attr(name, func, term) {
        if (!(term instanceof TermValue)) {
            throw new TypeError(`Expression.attr: the term for <${name}> is not a TermValue`);
        }
        if (!Object.values(Func).includes(func)) {
            throw new TypeError(`Expression.attr: unknown Func <${func}>`);
        }
        return new Expression({ op: 'attr', name: String(name), func, term });
    }
    and(other) {
        return new Expression({ op: 'and', a: this.node, b: other.node });
    }
    or(other) {
        return new Expression({ op: 'or', a: this.node, b: other.node });
    }
    not() {
        return new Expression({ op: 'not', a: this.node });
    }
    free() {}
}

// ---------------------------------------------------------------------------------------------
// Matching

const fold = (s) => s.toLowerCase();

/** Whether `value` matches `segments` (literals and WILD), the whole of it. */
function globMatch(value, segments) {
    // Merge adjacent literals and collapse runs of WILD.
    const parts = [];
    for (const seg of segments) {
        const last = parts[parts.length - 1];
        if (seg === WILD) {
            if (last !== WILD) {
                parts.push(WILD);
            }
        } else if (typeof last === 'string') {
            parts[parts.length - 1] = last + seg;
        } else {
            parts.push(seg);
        }
    }
    let pos = 0;
    for (let i = 0; i < parts.length; i++) {
        const part = parts[i];
        if (part === WILD) {
            continue;
        }
        const anchored = i === 0;
        const isLast = i === parts.length - 1;
        if (anchored) {
            if (!value.startsWith(part)) {
                return false;
            }
            pos = part.length;
            if (isLast) {
                return pos === value.length;
            }
            continue;
        }
        if (isLast) {
            // Last literal with nothing after it: must sit at the very end.
            return value.length - part.length >= pos && value.endsWith(part);
        }
        const at = value.indexOf(part, pos);
        if (at < 0) {
            return false;
        }
        pos = at + part.length;
    }
    // Pattern ended with WILD (or was only WILD), or was empty.
    return parts.length > 0 ? true : value.length === 0;
}

const stripAccents = (s) => s.normalize('NFKD').replace(/\p{M}+/gu, '').normalize('NFC');

function trigrams(s) {
    // Padded like pg_trgm: two spaces before, one after, so the ends of the string count too.
    const chars = [' ', ' ', ...s, ' '];
    const out = new Map();
    for (let i = 0; i + 3 <= chars.length; i++) {
        const t = chars[i] + chars[i + 1] + chars[i + 2];
        out.set(t, (out.get(t) ?? 0) + 1);
    }
    return out;
}

/** Dice coefficient over trigram multisets, 0 to 1. */
function similarity(a, b) {
    if (a === b) {
        return 1;
    }
    const ta = trigrams(a);
    const tb = trigrams(b);
    let na = 0;
    let nb = 0;
    let shared = 0;
    for (const n of ta.values()) {
        na += n;
    }
    for (const [t, n] of tb) {
        nb += n;
        shared += Math.min(n, ta.get(t) ?? 0);
    }
    if (na === 0 || nb === 0) {
        return 0;
    }
    return (2 * shared) / (na + nb);
}

const words = (s) => s.split(/[^\p{L}\p{N}]+/u).filter(Boolean);

const foldPattern = (segments) => segments.map((s) => (s === WILD ? s : fold(s)));

/**
 * Score of one attribute value against one condition, or 0 for no match.
 *
 * Tags are single values, compared byte for byte by Equals (Drive relies on that for paths like
 * "/vol~NodeId"). Text values are also split into words on anything that is not a letter or a
 * digit, and a condition matches if it matches the whole value or one of its words.
 */
function scoreValue(attr, func, term, config) {
    const isTag = attr.kind === kinds.tag;
    const isText = attr.kind === kinds.text;
    const ci = config.caseInsensitive;
    const cased = (s) => (ci ? fold(s) : s);
    const candidates = () => (isText ? [attr.value, ...words(attr.value)] : [attr.value]);
    switch (func) {
        case Func.Equals:
            if (term.kind === 'pattern') {
                const pattern = ci ? foldPattern(term.value) : term.value;
                return (isTag || isText) && candidates().some((v) => globMatch(cased(v), pattern)) ? 1 : 0;
            }
            if (term.kind === 'text') {
                return (isTag || isText) && candidates().some((v) => cased(v) === cased(term.value)) ? 1 : 0;
            }
            if (term.kind === 'int') {
                return attr.kind === kinds.int && attr.value === term.value ? 1 : 0;
            }
            return attr.kind === kinds.bool && attr.value === term.value ? 1 : 0;
        case Func.Matches:
            if (term.kind === 'pattern') {
                const pattern = foldPattern(term.value);
                if (isTag) {
                    return globMatch(fold(attr.value), pattern) ? 1 : 0;
                }
                return isText && candidates().some((v) => globMatch(fold(v), pattern)) ? 1 : 0;
            }
            if (term.kind === 'text') {
                if (isTag) {
                    // On a tag, Matches is a word match: every query word must be a word of the tag.
                    const have = new Set(words(fold(attr.value)));
                    const want = words(fold(term.value));
                    return want.length > 0 && want.every((t) => have.has(t)) ? 1 : 0;
                }
                if (!isText) {
                    return 0;
                }
                // Fuzzy: trigram similarity with the whole value, or of every query word with
                // some word of the value.
                const norm = (s) => stripAccents(cased(s));
                const whole = similarity(norm(attr.value), norm(term.value));
                if (whole >= MIN_SIMILARITY) {
                    return whole;
                }
                const have = words(attr.value).map(norm);
                const want = words(term.value).map(norm);
                if (want.length === 0 || have.length === 0) {
                    return 0;
                }
                let worst = 1;
                for (const w of want) {
                    const best = Math.max(...have.map((h) => similarity(h, w)));
                    worst = Math.min(worst, best);
                }
                return worst >= MIN_SIMILARITY ? worst : 0;
            }
            return scoreValue(attr, Func.Equals, term, config);
        default: {
            if (term.kind === 'int' && attr.kind === kinds.int) {
                return compare(attr.value, term.value, func) ? 1 : 0;
            }
            if (term.kind === 'text' && str) {
                return compare(attr.value, term.value, func) ? 1 : 0;
            }
            return 0;
        }
    }
}

function compare(a, b, func) {
    switch (func) {
        case Func.LessThan:
            return a < b;
        case Func.LessThanOrEqual:
            return a <= b;
        case Func.GreaterThan:
            return a > b;
        case Func.GreaterThanOrEqual:
            return a >= b;
    }
    return false;
}

/** Score of a document against an expression tree, or 0 for no match. */
function evaluate(node, attrs, config) {
    switch (node.op) {
        case 'attr': {
            let best = 0;
            for (const attr of attrs) {
                if (attr.name === node.name) {
                    best = Math.max(best, scoreValue(attr, node.func, node.term, config));
                }
            }
            return best;
        }
        case 'and': {
            const a = evaluate(node.a, attrs, config);
            return a === 0 ? 0 : Math.min(a, evaluate(node.b, attrs, config));
        }
        case 'or':
            return Math.max(evaluate(node.a, attrs, config), evaluate(node.b, attrs, config));
        case 'not':
            return evaluate(node.a, attrs, config) === 0 ? 1 : 0;
    }
    return 0;
}

// ---------------------------------------------------------------------------------------------
// Blobs

const encoder = new TextEncoder();
const decoder = new TextDecoder('utf-8', { fatal: true });

function bucketOf(id) {
    // FNV-1a over UTF-16 code units.
    let h = 0x811c9dc5;
    for (let i = 0; i < id.length; i++) {
        h ^= id.charCodeAt(i);
        h = Math.imul(h, 0x01000193) >>> 0;
    }
    return h % BUCKETS;
}

const emptyManifest = () => ({ nextId: MANIFEST_ID + 1, buckets: {}, obsolete: [], documents: 0 });

function encodeBlob(cached) {
    if (cached.manifest) {
        return encoder.encode(JSON.stringify({ format: FORMAT, manifest: cached.manifest }));
    }
    const docs = [];
    for (const [id, attrs] of cached.docs) {
        docs.push([id, attrs.map((a) => [a.name, a.kind, a.kind === kinds.int ? a.value.toString() : a.value])]);
    }
    return encoder.encode(JSON.stringify({ format: FORMAT, docs }));
}

function decodeBlob(bytes) {
    let parsed;
    try {
        parsed = JSON.parse(decoder.decode(bytes));
    } catch {
        parsed = undefined;
    }
    if (parsed?.format !== FORMAT) {
        throw new Error(`search blob is not in the ${FORMAT} format`);
    }
    if (parsed.manifest) {
        return { manifest: parsed.manifest };
    }
    const docs = new Map();
    for (const [id, attrs] of parsed.docs) {
        docs.set(
            id,
            attrs.map(([name, kind, value]) => ({ name, kind, value: kind === kinds.int ? BigInt(value) : value }))
        );
    }
    return { docs };
}

/** A decoded blob. The caller keeps these in its cache and hands them back with sendCached(). */
export class Cached {
    constructor(content, bytes) {
        this.manifest = content.manifest;
        this.docs = content.docs;
        this.bytes = bytes;
        this.freed = false;
    }
    serialize(_serdes) {
        if (this.freed) {
            throw new Error('Cached: used after free');
        }
        this.bytes ??= encodeBlob(this);
        return this.bytes.slice();
    }
    /** Eviction hint, lower is more important: the manifest is needed by every operation. */
    priority() {
        return this.manifest ? 0 : 1;
    }
    free() {
        this.freed = true;
    }
}

const ABSENT = Symbol('absent');

class BlobEvent {
    constructor(kind, id, payload) {
        this._kind = kind;
        this._id = id;
        this._payload = payload;
        this._provided = undefined;
    }
    kind() {
        return this._kind;
    }
    id() {
        return this._id;
    }
    /** Answers a Load event with the blob's bytes. Returns the decoded blob for the caller's cache. */
    send(_serdes, bytes) {
        const copy = new Uint8Array(bytes);
        const cached = new Cached(decodeBlob(copy), copy);
        this._provided = cached;
        return cached;
    }
    /** Answers a Load event with a blob the caller already holds. */
    sendCached(cached) {
        if (!(cached instanceof Cached) || cached.freed) {
            throw new Error('sendCached: not a live Cached blob');
        }
        this._provided = cached;
    }
    /** Answers a Load event for a blob that is not stored. */
    sendEmpty() {
        this._provided = ABSENT;
    }
    /** For a Save event: the blob to store. */
    recv() {
        return this._payload.cached;
    }
    free() {}
}

export class WriteEvent extends BlobEvent {
    stats() {
        return { documents: this._payload.documents, free() {} };
    }
}

export class QueryEvent extends BlobEvent {
    found() {
        return this._payload;
    }
}

export class ExportEvent extends BlobEvent {
    entry() {
        return this._payload;
    }
}

export class CleanupEvent extends BlobEvent {}

/**
 * The library is built with panic=abort: misuse traps with a bare RuntimeError, and the panic text
 * goes to console.error once setPanicHook() has been called. Drive's error handling expects
 * exactly that, so the one panic its callers can trigger (stepping on with a Load unanswered)
 * behaves the same here.
 */
let panicHook = false;
function panic(message) {
    if (panicHook) {
        console.error(`panicked at vaultdrive-search/index.js:0:0:\n${message}\n\nStack:\n${new Error().stack}`);
    }
    throw new WebAssembly.RuntimeError('unreachable');
}

/** Yields a Load event for blob `id` and returns what the caller answered with. */
function* load(EventClass, loadKind, id) {
    const event = new EventClass(loadKind, id);
    yield event;
    if (event._provided === undefined) {
        panic(`load event was not handled before next() (blob ${id})`);
    }
    return event._provided;
}

function* loadManifest(EventClass, loadKind) {
    const blob = yield* load(EventClass, loadKind, MANIFEST_ID);
    if (blob === ABSENT) {
        return emptyManifest();
    }
    if (!blob.manifest) {
        throw new Error('search engine: blob 0 is not a manifest');
    }
    return blob.manifest;
}

/** Loads the manifest and every bucket it lists. Returns the manifest and bucket -> docs. */
function* loadIndex(EventClass, loadKind) {
    const manifest = yield* loadManifest(EventClass, loadKind);
    const buckets = new Map();
    for (const [bucket, id] of Object.entries(manifest.buckets)) {
        const blob = yield* load(EventClass, loadKind, id);
        if (blob === ABSENT || !blob.docs) {
            // The manifest names it, so it must exist: the stored index is damaged.
            throw new Error(`search engine: index blob ${id} is missing`);
        }
        buckets.set(Number(bucket), blob.docs);
    }
    return { manifest, buckets };
}

/** Drives a generator through next()/free(), the way the library's iterator handles work. */
class Stepper {
    constructor(gen, onDone) {
        this._gen = gen;
        this._onDone = onDone;
        this._done = false;
    }
    next() {
        if (this._done) {
            return undefined;
        }
        let r;
        try {
            r = this._gen.next();
        } catch (e) {
            this._finish();
            throw e;
        }
        if (r.done) {
            this._finish();
            return undefined;
        }
        return r.value;
    }
    free() {
        if (!this._done) {
            this._gen.return(undefined);
        }
        this._finish();
    }
    _finish() {
        if (!this._done) {
            this._done = true;
            this._onDone?.();
        }
    }
}

// ---------------------------------------------------------------------------------------------
// Results

class Score {
    constructor(value) {
        this._value = value;
    }
    value() {
        return this._value;
    }
    free() {}
}

class Found {
    constructor(identifier, score) {
        this._identifier = identifier;
        this._score = score;
    }
    identifier() {
        return this._identifier;
    }
    score() {
        return new Score(this._score);
    }
    free() {}
}

class EntryValue {
    constructor(attr) {
        this._attr = attr;
    }
    value() {
        // Integers come back as plain numbers, like the library's export does.
        return this._attr.kind === kinds.int ? Number(this._attr.value) : this._attr.value;
    }
    free() {}
}

export class Entry {
    constructor(identifier, attrs) {
        this._identifier = identifier;
        this._attrs = attrs;
    }
    identifier() {
        return this._identifier;
    }
    attributes() {
        return [...new Set(this._attrs.map((a) => a.name))];
    }
    attribute(name) {
        return this._attrs.filter((a) => a.name === name).map((a) => new EntryValue(a));
    }
    free() {}
}

// ---------------------------------------------------------------------------------------------
// Engine

export class ProcessorConfig {
    constructor() {
        this.maxLength = undefined;
        this.caseInsensitive = false;
    }
    withMaxLength(n) {
        this.maxLength = Number(n);
        return this;
    }
    withCaseInsensitive(b) {
        this.caseInsensitive = Boolean(b);
        return this;
    }
    free() {}
}

export class TextIndex {
    withMaximumTokenBucketSize() {
        return this;
    }
    withTrigramCache() {
        return this;
    }
    free() {}
}

export class EngineBuilder {
    constructor() {
        this._config = new ProcessorConfig();
    }
    withBuiltinProcessor(config) {
        this._config = config;
        return this;
    }
    withDefaultIndices() {
        return this;
    }
    withTextIndex() {
        return this;
    }
    build() {
        return new Engine(this._config);
    }
}

export class Write {
    constructor(engine) {
        this._engine = engine;
        this._ops = [];
        this._open = true;
    }
    _check() {
        if (!this._open) {
            throw new Error('Write: used after commit or free');
        }
    }
    insert(doc) {
        this._check();
        const max = this._engine._config.maxLength;
        const clip = (a) =>
            max && a.kind === kinds.text && [...a.value].length > max
                ? { ...a, value: [...a.value].slice(0, max).join('') }
                : a;
        this._ops.push({ id: doc.id, attrs: doc.attrs.map(clip) });
    }
    remove(identifier) {
        this._check();
        this._ops.push({ id: String(identifier), attrs: undefined });
    }
    /** Consumes the writer. The write lock is held until the returned Execution ends. */
    commit() {
        this._check();
        this._open = false;
        return new Execution(writeSteps(this._ops), () => this._engine._unlock());
    }
    free() {
        if (this._open) {
            this._open = false;
            this._engine._unlock();
        }
    }
}

function* writeSteps(ops) {
    const { manifest, buckets } = yield* loadIndex(WriteEvent, WriteEventKind.Load);
    const changed = new Map();
    for (const op of ops) {
        const b = bucketOf(op.id);
        if (!changed.has(b)) {
            changed.set(b, new Map(buckets.get(b)));
        }
        if (op.attrs) {
            changed.get(b).set(op.id, op.attrs);
        } else {
            changed.get(b).delete(op.id);
        }
    }

    if (changed.size > 0) {
        const next = {
            nextId: manifest.nextId,
            buckets: { ...manifest.buckets },
            obsolete: [...manifest.obsolete],
            documents: 0,
        };
        for (const [b, docs] of [...changed].sort((x, y) => x[0] - y[0])) {
            // A bucket that became empty is still saved (empty), like any other change.
            if (next.buckets[b] !== undefined) {
                next.obsolete.push(next.buckets[b]);
            }
            const id = next.nextId++;
            next.buckets[b] = id;
            yield new WriteEvent(WriteEventKind.Save, id, { cached: new Cached({ docs }, undefined) });
        }
        for (let b = 0; b < BUCKETS; b++) {
            next.documents += (changed.get(b) ?? buckets.get(b))?.size ?? 0;
        }
        // Last, so the new buckets are stored before anything points at them.
        yield new WriteEvent(WriteEventKind.Save, MANIFEST_ID, { cached: new Cached({ manifest: next }, undefined) });
        yield new WriteEvent(WriteEventKind.Stats, -1, { documents: next.documents });
        return;
    }
    yield new WriteEvent(WriteEventKind.Stats, -1, { documents: manifest.documents });
}

export class Execution extends Stepper {}

export class Query {
    constructor(engine) {
        this._engine = engine;
        this._expr = undefined;
    }
    withStructuredExpression(expr) {
        this._expr = expr;
        return this;
    }
    /** Runs the query. A query with no expression matches nothing. */
    search() {
        this._engine._live();
        return new Search(querySteps(this._expr?.node, this._engine._config));
    }
    free() {}
}

function* querySteps(node, config) {
    const { buckets } = yield* loadIndex(QueryEvent, QueryEventKind.Load);
    const hits = [];
    if (node) {
        for (const docs of buckets.values()) {
            for (const [id, attrs] of docs) {
                const score = evaluate(node, attrs, config);
                if (score > 0) {
                    hits.push([id, score]);
                }
            }
        }
    }
    hits.sort((a, b) => b[1] - a[1] || (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0));
    for (const [id, score] of hits) {
        yield new QueryEvent(QueryEventKind.Found, -1, new Found(id, score));
    }
    yield new QueryEvent(QueryEventKind.Stats, -1, undefined);
}

export class Search extends Stepper {}

function* exportSteps() {
    const { buckets } = yield* loadIndex(ExportEvent, ExportEventKind.Load);
    for (const b of [...buckets.keys()].sort((x, y) => x - y)) {
        for (const [id, attrs] of buckets.get(b)) {
            yield new ExportEvent(ExportEventKind.Entry, -1, new Entry(id, attrs));
        }
    }
}

export class Export extends Stepper {}

function* cleanupSteps() {
    const manifest = yield* loadManifest(CleanupEvent, CleanupEventKind.Load);
    if (manifest.obsolete.length > 0) {
        for (const id of manifest.obsolete) {
            yield new CleanupEvent(CleanupEventKind.Release, id, undefined);
        }
        const next = { ...manifest, obsolete: [] };
        yield new CleanupEvent(CleanupEventKind.Save, MANIFEST_ID, { cached: new Cached({ manifest: next }, undefined) });
    }
    // Every blob still in use, the manifest included even before it is first saved. The caller
    // deletes stored blobs that are not among them.
    yield new CleanupEvent(CleanupEventKind.Tracked, MANIFEST_ID, undefined);
    for (const id of Object.values(manifest.buckets)) {
        yield new CleanupEvent(CleanupEventKind.Tracked, id, undefined);
    }
}

export class Cleanup extends Stepper {}

export class Engine {
    constructor(config) {
        this._config = config ?? new ProcessorConfig();
        this._locked = false;
        this._freed = false;
    }
    static builder() {
        return new EngineBuilder();
    }
    _live() {
        if (this._freed) {
            throw new Error('null pointer passed to rust');
        }
    }
    _unlock() {
        this._locked = false;
    }
    /** An exclusive writer, or undefined while another write or cleanup holds the lock. */
    write() {
        this._live();
        if (this._locked) {
            return undefined;
        }
        this._locked = true;
        return new Write(this);
    }
    query() {
        this._live();
        return new Query(this);
    }
    export() {
        this._live();
        return new Export(exportSteps());
    }
    /** A cleanup pass, or undefined while a write holds the lock. */
    cleanup() {
        this._live();
        if (this._locked) {
            return undefined;
        }
        this._locked = true;
        return new Cleanup(cleanupSteps(), () => this._unlock());
    }
    free() {
        this._freed = true;
    }
}
