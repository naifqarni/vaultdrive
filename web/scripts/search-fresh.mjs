#!/usr/bin/env node
// Drive search that keeps up with the person using it. Drive indexes file names in the browser
// (e2e/packages/proton-foundation-search); the server never sees a name or a query. Upstream,
// three things made search look broken right after a change:
//
//   1. A search run while the index was still being built or updated said "No results found",
//      and stayed that way: the results were never looked up again once indexing caught up.
//      Now the empty page says search is still being prepared (with the indexing progress), and a
//      search on screen runs again whenever the index changes under it.
//   2. New, renamed, moved or trashed files reached the index only on the next 30-second poll of
//      the volume's events, then waited out a 5-second debounce and a 60-second minimum between
//      two index updates: a renamed file could take 90 seconds to be found by its new name.
//      Now an action in Drive (the same local events Drive's own file list reacts to: upload,
//      rename, move, trash, restore, delete, new folder, copy) has Drive poll the volume's events
//      at once, in every open Drive tab, and an index update follows within about a second. The
//      30-second poll stays for changes made elsewhere.
//   3. The minimum gap between two index updates is 5 seconds instead of 60. Proton keeps it
//      long because its engine's commits slow down on large indexes; ours writes only the
//      buckets a change touched (e2e/packages/proton-foundation-search/README.md).
//
// Nothing here changes what the server sees: the event fetches are the same calls Drive already
// makes every 30 seconds, made earlier, and the nudge between tabs is a same-origin BroadcastChannel that
// carries no names or IDs. Each patch is skipped with a warning when the upstream code moved.
//
// Usage: node search-fresh.mjs <path-to-WebClients>
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const root = process.argv[2];
if (!root) {
    console.error('usage: search-fresh.mjs <path-to-WebClients>');
    process.exit(2);
}

let applied = 0;
let missed = 0;
const patch = (file, from, to, what) => {
    let text;
    try {
        text = readFileSync(join(root, file), 'utf8');
    } catch {
        return; // not in this checkout (the Docs pin has no Drive app)
    }
    if (text.includes(to)) {
        return; // patched already
    }
    if (!text.includes(from)) {
        console.warn(`search-fresh: ${file}: ${what} not patched, the code changed`);
        missed++;
        return;
    }
    writeFileSync(join(root, file), text.replace(from, to));
    applied++;
};

const search = 'applications/drive/src/app/modules/search/internal';
const view = 'applications/drive/src/app/sections/search/searchView';

// --- 3. Shorter waits between index updates ------------------------------------------------------
patch(
    `${search}/worker/indexer/TreeSubscriptionRegistry.ts`,
    'const INCREMENTAL_UPDATE_DEBOUNCE_MS = 5_000;',
    'const INCREMENTAL_UPDATE_DEBOUNCE_MS = 750; // vaultdrive: web/scripts/search-fresh.mjs',
    'incremental update debounce'
);
patch(
    `${search}/worker/indexer/TreeSubscriptionRegistry.ts`,
    'const INCREMENTAL_UPDATE_MIN_INTERVAL_MS = 60_000;',
    'const INCREMENTAL_UPDATE_MIN_INTERVAL_MS = 5_000; // vaultdrive: web/scripts/search-fresh.mjs',
    'incremental update minimum interval'
);

// --- 2. Fetch the volume's events at once after an action in Drive -------------------------------
// Upstream, the search indexer listens to the My files events that Drive's BusDriver polls for the
// app every 30 seconds (SearchEventsBridge). After a local action Drive now asks that same poll to
// run at once (BusDriver.pollSdkEventsMyUpdatesNow, the call behind Drive's own "refresh" in the
// sidebar), so the change reaches the index within about a second. Other Drive tabs are told over
// a same-origin BroadcastChannel and poll too. The poll coalesces calls already running.
patch(
    `${search}/mainThread/MainThreadBridge.ts`,
    `import { ValidationError } from '@proton/drive/sdk';`,
    `import { ValidationError } from '@proton/drive/sdk';
import { BusDriverEventName, getBusDriver } from '@proton/drive/modules/busDriver';`,
    'bus driver imports'
);
// Only actions taken here go through BusDriver.emit; the events its poll turns into the same bus
// events do not. Nudging on emit alone keeps a poll from setting off another one.
patch(
    'packages/drive/modules/busDriver/internal/BusDriver.ts',
    `        await wait(500);

        await this.emitInternal(event, driveClient);
    }
`,
    `        await wait(500);

        await this.emitInternal(event, driveClient);
        // vaultdrive (web/scripts/search-fresh.mjs): tell who asked that a local action happened.
        for (const listener of this.vdLocalEmitListeners) {
            try {
                listener(event.type);
            } catch {}
        }
    }

    private vdLocalEmitListeners = new Set<(type: BusDriverEventName) => void>();

    /** vaultdrive: called after each event emitted for an action taken in this tab. */
    onLocalEmit(listener: (type: BusDriverEventName) => void): () => void {
        this.vdLocalEmitListeners.add(listener);
        return () => this.vdLocalEmitListeners.delete(listener);
    }
`,
    'local emit hook'
);
patch(
    `${search}/mainThread/MainThreadBridge.ts`,
    `const SEARCH_EVENTS_CONSUMER_ID = 'search';
`,
    `const SEARCH_EVENTS_CONSUMER_ID = 'search';

// vaultdrive (web/scripts/search-fresh.mjs): same-origin channel on which every Drive tab says
// "something changed, fetch the events now". It carries nothing else.
const VD_SEARCH_NUDGE_CHANNEL = 'vaultdrive-drive-search-nudge';
const VD_NUDGE_DELAY_MS = 300;

// Local actions that change names or where files are, the ones Drive's own lists react to.
const VD_NUDGE_EVENTS = [
    BusDriverEventName.CREATED_NODES,
    BusDriverEventName.RENAMED_NODES,
    BusDriverEventName.MOVED_NODES,
    BusDriverEventName.TRASHED_NODES,
    BusDriverEventName.RESTORED_NODES,
    BusDriverEventName.DELETED_NODES,
    BusDriverEventName.UPDATED_NODES,
];

let vdNudgeTimer: ReturnType<typeof setTimeout> | undefined;
let vdSendTimer: ReturnType<typeof setTimeout> | undefined;
const vdPollSoon = () => {
    if (vdNudgeTimer) {
        return;
    }
    // Drive waits 500 ms before telling its own lists, so the change is committed by now; a short
    // delay more gathers a burst (a folder upload) into one fetch.
    vdNudgeTimer = setTimeout(() => {
        vdNudgeTimer = undefined;
        getBusDriver()
            .pollSdkEventsMyUpdatesNow()
            .catch((error: unknown) => Logger.warn(\`SearchEventsBridge: early poll failed (\${error})\`));
    }, VD_NUDGE_DELAY_MS);
};
let vdNudgeSourcesStarted = false;
const vdStartNudgeSources = () => {
    if (vdNudgeSourcesStarted) {
        return;
    }
    vdNudgeSourcesStarted = true;
    let channel: BroadcastChannel | undefined;
    try {
        channel = new BroadcastChannel(VD_SEARCH_NUDGE_CHANNEL);
        channel.onmessage = () => vdPollSoon();
    } catch {
        // No BroadcastChannel: only this tab's own actions hurry its polls.
    }
    try {
        const nudgeEvents = new Set<BusDriverEventName>(VD_NUDGE_EVENTS);
        getBusDriver().onLocalEmit((type) => {
            if (nudgeEvents.has(type)) {
                vdPollSoon();
                // One message per burst of local actions; the other tabs gather theirs the same way.
                if (!vdSendTimer) {
                    channel?.postMessage(1);
                    vdSendTimer = setTimeout(() => {
                        vdSendTimer = undefined;
                    }, VD_NUDGE_DELAY_MS);
                }
            }
        });
    } catch (error) {
        Logger.warn(\`SearchEventsBridge: no local Drive events, polling only (\${error})\`);
    }
};
`,
    'early poll after local actions'
);
patch(
    `${search}/mainThread/MainThreadBridge.ts`,
    `        Logger.info(\`SearchEventsBridge: subscribing to tree events for scope \${treeEventScopeId}\`);`,
    `        Logger.info(\`SearchEventsBridge: subscribing to tree events for scope \${treeEventScopeId}\`);
        // Every Drive tab listens for its own actions and tells the others (search-fresh.mjs).
        vdStartNudgeSources();`,
    'start the early polls with the search'
);

// --- 1. "Still preparing search", and look again once indexing settles ---------------------------
patch(
    `${view}/type.ts`,
    `    isIndexPartial: boolean;
};`,
    `    isIndexPartial: boolean;
    isIndexing: boolean;
};`,
    'isIndexing in the view model'
);
// The worker sends a new list of populator statuses after each change to the index (the initial
// walk's progress and every incremental update), and only then: that is the "index changed" signal.
patch(
    `${search}/hooks/useSearchModule.tsx`,
    `          // Whether the user has opted in to the search experience.
          isUserOptIn: boolean;`,
    `          // vaultdrive (search-fresh.mjs): changes identity each time the index changes.
          indexRevision: unknown;
          // Whether the user has opted in to the search experience.
          isUserOptIn: boolean;`,
    'index revision in the module type'
);
patch(
    `${search}/hooks/useSearchModule.tsx`,
    `            isUserOptIn: searchModuleState.isUserOptIn,`,
    `            indexRevision: searchModuleState.indexPopulatorStatuses,
            isUserOptIn: searchModuleState.isUserOptIn,`,
    'index revision in the module'
);
patch(
    `${view}/hooks/useSearchViewModel.ts`,
    `    const isReady = searchModule.isAvailable && searchModule.isSearchable;
`,
    `    const isReady = searchModule.isAvailable && searchModule.isSearchable;
    const isIndexing = searchModule.isAvailable ? searchModule.isIndexing : false;
    const indexRevision = searchModule.isAvailable ? searchModule.indexRevision : undefined;

    // vaultdrive (web/scripts/search-fresh.mjs): when the index changes under a search on screen
    // (an upload, a rename, the initial walk going on), run the search again, so a file that was
    // still on its way in shows up without searching again. Coalesced to one run a second.
    const lastRevisionRef = useRef(indexRevision);
    const rerunTimerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
    useEffect(() => {
        if (indexRevision === lastRevisionRef.current) {
            return;
        }
        lastRevisionRef.current = indexRevision;
        if (!isReady || rerunTimerRef.current) {
            return;
        }
        rerunTimerRef.current = setTimeout(() => {
            rerunTimerRef.current = undefined;
            void doSearch();
        }, 1_000);
    }, [indexRevision, isReady, doSearch]);
    useEffect(() => () => clearTimeout(rerunTimerRef.current), []);
`,
    'search again when the index changes'
);
patch(
    `${view}/hooks/useSearchViewModel.ts`,
    `        isIndexPartial: searchModule.isAvailable ? searchModule.isIndexPartial : false,
    };`,
    `        isIndexPartial: searchModule.isAvailable ? searchModule.isIndexPartial : false,
        isIndexing,
    };`,
    'isIndexing returned'
);
patch(
    `${view}/index.tsx`,
    `        indexingProgress,
        isIndexPartial,
    } = searchModel;`,
    `        indexingProgress,
        isIndexPartial,
        isIndexing,
    } = searchModel;`,
    'isIndexing in the view'
);
patch(
    `${view}/index.tsx`,
    `        return <NoSearchResultsView isIndexPartial={isIndexPartial} />;`,
    `        return (
            <NoSearchResultsView
                isIndexPartial={isIndexPartial}
                isIndexing={isIndexing}
                indexingProgress={indexingProgress}
            />
        );`,
    'indexing state for the empty page'
);
patch(
    `${view}/NoSearchResultsView.tsx`,
    `type Props = {
    isIndexPartial?: boolean;
};

export const NoSearchResultsView = ({ isIndexPartial = false }: Props) => {`,
    `import type { IndexingProgress } from '../../../modules/search';
import { formatIndexingProgress, hasIndexedAnything } from '../formatIndexingProgress';

type Props = {
    isIndexPartial?: boolean;
    isIndexing?: boolean;
    indexingProgress?: IndexingProgress;
};

export const NoSearchResultsView = ({ isIndexPartial = false, isIndexing = false, indexingProgress }: Props) => {
    // vaultdrive (web/scripts/search-fresh.mjs): while files are still being indexed, an empty
    // result says so instead of "No results found"; the search runs again when indexing settles.
    if (isIndexing) {
        const progress =
            indexingProgress && hasIndexedAnything(indexingProgress)
                ? formatIndexingProgress(indexingProgress, false)
                : null;
        return (
            <DriveEmptyView
                image={noResultSearchSvg}
                title={c('Title').t\`Still preparing search\`}
                subtitle={[
                    c('Info').t\`Your files are being indexed on this device. Results will appear here as soon as it finishes.\`,
                    progress,
                ]}
                dataTestId="search-still-indexing"
            ></DriveEmptyView>
        );
    }
`,
    '"still preparing search" page'
);

if (missed > 0) {
    // A half-applied set would leave the bridge or the view inconsistent: fail the build.
    console.error(`search-fresh: ${missed} patch(es) did not apply; update web/scripts/search-fresh.mjs for this WebClients pin`);
    process.exit(1);
}
console.log(`search-fresh: ${applied} patches applied`);
