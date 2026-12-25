# Server behaviour the clients rely on

The request and response shapes are in [inventory/](inventory/). This page covers the other half of compatibility: the rules that the types don't show. That means which `Code` values clients branch on, which HTTP statuses they retry, how they page and poll, and what state transitions they assume. Each rule below was read out of the open-source clients' handling code.

**How to read a rule.** **Confirmed** means the cited code literally shows the behaviour, for example a client constant, an enum value, or a branch on a code. **Inferred** means the rule is the server behaviour that the client handling implies but does not state, for example "the server should check the verification token". There are 99 confirmed and 4 inferred rules. Where clients disagree, the rule states the strictest combination, because a server has to satisfy all of them at once.

**Citations.** Every source link points to the exact line at the pinned commit below. A script checked each cited line against the file text before this page was written, so every link resolves to the line quoted in the check. `sdk` links point into the official SDK. Most go to the TypeScript client in `client/js/src/internal/`, which the web app and the newer mobile apps use; some go to the C# client in `client/cs/`.

| Label | Repository | Commit | Date |
|---|---|---|---|
| sdk | [ProtonDriveApps/sdk](https://github.com/ProtonDriveApps/sdk) | `f62d64338074` | 2026-12-02 |
| web | [ProtonMail/WebClients](https://github.com/ProtonMail/WebClients) | `90196cf3ca48` | 2026-12-09 |
| android | [ProtonDriveApps/android-drive](https://github.com/ProtonDriveApps/android-drive) | `51fa6fe59ee3` | 2026-11-27 |
| windows | [ProtonDriveApps/windows-drive](https://github.com/ProtonDriveApps/windows-drive) | `123f65d8aa23` | 2026-10-29 |
| go-proton-api | [ProtonMail/go-proton-api](https://github.com/ProtonMail/go-proton-api) | `c1213d030749` | 2026-12-02 |
| api-bridge | [henrybear327/Proton-API-Bridge](https://github.com/henrybear327/Proton-API-Bridge) | `4ab06a053b20` | 2025-01-27 |

The web checkout was sparse: `applications/drive`, `packages/drive` and the relevant parts of `packages/shared`. The Windows and Android apps call the SDK as a compiled package, so their own trees only show what they add on top: retries, quota pre-checks, event handling and sync rules. Proton-API-Bridge builds against a fork of go-proton-api; calls that exist only in that fork (`CreateRevision`, `EmptyTrash`, `CheckAvailableHashes`) are cited from the Bridge's call sites.

## Quick checklist

If only one thing is read, read this. A server that follows these ten points avoids every failure found below that would lock a client out, loop forever, or lose data.

1. Answer business errors with HTTP 422 and a JSON body `{Code, Error, Details?}` with `Content-Type: application/json` and a non-empty `Error`. Never use HTTP 404 or 400 for them. (1.2 to 1.6)
2. Send a correct `Date` header on every response. (1.7)
3. Return HTTP 401 only for an expired access token. Return 400 or 422 from refresh only when the refresh token is really dead. (3.2, 3.3)
4. Rate-limit ordinary API work with HTTP 429 and `Retry-After` as a small integer number of seconds (under 10). Sign-in and password limits are the exception: they answer 422 with code 2028 so that the client stops and shows an error. (4.1, 4.2, 4.6)
5. Never send 5002, 5003, 9001, 10002 or 10003. (2.11)
6. Paging: fill every page, end with an empty page, and on anchor listings end with `More: false` and `AnchorID: null`. (6.1 to 6.4)
7. Events: always return the next cursor in `EventID`, make `More` reach false, keep events oldest first, and send `Refresh` only when history is really gone. (5.2 to 5.5)
8. Name collisions: 2500 with `Details.ConflictLinkID`, plus `ConflictRevisionID` for a committed file or `ConflictDraftRevisionID` and `ConflictDraftClientUID` for an unfinished upload. (7.6)
9. Uploads: expired block token is HTTP 404; re-declaring a block must work; the commit carries no block list. (8.6, 8.7, 8.10)
10. Multi-link replies: HTTP 200, top-level 1001, one `{LinkID, Response: {Code: 1000}}` per requested link, in request order, with no `Error` on success. (9.1 to 9.3)

## Contents

1. [Response envelope and HTTP status](#1-response-envelope-and-http-status)
2. [Error codes clients branch on](#2-error-codes-clients-branch-on)
3. [Sessions and authentication](#3-sessions-and-authentication)
4. [Rate limiting and retries](#4-rate-limiting-and-retries)
5. [Events and polling](#5-events-and-polling)
6. [Pagination and batch limits](#6-pagination-and-batch-limits)
7. [Links, revisions and drafts](#7-links-revisions-and-drafts)
8. [Upload and download block flow](#8-upload-and-download-block-flow)
9. [Trash, restore and permanent delete](#9-trash-restore-and-permanent-delete)
10. [Quotas, volumes and limits](#10-quotas-volumes-and-limits)
11. [Sharing, invitations and public links](#11-sharing-invitations-and-public-links)
12. [Notes on the current server](#notes-on-the-current-server)

## 1. Response envelope and HTTP status

**1.1 Every JSON response carries a numeric `Code`; success is 1000, 1001 or 1002**

**Confirmed.** The SDK throws unless the HTTP status is 2xx and `Code` is 1000 (OK), 1001 (multi-response) or 1002 (accepted, finishing asynchronously). The Windows sync client accepts only 1000 and 1001, and the C# SDK only 1000, on the top-level envelope. Use 1000 for single results and 1001 only on the outer envelope of a `Responses[]` reply; reserve 1002 for truly deferred work.

Source: [sdk: `apiService.ts:200`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/apiService.ts#L200); [sdk: `errorCodes.ts:10`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/errorCodes.ts#L10); [windows: `ApiResponse.cs:9`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Shared/Client/ApiResponse.cs#L9); [sdk: `ApiResponse.cs:7`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Sdk/Api/ApiResponse.cs#L7); [sdk: `ApiResponse.cs:12`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Sdk/Api/ApiResponse.cs#L12)

**1.2 Error body is `{Code, Error, Details?}` and `Error` must be non-empty**

**Confirmed.** Errors are read from `Code` (number), `Error` (message string, not `Message`) and optional `Details` (object). The web client drops `Code` and `Details` entirely when `Error` is missing, so code-based handling silently stops working.

Source: [sdk: `errors.ts:41`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/errors.ts#L41); [web: `apiErrorHelper.ts:31`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/api/helpers/apiErrorHelper.ts#L31); [web: `apiErrorHelper.ts:33`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/api/helpers/apiErrorHelper.ts#L33); [go-proton-api: `response.go:46`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/response.go#L46)

**1.3 Errors must use a non-2xx HTTP status as well as a `Code`**

**Confirmed.** The web and Go clients decide success purely on HTTP status (2xx), while the SDK checks both. An error sent as HTTP 200 with a failing `Code` is invisible to the Go client, and a 4xx with `Code` 1000 is still an error everywhere.

Source: [web: `status.ts:6`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/fetch/status.ts#L6); [go-proton-api: `response.go:118`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/response.go#L118); [sdk: `apiService.ts:200`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/apiService.ts#L200)

**1.4 Use HTTP 422 (or 409) for business errors the client must branch on**

**Confirmed.** The C# SDK parses `Code` and `Details` only on 422 and 409 (400 gets `Code` and `Error` without `Details`); the web client's name-conflict check requires status 422 together with code 2500. The Windows circuit breaker counts 400 as a failure but treats 401, 403, 404, 409 and 422 as healthy. So send expected failures (conflict, not found, quota, permission) as 422.

Source: [sdk: `HttpResponseMessageExtensions.cs:20`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Sdk/Api/Http/HttpResponseMessageExtensions.cs#L20); [sdk: `HttpResponseMessageExtensions.cs:28`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Sdk/Api/Http/HttpResponseMessageExtensions.cs#L28); [web: `isErrorDueToNameConflict.ts:5`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/applications/drive/src/app/utils/isErrorDueToNameConflict.ts#L5); [windows: `OfflineService.cs:114`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Offline/OfflineService.cs#L114)

**1.5 HTTP 404 is never a typed "not found"**

**Confirmed.** The SDK turns any HTTP 404 into a plain `APIHTTPError` and ignores the body, even when the body says 2501. A missing resource must therefore be HTTP 422 with `Code` 2501. Real 404 is reserved for expired block URLs (see section 8).

Source: [sdk: `errors.ts:22`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/errors.ts#L22); [sdk: `errors.ts:58`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/errors.ts#L58)

**1.6 Response `Content-Type` must be exactly `application/json`**

**Confirmed.** The C# SDK and the Windows client parse a body only when its media type is `application/json`, even though they send `Accept: application/vnd.protonmail.api+json` (the JS SDK sends `application/vnd.protonmail.v1+json`). Echoing the vendor type back loses every error code.

Source: [sdk: `HttpResponseMessageExtensions.cs:64`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Sdk/Api/Http/HttpResponseMessageExtensions.cs#L64); [sdk: `HttpRequestHeadersExtensions.cs:7`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Http/HttpRequestHeadersExtensions.cs#L7); [windows: `ApiResponseExtensions.cs:147`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/ApiResponseExtensions.cs#L147); [sdk: `apiService.ts:176`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/apiService.ts#L176)

**1.7 Every response needs a valid `Date` header**

**Confirmed.** The Go client parses `Date` as RFC 1123 on every response and fails the call if it is missing; the web client throws "Could not fetch server time" without `Date` or `x-pm-date`. The value is used as the clock for signature verification, so it must be accurate.

Source: [go-proton-api: `response.go:136`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/response.go#L136); [web: `createApi.ts:244`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/api/createApi.ts#L244)

**1.8 Wire booleans differ by endpoint generation**

**Confirmed.** Legacy and core endpoints encode booleans as integers 0/1 (`More`, `Refresh`, `SyncState`); the Go and Windows clients fail to parse JSON `true`/`false` there. The v2 volume events endpoint and the anchor-paged v2 listings use real JSON booleans. Match the type per endpoint, never mix.

Source: [go-proton-api: `boolean.go:23`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/boolean.go#L23); [windows: `BooleanToIntegerJsonConverter.cs:10`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/BooleanToIntegerJsonConverter.cs#L10); [sdk: `apiService.ts:51`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/apiService.ts#L51); [sdk: `apiService.ts:87`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/apiService.ts#L87)

**1.9 Drive routes live under `drive/`, auth and core beside it; the web app expects `/api` on the same origin**

**Confirmed.** Paths are `drive/...`, `core/v4|v5|v6/...` and `auth/v4/...` relative to the API base. The web client hard-codes the base as `<host>/api`.

Source: [sdk: `ProtonDriveDefaults.cs:7`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/ProtonDriveDefaults.cs#L7); [sdk: `SdkHttpClientFactoryDecorator.cs:27`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Http/SdkHttpClientFactoryDecorator.cs#L27); [web: `sdk.ts:164`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/drive/sdk.ts#L164)

**1.10 Server must answer within the client timeouts**

**Confirmed.** Metadata calls time out after 30 s in the SDK, web and Windows clients; block transfers after 600 s (SDK) or 5 min (Windows); commit after 90 s on Windows.

Source: [sdk: `apiService.ts:15`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/apiService.ts#L15); [sdk: `apiService.ts:20`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/apiService.ts#L20); [windows: `ProtonDrive.config.json:19`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/src/Proton.Drive.App/ProtonDrive.config.json#L19)

**1.11 Send times as Unix seconds to every client, including the Apple apps**

**Confirmed.** The Apple apps decode responses with a `JSONDecoder` that sets only the key strategy, so the few fields typed `Date` (invitation and member `CreateTime`, `ShareURL.CreateTime`, photo `AddedTime`, device times) use Foundation's default and read a number as seconds since 2001-01-01. The Proton API sends Unix seconds there like everywhere else, so the apps already see those dates 31 years late. They only sort by them (newest invitation, device or share first), which an offset does not change; every time the app shows (`CreateTime`, `ModifyTime`, revision times) is a `TimeInterval` turned into a date with `timeIntervalSince1970`. This server therefore sends Unix seconds to every client and does not special-case Apple. What does matter is that these fields are JSON numbers: a string or `null` in a required `Date` fails the whole response.

Source: [ios-drive: `KeyDecodingStrategy+Extension.swift:28`](https://github.com/ProtonDriveApps/ios-drive/blob/d8966b7922ee12931a33e767407a02d7d634eb10/PDClient/PDClient/Infrastructure/KeyDecodingStrategy+Extension.swift#L28); [ios-drive: `ShareMember.swift:68`](https://github.com/ProtonDriveApps/ios-drive/blob/d8966b7922ee12931a33e767407a02d7d634eb10/PDClient/PDClient/Model/ShareMember.swift#L68); [ios-drive: `StorageManager+Output.swift:448`](https://github.com/ProtonDriveApps/ios-drive/blob/d8966b7922ee12931a33e767407a02d7d634eb10/PDCore/PDCore/Storage/StorageManager/StorageManager+Output.swift#L448); [ios-drive: `CoreData+PDClient.swift:108`](https://github.com/ProtonDriveApps/ios-drive/blob/d8966b7922ee12931a33e767407a02d7d634eb10/PDCore/PDCore/CloudSlot/CoreData+PDClient.swift#L108)

**1.12 Older apps call unversioned and share-scoped paths**

**Confirmed.** ProtonCore on iOS and macOS sends `/users`, `/addresses`, `/keys/salts`, `/keys/setup`, `/keys/address`, `/keys/private`, `/settings/password`, `/users/available`, `/users/availableExternal`, `/users/code`, `/users/check`, `/users/external`, `/v4/users` and `/auth/modulus` without the `/core/v4` prefix. Windows, Android with its SDK flags off and the Go client use the share-scoped `drive/shares/{shareID}/...` routes for metadata, trash, events and revisions. The server registers all of these as aliases of the current routes (`internal/server/compat.go` and `legacy.go`), resolving the share to its volume. Older bodies name the signer `SignatureAddress` where current ones say `SignatureEmail` or `NameSignatureEmail`; both are accepted.

Source: [inventory: apple.md](inventory/apple.md); [inventory: android.md](inventory/android.md); [inventory: windows.md](inventory/windows.md)

## 2. Error codes clients branch on

The table lists every code with client-side handling that was found. "Typed" means the SDK maps the code to a user-facing validation error instead of a generic server error.

**2.1 Code table defined by the SDK**

**Confirmed.** 2000 invalid requirements, 2001 invalid value, 2011 not enough permissions, 2026 not enough permissions to grant, 2500 already exists, 2501 does not exist, 2511 incompatible state (C# only), 200001 insufficient quota, 200002 insufficient space, 200003 max file size, 200004 public edit mode, 200100 volume quota, 200101 device quota, 200201 already member with another address, 200300 too many children, 200301 nesting too deep, 200302 album has photos not in timeline, 200600/200601/200602 invitation, share and joined-share quotas, 200800 bookmarks quota. All of these except 2511 become typed validation errors; anything else is a generic server error.

Source: [sdk: `errorCodes.ts:17`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/errorCodes.ts#L17); [sdk: `errors.ts:84`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/errors.ts#L84); [sdk: `errors.ts:86`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/errors.ts#L86); [sdk: `DriveApiResponseCodes.cs:10`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/DriveApiResponseCodes.cs#L10); [sdk: `DriveApiResponseCodes.cs:11`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/DriveApiResponseCodes.cs#L11); [sdk: `DriveApiResponseCodes.cs:14`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/DriveApiResponseCodes.cs#L14); [sdk: `DriveApiResponseCodes.cs:18`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/DriveApiResponseCodes.cs#L18)

**2.2 2500 = name collision, with `Details.ConflictLinkID`**

**Confirmed.** Create folder, create file, rename, move and copy must fail with 2500 when the name hash is taken in the target folder, and put the existing link's ID in `Details.ConflictLinkID`. The SDK exposes that node to the app; Android reuses the folder ID during folder-tree uploads and aborts without it.

Source: [sdk: `apiService.ts:742`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L742); [sdk: `apiService.ts:749`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L749); [android: `CreateFolderTreeAndScheduleUpload.kt:305`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/drivelink-upload/data/src/main/kotlin/me/proton/core/drive/drivelink/upload/data/usecase/CreateFolderTreeAndScheduleUpload.kt#L305); [windows: `ExceptionMapping.cs:138`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/ExceptionMapping.cs#L138)

**2.3 2500 also means "already created" for singletons**

**Confirmed.** Creating a second main volume, a second photo share, or a share for a node that is already shared must return 2500. Clients then re-read the existing object instead of failing.

Source: [android: `GetOrCreateVolume.kt:70`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/volume-crypto/domain/src/main/kotlin/me/proton/core/drive/volume/crypto/domain/usecase/GetOrCreateVolume.kt#L70); [sdk: `sharingManagement.ts:189`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/sharing/sharingManagement.ts#L189)

**2.4 2501 = gone**

**Confirmed.** Return 2501 for a missing or deleted link, share, volume or invitation. Clients use it to drop local state: Android deletes the link locally after a failed trash, removes volumes and shares, and the SDK stops a volume's event loop.

Source: [android: `TrashFileNodesWorker.kt:133`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/trash/data/src/main/kotlin/me/proton/core/drive/trash/data/manager/worker/TrashFileNodesWorker.kt#L133); [android: `RefreshVolume.kt:42`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/volume/domain/src/main/kotlin/me/proton/core/drive/volume/domain/usecase/RefreshVolume.kt#L42); [sdk: `volumeEventManager.ts:75`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/volumeEventManager.ts#L75)

**2.5 2501 on `GET drive/v2/shares/my-files` means "no volume yet"**

**Confirmed.** A user without a main volume must get exactly 2501 (on 422). The SDK then creates the volume with `POST drive/volumes`; any other error is fatal for start-up.

Source: [sdk: `manager.ts:77`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/shares/manager.ts#L77); [sdk: `manager.ts:79`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/shares/manager.ts#L79); [sdk: `NodeOperations.cs:33`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/NodeOperations.cs#L33); [sdk: `SharesApiClient.cs:18`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Shares/SharesApiClient.cs#L18)

**2.6 2000 = client state is stale ("node out of sync")**

**Confirmed.** Rename and move send the node's current name hash. When it no longer matches, answer 2000; the SDK maps it to a specific out-of-sync error and the C# SDK refetches the link and retries the move once.

Source: [sdk: `apiService.ts:379`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L379); [sdk: `apiService.ts:381`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L381); [sdk: `NodeMoveOperation.cs:245`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/Move/NodeMoveOperation.cs#L245); [sdk: `NodeMoveOperation.cs:110`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/Move/NodeMoveOperation.cs#L110)

**2.7 2011 = no permission, 2061 = malformed or unknown ID**

**Confirmed.** Use 2011 when the user lacks access (the web folder view shows "no access", Android stops the volume event loop and rechecks its shares). The web client treats 2061 as an invalid ID and renders Not Found; the Windows client treats 2061 on an events cursor as "cursor lost". The web client caches 2501, 2011 and 2061 link failures for 10 minutes, so never return them for transient conditions.

Source: [web: `useLink.ts:164`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/applications/drive/src/app/legacy/store/_links/useLink.ts#L164); [web: `useLink.ts:48`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/applications/drive/src/app/legacy/store/_links/useLink.ts#L48); [android: `OnEventEndpointFetchError.kt:47`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/event-manager/domain/src/main/kotlin/me/proton/core/drive/eventmanager/usecase/OnEventEndpointFetchError.kt#L47); [windows: `VolumeEventClient.cs:93`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Volumes/Events/VolumeEventClient.cs#L93)

**2.8 2001 when listing children of a non-folder**

**Confirmed.** The web client rethrows exactly 2001 ("invalid link type") from the children listing instead of showing a paging error.

Source: [web: `useLinksListingHelpers.tsx:180`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/applications/drive/src/app/legacy/store/_links/useLinksListing/useLinksListingHelpers.tsx#L180)

**2.9 2511 on a repeated commit**

**Confirmed.** If a commit reaches a revision that is no longer a draft, return 2511. The C# SDK then reads the revision and treats the commit as done when its `State` is 1 or 2, which makes commit retries safe.

Source: [sdk: `RegularRevisionUploadBackend.cs:151`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/RegularRevisionUploadBackend.cs#L151); [sdk: `RegularRevisionUploadBackend.cs:271`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/RegularRevisionUploadBackend.cs#L271)

**2.10 200501 = block verification failed**

**Confirmed.** Reject a block whose verification token does not match with 200501. Windows reports it as an integrity failure; Android names the same constant.

Source: [windows: `ExceptionMapping.cs:146`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/ExceptionMapping.cs#L146); [android: `ProtonApiCode.kt:38`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/base/domain/src/main/kotlin/me/proton/core/drive/base/domain/api/ProtonApiCode.kt#L38)

**2.11 Codes a self-hosted server must never send**

**Confirmed.** 5002 and 5003 (bad app version) lock the Windows and web clients out until restart or update. 9001 starts a captcha flow. 10002 and 10003 sign the user out. 10013 means the refresh token is dead. Accept any `x-pm-appversion`.

Source: [windows: `OfflineService.cs:129`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Offline/OfflineService.cs#L129); [web: `withApiHandlers.ts:129`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/api/helpers/withApiHandlers.ts#L129); [web: `withApiHandlers.ts:137`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/api/helpers/withApiHandlers.ts#L137); [windows: `AuthorizationHandler.cs:51`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Authentication/AuthorizationHandler.cs#L51); [go-proton-api: `response.go:31`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/response.go#L31)

**2.12 Other codes with handling**

**Confirmed.** 2026 on public-link auth means wrong password. 200004 on public-link editor role opens an upsell. 200302 on album delete means photos would be lost and the client retries with `DeleteAlbumPhotos=1`. HTTP 424 with code 2032 means "feature disabled, retry later". 33102 and 33103 from key lookup mark an invitee as external.

Source: [web: `usePublicLink.ts:194`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/applications/drive/src/app/sections/publicPage/usePublicLink.ts#L194); [web: `PublicSharing.tsx:78`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/drive/modals/sharingModal/internal/PublicSharing/PublicSharing.tsx#L78); [android: `ConfirmDeleteAlbumDialogViewModel.kt:161`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/app/src/main/kotlin/me/proton/android/drive/ui/viewmodel/ConfirmDeleteAlbumDialogViewModel.kt#L161); [android: `Throwable.kt:147`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/base/data/src/main/kotlin/me/proton/core/drive/base/data/extension/Throwable.kt#L147); [android: `GetPublicAddressInfo.kt:62`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/key/domain/src/main/kotlin/me/proton/core/drive/key/domain/usecase/GetPublicAddressInfo.kt#L62)

## 3. Sessions and authentication

**3.1 Session is `x-pm-uid` plus `Authorization: Bearer <AccessToken>`**

**Confirmed.** Both headers are sent on every authenticated call, together with `x-pm-appversion`. Proton's own test server returns a bare 401 when either is missing or the pair does not match.

Source: [go-proton-api: `client.go:164`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/client.go#L164); [go-proton-api: `router.go:306`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/server/router.go#L306); [windows: `AuthorizationHandler.cs:13`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Authentication/AuthorizationHandler.cs#L13)

**3.2 401 means "access token expired" and nothing else**

**Confirmed.** Every client answers a 401 by refreshing the session and replaying the request once (the web client up to 5 attempts); a second 401 ends the session on Windows. Never use 401 for permission errors.

Source: [go-proton-api: `client.go:143`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/client.go#L143); [windows: `AuthorizationHandler.cs:94`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Authentication/AuthorizationHandler.cs#L94); [web: `withApiHandlers.ts:85`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/api/helpers/withApiHandlers.ts#L85)

**3.3 Refresh failures: 400/422 kill the session, 409/429/5xx keep it**

**Confirmed.** `POST auth/v4/refresh` must return 400 or 422 only when the refresh token is really invalid (Go fires its logout handlers, web treats 400/401/422 as logged out, Windows signs out on any 4xx except 408 and 429). Use 5xx or 429 for transient trouble. The refresh must rotate both tokens under the same UID. This server makes the refresh idempotent so that concurrent refreshes (several tabs, apps sharing the refresh cookie, a retry after a lost response) never produce that 422; see [architecture.md](architecture.md#3-sessions-and-authentication).

Source: [go-proton-api: `client.go:187`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/client.go#L187); [go-proton-api: `client.go:195`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/client.go#L195); [web: `refreshHandlers.ts:47`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/api/helpers/refreshHandlers.ts#L47); [windows: `AuthenticationService.cs:389`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Authentication/AuthenticationService.cs#L389); [go-proton-api: `api_auth.go:81`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/server/backend/api_auth.go#L81)

**3.4 Access-token expiry must not drop the session**

**Confirmed.** Proton's test server blanks only the access token when it expires and keeps the refresh token, so the 401 that follows can be repaired by a refresh. rclone stores UID, access and refresh tokens and resumes from them without logging in again.

Source: [go-proton-api: `backend.go:664`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/server/backend/backend.go#L664); [api-bridge: `user.go:61`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/common/user.go#L61)

**3.5 SRP login: info, then auth, with a single-use SRP session and a checked `ServerProof`**

**Confirmed.** `POST auth/v4/info` returns `Version` (4), signed `Modulus`, `ServerEphemeral`, `Salt` and `SRPSession`. `POST auth/v4` verifies the client proof, deletes the SRP session, and must return a correct base64 `ServerProof`, which the client compares byte for byte. An unknown user or a bad proof is HTTP 422 with `Code` 8002 (`INVALID_LOGIN` in the web client), which the clients show as a wrong-password error. Proton's live API answers the same way, and this server matches it. (go-proton-api's test server uses 401 here, but no client branches on that.)

Source: [go-proton-api: `manager_auth.go:67`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/manager_auth.go#L67); [go-proton-api: `api_auth.go:51`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/server/backend/api_auth.go#L51); [go-proton-api: `api_auth.go:32`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/server/backend/api_auth.go#L32); [sdk: `AuthenticationApiClient.cs:20`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/incubating/account/cs/src/Proton.Drive.Sdk.Account/Api/Authentication/AuthenticationApiClient.cs#L20); [sdk: `AuthenticationApiClient.cs:42`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/incubating/account/cs/src/Proton.Drive.Sdk.Account/Api/Authentication/AuthenticationApiClient.cs#L42)

**3.6 `PasswordMode` 1, `2FA.Enabled` 0, scope `drive`, `Delinquent` 0**

**Confirmed.** `PasswordMode` 2 makes rclone demand a second mailbox password. `2FA.Enabled` is a bitmask (1 TOTP, 2 FIDO2). Windows refuses to start unless the session scopes contain `drive` and blocks accounts whose `User.Delinquent` is 3 or 4.

Source: [api-bridge: `user.go:110`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/common/user.go#L110); [api-bridge: `user.go:96`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/common/user.go#L96); [windows: `AccountService.cs:211`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Agent/Account/AccountService.cs#L211); [windows: `User.cs:62`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Contracts/User.cs#L62)

**3.7 `GET core/v4/keys/salts` must work right after password login**

**Confirmed.** rclone fetches key salts once after login to derive the key passphrase, then caches it.

Source: [go-proton-api: `salt.go:15`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/salt.go#L15); [api-bridge: `keyring.go:52`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/common/keyring.go#L52)

## 4. Rate limiting and retries

**4.1 Rate limit with HTTP 429 and `Retry-After` in whole seconds**

**Confirmed.** The SDK waits `Retry-After` seconds (10 s when absent) and retries the same request without limit until 50 consecutive 429s, then refuses all requests for 60 s. Go, Kotlin, Windows and web all parse the header as an integer number of seconds only, so never send the HTTP-date form. A 429 needs no particular body, but a JSON envelope is safest.

Source: [sdk: `apiService.ts:361`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/apiService.ts#L361); [sdk: `apiService.ts:35`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/apiService.ts#L35); [go-proton-api: `response.go:154`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/response.go#L154); [windows: `TooManyRequestsHandler.cs:84`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Shared/Net/Http/TooManyRequestsHandler.cs#L84); [go-proton-api: `router.go:233`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/server/router.go#L233)

**4.2 Keep `Retry-After` short**

**Confirmed.** The web client fails the request without retrying when `Retry-After` is 10 s or more. The Go client gives up after 3 retries and caps waits at one minute. Windows caps at 10 minutes and blocks every request to the same host until the delay passes, so one 429 throttles the whole client.

Source: [web: `retryHandler.ts:10`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/api/helpers/retryHandler.ts#L10); [go-proton-api: `manager_builder.go:39`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/manager_builder.go#L39); [windows: `TooManyRequestsHandler.cs:17`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Shared/Net/Http/TooManyRequestsHandler.cs#L17); [windows: `TooManyRequestsHandler.cs:118`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Shared/Net/Http/TooManyRequestsHandler.cs#L118)

**4.3 5xx is retried, so writes must tolerate replays**

**Confirmed.** The SDK retries any 5xx once after 1 s, and stops all requests for 60 s after 10 consecutive 5xx. Windows retries 429, 408 and 5xx up to 7 times for Drive calls. Go retries 429 and 503. A write that succeeded but answered 5xx will be sent again, so creates must be idempotent or fail with 2500 (see the draft rules in section 7).

Source: [sdk: `apiService.ts:370`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/apiService.ts#L370); [sdk: `apiService.ts:46`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/apiService.ts#L46); [windows: `ProtonDrive.config.json:21`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/src/Proton.Drive.App/ProtonDrive.config.json#L21); [go-proton-api: `response.go:173`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/response.go#L173)

**4.4 4xx is final**

**Confirmed.** 422 is never retried by the Go client. In the C# SDK any 4xx during a transfer makes it non-resumable and deletes the upload draft, while 5xx and network errors keep it resumable. Use 5xx or 429, not 4xx, for anything temporary.

Source: [go-proton-api: `manager_test.go:180`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/manager_test.go#L180); [sdk: `RevisionWriter.cs:79`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/Upload/RevisionWriter.cs#L79); [sdk: `RevisionReader.cs:63`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/Download/RevisionReader.cs#L63)

**4.5 500 and 503 put the web app into "servers unreachable"**

**Confirmed.** Even with a JSON body. Never use them for application errors.

Source: [web: `apiErrorHelper.ts:69`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/api/helpers/apiErrorHelper.ts#L69)

**4.6 Sign-in limits answer 422 with code 2028, not 429**

**Server decision.** Failed-login lockout, public-link password lockout, re-authentication limits, the per-address limit on routes without a session, and the cap on pending SRP challenges (`internal/server/limit_srp.go`) all answer HTTP 422 with `Code` 2028 and no `Retry-After`. Retrying a sign-in automatically cannot succeed, because the user has to wait or re-enter the password. A 429 would make the SDK retry up to 50 times, would make the web client retry silently, and would make Windows block every request to the host for the whole `Retry-After`, including the user's other sessions (4.2). A 422 ends the attempt cleanly in every client, and the web and Windows apps show the server's message. The pending-SRP cap only trips under a flood of `auth/v4/info` calls, and retrying would add to that flood, so it follows the same rule. 4.4 still holds for this case: the request is final, and the user decides when to try again.

## 5. Events and polling

There is no push channel. Clients poll three families: core events (account-level), v2 volume events (the SDK, thin payload), and legacy volume and share events (Windows, Android, Go; full link payload). Windows and Android still read the legacy family, so a server needs both.

**5.1 Cursor bootstrap: `events/latest` returns `{EventID}`**

**Confirmed.** `GET core/v4/events/latest` and `GET drive/volumes/{id}/events/latest` return the newest event ID as an opaque non-empty string. The client stores it and fetches nothing older. A 4xx here stops the web event loop permanently; 2501 here makes the SDK unsubscribe from the volume.

Source: [sdk: `apiService.ts:39`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/apiService.ts#L39); [sdk: `apiService.ts:75`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/apiService.ts#L75); [sdk: `eventManager.ts:43`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/eventManager.ts#L43); [web: `eventManager.ts:302`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/eventManager/eventManager.ts#L302); [sdk: `volumeEventManager.ts:92`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/volumeEventManager.ts#L92)

**5.2 Every events response returns the next cursor in top-level `EventID`**

**Confirmed.** Even when `Events` is empty. With nothing new, return the same ID that was asked for. If the ID changes while `Events` is empty, the SDK fast-forwards its cursor. Windows treats an empty `EventID` as a lost cursor and does a full resync.

Source: [sdk: `volumeEventManager.ts:63`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/volumeEventManager.ts#L63); [sdk: `volumeEventManager.ts:72`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/volumeEventManager.ts#L72); [go-proton-api: `event.go:85`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/event.go#L85); [windows: `VolumeEventClient.cs:46`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Volumes/Events/VolumeEventClient.cs#L46)

**5.3 `More` drives an immediate re-request, so it must reach false**

**Confirmed.** While `More` is set the client re-requests at once with the `EventID` just returned (the Go core loop caps this at 50 rounds, the others do not). `More` true with an unchanged `EventID` is a tight infinite loop. Events must be returned oldest first, and the top-level `EventID` must be the ID of the last event in the page.

Source: [sdk: `volumeEventManager.ts:40`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/volumeEventManager.ts#L40); [go-proton-api: `event.go:27`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/event.go#L27); [web: `eventManager.ts:347`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/eventManager/eventManager.ts#L347); [sdk: `VolumesApiClient.cs:38`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Volumes/VolumesApiClient.cs#L38); [sdk: `VolumeOperations.cs:214`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Volumes/VolumeOperations.cs#L214)

**5.4 `Refresh` means "history unavailable, reload everything" and is expensive**

**Confirmed.** On v2 volume events the SDK drops the page and emits a tree refresh. Windows discards the events and rescans. Android signs the user out when it arrives for the main volume. Send it only when the requested cursor can no longer be replayed, and still return a usable `EventID`.

Source: [sdk: `volumeEventManager.ts:54`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/volumeEventManager.ts#L54); [windows: `RemoteEventLogClient.cs:196`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/RemoteEventLogClient.cs#L196); [android: `OnResetAllEvent.kt:64`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/event-manager/domain/src/main/kotlin/me/proton/core/drive/eventmanager/usecase/OnResetAllEvent.kt#L64)

**5.5 Unknown or expired cursor: answer `Refresh`, or 2061 for the legacy endpoints**

**Confirmed.** Windows recovers from code 2061 by fetching `latest` and resyncing. Do not answer 2501 for a bad cursor on a live volume, because the SDK reads 2501 as "volume removed" and stops polling it for good.

Source: [windows: `VolumeEventClient.cs:93`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Volumes/Events/VolumeEventClient.cs#L93); [sdk: `volumeEventManager.ts:78`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/volumeEventManager.ts#L78)

**5.6 Event types are 0 delete, 1 create, 2 update content, 3 update metadata**

**Confirmed.** Same numbers in every client. Rename, move, trash and restore are type 3. The C# SDK throws on any other value, Android and Windows skip it.

Source: [sdk: `apiService.ts:21`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/apiService.ts#L21); [sdk: `apiService.ts:24`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/apiService.ts#L24); [windows: `EventType.cs:25`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Contracts/EventType.cs#L25); [sdk: `VolumeEventType.cs:5`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Volumes/Events/VolumeEventType.cs#L5); [sdk: `VolumeEventType.cs:8`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Volumes/Events/VolumeEventType.cs#L8)

**5.7 v2 volume events are thin**

**Confirmed.** `GET drive/v2/volumes/{id}/events/{eventID}` returns `Events[]` of `{EventID, EventType, Link: {LinkID, ParentLinkID, IsTrashed, IsShared}}` with boolean `More` and `Refresh`. The SDK refetches the node itself, so no encrypted link data is needed. The optional `ConvertibleExternalInvitations[].LinkID` list announces external invitees who have signed up.

Source: [sdk: `apiService.ts:82`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/apiService.ts#L82); [sdk: `apiService.ts:95`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/apiService.ts#L95); [sdk: `apiService.ts:101`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/apiService.ts#L101); [sdk: `apiService.ts:89`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/apiService.ts#L89)

**5.8 Legacy volume and share events carry the full link and `ContextShareID`**

**Confirmed.** `GET drive/volumes/{id}/events/{eventID}` and `GET drive/shares/{id}/events/{eventID}` return events with a complete encrypted `Link` and, for types 1 to 3, a `ContextShareID`. Android fails to parse the whole batch without it; Windows skips the event. Delete events need only `Link.LinkID`. `More` and `Refresh` are integers here.

Source: [android: `LinksEvent.kt:72`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/event-manager/data/src/main/kotlin/me/proton/core/drive/eventmanager/api/response/LinksEvent.kt#L72); [windows: `RemoteEventLogClient.cs:242`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/RemoteEventLogClient.cs#L242); [windows: `IVolumeEventApiClient.cs:12`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Volumes/Events/IVolumeEventApiClient.cs#L12); [windows: `IShareEventApiClient.cs:12`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Shares/Events/IShareEventApiClient.cs#L12)

**5.9 Trash is a metadata event, not a delete**

**Confirmed.** Trashing emits type 3 with `IsTrashed` true (v2) or `Link.State` 2 (legacy); Windows treats any non-active state in an event as a deletion. Emit type 0 only on permanent delete.

Source: [windows: `RemoteEventLogClient.cs:107`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/RemoteEventLogClient.cs#L107); [sdk: `apiService.ts:101`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/apiService.ts#L101)

**5.10 A client's own writes must appear in its event stream**

**Inferred.** Android runs trash and similar writes with the event loop suspended and reconciles local state from the events fetched right after. Do not filter out events caused by the requesting session.

Source: [android: `TrashFileNodesWorker.kt:80`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/trash/data/src/main/kotlin/me/proton/core/drive/trash/data/manager/worker/TrashFileNodesWorker.kt#L80)

**5.11 Core events: `core/v5/events/{id}` with `More` 0/1 and `Refresh` bitmask**

**Confirmed.** Any non-zero `Refresh` (255 means everything) makes the SDK reload shared-with-me; so does `DriveShareRefresh: {Action: 2}`, which the server should emit when a user gains or loses access to a share. Core events also carry `User`, `UsedSpace` and `UsedDriveSpace` deltas that Windows uses for quota. Incubating C# clients call `core/v6/events`.

The web apps' v5 loop (Drive, Calendar) applies `UserSettings` (the whole object, as `GET core/v4/settings`) and `Addresses` (`[{ID, Action, Address}]`, the address as `GET core/v4/addresses` with its keys; `Action` 0 deletes, 1 and 2 both upsert) to its store, so an open tab sees settings, 2FA, address and address-key changes made elsewhere. This server records them by comparing each user's User object, settings and addresses with the last ones announced, on that user's own poll (`internal/server/core_events.go`).

`core/v6/events/{id}` has another layout: each changed kind is only named, as `[{ID, Action}]` lists (`Users`, `UserSettings`, `Addresses`, `Organizations`, ...), and the Account app fetches what is named. A truthy `Refresh` there makes it reload the page, so this server sends `Refresh` 0 except when everything must be reloaded (255). The web client types `More` and `Refresh` as booleans but only tests them for truth, while the C# SDK reads `More` with an integer converter, `Refresh` as a bitmask and `UsedSpace`/`UsedDriveSpace` from the same route, so both stay integers and the space fields stay.

Source: [web: `userSettings/index.ts:59`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/account/userSettings/index.ts#L59); [web: `addresses/index.ts:72`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/account/addresses/index.ts#L72); [web: `api/events.ts:78`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/api/events.ts#L78); [web: `persist/listener.ts:93`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/account/persist/listener.ts#L93); [sdk: `EventListResponse.cs:13`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/incubating/account/cs/src/Proton.Drive.Sdk.Account/Api/Events/EventListResponse.cs#L13); [sdk: `BooleanToIntegerJsonConverter.cs:10`](https://github.com/ProtonDriveApps/sdk/blob/3b26083d5e174956e3ea5936c6d601513caa3162/client/cs/src/Proton.Sdk/Serialization/BooleanToIntegerJsonConverter.cs#L10)

Source: [sdk: `apiService.ts:45`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/apiService.ts#L45); [sdk: `apiService.ts:61`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/apiService.ts#L61); [android: `DriveCoreEventListener.kt:74`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/event-manager/data/src/main/kotlin/me/proton/core/drive/eventmanager/DriveCoreEventListener.kt#L74); [sdk: `EventsApiClient.cs:23`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/incubating/account/cs/src/Proton.Drive.Sdk.Account/Api/Events/EventsApiClient.cs#L23); [sdk: `EventListResponse.cs:13`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/incubating/account/cs/src/Proton.Drive.Sdk.Account/Api/Events/EventListResponse.cs#L13)

**5.12 Expected polling load**

**Confirmed.** SDK: core every 30 s, own volume every 30 s, other volumes every 60 s, with the interval multiplied by 1, 1, 2, 3, 5, 8, 13 after consecutive failures. Windows: 90 s per own volume, 10 min per foreign volume. Android: foreign volumes at most every 10 min.

Source: [sdk: `index.ts:26`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/index.ts#L26); [sdk: `index.ts:27`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/index.ts#L27); [sdk: `eventManager.ts:4`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/eventManager.ts#L4); [windows: `ProtonDrive.config.json:24`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/src/Proton.Drive.App/ProtonDrive.config.json#L24); [android: `ConfigurationProvider.kt:112`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/base/domain/src/main/kotlin/me/proton/core/drive/base/domain/provider/ConfigurationProvider.kt#L112)

**5.13 Event-endpoint errors that stop polling**

**Confirmed.** 2501 on v2 volume events makes the SDK emit "tree removed" and stop. On Android, 2000 or 2501 stops the volume loop and 2011 stops it and rechecks every share of that volume. Use them only when access is really gone.

Source: [sdk: `volumeEventManager.ts:75`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/events/volumeEventManager.ts#L75); [android: `OnEventEndpointFetchError.kt:41`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/event-manager/domain/src/main/kotlin/me/proton/core/drive/eventmanager/usecase/OnEventEndpointFetchError.kt#L41)

## 6. Pagination and batch limits

Clients disagree on how they detect the last page. A server that fills every page completely, returns an empty page after the last one, and sets `More` false with a null `AnchorID` at the end satisfies all of them.

**6.1 Anchor listings: `AnchorID` plus boolean `More`**

**Confirmed.** Used by `drive/v2/volumes/{v}/folders/{l}/children`, `drive/v2/volumes/{v}/shares`, `drive/v2/sharedwithme`, `drive/v2/shares/invitations` and `drive/photos/albums/shared-with-me`. The first request has no `AnchorID`. The SDK stops when `More` is false or `AnchorID` is empty. Android crashes if `More` is true with a null `AnchorID`, and one Android path loops until `AnchorID` is null regardless of `More`. So: last page has `More: false` and `AnchorID: null`; every other page has `More: true` and an anchor that moves forward.

Source: [sdk: `apiService.ts:305`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L305); [sdk: `apiService.ts:312`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L312); [android: `SharedRemoteMediator.kt:110`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/drivelink-shared/data/src/main/kotlin/me/proton/core/drive/drivelink/shared/data/paging/SharedRemoteMediator.kt#L110); [android: `FetchAllSharedByMeOnPhotoVolume.kt:59`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/share-user/domain/src/main/kotlin/me/proton/core/drive/share/user/domain/usecase/FetchAllSharedByMeOnPhotoVolume.kt#L59)

**6.2 v2 children returns link IDs only**

**Confirmed.** `LinkIDs[]`, then the client loads metadata through `POST drive/v2/volumes/{v}/links` in batches. No page size is sent.

Source: [sdk: `FoldersApiClient.cs:14`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Folders/FoldersApiClient.cs#L14); [sdk: `FolderOperations.cs:39`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/FolderOperations.cs#L39); [sdk: `apiService.ts:690`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L690)

**6.3 Legacy children listing: `Page`, `PageSize`, `ShowAll`**

**Confirmed.** `GET drive/shares/{s}/folders/{l}/children` with a 0-based `Page`. Windows (page size 150) and web and Android (50) stop on the first short page; the Go client stops only on an empty page. Honour `PageSize` exactly, fill pages, and return an empty `Links` array past the end. `ShowAll=0` returns active children only; `ShowAll=1` also returns drafts and trashed links, which clients filter by `State`.

Source: [windows: `RemoteFileSystemClient.cs:131`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/RemoteFileSystemClient.cs#L131); [go-proton-api: `link_folder.go:33`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/link_folder.go#L33); [go-proton-api: `paging.go:13`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/paging.go#L13); [web: `useLinksListingHelpers.tsx:173`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/applications/drive/src/app/legacy/store/_links/useLinksListing/useLinksListingHelpers.tsx#L173); [api-bridge: `delete.go:49`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/delete.go#L49)

**6.4 Trash listing: `GET drive/volumes/{v}/trash?Page=N`, grouped by share**

**Confirmed.** Returns `Trash[]` of `{ShareID, LinkIDs, ParentIDs}`. The SDK sends only `Page` and stops on a completely empty page; the C# SDK asks for `pageSize=500` and stops below 500; the web client stops below its page size. Fill pages and end with an empty one.

Source: [sdk: `apiService.ts:324`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L324); [sdk: `apiService.ts:343`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L343); [sdk: `TrashApiClient.cs:18`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/TrashApiClient.cs#L18); [sdk: `VolumeOperations.cs:16`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Volumes/VolumeOperations.cs#L16)

**6.5 Metadata by ID silently omits missing links**

**Confirmed.** `POST drive/v2/volumes/{v}/links` (SDK, up to 100 IDs; C# SDK 50) and `POST drive/shares/{s}/links/fetch_metadata` (Windows, Android, up to 150) must return only the links that exist and are readable. Clients detect the gap themselves. Failing the whole call breaks listing a folder that has one inaccessible child.

Source: [sdk: `apiService.ts:32`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L32); [windows: `RemoteFileSystemClient.cs:222`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/RemoteFileSystemClient.cs#L222); [android: `FetchLinks.kt:40`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/link/domain/src/main/kotlin/me/proton/core/drive/link/domain/usecase/FetchLinks.kt#L40); [sdk: `NodeProvider.cs:18`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/NodeProvider.cs#L18); [sdk: `LinksApiClient.cs:17`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Links/LinksApiClient.cs#L17)

**6.6 Largest batches clients send**

**Confirmed.** Accept at least: 150 link IDs for trash, restore, delete and `fetch_metadata`; 150 items for `move-multiple`; 100 for v2 link metadata; 30 thumbnail IDs; 10 name hashes for `checkAvailableHashes`; 150 name hashes for photo duplicates; 100 photos for album `add-multiple`. The SDK runs up to 15 API calls in parallel.

Source: [android: `ConfigurationProvider.kt:37`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/base/domain/src/main/kotlin/me/proton/core/drive/base/domain/provider/ConfigurationProvider.kt#L37); [sdk: `apiService.ts:29`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L29); [sdk: `apiService.ts:8`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/download/apiService.ts#L8); [sdk: `nodesManagement.ts:18`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/nodesManagement.ts#L18); [windows: `PhotoImportEngine.cs:13`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/src/Proton.Drive.App/Photos/Import/PhotoImportEngine.cs#L13); [sdk: `NodeOperations.cs:17`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/NodeOperations.cs#L17); [sdk: `TrashApiClient.cs:28`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/TrashApiClient.cs#L28)

**6.7 Revision blocks are paged by `FromBlockIndex` and `PageSize`**

**Confirmed.** `GET drive/v2/volumes/{v}/files/{l}/revisions/{r}?PageSize=20&FromBlockIndex=1`. Indexes start at 1 and must be consecutive with no gaps. Clients ask for the next page while pages come back full. `NoBlockUrls=true` returns the revision without block URLs, and the call must also work with no paging parameters.

Source: [sdk: `apiService.ts:42`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/download/apiService.ts#L42); [sdk: `apiService.ts:594`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L594); [go-proton-api: `link_file.go:27`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/link_file.go#L27); [sdk: `RevisionReader.cs:329`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/Download/RevisionReader.cs#L329); [sdk: `RevisionReader.cs:333`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/Download/RevisionReader.cs#L333)

## 7. Links, revisions and drafts

**7.1 Link states 0 draft, 1 active, 2 trashed, 3 deleted, 4 restoring; types 1 folder, 2 file, 3 album**

**Confirmed.** Identical in every client.

Source: [go-proton-api: `link_types.go:42`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/link_types.go#L42); [android: `LinkDto.kt:155`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/link/data/src/main/kotlin/me/proton/core/drive/link/data/api/entity/LinkDto.kt#L155); [windows: `LinkState.cs:19`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Contracts/LinkState.cs#L19)

**7.2 Revision states 0 draft, 1 active, 2 obsolete**

**Confirmed.** The Go client also names 3 deleted. The revision list shown to users contains only states 1 and 2.

Source: [sdk: `apiService.ts:117`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L117); [sdk: `apiService.ts:608`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L608); [go-proton-api: `link_types.go:180`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/link_types.go#L180); [sdk: `ApiRevisionState.cs:5`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/ApiRevisionState.cs#L5); [sdk: `ApiRevisionState.cs:6`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/ApiRevisionState.cs#L6)

**7.3 Exactly one active revision per file, switched atomically on commit**

**Confirmed.** Committing a draft makes it active and the previous active revision obsolete in one step. rclone fails a download unless exactly one revision is active, and Windows compares `FileProperties.ActiveRevision.ID` with the revision it last synced before overwriting a file.

Source: [api-bridge: `file.go:103`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/file.go#L103); [windows: `RemoteFileSystemClientBase.cs:246`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/RemoteFileSystemClientBase.cs#L246)

**7.4 Creating a file creates a draft link with one draft revision**

**Confirmed.** `POST drive/v2/volumes/{v}/files` returns the new link ID and its draft `RevisionID`. The link is in state 0 until the first commit and occupies its name hash meanwhile.

Source: [sdk: `apiService.ts:114`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/apiService.ts#L114); [go-proton-api: `link_file_types.go:22`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/link_file_types.go#L22)

**7.5 Draft links stay out of v2 metadata and listings**

**Confirmed.** The C# SDK throws "Draft nodes are not supported" if a state-0 link appears in link details. Legacy listings return drafts only with `ShowAll=1`.

Source: [sdk: `DtoToMetadataConverter.cs:86`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/DtoToMetadataConverter.cs#L86); [sdk: `DtoToMetadataConverter.cs:89`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/DtoToMetadataConverter.cs#L89)

**7.6 Name collision on file create: 2500 with four `Details` fields**

**Confirmed.** `ConflictLinkID` always. If the existing link is a committed file, set `ConflictRevisionID`. If it is an unfinished upload, leave `ConflictRevisionID` null and set `ConflictDraftRevisionID` and `ConflictDraftClientUID` (the `ClientUID` that created the draft). Clients tell "file exists" from "unfinished upload" purely by which fields are set.

Source: [sdk: `manager.ts:262`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/manager.ts#L262); [sdk: `manager.ts:267`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/manager.ts#L267); [sdk: `manager.ts:279`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/manager.ts#L279); [sdk: `NewFileDraftProvider.cs:117`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/Upload/NewFileDraftProvider.cs#L117); [sdk: `NewFileDraftProvider.cs:118`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/Upload/NewFileDraftProvider.cs#L118)

**7.7 `ClientUID` is stored on the draft and echoed back**

**Confirmed.** Sent on file and revision creation (may be null). When the conflict's `ConflictDraftClientUID` equals the caller's own, the client deletes the stale draft and retries on its own; a draft from another client is deleted only when the user chooses to replace it. Windows and Android never override another client's draft.

Source: [sdk: `apiService.ts:120`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/apiService.ts#L120); [sdk: `manager.ts:286`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/manager.ts#L286); [windows: `SdkFileSystemClient.cs:118`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/SdkFileSystemClient.cs#L118); [android: `CreateNewFileSdk.kt:131`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/upload/domain/src/main/kotlin/me/proton/core/drive/upload/domain/usecase/CreateNewFileSdk.kt#L131)

**7.8 A draft link is deleted with `delete_multiple`, skipping trash**

**Confirmed.** `POST drive/v2/volumes/{v}/delete_multiple` with `LinkIDs` must permanently delete a state-0 link and free its name hash at once. The response needs a `Responses[]` entry for the link; per-link 2501 ("already gone") is accepted by the C# SDK. The legacy form is `POST drive/shares/{s}/folders/{parent}/delete_multiple`.

Source: [sdk: `apiService.ts:284`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/apiService.ts#L284); [sdk: `apiService.ts:290`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/apiService.ts#L290); [api-bridge: `file_upload.go:41`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/file_upload.go#L41); [sdk: `NewFileDraftProvider.cs:131`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/Upload/NewFileDraftProvider.cs#L131); [sdk: `NewFileDraftProvider.cs:127`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/Upload/NewFileDraftProvider.cs#L127)

**7.9 One draft revision per file**

**Confirmed.** `POST drive/v2/volumes/{v}/files/{l}/revisions` (with `CurrentRevisionID` and `ClientUID`) on a file that already has a draft revision fails with 2500 and `Details.ConflictDraftRevisionID` plus `ConflictDraftClientUID`. The owner deletes the old draft with `DELETE .../revisions/{id}` and retries.

Source: [sdk: `apiService.ts:150`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/apiService.ts#L150); [sdk: `apiService.ts:298`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/apiService.ts#L298); [api-bridge: `file_upload.go:31`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/file_upload.go#L31); [sdk: `NewRevisionDraftProvider.cs:95`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/Upload/NewRevisionDraftProvider.cs#L95); [sdk: `NewRevisionDraftProvider.cs:96`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/Upload/NewRevisionDraftProvider.cs#L96)

**7.10 Abandoned drafts must expire**

**Inferred.** Clients that will not override a foreign draft stay blocked until it disappears, and a fully sent block is never cancelled client-side, so orphaned drafts and blocks are normal. The Windows contract comments say drafts are collected when no block arrives for 3 hours. The exact period is the server's choice.

Source: [windows: `LinkState.cs:7`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Contracts/LinkState.cs#L7); [web: `useHttpClient.ts:140`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/drive/internal/useHttpClient.ts#L140)

**7.11 `checkAvailableHashes` returns the free subset and the caller's pending drafts**

**Confirmed.** `POST drive/v2/volumes/{v}/links/{folder}/checkAvailableHashes` with up to 10 `Hashes` returns `AvailableHashes`, the submitted hashes that no link in the folder uses (drafts count as used). Never return a hash that was not submitted. The client tries up to 1000 candidate names.

Source: [sdk: `apiService.ts:642`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L642); [sdk: `nodesManagement.ts:19`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/nodesManagement.ts#L19); [api-bridge: `search.go:87`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/search.go#L87); [sdk: `NodeOperations.cs:254`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/NodeOperations.cs#L254); [sdk: `NodeOperations.cs:304`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/NodeOperations.cs#L304)

**7.12 Revision restore may answer 1002**

**Confirmed.** `POST .../revisions/{id}/restore` returns 1000 when done or 1002 when it will finish in the background; the result then arrives through events. This is the only place a client type names 1002 explicitly.

**Observed.** The web client's version history (`RevisionsModal`) shows the first revision `GET .../files/{l}/revisions` returns as the current version and the rest as older ones. A restored revision is older than the one it replaced, so vaultdrive lists the active revision first and the others newest first.

Source: [web: `file.ts:108`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/interfaces/drive/file.ts#L108); [sdk: `apiService.ts:616`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L616)

**7.13 File links embed their active revision**

**Confirmed.** Legacy link responses must include `FileProperties.ActiveRevision` and the encrypted `XAttr`; rclone reads size, mtime and SHA1 from there with no extra call. The root link has a null `ParentLinkID`.

Source: [api-bridge: `file.go:52`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/file.go#L52); [go-proton-api: `link_types.go:18`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/link_types.go#L18)

## 8. Upload and download block flow

**8.1 Blocks are 4 MiB of plaintext, indexed from 1**

**Confirmed.** The size is a client constant, not negotiated. Encrypted blocks are slightly larger (Windows budgets 56 bytes of overhead per block), so the per-block limit must be above 4 MiB. An empty file has zero blocks and its commit must be accepted.

Source: [sdk: `streamUploader.ts:24`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/streamUploader.ts#L24); [api-bridge: `file_upload.go:370`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/file_upload.go#L370); [windows: `Constants.cs:13`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Constants.cs#L13); [api-bridge: `file_upload.go:325`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/file_upload.go#L325)

**8.2 Verification data comes first**

**Confirmed.** `GET drive/v2/volumes/{v}/links/{l}/revisions/{r}/verification` returns `VerificationCode` (32 bytes, base64) and `ContentKeyPacket`. The client decrypts each block it just encrypted and computes the per-block token as `VerificationCode` XOR the first 32 bytes of the encrypted block (zero-padded if shorter).

Source: [sdk: `apiService.ts:169`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/apiService.ts#L169); [sdk: `BlockVerificationApiClient.cs:21`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/BlockVerification/BlockVerificationApiClient.cs#L21); [sdk: `VerificationToken.cs:18`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/Upload/Verification/VerificationToken.cs#L18)

**8.3 The server should recompute the token and reject mismatches with 200501**

**Inferred.** Clients only show how the token is built and how 200501 is handled. Checking it server-side is the evident purpose, and the server can do it because it knows the code and receives the ciphertext.

Source: [android: `VerifierImpl.kt:52`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/verifier/data/src/main/kotlin/me/proton/android/drive/verifier/data/entity/VerifierImpl.kt#L52); [windows: `ExceptionMapping.cs:146`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/ExceptionMapping.cs#L146)

**8.4 `POST drive/blocks` hands out one upload URL per declared block**

**Confirmed.** Request: `AddressID`, `VolumeID`, `LinkID`, `RevisionID`, `BlockList[{Index, EncSignature, Verifier: {Token}}]` and `ThumbnailList[{Type}]`. Response: `UploadLinks[{Index, BareURL, Token}]` and `ThumbnailLinks[{ThumbnailType, BareURL, Token}]`, both always present as arrays. The JS SDK matches links by `Index`, the C# SDK takes element 0, and rclone pairs them by position, so return one link per block, in request order, with `Index` set.

Source: [sdk: `apiService.ts:225`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/apiService.ts#L225); [sdk: `apiService.ts:244`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/apiService.ts#L244); [api-bridge: `file_upload.go:292`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/file_upload.go#L292); [sdk: `FilesApiClient.cs:46`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/FilesApiClient.cs#L46); [sdk: `RegularRevisionUploadBackend.cs:180`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/RegularRevisionUploadBackend.cs#L180)

**8.5 `Hash` and `Size` in `BlockList` are optional**

**Confirmed.** The current JS SDK omits them (it treats the fields as deprecated); the C# SDK and rclone send the base64 SHA-256 of the ciphertext and the encrypted size. The server must therefore compute hash and size from the uploaded bytes itself, and may cross-check when the client declared them. Legacy requests identify the file by `ShareID` instead of `VolumeID`.

Source: [sdk: `apiService.ts:221`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/apiService.ts#L221); [api-bridge: `file_upload.go:371`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/file_upload.go#L371); [sdk: `BlockCreationRequest.cs:14`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/BlockCreationRequest.cs#L14); [sdk: `BlockCreationRequest.cs:17`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/BlockCreationRequest.cs#L17)

**8.6 Block upload: multipart `POST` to `BareURL` with `pm-storage-token`**

**Confirmed.** One form field named `Block` (filename `blob`). `BareURL` is used as given, so it must be absolute. The SDK sends no session headers and the web client sends no cookies on this request, so the token alone must authorize it; browsers also need CORS to allow the `pm-storage-token` header. On failure (status 400 or above) the body must be the usual JSON error envelope.

Source: [sdk: `apiService.ts:309`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/apiService.ts#L309); [sdk: `apiService.ts:245`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/apiService.ts#L245); [sdk: `apiService.ts:257`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/apiService.ts#L257); [web: `useHttpClient.ts:88`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/drive/internal/useHttpClient.ts#L88); [go-proton-api: `block.go:39`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/block.go#L39)

**8.7 Expired upload token: 404, then the same block is requested again**

**Confirmed.** On HTTP 404 (or code 2501) from the storage URL the SDK calls `POST drive/blocks` again for that single index and retries. So an expired or unknown token must be 404, and re-declaring an already declared index must succeed and replace the earlier URL. Re-uploading a block that already arrived must also succeed.

Source: [sdk: `streamUploader.ts:539`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/streamUploader.ts#L539); [sdk: `streamUploader.ts:543`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/streamUploader.ts#L543); [sdk: `RegularRevisionUploadBackend.cs:214`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/RegularRevisionUploadBackend.cs#L214); [sdk: `RegularRevisionUploadBackend.cs:220`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/RegularRevisionUploadBackend.cs#L220)

**8.8 Upload concurrency to expect**

**Confirmed.** Up to 5 block uploads at once per file and 5 files at once per client; each block is tried up to 3 times. rclone requests 8 blocks per `drive/blocks` call.

Source: [sdk: `streamUploader.ts:69`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/streamUploader.ts#L69); [sdk: `queue.ts:11`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/queue.ts#L11); [sdk: `streamUploader.ts:82`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/streamUploader.ts#L82); [api-bridge: `constants.go:7`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/constants.go#L7)

**8.9 Thumbnails are blocks without an index**

**Confirmed.** Declared in `ThumbnailList` by `Type` (1 = thumbnail, up to about 60 kB; 2 = HD preview, up to 1 MB), at most one per type, uploaded like content blocks through `ThumbnailLinks`.

Source: [sdk: `BlockUploadPreparationRequest.cs:25`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/BlockUploadPreparationRequest.cs#L25); [sdk: `ThumbnailType.cs:5`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/ThumbnailType.cs#L5); [web: `constants.ts:50`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/drive/constants.ts#L50)

**8.10 Commit sends no block list**

**Confirmed.** `PUT drive/v2/volumes/{v}/files/{l}/revisions/{r}` carries `ManifestSignature`, `SignatureAddress`, `XAttr`, `ChecksumVerified` and `Photo` only. The server assembles the revision from the blocks uploaded against that revision, in index order, and must reject a commit whose declared blocks have not all arrived. The legacy commit (`PUT drive/shares/{s}/files/{l}/revisions/{r}`) can carry `BlockList[{Index, Token}]` and `State`.

Source: [sdk: `apiService.ts:271`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/apiService.ts#L271); [sdk: `apiService.ts:269`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/apiService.ts#L269); [go-proton-api: `link_file.go:53`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/link_file.go#L53); [sdk: `FilesApiClient.cs:59`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/FilesApiClient.cs#L59); [sdk: `RevisionUpdateRequest.cs:15`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/RevisionUpdateRequest.cs#L15)

**8.11 Stored block metadata is returned unchanged**

**Confirmed.** The manifest the client signs is the concatenated SHA-256 digests of thumbnails (by type) then content blocks (by index). Downloaders recompute each block's hash and compare it with the `Hash` the server returns, and verify `EncSignature`, `ManifestSignature` and `XAttr` as stored. Any server-side change to these breaks downloads.

Source: [api-bridge: `file_upload.go:366`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/file_upload.go#L366); [api-bridge: `crypto.go:163`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/crypto.go#L163)

**8.12 Small files can be uploaded in one request, behind a feature flag**

**Confirmed.** Below 128 KiB the SDK may `POST` multipart form data to `drive/v2/volumes/{v}/files/small` or `.../files/{l}/revisions/small` with no draft step. A server that does not implement this should keep the `DriveSmallFileUpload` flag off; a 2500 answer makes the C# SDK fall back to the regular flow.

Source: [sdk: `index.ts:13`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/index.ts#L13); [sdk: `apiService.ts:411`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/upload/apiService.ts#L411); [sdk: `SmallRevisionUploadBackend.cs:191`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/SmallRevisionUploadBackend.cs#L191); [sdk: `FileUploader.cs:181`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/Upload/FileUploader.cs#L181)

**8.13 Block download: `GET BareURL` with `pm-storage-token`; expired token is 404**

**Confirmed.** The body is the raw encrypted block. On 404 the SDK refetches that one block with `PageSize=1&FromBlockIndex=<index>` and expects a fresh `BareURL` and `Token`.

Source: [sdk: `fileDownloader.ts:331`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/download/fileDownloader.ts#L331); [sdk: `apiService.ts:84`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/download/apiService.ts#L84); [go-proton-api: `block.go:12`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/block.go#L12)

**8.14 Thumbnail URLs: `POST drive/volumes/{v}/thumbnails`**

**Confirmed.** Up to 30 `ThumbnailIDs`; returns `Thumbnails[{ThumbnailID, BareURL, Token}]` and `Errors[{ThumbnailID, Error}]`, both always present.

Source: [sdk: `apiService.ts:126`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/download/apiService.ts#L126); [sdk: `FileOperations.cs:9`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/FileOperations.cs#L9); [sdk: `FilesApiClient.cs:111`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Files/FilesApiClient.cs#L111)

## 9. Trash, restore and permanent delete

**9.1 Multi-link endpoints answer HTTP 200 with a per-link `Responses[]`**

**Confirmed.** `POST drive/v2/volumes/{v}/trash_multiple`, `PUT drive/v2/volumes/{v}/trash/restore_multiple`, `POST drive/v2/volumes/{v}/trash/delete_multiple` and `POST drive/v2/volumes/{v}/delete_multiple` take `{LinkIDs}` and return `Responses: [{LinkID, Response: {Code, Error?}}]` under a top-level 1001. Per-link failures go inside, not in the HTTP status.

Source: [sdk: `apiService.ts:479`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L479); [sdk: `apiService.ts:497`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L497); [sdk: `apiService.ts:511`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L511); [go-proton-api: `link_folder.go:65`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/link_folder.go#L65)

**9.2 Per-link success is exactly `Code: 1000` with no `Error`**

**Confirmed.** The SDK fails a link when its code is missing, not OK, or when `Error` is present at all. The web batch helper, Go, the C# SDK and Android's move path accept only 1000. So never use 1001 or 1002 per link, and omit `Error` on success.

Source: [sdk: `apiService.ts:724`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L724); [android: `LinkResponse.kt:27`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/link/data/src/main/kotlin/me/proton/core/drive/link/data/extension/LinkResponse.kt#L27); [web: `useLinksActions.ts:869`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/applications/drive/src/app/legacy/store/_links/useLinksActions.ts#L869)

**9.3 One entry per requested link, in request order, always with `LinkID`**

**Confirmed.** Windows treats a missing entry as an error. Android and one web path fall back to matching by array position when `LinkID` is absent. The SDK assumes success for links without an entry, so leaving a failed link out reports a false success.

Source: [windows: `RemoteFileSystemClient.cs:477`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/RemoteFileSystemClient.cs#L477); [android: `GetLinkResponses.kt:33`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/link/data/src/main/kotlin/me/proton/core/drive/link/data/api/extension/GetLinkResponses.kt#L33); [web: `useLinksActions.ts:867`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/applications/drive/src/app/legacy/store/_links/useLinksActions.ts#L867); [sdk: `apiService.ts:735`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L735)

**9.4 Legacy trash is scoped to a parent folder**

**Confirmed.** `POST drive/shares/{s}/folders/{parent}/trash_multiple` and `.../delete_multiple`, with the links' parent in the path. Windows sends one link per call, Go up to 150.

Source: [go-proton-api: `link_folder.go:59`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/link_folder.go#L59); [windows: `IFolderApiClient.cs:20`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/IFolderApiClient.cs#L20)

**9.5 Trashed links stay readable by ID with state 2**

**Confirmed.** Fetching a trashed link returns it with `State` 2 rather than an error; clients decide what to do with a non-active link. Only permanently deleted links answer 2501.

Source: [windows: `RemoteFileSystemClientBase.cs:70`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/RemoteFileSystemClientBase.cs#L70)

**9.6 Empty trash is `DELETE drive/volumes/{v}/trash`**

**Confirmed.** A plain envelope; no client polls for completion. If the server finishes in the background it may answer 1002, and the deletions must then arrive as type 0 events. The web app empties the Drive and Photos volumes together and reports failure if either call fails, so an empty or missing trash must still succeed.

Source: [sdk: `apiService.ts:491`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L491); [web: `useTrashActions.ts:206`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/applications/drive/src/app/sections/trash/useTrashActions.ts#L206); [sdk: `apiService.ts:203`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/apiService.ts#L203)

**9.7 Move reports per-link codes**

**Confirmed.** `PUT drive/volumes/{v}/links/move-multiple` returns `Responses[]`; the C# SDK maps 2500 (name exists), 2501 (target missing), 200300, 200301, 2511 and 2000 (out of sync) to distinct errors. The JS SDK's single move is `PUT drive/v2/volumes/{v}/links/{l}/move` and needs 2500 with `ConflictLinkID` on a collision.

Source: [sdk: `apiService.ts:410`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L410); [sdk: `apiService.ts:428`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/nodes/apiService.ts#L428); [sdk: `LinksApiClient.cs:36`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Links/LinksApiClient.cs#L36); [sdk: `NodeMoveOperation.cs:16`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Nodes/Move/NodeMoveOperation.cs#L16)

## 10. Quotas, volumes and limits

**10.1 Storage full is 200002 (or 200001)**

**Confirmed.** Web and Android show the storage-full state only for 200002; Windows accepts both. Return it from draft creation, block request or commit.

Source: [web: `subscribeToUploadEvents.ts:42`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/applications/drive/src/app/sections/transferManager/subscribeToUploadEvents.ts#L42); [android: `ApiException.kt:27`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/upload/data/src/main/kotlin/me/proton/core/drive/upload/data/extension/ApiException.kt#L27); [windows: `ExceptionMapping.cs:141`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/ExceptionMapping.cs#L141)

**10.2 Clients pre-check quota from the user object**

**Confirmed.** Windows and Android compute free space from `MaxDriveSpace`/`UsedDriveSpace` (falling back to `MaxSpace`/`UsedSpace`) on `GET core/v4/users` and refuse uploads locally. These numbers must be current and `MaxSpace` non-zero; push changes through core events.

Source: [windows: `RemoteSpaceCheckingFileSystemClientDecorator.cs:100`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Agent/FileSystem/Remote/RemoteSpaceCheckingFileSystemClientDecorator.cs#L100); [android: `User.kt:27`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/base/domain/src/main/kotlin/me/proton/core/drive/base/domain/extension/User.kt#L27); [windows: `UserState.cs:66`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Agent/Account/UserState.cs#L66)

**10.3 Too many children is 200300, nesting too deep is 200301**

**Confirmed.** On create and move. Windows attributes 200300 to the destination folder and backs off further writes into it. The actual limits are server policy; no client hard-codes them.

Source: [windows: `RemoteFileSystemClient.cs:648`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/RemoteFileSystemClient.cs#L648); [android: `Throwable.kt:109`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/upload/data/src/main/kotlin/me/proton/core/drive/upload/data/extension/Throwable.kt#L109)

**10.4 Volume states 1 active, 2 deleted, 3 locked; types 1 regular, 2 photos**

**Confirmed.** Clients use only state-1 volumes. If `GET drive/volumes` lists no volume with `State` 1 and `Type` 1, the web, Windows and Android clients immediately try to create one, so a wrongly serialized state causes create attempts (which must then answer 2500).

Source: [web: `useDefaultShare.ts:85`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/applications/drive/src/app/legacy/store/_shares/useDefaultShare.ts#L85); [windows: `ActiveVolumeService.cs:88`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Agent/Volumes/ActiveVolumeService.cs#L88); [api-bridge: `drive.go:72`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/drive.go#L72); [sdk: `VolumeState.cs:8`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Volumes/VolumeState.cs#L8); [sdk: `VolumeType.cs:6`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Volumes/VolumeType.cs#L6)

**10.5 The main share is `Type` 1 with `Flags` exactly 1**

**Confirmed.** rclone looks for the share whose `ShareID` and `LinkID` match the volume's and requires `Type == 1` and `Flags == 1` (compared by equality). `GET drive/shares/{id}` must return `AddressID`, `Key`, `Passphrase`, `PassphraseSignature`, `LinkID`, `Creator` and `Locked: false`.

Source: [api-bridge: `drive.go:94`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/drive.go#L94); [api-bridge: `drive.go:124`](https://github.com/henrybear327/Proton-API-Bridge/blob/4ab06a053b2034ea9e3cbe6664620adcc384882d/drive.go#L124); [windows: `RemoteNodeService.cs:230`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/RemoteNodes/RemoteNodeService.cs#L230)

**10.6 Devices are shares of type 3**

**Confirmed.** `GET drive/devices` returns `Devices[{Device: {DeviceID, VolumeID, Type, SyncState}, Share: {ShareID, LinkID, Name}}]` with `Type` 1 Windows, 2 macOS and `SyncState` as 0/1. Creating a device creates a type-3 share with its own root folder. The device name is the root link's encrypted name, and renaming it sends a random `NameHash`, so root links must be renamable without a hash-uniqueness check.

Source: [sdk: `apiService.ts:33`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/devices/apiService.ts#L33); [windows: `DeviceClient.cs:142`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Devices/DeviceClient.cs#L142); [windows: `DevicePlatform.cs:5`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Devices/DevicePlatform.cs#L5)

**10.7 Revision retention comes from server settings**

**Confirmed.** `GET drive/me/settings` returns `UserSettings` and `Defaults` with `RevisionRetentionDays`, one of 0, 7, 30, 180, 365, 3650.

Source: [web: `userSettings.ts:17`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/interfaces/drive/userSettings.ts#L17)

## 11. Sharing, invitations and public links

**11.1 Share types 1 main, 2 standard, 3 device, 4 photos; states 1 active, 2 deleted, 3 restored**

**Confirmed.** `GET drive/shares?ShareType=n` must honour the filter. Clients ignore shares that are not active or are locked.

Source: [android: `ShareDto.kt:75`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/share/data/src/main/kotlin/me/proton/core/drive/share/data/api/ShareDto.kt#L75); [web: `interface.ts:16`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/applications/drive/src/app/legacy/store/_shares/interface.ts#L16); [go-proton-api: `share_types.go:82`](https://github.com/ProtonMail/go-proton-api/blob/c1213d030749f710cc0ac4d2e2a4ad2ff62bc3c4/share_types.go#L82); [sdk: `ShareType.cs:6`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Shares/ShareType.cs#L6); [sdk: `ShareState.cs:7`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/cs/src/Proton.Drive.Sdk/Api/Shares/ShareState.cs#L7)

**11.2 Permissions are a bitmask and only 4, 6 and 22 are understood**

**Confirmed.** Write 2, read 4, admin 16. Viewer is 4, editor 6, admin 22; Android also names owner as 55. The SDK downgrades any other value to viewer, and a missing value means "inherited". Store and return these integers unchanged. With `EditorsCanShare` on (`PUT drive/shares/{id}/editors-can-share`), the editors of that share are served and treated as admins (22), as the web client expects ("if editors can manage access they are actually admins"); the stored 6 stays, so turning it off makes them editors again.

Source: [sdk: `transformers.ts:37`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/transformers.ts#L37); [sdk: `transformers.ts:41`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/apiService/transformers.ts#L41); [web: `permissions.ts:19`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/drive/permissions.ts#L19); [windows: `SharedWithMeClient.cs:87`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Shares/SharedWithMe/SharedWithMeClient.cs#L87)

**11.3 Sharing a node creates a standard share once**

**Confirmed.** `POST drive/volumes/{v}/shares`; a second attempt for the same node returns 2500 and the client reloads the existing share. Unsharing is `DELETE drive/shares/{id}?Force=1`, which removes members, invitations and URLs with it; with `Force=0` the server should refuse while any remain.

Source: [sdk: `apiService.ts:448`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/sharing/apiService.ts#L448); [sdk: `apiService.ts:464`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/sharing/apiService.ts#L464); [android: `DeleteShare.kt:41`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/share/domain/src/main/kotlin/me/proton/core/drive/share/domain/usecase/DeleteShare.kt#L41)

**11.4 Invitation lifecycle**

**Confirmed.** Invite with `POST drive/v2/shares/{s}/invitations`; the invitee lists `GET drive/v2/shares/invitations`, reads one, then `POST .../accept` or `.../reject`. Invitation state is 1 pending, 2 rejected, 3 deleted; acceptance turns the invitation into a member, so an accepted invitation is no longer listed. A handled or revoked invitation answers 2501, which the web client silences.

Source: [sdk: `apiService.ts:332`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/sharing/apiService.ts#L332); [sdk: `apiService.ts:341`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/sharing/apiService.ts#L341); [web: `constants.ts:218`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/drive/constants.ts#L218); [web: `invitation.ts:27`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/api/drive/invitation.ts#L27)

**11.5 External invitations: state 1 pending, 2 user registered**

**Confirmed.** For addresses without an account. When the invitee registers, the state becomes 2 and the server announces it (v2: `ConvertibleExternalInvitations` in volume events; legacy: `Data.ExternalInvitationSignup` on a link event). A client with admin rights then converts it into a normal invitation.

Source: [sdk: `apiService.ts:728`](https://github.com/ProtonDriveApps/sdk/blob/f62d64338074b566cd5a3d1710a24fa38afacdd6/client/js/src/internal/sharing/apiService.ts#L728); [web: `constants.ts:225`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/drive/constants.ts#L225); [android: `LinksEvent.kt:63`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/event-manager/data/src/main/kotlin/me/proton/core/drive/eventmanager/api/response/LinksEvent.kt#L63)

**11.6 Shared-with-me needs the caller's membership on the share**

**Confirmed.** `GET drive/shares/{id}` for a shared item must include `Memberships[0]` for the current user with `Permissions`, `MemberID`, `Inviter` and `CreateTime`. Windows skips the item without it or without the read bit, and makes it read-only without the write bit. Its `Passphrase` keeps the key packets it was made with (the shared folder's node key and the creator's address key) and adds the member's: the web SDK opens it with the node key when an admin member manages the share.

Source: [windows: `SharedWithMeClient.cs:128`](https://github.com/ProtonDriveApps/windows-drive/blob/123f65d8aa2338ee2649e4e3d21b8beb8429eb2a/sync/cs/src/Proton.Drive.Sdk.Sync.Client/Shares/SharedWithMe/SharedWithMeClient.cs#L128)

**11.7 Public link flags and password layout**

**Confirmed.** `Flags` bit 1 = custom password, bit 2 = generated password included; store and return it unchanged. New links are created with `Permissions` 4, `MaxAccesses` 0 (unlimited) and `Flags` 2. With both bits set, the first 12 characters of the password are the generated part kept in the URL fragment. Clients cap passwords at 50 characters and expiry at 90 days.

Source: [web: `sharing.ts:103`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/interfaces/drive/sharing.ts#L103); [web: `constants.ts:45`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/drive/constants.ts#L45); [android: `CreateShareUrlInfo.kt:82`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/crypto/domain/src/main/kotlin/me/proton/core/drive/crypto/domain/usecase/share/CreateShareUrlInfo.kt#L82); [android: `ConfigurationProvider.kt:62`](https://github.com/ProtonDriveApps/android-drive/blob/51fa6fe59ee3ac560f93a3dc3fd003d6fc816bab/drive/base/domain/src/main/kotlin/me/proton/core/drive/base/domain/provider/ConfigurationProvider.kt#L62)

**11.8 Public link access is its own SRP session**

**Inferred.** `GET drive/urls/{token}/info` returns `Modulus`, `ServerEphemeral`, `UrlPasswordSalt`, `SRPSession`, `Version` and `Flags`; `POST drive/urls/{token}/auth` completes SRP and yields a session used with `x-pm-uid`. Wrong password is 2026; unknown, revoked or expired token is 2501.

Source: [web: `sharing.ts:79`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/packages/shared/lib/interfaces/drive/sharing.ts#L79); [web: `usePublicLink.ts:37`](https://github.com/ProtonMail/WebClients/blob/90196cf3ca48e3913f5eff4f48fc29f64854d9ff/applications/drive/src/app/sections/publicPage/usePublicLink.ts#L37)

## Notes on the current server

A quick read of `internal/server` against the rules above. No server code was changed in this pull request; the main thread owns these.

- **Throttling answers HTTP 422 with code 2028 and no `Retry-After`** (`internal/server/limit_client.go`). This covers failed logins and public-link passwords, re-authentication, the per-address limit on routes without a session, and the cap on pending SRP challenges (`limit_srp.go`). See 4.6. Per 4.1 and 4.2 a 429 would make the SDK sleep and retry and make Windows block every request to the host, while a 422 ends the attempt cleanly in every client.
- **Unknown routes answer HTTP 404 with `Code` 2501.** That is fine, because the SDK treats any 404 as a plain HTTP error (1.5). Resource lookups already use 422 with 2501, which is what 2.4 needs.
- **Multi-link replies already return `Code` 1000 with no `Error` per link and 1001 on top,** which matches 9.1 and 9.2.

## How this page was made

The six repositories above were cloned at the pinned commits and read without building or running anything. Five read-only passes covered the Android, Windows, web, Go and C# SDK sources, and the TypeScript SDK was read directly. Each finding was kept only with a file and line. The script that produced this page then compared every cited line with the actual file text, and the page was not written until all citations matched.

Things not found in any client, so left to server policy: the actual limits behind 200300 and 200301, a maximum file size, and how long drafts and block URLs live (only the 3-hour draft note in 7.10 exists).
