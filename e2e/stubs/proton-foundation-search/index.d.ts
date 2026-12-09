// Loose types for the e2e stub. The client is built without type checking, so these only need
// to resolve.
declare const anyExport: any;
export default function init(): Promise<any>;
export type Cleanup = any;
export type CleanupEvent = any;
export type Entry = any;
export type Execution = any;
export type ExportEvent = any;
export type InitOutput = any;
export type Query = any;
export type QueryEvent = any;
export type Write = any;
export type WriteEvent = any;
export {
    anyExport as Cached,
    anyExport as CleanupEventKind,
    anyExport as Document,
    anyExport as Engine,
    anyExport as ExportEventKind,
    anyExport as Expression,
    anyExport as Func,
    anyExport as initSync,
    anyExport as ProcessorConfig,
    anyExport as QueryEventKind,
    anyExport as SerDes,
    anyExport as setPanicHook,
    anyExport as TermValue,
    anyExport as TextIndex,
    anyExport as TrigramCache,
    anyExport as Value,
    anyExport as WriteEventKind,
};
