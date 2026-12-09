// Types for the drop-in. They follow the shape of the wasm-bindgen classes Drive imports from
// Proton's @proton/proton-foundation-search 2.0.0-rc1, as far as Drive uses them.

export interface InitOutput {
    readonly memory: { readonly buffer: ArrayBufferLike };
}
export default function init(moduleOrPath?: unknown): Promise<InitOutput>;
export function initSync(module?: unknown): InitOutput;
export function setPanicHook(): void;

export enum SerDes {
    Cbor = 0,
    Json = 1,
}
export enum TrigramCache {
    Disabled = 0,
    Enabled = 1,
}
export enum Func {
    Equals = 0,
    Matches = 1,
    LessThan = 2,
    LessThanOrEqual = 3,
    GreaterThan = 4,
    GreaterThanOrEqual = 5,
}
export enum WriteEventKind {
    Load = 0,
    Save = 1,
    Stats = 2,
}
export enum QueryEventKind {
    Load = 0,
    Found = 1,
    Stats = 2,
}
export enum ExportEventKind {
    Load = 0,
    Entry = 1,
}
export enum CleanupEventKind {
    Load = 0,
    Save = 1,
    Release = 2,
    Tracked = 3,
}

export class Value {
    private constructor();
    static tag(value: string): Value;
    static text(value: string): Value;
    static bool(value: boolean): Value;
    static int(value: bigint | number): Value;
    free(): void;
}

export class Document {
    constructor(identifier: string);
    addAttribute(name: string, value: Value): Document;
    free(): void;
}

export class TermValue {
    private constructor();
    static text(value: string): TermValue;
    static int(value: bigint | number): TermValue;
    static bool(value: boolean): TermValue;
    static wild(): TermValue;
    then(literal: string): TermValue;
    wildcard(): TermValue;
    free(): void;
}

export class Expression {
    private constructor();
    static attr(name: string, func: Func, term: TermValue): Expression;
    and(other: Expression): Expression;
    or(other: Expression): Expression;
    not(): Expression;
    free(): void;
}

export class Cached {
    private constructor();
    serialize(serdes: SerDes): Uint8Array;
    priority(): number;
    free(): void;
}

interface BlobEvent<K> {
    kind(): K;
    id(): number;
    send(serdes: SerDes, bytes: Uint8Array): Cached;
    sendCached(cached: Cached): void;
    sendEmpty(): void;
    free(): void;
}

export interface Stats {
    readonly documents: number;
    free(): void;
}
export interface Score {
    value(): number;
    free(): void;
}
export interface Found {
    identifier(): string;
    score(): Score;
    free(): void;
}
export interface EntryValue {
    value(): string | number | boolean;
    free(): void;
}

export class Entry {
    private constructor();
    identifier(): string;
    attributes(): string[];
    attribute(name: string): EntryValue[];
    free(): void;
}

export class WriteEvent implements BlobEvent<WriteEventKind> {
    private constructor();
    kind(): WriteEventKind;
    id(): number;
    send(serdes: SerDes, bytes: Uint8Array): Cached;
    sendCached(cached: Cached): void;
    sendEmpty(): void;
    recv(): Cached;
    stats(): Stats;
    free(): void;
}
export class QueryEvent implements BlobEvent<QueryEventKind> {
    private constructor();
    kind(): QueryEventKind;
    id(): number;
    send(serdes: SerDes, bytes: Uint8Array): Cached;
    sendCached(cached: Cached): void;
    sendEmpty(): void;
    found(): Found | undefined;
    free(): void;
}
export class ExportEvent implements BlobEvent<ExportEventKind> {
    private constructor();
    kind(): ExportEventKind;
    id(): number;
    send(serdes: SerDes, bytes: Uint8Array): Cached;
    sendCached(cached: Cached): void;
    sendEmpty(): void;
    entry(): Entry | undefined;
    free(): void;
}
export class CleanupEvent implements BlobEvent<CleanupEventKind> {
    private constructor();
    kind(): CleanupEventKind;
    id(): number;
    send(serdes: SerDes, bytes: Uint8Array): Cached;
    sendCached(cached: Cached): void;
    sendEmpty(): void;
    recv(): Cached;
    free(): void;
}

export class Execution {
    private constructor();
    next(): WriteEvent | undefined;
    free(): void;
}
export class Search {
    private constructor();
    next(): QueryEvent | undefined;
    free(): void;
}
export class Export {
    private constructor();
    next(): ExportEvent | undefined;
    free(): void;
}
export class Cleanup {
    private constructor();
    next(): CleanupEvent | undefined;
    free(): void;
}

export class Write {
    private constructor();
    insert(document: Document): void;
    remove(identifier: string): void;
    commit(): Execution;
    free(): void;
}

export class Query {
    private constructor();
    withStructuredExpression(expression: Expression): Query;
    search(): Search;
    free(): void;
}

export class ProcessorConfig {
    constructor();
    withMaxLength(length: number): ProcessorConfig;
    withCaseInsensitive(caseInsensitive: boolean): ProcessorConfig;
    free(): void;
}

export class TextIndex {
    constructor();
    withMaximumTokenBucketSize(size: number): TextIndex;
    withTrigramCache(cache: TrigramCache): TextIndex;
    free(): void;
}

export class EngineBuilder {
    private constructor();
    withBuiltinProcessor(config: ProcessorConfig): EngineBuilder;
    withDefaultIndices(): EngineBuilder;
    withTextIndex(index: TextIndex): EngineBuilder;
    build(): Engine;
}

export class Engine {
    private constructor();
    static builder(): EngineBuilder;
    write(): Write | undefined;
    query(): Query;
    export(): Export;
    cleanup(): Cleanup | undefined;
    free(): void;
}
