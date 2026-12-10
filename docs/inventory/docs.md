# Proton Docs client API inventory

Every backend call made by Proton's open-source Docs and Sheets web client, the real-time collaboration protocol, and how this server implements them.

## Sources and method

| Source | Version read |
|---|---|
| `ProtonMail/WebClients`: `applications/docs`, `applications/docs-editor`, `packages/docs-core`, `packages/docs-shared`, `packages/docs-proto` | commit `90196cf3` (the commit `e2e/webclients.lock` pins) |

1. The Docs API is described in one place: the route builders in `packages/docs-core/lib/Api/Routes/` (`DocsApiPrivateRouteBuilder`, `DocsApiPublicRouteBuilder`, `DocsApiRouteBuilder`). `tools/inventory/extract_web_routes.py` was run over every file in the Docs packages and apps; the builders' relative URLs were then expanded by hand with their base paths.
2. The remaining `url:` hits were read one by one: `useCreateDocumentNode.ts` (document creation through `drive/v2`), `getRecentDocuments.ts`, the image proxy (`forgeImageURL`, `core/v4/images`) and the websocket URL (`Realtime/getWebSocketServerURL.ts`).
3. The relay protocol comes from `packages/docs-proto` (the generated Protocol Buffers classes, the event and close-code enums) and from the client's handling of it in `Realtime/WebsocketConnection.ts`, `Services/Websockets/WebsocketService.ts` and `RealtimeController/RealtimeController.ts`.
4. Request and response shapes come from `packages/docs-core/lib/Api/Types` and `Api/Requests`.

Nothing here was verified against a running client yet.

### Two engines

The text editor has two engines. **v0** (`packages/docs-core`, all open source) and **v1** ("doc2"), built on `@proton-docs/realtime-sdk`, which is published only on Proton's own registry and whose source is not in WebClients. The client picks v1 only when the feature flag `DocsRealtimeSdkEnabled` is on (`applications/docs/src/app/utils/engine.ts`). Sheets always use v0. This server does not turn that flag on, so every document opens on v0, and this inventory covers v0. v1 also uses the Docs API through `createDocsApiFetch`, but its exact calls cannot be read from source.

### Sheets

The server answers Sheets the same as documents (`DocumentType` 2, media type `application/vnd.proton.sheet`), but no build of the web client can open one, so `GET /feature/v2/frontend` turns on Proton's kill switch `DocsSheetsDisabled`: Drive then hides "New spreadsheet" and does not open sheets in Docs, and Docs creates none.

The spreadsheet editor is not open source:

- Since WebClients `cdbdcb49` (2026-11-09) `applications/docs-editor` loads it only from `@proton-docs/sheets-editor`, on Proton's private registry (`pkg.protontech.ch`). The web build replaces that package with a stub (`e2e/scripts/stub-docs-deps.mjs`) that throws.
- Before that, the in-tree editor (`applications/docs-editor/src/app/Containers/Spreadsheet`) imported `@rowsncolumns/*` from `vendor/rowsncolumns`, Proton's fork of the Rows n' Columns spreadsheet, which has never been in the public repository (since `09cf8226`, 2025-05-27). The `@rowsncolumns/*` packages on npm are commercial: without a license key they may be used only for evaluation, not in production.

So Sheets can come back only with Proton's package or a Rows n' Columns license.

Spreadsheets came back another way: Drive's "New spreadsheet" now makes an .xlsx file that opens in vaultdrive's office editor, ONLYOFFICE running entirely in the browser and still end-to-end encrypted (web/office/README.md). Proton Sheets stays switched off.

Besides the routes below, the Docs app signs in and loads node keys and metadata like the Drive web app, through the account routes and the Drive SDK, which are already in `web-account-api.txt` and `drive-api.txt`.

## Routes

`docs/inventory/docs-api.txt` lists 35 routes. `{base}` is `/docs/volumes/{volumeID}/documents/{linkID}` for signed-in users, and `{public}` is `/docs/urls/{token}/documents/{linkID}` for visitors of a public link (they send the public-link session's `x-pm-uid` and `Authorization`).

| Route | Signed in | Public | Body | Answer |
|---|---|---|---|---|
| `GET /docs/recent` | yes | | | `RecentDocuments: [{VolumeID, LinkID, LastOpenTime, ContextShareID, AncestorIDs}]` |
| `GET .../meta` | yes | yes | | `Document: {VolumeID, LinkID, CommitIDs, CreateTime, ModifyTime}`. The client loads only the last commit ID. |
| `GET .../commits/{commitID}` | yes | yes | | raw `Commit` protobuf |
| `POST .../seed-initial-commit` | yes | | raw `Commit` protobuf | `{CommitID, LinkID, VolumeID}` |
| `POST .../lock` | yes | | `{FetchCommitID}` | raw `SquashLock` protobuf |
| `POST .../unlock` | yes | | `{LockID}` | empty |
| `PUT .../commits/{commitID}/squash` | yes | | raw `SquashCommit` protobuf | `{CommitID}` |
| `POST .../tokens` | yes | yes | `{LastCommitID}` | `ValetToken: {Token, RtsApiUrl, Preferences: [{Name: "IncludeDocumentName", Value}]}`, or code `250000` when `LastCommitID` is not the latest commit |
| `GET .../threads` | yes | yes | | `CommentThreads: [threadID]` |
| `POST .../threads` | yes | yes | `{Mark, Type, Comment: {Type, Content, AuthorEmail, DocumentName}}` | `CommentThread` |
| `GET .../threads/{threadID}` | yes | yes | | `CommentThread` |
| `POST .../threads/{threadID}` | yes | yes | `{Type, Content, ParentCommentId, AuthorEmail, DocumentName}` | `Comment` |
| `DELETE .../threads/{threadID}` | yes | yes | | |
| `PUT .../threads/{threadID}/resolve`, `/unresolve` | yes | yes | | |
| `PUT .../threads/{threadID}/suggestion/{accept,reject,reopen}` | yes | yes | | |
| `PUT .../threads/{threadID}/comments/{commentID}` | yes | yes | `{Content, AuthorEmail}` | `Comment` |
| `DELETE .../threads/{threadID}/comments/{commentID}` | yes | yes | | |
| `POST /drive/v2/volumes/{volumeID}/documents` | yes | | the draft file fields plus `ManifestSignature`, `DocumentType` (1 doc, 2 sheet) | `Document: {LinkID}` |
| `POST /drive/v2/volumes/{volumeID}/links` | yes | | `{LinkIDs}` | used to unlock the parent's keys before creating a document |
| `GET /core/v4/images?Url=&UID=` | yes | | | the image proxy, for images pasted by URL. **Not implemented** (see below). |
| `GET /websockets?token=&appversion=` | | | websocket | the relay |

`CommentThread` is `{CommentThreadID, CreateTime, ModifyTime, Mark, Comments, State, Type}` with `State` 1 active, 2 resolved, 4 accepted, 5 rejected, and `Type` 1 comment, 2 suggestion. `Comment` is `{CommentID, CreateTime, ModifyTime, Content, Author, AuthorEmail, ParentCommentID, Comments, Type}`.

Error codes the client acts on: `250000` CommitIdOutOfSync (refetch the document), `250004` NeedsReadonlyMode, `2011` InsufficientPermissions.

## The document model

- A document is a Drive file link with media type `application/vnd.proton.doc` or `application/vnd.proton.sheet`, created with an empty committed revision. Its content is not in Drive blocks.
- The content is a list of **document updates** (Yjs updates for docs), each encrypted by the client with the document's content session key: `DocumentUpdate{encryptedContent=1, version=2, timestamp=3, authorAddress=4, uuid=5}`.
- A **commit** is the whole document: `Commit{updates=1: DocumentUpdateArray{documentUpdates=1}, version=2, lockId=3}`. The client loads the newest commit and then follows the relay.
- **Squashing** (behind the client flags `DocsClientSquashingEnabled` and `SheetsClientSquashingEnabled`): when a commit has more than 500 updates (250 for sheets), a client locks the document, receives `SquashLock{lockId=1, lockExpiration=2, commitId=3, commit=4}`, merges the updates locally and uploads `SquashCommit{lockId=1, commitId=2, commit=3}`.

## The real-time relay (RTS)

**Connecting.** The client asks `POST .../tokens` for a token tied to the commit it loaded, then opens `wss://docs-rts.<domain>/websockets/?token=<token>&appversion=<client id>` with its bare app version as the only websocket subprotocol. The host is derived from the page's own host name (`docs.example.com` becomes `docs-rts.example.com`); `RtsApiUrl` in the token answer is not used. The client decodes the token as a JWT, without checking it, and reads `Permissions` to choose the editor's role (16 admin, 2 write, else viewer).

**Messages** are binary Protocol Buffers:

- Client to server: `ClientMessage{documentUpdatesMessage=2: {updates=2: DocumentUpdateArray}, eventsMessage=3: {events=1}}`.
- Server to client: `ServerMessage{type=1, documentUpdatesMessage=2: {updates=1: DocumentUpdateArray}, eventsMessage=3: {events=1}, acksMessage=4: {acks=1: MessageAck{uuid=1}}}`, with type 0 updates, 1 events, 2 acks.
- `Event{type=1, content=2, version=3, timestamp=4, authorAddress=5}`. Client events are encrypted; the server's own events carry JSON.

**Flow.**

1. On connect the server sends the updates received since the token's commit, then event 15 (ServerIsReadyToAcceptClientMessages, `{connectionId, clientUpgradeRecommended, clientUpgradeRequired}`) and event 13 (ServerHasMoreOrLessGivenTheClientEverythingItHas). The client sends nothing before 15.
2. An editor sends updates; the server stores them, relays them to the others and acknowledges each by uuid, which the client shows as "saved".
3. Events 2 (presence), 7 (comment changed) and 10 (request state) are relayed to the others. The server sends 11 to ask clients to announce their presence. Event 8 asks the server to commit now.
4. The server folds pending updates into a new commit and sends event 9 with `{commitId, volumeId, linkId}`. The client then uses that commit ID for its next token.

**Close codes** the client reacts to: 3000 stale commit (refetch), 3003 unauthorized (no reconnect), 3005 document timeout, 3024 read-only mode required (no reconnect); the full list is in `ConnectionCloseReason.ts`.

## How this server implements it

- `internal/server/docs.go` (routes, commits, locks, tokens, recents), `internal/server/docs_comments.go` (threads), `internal/rts` (protobuf framing, tokens, the relay hub). Tables `doc_commits`, `doc_updates`, `doc_locks`, `doc_threads`, `doc_comments`, `doc_recents`.
- **Ciphertext only.** Updates, commits and comment contents are stored and relayed byte for byte; the server reads only the envelope (field numbers, uuids for acknowledgements). The plain-text `DocumentName` that clients send with comments for e-mail notifications is dropped, and `IncludeDocumentName` is answered with `false`.
- **Updates are durable before they are acknowledged**: each one is written to `doc_updates` first. The relay commits them after 30 seconds, after 100 updates, when the last editor leaves, on event 8, and when someone loads the document's meta. A commit is the previous commit's updates plus the pending ones. Only the newest three commits are kept, because clients only load the newest.
- **Tokens** are HS256 JWTs with `VolumeID`, `LinkID`, `CommitID`, `Permissions`, and the user or public link, valid for five minutes to open a connection. Holders without write permission may follow along; if they send an update the connection is closed with 3024.
- **Locks** last ten minutes. The relay does not commit while a document is locked; updates keep arriving and are committed after the squash or unlock.
- **Comments.** Creating or changing comments needs write permission. A signed-in author's `AuthorEmail` must be one of their own addresses. An anonymous public-link visitor cannot prove an address, so none is stored for them and they can edit and delete only comments from their own link session. Admins may delete any comment or thread; others only their own.
- **Deleting** a document link removes its Docs data.
- **The relay host.** The client connects to `docs-rts.<the Docs app's domain>`, path `/websockets`. Point that name at this server (the Caddy config can serve it like the API). The relay accepts any origin, because the token, not a cookie, authenticates.

## Not implemented

- `GET /core/v4/images`, the image proxy. It fetches arbitrary URLs from the server, which needs SSRF protection before it can be offered. Without it, pasting an image by URL fails; uploading images works.
- Notification e-mails for comments.
- The v1 engine (`@proton-docs/realtime-sdk`), whose calls are not in the open source.
- The relay checks permissions when a token is issued, not again while a connection stays open.
