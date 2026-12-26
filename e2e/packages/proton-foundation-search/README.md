# Drop-in for `@proton/proton-foundation-search`

Proton Drive's web client searches file names in the browser. A SharedWorker decrypts the names
it already has, indexes them with Proton's search engine (Rust compiled to WASM), and keeps the
index in IndexedDB, encrypted with an AES-GCM key that is itself wrapped with the user's OpenPGP
key. The server only serves the usual listing calls; it never sees a name or a query.

That engine is published only on Proton's own registry (`pkg.protontech.ch`), which is not
reachable from every network. This package implements, in plain JavaScript, the part of its API
that Drive uses, with the same behaviour, so the client can be built without it and search still
works the same way: in the browser, end to end.

## Status

- Drive's own search test suite (`applications/drive/src/app/modules/search`, 51 files, 793
  tests, at the WebClients commit in `../../webclients.lock`) passes against this package: 792
  pass and the one `it.fails` (a gap Proton documents in its engine) fails as expected. Those
  tests drive the real indexer, blob store, cleanup and query code with this engine underneath.
- `../../tests/search.spec.ts` builds the real client with this package and searches in it.
- `test/drive.test.mjs` (`node --test`) is a standalone copy of the main query cases, so the
  package can be checked without a WebClients checkout.

## What Drive uses, and how it maps

| Drive code | API |
| --- | --- |
| `IndexRegistry` | `init()`, `setPanicHook()`, `Engine.builder()...build()`, `ProcessorConfig`, `TextIndex`, `TrigramCache`, `engine.free()` |
| `IndexWriter` | `engine.write()`, `Document`, `Value.tag/text/bool/int`, `Write.insert/remove/commit/free`, `Execution.next/free`, `WriteEvent` (`Load`, `Save`, `Stats`) |
| `IndexReader`, `SearchQueryExecutor`, `NodeTreeIndexPopulator` | `engine.query()`, `Query.withStructuredExpression`, `Expression.attr/and/or`, `Func.Equals/Matches/LessThan`, `TermValue.text/int/bool/wild/then/wildcard`, `QueryEvent` (`Load`, `Found`, `Stats`) |
| `IndexBlobStore` | `event.id/send/sendCached/sendEmpty/recv`, `Cached.serialize/priority/free`, `SerDes.Cbor` |
| `exportEntries`, cleanup tasks | `engine.export()`, `Entry.identifier/attributes/attribute`, `engine.cleanup()`, `CleanupEvent` (`Load`, `Save`, `Release`, `Tracked`) |

Query semantics, as Drive's tests pin them down:

- `Func.Equals` with a pattern (`TermValue.wild().then('x').wildcard()`) is a glob over the raw,
  case-exact value. Literals are taken verbatim, so a `*` in a file name is just a `*`. Drive
  lowercases names into the `filenameTag` attribute itself.
- Text attributes are also split into words on anything that is not a letter or a digit; a
  condition matches the whole value or one of its words.
- `Func.Matches` with a text term on a text attribute is fuzzy: Dice similarity of padded
  character trigrams, accents removed, cut-off 0.75 (whole value, or every query word against some
  value word). It is case-sensitive, as the engine is with `withCaseInsensitive(false)`.
- `and` scores the lower side, `or` the higher; results come out best first. A query with no
  expression matches nothing.

Storage: blob 0 is a manifest; documents are spread over 8 bucket blobs by a hash of their id. A
write saves the buckets it changed under new ids and then the manifest, and lists the replaced
ids as obsolete; the next cleanup releases them. So an interrupted write leaves the old index
intact, and a query that is still reading old blobs keeps them until it is done. The blobs are
JSON in this package's own format: an index written by Proton's engine is not readable here (and
the reverse), and Drive rebuilds the index when that happens.

## Using it

`../../scripts/build-client.sh` and `web/build.sh` (through `web/build-deps.sh`) always use it:
`../../scripts/replace-unpublished-deps.mjs` copies this directory into the WebClients checkout
and points Drive's dependency at it (`link:`), in `package.json` and in `pnpm-lock.yaml`.

`proton_foundation_search_bg.wasm` is an empty file. Drive's test setup resolves that path to
hand the bytes to `initSync()`, which ignores them here.
