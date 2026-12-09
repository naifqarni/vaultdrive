// Stand-in for @proton/proton-foundation-search, the WASM full-text search engine Drive's
// in-browser search uses. The real package is published only on pkg.protontech.ch. The rig
// installs this stub when E2E_STUB_UNPUBLISHED=1 (see scripts/stub-unpublished-deps.mjs).
//
// init() rejects, so Drive's search worker fails to start and search is unavailable; the client
// already handles that case. Nothing else in Drive depends on this package. Every other export
// throws if it is ever used, so a silent wrong result is impossible.
const unavailable = (name) => {
    const fail = () => {
        throw new Error(`@proton/proton-foundation-search is stubbed in the e2e rig (${name})`);
    };
    return new Proxy(function () {}, { get: (_t, p) => (p === 'prototype' ? {} : fail), apply: fail, construct: fail });
};

export default function init() {
    return Promise.reject(new Error('@proton/proton-foundation-search is stubbed in the e2e rig'));
}
export const initSync = unavailable('initSync');
export const setPanicHook = () => {};

export const Cached = unavailable('Cached');
export const Document = unavailable('Document');
export const Engine = unavailable('Engine');
export const Expression = unavailable('Expression');
export const Func = unavailable('Func');
export const ProcessorConfig = unavailable('ProcessorConfig');
export const SerDes = unavailable('SerDes');
export const TermValue = unavailable('TermValue');
export const TextIndex = unavailable('TextIndex');
export const TrigramCache = unavailable('TrigramCache');
export const Value = unavailable('Value');

export const CleanupEventKind = unavailable('CleanupEventKind');
export const ExportEventKind = unavailable('ExportEventKind');
export const QueryEventKind = unavailable('QueryEventKind');
export const WriteEventKind = unavailable('WriteEventKind');
