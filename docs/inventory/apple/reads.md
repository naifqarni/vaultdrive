# Slice A: GET/, Bookmarks/, Activity/, Pagination/, LinksMetadata/ + shared models

Sources read: `ios-drive/PDClient/PDClient/{GET,Bookmarks,Activity,Pagination,LinksMetadata,Model,Infrastructure}` and `Client*.swift`, plus the same paths in `mac-drive`. Every file in this slice is byte-identical between ios-drive 3.1.0 and mac-drive 3.2.0 (`diff -rq`); only `Infrastructure/BaseHeadersFactory.swift`, `RateLimitGate.swift` and `CodeResponse.swift` differ. So iOS/macOS = `yes` for every definition; what differs is which app actually calls it (see Used).

## Conventions that apply to every call below

- **Path prefix.** `APIService.url(of:)` (Infrastructure/APIService.swift:45) strips the leading slash and appends to `driveApiBaseComponents`, whose path is `/drive/`. So every `service.url(of: "/x")` is `/drive/x` on the wire. Only `ShareSRPEndpoint` overrides the path (`/auth/modulus`, no `/drive`).
- **Host.** Requests go through ProtonCore `PMAPIService`: `EndpointWithRawResponse.path` (Endpoint.swift:39) hands core only `url.path + "?" + query`, and core prepends its own host (`dohInterface.getCurrentlyUsedHostUrl() + path`, protoncore_ios `ProtonMailAPIService+Request.swift:226`). The `drive-api.` host computed in `APIService.Configuration` is not used for these calls. The one exception is `DownloadBlockEndpoint`, sent with a raw `URLSession` to the absolute URL the server returned.
- **Default headers ("defaults" below).** Endpoint sets (`DriveBaseHeadersFactory`, `APIService.authHeaders`): `x-pm-appversion: <clientVersion>`, `Accept: application/vnd.protonmail.v1+json`, `Content-Type: application/json;charset=utf-8`, `Authorization: Bearer <accessToken>`, `x-pm-uid: <UID>`, and optionally `x-pm-client-features: Drive.DriveiOSPaymentsV2` (ios-drive: only on iOS when flag `driveiOSPaymentsV2` is on; mac-drive copy: always on iOS builds, never on macOS). Core then re-sets `Authorization`/`x-pm-uid` from its own session, `Accept`, `x-pm-appversion`, and adds `x-pm-locale`, `User-Agent`, DoH headers and `serviceDelegate.additionalHeaders` (`ProtonMailAPIService+Request.swift:711-756`).
- **Success criteria.** Core accepts only HTTP 200 (`successStatusCodes = [.ok]`) and body `Code` 1000 or 1001 (`Route.swift:105-110`). Anything else is a `ResponseError`.
- **JSON keys.** Decoder is `JSONDecoder(strategy: .driveImplementationOfDecapitaliseFirstLetter)` (Endpoint.swift:28). A wire key with exactly one leading uppercase letter is lowercased at the first letter (`LinkID` -> `linkID`); keys starting with 2+ uppercase letters are left as is (`MIMEType`, `XAttr`, `ID`, `URL`, `SRPVerifier`). All keys below are written as on the wire.
- **Type strictness.** The response dictionary is re-serialised and decoded with Swift `JSONDecoder`: `Bool` fields must be JSON `true`/`false` (0/1 fails); `Int` enum fields must be numbers; an unknown enum raw value fails the whole response.
- **`Date` fields.** The decoder uses the default `dateDecodingStrategy` (`.deferredToDate`), so `Date` fields must be JSON numbers; the client interprets them as seconds since 2001-01-01, not Unix epoch (no correction found in this slice). `TimeInterval`/`Int` time fields are plain numbers the app treats as Unix seconds.
- **In-body error shape.** After core succeeds, `PMAPIService+DriveAPIService.swift:102` first tries to decode `ErrorResponse` (`Code: Int`, `Error: String`, `ErrorDescription: String`, all required). If all three keys are present the call fails even with HTTP 200. Do not send `Error` + `ErrorDescription` in success bodies.
- **429.** `Client.request` (Client.swift:88) retries up to `maxRetryCount = 6` attempts on HTTP 429, honouring `Retry-After`, with a shared per-family gate. Response headers of every call are also fed to `UpgradeRequirementsParser`.

## Summary

| Method | Path | Swift type | Feature | iOS | macOS | Used |
|---|---|---|---|---|---|---|
| GET | `/drive/me/active` | `ActiveEndpoint` | Activity ping (telemetry) | yes | yes | yes, macOS only: `ActivityService.pingActive`. No iOS caller |
| GET | `{Block.URL}` (absolute, server-issued) | `DownloadBlockEndpoint` | File block download | yes | yes | yes: `DownloadBlockOperation.makeRequest` |
| GET | `/drive/v2/checklist/get-started` | `DriveChecklistEndpoint` | Storage bonus checklist promo | yes | yes | yes, iOS only: `StoragePromoBonusStatusRepository` |
| GET | `/drive/entitlements` | `DriveEntitlementsEndpoint` | Entitlements (public collaboration) | yes | yes | yes: `EntitlementsManager` |
| GET | `/drive/volumes/{volumeID}/events/{eventID}` | `EventsEndpoint` | Volume event loop polling | yes | yes | yes: `CloudSlot.scanEventsFromRemote` |
| GET | `/drive/volumes/{volumeID}/events/latest` | `LatestEventEndpoint` | Event loop start anchor | yes | yes | yes: `CloudSlot.fetchInitialEvent` |
| GET | `/drive/shares/{shareID}/folders/{folderID}/children` | `FolderChildrenEndpoint` | Folder listing (legacy, paged) | yes | yes | yes: `CloudSlot.scanChildren`, `FolderChildrenPages` |
| GET | `/drive/v2/volumes/{volumeID}/folders/{folderID}/children` | `FolderChildrenListV2Endpoint` | Metadata scan v2 (child ID listing) | yes | yes | yes: `FolderChildrenLister` |
| GET | `/drive/me/settings` | `GetDriveUserSettingsEndpoint` | Drive user settings bootstrap | yes | yes | yes: `DriveUserSettingsInitializerInteractor` |
| GET | `/drive/shares/{shareID}/files/{fileID}/revision/{revisionID}` | `GetRevisionEndpoint` | Short revision fetch | yes | yes | unused (both repos): wrapper `Client.getRevision(shareID:fileID:revisionID:)` has no caller |
| GET | `/drive/shares/{shareID}` | `GetShareBootstrapEndpoint` | Share bootstrap (keys + memberships) | yes | yes | yes: `Client.bootstrapShare`, `getMetadata(forShare:)` |
| GET | `/drive/shares/{shareID}` | `ShareEndpoint` | Same path, older decoder | yes | yes | yes: `CloudSlot.scanShare`, `scanShareAndRootFolder`, `bootstrapPhotosShare` |
| GET | `/drive/shares/{shareID}/links/{linkID}` | `LinkEndpoint` | Single link metadata | yes | yes | yes: `CloudSlot.scanNode`, `NodeScanner` |
| GET | `/drive/devices` | `ListDevicesEndpoint` | Computers tab | yes | yes | yes, iOS only: `ScannedDeviceDataSource` |
| GET | `/drive/v2/shares/{shareID}/external-invitations` | `ListExternalInvitationsEndpoint` | Sharing: external invitees | yes | yes | yes, iOS only: `InviteeListLoadInteractor`, `ExternalInvitationConverter` |
| GET | `/drive/v2/shares/{shareID}/members` | `ListShareMemberEndPoint` | Sharing: members | yes | yes | yes, iOS only: `InviteeListLoadInteractor` |
| GET | `/drive/v2/shares/{shareID}/invitations` | `ShareInvitationListEndpoint` | Sharing: pending Proton invitees | yes | yes | yes, iOS only: `InviteeListLoadInteractor` |
| GET | `/drive/volumes/{volumeID}/urls` | `ListShareURLEndpoint` | Shared-by-link listing per volume | yes | yes | yes: `PublicLinkScanner` |
| GET | `/drive/shares` | `ListSharesEndpoint` | Share listing with filters | yes | yes | yes: iOS populate/volume-lock, photo share lookup (`Client+Photos`) |
| GET | `/drive/shares` | `SharesEndpoint` | Same path, no query, older decoder | yes | yes | yes: `CloudSlot.scanVolumes` (result discarded) |
| GET | `/drive/shares/{shareID}/files/{fileID}/revisions/{revisionID}` | `RevisionEndpoint` | Full revision with block URLs | yes | yes | yes: `CloudSlot.scanRevision`, `RevisionScanner` |
| GET | `/drive/shares/{shareID}/files/{fileID}/revisions/{revisionID}/thumbnail` | `RevisionThumbnailEndpoint` | Thumbnail URL | yes | yes | unused in practice (both repos): only reachable via `CloudSlot.downloadThumbnailURL`, which nothing calls |
| GET | `/drive/shares/{shareID}/files/{fileID}/revisions` | `RevisionsEndpoint` | Revision list | yes | yes | unused (both repos): `Client.getRevisions` has no caller |
| GET | `/auth/modulus` | `ShareSRPEndpoint` | SRP modulus for public link password | yes | yes | yes: `PublicLinkCreator`, `PublicLinkUpdater` |
| GET | `/drive/shares/{shareID}/urls` | `ShareURLEndpoint` | Public links of one share | yes | yes | yes: `RemoteCachingPublicLinkProvider` |
| GET | `/drive/shares/{shareID}/trash` | `TrashListingEndpoint` | Trash (legacy, per share) | yes | yes | unused (both repos): `Client.getTrash` has no caller |
| GET | `/drive/volumes/{volumeID}/trash` | `ListVolumeTrashEndpoint` | Trash listing per volume | yes | yes | yes: `CloudSlot.fetchTrash`, `TrashScanner` |
| GET | `/drive/volumes` | `VolumesEndpoint` | Volume list at bootstrap | yes | yes | yes: `CloudSlot.scanVolumes` |
| DELETE | `/drive/v2/urls/{token}/bookmark` | `DeleteBookmarkEndpoint` | Remove a saved public-link bookmark | yes | yes | yes, iOS only: `DeleteBookmarkDataSource` |
| GET | `/drive/v2/shared-bookmarks` | `ListBookmarksEndpoint` | List saved public-link bookmarks | yes | yes | yes, iOS only: `Client.getBookmarks` |
| POST | `/drive/shares/{shareID}/links/fetch_metadata` | `LinksMetadataEndpoint` | Batch link metadata | yes | yes | yes: trash, public links, shared-by-me, photos, ancestors |

`Pagination/AllChildrenSequence.swift` declares no endpoint; `FolderChildrenPages` is a client-side pager over `FolderChildrenEndpoint`. `LinksMetadata/` holds only the `LinksMetadataRepository` protocol; the endpoint it wraps lives in `POST/LinksMetadataEndpoint.swift` and is documented here because it returns `LinksResponse` (may overlap the POST slice).

---

### `GET /drive/me/active`
- **Source:** ios-drive/PDClient/PDClient/GET/ActiveEndpoint.swift:20; wrapper Activity/Resource/Client+Activity.swift:21
- **Feature:** macOS background ping, once at start then every 6 h (`Constants.activeFrequency`), only when telemetry is enabled. mac-drive/ProtonDrive-macOS/ProtonDriveMac/ActivityService.swift:55. No call site in ios-drive.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int required; `Active` Bool required. Result is discarded.
- **Error codes handled:** none (failure only logged)
- **Notes:** `Active` must be a JSON boolean or decoding fails.

### `GET {Block.URL}` (block download)
- **Source:** ios-drive/PDClient/PDClient/GET/DownloadBlockEndpoint.swift:20; factory Infrastructure/EndpointFactory.swift:37
- **Feature:** downloading file content blocks. ios-drive/PDCore/PDCore/Downloader/BinaryDownload/DownloadBlockOperation.swift:94, created from `DownloadFileOperation.swift:356` and `LegacyDownloadFileOperation.swift:199`.
- **Auth:** bearer session. There is no separate token header: whatever token the server needs must be inside the URL itself.
- **Headers:** exactly the endpoint's own set, because the request bypasses ProtonCore: `x-pm-appversion`, `Accept: application/vnd.protonmail.v1+json`, `Content-Type: application/json;charset=utf-8`, `Authorization: Bearer <accessToken>`, `x-pm-uid: <UID>`, optional `x-pm-client-features`. No `x-pm-locale`, no custom `User-Agent`, no `pm-storage-token`.
- **Query:** whatever the server put in the URL; the client adds nothing.
- **Request body:** none
- **Response:** raw bytes, written to a temp file by `URLSession.downloadTask`. `Response { Code }` is declared but never decoded.
- **Error codes handled:** any status other than 200 fails the block with `BlockDownloadError(code:)`. No redirect or 206 handling in this code.
- **Notes:**
  - How the URL is obtained: `Revision.Blocks[].URL` from `RevisionEndpoint` is stored as `DownloadBlock.downloadUrl = meta.URL.absoluteString` (PDCore/CloudSlot/CoreData+PDClient.swift:144) and passed back verbatim as `URL(string: block.downloadUrl)`. The client never reads `BareURL`/`Token` for blocks; this model has only `URL`.
  - The URL must be absolute (scheme + host) and unique per block: `DownloadBlock` rows are keyed by `downloadUrl` (CloudSlot.swift:1108).
  - Session is `URLSessionConfiguration.ephemeral`, 16 connections per host.
  - Expiry: client assumes links live 30 min (`linkExpiredTime = 30*60 - 60`, `expiredBuffer = 5*60`, DownloadFileOperation.swift:63). Before that it re-calls `RevisionEndpoint` and restarts with the new URLs, so each revision fetch must return fresh, valid URLs.
  - Block bytes are the encrypted block; decryption is outside this slice.

### `GET /drive/v2/checklist/get-started`
- **Source:** ios-drive/PDClient/PDClient/GET/DriveChecklistEndpoint.swift:22
- **Feature:** iOS storage-bonus onboarding checklist. ios-drive/ProtonDrive-iOS/ProtonDrive/StorageBonusPromo/ShowStorageBonusPromo/Data/StoragePromoBonusStatusRepository.swift:51. No macOS caller.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** all required unless marked:
  - `Code` Int
  - `Items` [String]
  - `CreatedAt` Double, optional (missing -> epoch 0)
  - `ExpiresAt` Double, optional (missing -> epoch 0)
  - `UserWasRewarded` Bool
  - `Seen` Bool
  - `Completed` Bool
  - `RewardInGB` Int
  - `Visible` Bool
- **Error codes handled:** none
- **Notes:** `CreatedAt`/`ExpiresAt` are converted with `Date(timeIntervalSince1970:)`. Item string values are not enumerated in this slice.

### `GET /drive/entitlements`
- **Source:** ios-drive/PDClient/PDClient/GET/DriveEntitlementsEndpoint.swift:22
- **Feature:** entitlement refresh. ios-drive/PDCore/PDCore/Entitlements/EntitlementsManager.swift:63 (same in mac-drive).
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int required; `Entitlements` object required:
  - `PublicCollaboration` Bool required
- **Error codes handled:** none

### `GET /drive/volumes/{volumeID}/events/{eventID}`
- **Source:** ios-drive/PDClient/PDClient/GET/EventsEndpoint.swift:103
- **Feature:** per-volume event loop polling. `CloudSlot.scanEventsFromRemote` (PDCore/CloudSlot/CloudSlot.swift:797) from `DriveEventsLoop.poll` (PDCore/CoreEvents/DriveEventsLoop.swift:103).
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none. `{eventID}` is the last known event ID.
- **Request body:** none
- **Response (`EventsResponse`):**
  - `Code` Int required
  - `EventID` String required (new anchor)
  - `More` Int required, enum `More`: 0 false, 1 true
  - `Refresh` Int required, enum `Refresh`: 0 false, 1 true
  - `Events` array required, each `Event`:
    - `EventID` String required
    - `EventType` Int required, enum `EventType`: 0 delete, 1 create, 2 updateContent, 3 updateMetadata
    - `CreateTime` Double required
    - `ContextShareID` String, required except for delete events (missing -> `""`)
    - `Link` required. Full `Link` (see Shared models) for create/update. For delete, a minimal `{ "LinkID": String }` is accepted and expanded to an empty deleted link.
    - `Data` object optional: `ExternalInvitationSignup` String optional
- **Error codes handled:** none specific
- **Notes:** `More`/`Refresh` are integers here, not booleans. `Refresh == 1` means the client clears its cache (`requiresClearCache`); `More == 1` means poll again immediately. A non-delete event whose `Link` fails full `Link` decoding fails the whole page. `Data.ExternalInvitationSignup` triggers external-invitation conversion (PDCore/CoreEvents/DriveEventsLoopProcessor.swift:230).

### `GET /drive/volumes/{volumeID}/events/latest`
- **Source:** ios-drive/PDClient/PDClient/GET/LatestEventEndpoint.swift:22
- **Feature:** initial event anchor when an event loop starts. `CloudSlot.fetchInitialEvent` (CloudSlot.swift:791), called from DriveEventsLoop.swift:88 and Tower+Events.swift:103.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int required; `EventID` String required
- **Error codes handled:** none

### `GET /drive/shares/{shareID}/folders/{folderID}/children`
- **Source:** ios-drive/PDClient/PDClient/GET/FolderChildrenEndpoint.swift:56
- **Feature:** folder browsing and tree scans. `CloudSlot.scanChildren` (CloudSlot.swift:392, 414) from `NodesFetching.swift:74` (Finder paging) and `ScanNodeOperation.swift:171` (offline/download tree scan); `FolderChildrenPages` used by the diagnostic `CloudChildrenProvider.swift:35`.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** all optional, sent only when the caller passes them:
  - `Page` Int (0-based)
  - `PageSize` Int (callers use 150)
  - `ShowAll` = `1` (sent by `ScanNodeOperation.swift:167` when `shouldIncludeDeletedItems` is set, i.e. to include deleted/trashed children)
  - `Keys` = `1` (`.withKeys`; no caller found)
  - `Sort` String, enum `SortField`: `MIMEType`, `Size`, `ModifyTime` (sent by `NodesFetching.swift:68` when the UI sort maps to an API sort)
  - `Desc` Int, enum `SortOrder`: 0 asc, 1 desc (sent together with `Sort`)
  - `Thumbnails` = `1` (no caller found)
- **Request body:** none
- **Response:** `Code` Int required; `Links` [Link] required (see Shared models)
- **Error codes handled:** none specific
- **Notes:** no `More` flag. `FolderChildrenPages` stops when a page has fewer than `PageSize` items. `CloudSlot.scanChildren` drops links with `State == 0` (draft) and replaces the folder's children when no `Page` is sent, appends otherwise.

### `GET /drive/v2/volumes/{volumeID}/folders/{folderID}/children`
- **Source:** ios-drive/PDClient/PDClient/GET/FolderChildrenListV2Endpoint.swift:37
- **Feature:** metadata refresh "Sync v2": lists child link IDs only. `FolderChildrenLister.listAllChildren` (PDCore/RefreshingNodesService/FolderChildrenLister.swift:60), built in `MetadataScanEngineV2.swift:114`.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:**
  - `AnchorID` String optional (omitted on first page)
  - `FoldersOnly` `0`/`1` required, always sent
- **Request body:** none
- **Response (`FolderChildrenListV2Response`):**
  - `Code` Int required
  - `LinkIDs` [String] required
  - `AnchorID` String optional
  - `More` Bool required (JSON boolean)
- **Error codes handled:** none specific; each page is retried through `ScanRetry` with `HttpClientResilience.Configuration.forDriveAPICalls`.
- **Notes:** anchor pagination. If `More` is true but `AnchorID` is missing or repeats, the client logs and abandons the rest of the listing.

### `GET /drive/me/settings`
- **Source:** ios-drive/PDClient/PDClient/GET/GetDriveUserSettingsEndpoint.swift:74
- **Feature:** Drive user settings load. `Client.fetchUserSettings` (Client+Async.swift:602) from PDCore/User/UserInfo/Settings/DriveUserSettingsInitializerInteractor.swift:69, 87.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response (`DriveUserSettingsResponse`):**
  - `Code` Int required
  - `UserSettings` object required, every field optional/nullable:
    - `Layout` Int, `Sort` Int, `RevisionRetentionDays` Int, `B2BPhotosEnabled` Bool, `DocsCommentsNotificationsEnabled` Bool, `DocsCommentsNotificationsIncludeDocumentName` Bool, `PhotoTags` [Int]
  - `Defaults` object required, every field required:
    - `RevisionRetentionDays` Int, `B2BPhotosEnabled` Bool, `DocsCommentsNotificationsEnabled` Bool, `DocsCommentsNotificationsIncludeDocumentName` Bool, `PhotoTags` [Int]
- **Error codes handled:** none
- **Notes:** `Defaults` with all five fields is mandatory or the call fails. Meaning of `Layout`/`Sort` integers not determined from source in this slice.

### `GET /drive/shares/{shareID}/files/{fileID}/revision/{revisionID}`
- **Source:** ios-drive/PDClient/PDClient/GET/GetRevisionEndpoint.swift:22
- **Feature:** none found. Wrapper `Client.getRevision(shareID:fileID:revisionID:) -> RevisionShort` (Client+Async.swift:87) has no caller in ios-drive or mac-drive.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int required; `Revision` `RevisionShort` required (see Shared models)
- **Error codes handled:** none
- **Notes:** path segment is singular `revision`, unlike `RevisionEndpoint`. Dead code; low priority.

### `GET /drive/shares/{shareID}` (decoded as `GetShareBootstrapEndpoint.Response`)
- **Source:** ios-drive/PDClient/PDClient/GET/GetShareBootstrapEndpoint.swift:20
- **Feature:** share bootstrap with keys and memberships. `Client.bootstrapShare` (Client+Async.swift:192) from `PublicLinkProvider.swift:68, 91`, `RemoteSharesBootstrapStarter.swift:105` (iOS login populate, via `bootstrapRoot`), `ScannedDeviceDataSource.swift:48`, `RemotePhotoVolumeBootstrapResource.swift:41`; `Client.getMetadata(forShare:)` (Client+Async.swift:482) from `ShareMetadataController.swift:227`, `SharedWithMeLinksMetadataRetriever.swift:105`, `ExternalInvitationConverter.swift:49`.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response (`BootstrapedShareResponse`, alias `ShareMetadata`):**
  - `Code` Int required
  - `ShareID` String required
  - `VolumeID` String required
  - `Type` Int required (source comment: "1=folder, 2=file"; compare `Share.Type` below)
  - `State` Int required (source comment: "0=draft, 1=active, 2=trashed")
  - `Creator` String required
  - `Locked` Bool optional
  - `CreateTime` Int optional
  - `ModifyTime` Int optional
  - `LinkID` String required
  - `LinkType` Int required, enum `LinkType`: 1 folder, 2 file, 3 album
  - `Key` String required
  - `Passphrase` String required
  - `PassphraseSignature` String required
  - `AddressID` String optional
  - `AddressKeyID` String optional
  - `Memberships` array required (may be empty), each `Membership`:
    - `MemberID` String required
    - `ShareID` String required
    - `AddressID` String required
    - `AddressKeyID` String required
    - `Inviter` String required
    - `Permissions` Int required
    - `KeyPacket` String required
    - `KeyPacketSignature` String optional
    - `SessionKeySignature` String optional
    - `State` Int required
    - `Unlockable` Bool optional
    - `CreateTime` Int required
    - `ModifyTime` Int required
  - `RootLinkRecoveryPassphrase` String optional
  - `EditorsCanShare` Bool optional
- **Error codes handled:** none specific
- **Notes:** `Key` is the share's armored key, `Passphrase` its encrypted passphrase, `PassphraseSignature` the signature over it; `Memberships[].KeyPacket` carries the share passphrase session key for a member. Exact key usage is in PDCore decryption code, outside this slice. `bootstrapRoot` runs this call concurrently with `POST .../links/fetch_metadata` for the root link.

### `GET /drive/shares/{shareID}` (decoded as `Share`)
- **Source:** ios-drive/PDClient/PDClient/GET/ShareEndpoint.swift:20
- **Feature:** main/root share scan at bootstrap. `CloudSlot.scanShare` (CloudSlot.swift:265), `scanShareAndRootFolder` (CloudSlot.swift:336, from `scanRootsAsync`), `Client.bootstrapPhotosShare` (Photos/Client+Photos.swift:54), diagnostic `CloudHierarchyDumper.swift:44`.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** the body is decoded directly as `Share` (see Shared models). `Code` is not decoded. Required: `Flags`, `ShareID`, `VolumeID`, `LinkID`, `Creator`, `Key`, `Passphrase`, `PassphraseSignature`, `Type`. Optional: `AddressID`.
- **Error codes handled:** none specific
- **Notes:** same wire call as the previous section with a stricter decoder: the server response must satisfy both, so `Flags` (Int) and a `Type` in 0...4 are mandatory on this route.

### `GET /drive/shares/{shareID}/links/{linkID}`
- **Source:** ios-drive/PDClient/PDClient/GET/LinkEndpoint.swift:26
- **Feature:** fetch one node. `Client.getNode` (legacy, Client+Legacy.swift:77) from `CloudSlot.scanNode` (CloudSlot.swift:439); `Client.getLink` from CloudSlot.swift:648, `NodeFetchAndCacheService.swift:37`, `CloudHierarchyDumper.swift:45`; `Client.getNode(shareID:nodeID:)` from `NodeScanner.swift:32`; `bootstrapPhotosRoot` in Client+Photos.swift.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int required; `Link` `Link` required (see Shared models)
- **Error codes handled:** none in this slice
- **Notes:** the initializer throws `InvalidLinkIdError` without sending anything if `linkID` parses as a UUID (`UUID(uuidString:) != nil`). A self-hosted server must not issue UUID-formatted link IDs.

### `GET /drive/devices`
- **Source:** ios-drive/PDClient/PDClient/GET/ListDevicesEndpoint.swift:22
- **Feature:** iOS Computers tab. ios-drive/ProtonDrive-iOS/ProtonDrive/Computers/ComputerList/Data/ScannedDeviceDataSource.swift:29. No macOS caller of this type.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int required; `Devices` array required, each:
  - `Device` object required:
    - `DeviceID` String required
    - `VolumeID` String required
    - `CreationTime` number required (decoded as `Date`)
    - `ModifyTime` number optional (`Date`)
    - `LastSyncTime` number optional (`Date`)
    - `Type` Int required (caller maps 1 windows, 2 macOS, 3 linux, other -> windows)
    - `SyncState` Int required
  - `Share` object required:
    - `ShareID` String required
    - `Name` String required
    - `LinkID` String required
- **Error codes handled:** none
- **Notes:** the times are `Date` under the default strategy (see Conventions). Follow-up calls: links metadata by volume for all `Share.LinkID` using the first device's `VolumeID`, then `GET /drive/shares/{shareID}` per device.

### `GET /drive/v2/shares/{shareID}/external-invitations`
- **Source:** ios-drive/PDClient/PDClient/GET/ListExternalInvitationsEndpoint.swift:22
- **Feature:** sharing screen invitee list and external-invitation conversion. ios-drive/PDCore/PDCoreIOS/Sharing/SharingMember/ShareConfig/Domain/InviteeListLoadInteractor.swift:58; PDCoreIOS/Sharing/Application/ExternalInvitationConverter.swift:77. iOS only.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int required; `ExternalInvitations` [`ExternalInvitation`] required (see Shared models)
- **Error codes handled:** none

### `GET /drive/v2/shares/{shareID}/members`
- **Source:** ios-drive/PDClient/PDClient/GET/ListShareMemberEndPoint.swift:22
- **Feature:** sharing screen member list. InviteeListLoadInteractor.swift:63. iOS only.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int required; `Members` [`ShareMember`] required (see Shared models)
- **Error codes handled:** none

### `GET /drive/v2/shares/{shareID}/invitations`
- **Source:** ios-drive/PDClient/PDClient/GET/ShareInvitationListEndpoint.swift:22
- **Feature:** sharing screen pending Proton-user invitations. InviteeListLoadInteractor.swift:53. iOS only.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int required; `Invitations` [`ShareMemberInvitation`] required (see Shared models)
- **Error codes handled:** none

### `GET /drive/volumes/{volumeID}/urls`
- **Source:** ios-drive/PDClient/PDClient/GET/ListShareURLEndpoint.swift:22
- **Feature:** scan of all public links in a volume. PDCore/CloudSlot/FolderCreator/PublicLinkScanner.swift:44 (both repos).
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** `Page` Int optional, `PageSize` Int optional (caller always sends both; page starts at 0, size 150)
- **Request body:** none
- **Response:**
  - `Code` Int required
  - `More` Bool required (JSON boolean)
  - `ShareURLContexts` array required, each:
    - `ContextShareID` String required
    - `ShareURLs` [`ShareURLMeta`] required (see Shared models)
    - `LinkIDs` [String] required
- **Error codes handled:** none
- **Notes:** client pages until `More` is false; for each context it batches `LinkIDs` in groups of 150 into `POST /drive/shares/{contextShareID}/links/fetch_metadata`.

### `GET /drive/shares` (decoded as `ListSharesEndpoint.Response`)
- **Source:** ios-drive/PDClient/PDClient/GET/ListSharesEndpoint.swift:22
- **Feature:** share discovery. `Client.listShares(showAll: .disabled)` from ios-drive/ProtonDrive-iOS/ProtonDrive/DependencyContainer/DC+Populate.swift:260 and VolumeLock/Injection/VolumeLockFactory.swift:48; `listShares(parameters:)` from PDPhotos `RemotePhotoVolumeBootstrapResource.swift:53`; `Client.getActivePhotoShares` (Photos/Client+Photos.swift:46, `ShareType=4&ShowAll=0`), used by `CloudSlot.scanRootsAsync` in both repos.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** all optional:
  - `AddressID` String
  - `ShowAll` Int, enum `ShowAll`: 0 default, 1 disabled
  - `ShareType` Int, enum `ShareType`: 1 main, 2 standard, 3 device, 4 photos
- **Request body:** none
- **Response:** `Code` Int required; `Shares` array required, each `ShareListing`:
  - `ShareID` String required
  - `VolumeID` String required
  - `Type` Int required: 1 main, 2 standard, 3 device, 4 photos
  - `State` Int required: 1 active, 2 deleted, 3 restored, 6 locked
  - `Creator` String required
  - `Locked` Bool optional
  - `CreateTime` Int optional
  - `ModifyTime` Int optional
  - `LinkID` String required
  - `VolumeType` Int required: 1 regular, 2 photo
- **Error codes handled:** none
- **Notes:** any `Type`, `State` or `VolumeType` outside the listed values fails the whole response. `getActivePhotoShares` keeps shares with `State == 1` and `Locked != true`.

### `GET /drive/shares` (decoded as `SharesEndpoint.Response`)
- **Source:** ios-drive/PDClient/PDClient/GET/SharesEndpoint.swift:20
- **Feature:** called first in `CloudSlot.scanVolumes` (CloudSlot.swift:298), result discarded. Source comment: "the BE updates volume state as a hidden side effect".
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int required; `Shares` [`ShareShort`] required: `ShareID`, `VolumeID`, `Flags` (Int), `LinkID`, `Creator`, all required (see Shared models)
- **Error codes handled:** none
- **Notes:** although the result is unused, a decoding failure throws and aborts `scanVolumes`. So share objects on this route need `Flags` as well as the `ShareListing` fields above.

### `GET /drive/shares/{shareID}/files/{fileID}/revisions/{revisionID}`
- **Source:** ios-drive/PDClient/PDClient/GET/RevisionEndpoint.swift:20
- **Feature:** fetch a revision with its block list before or during download, and on link expiry. `CloudSlot.scanRevision` (CloudSlot.swift:609 legacy, 628 async) from `DownloadFileOperation.swift:203` and `LegacyDownloadFileOperation.swift:73`; `RevisionScanner.swift:32`.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** `random` Int 0...100, always sent, cache-buster only. No `FromBlockIndex`/`PageSize` is sent by this type.
- **Request body:** none
- **Response:** `Code` Int required; `Revision` `Revision` required (see Shared models), including `Blocks[]` with absolute `URL`.
- **Error codes handled:** none specific
- **Notes:** the client expects every block of the revision in one response (no pagination in this type). `Blocks[].URL` feeds `DownloadBlockEndpoint`.

### `GET /drive/shares/{shareID}/files/{fileID}/revisions/{revisionID}/thumbnail`
- **Source:** ios-drive/PDClient/PDClient/GET/RevisionThumbnailEndpoint.swift:34
- **Feature:** none reachable. `Client.getRevisionThumbnailURL` (Client+Legacy.swift:235) is forwarded by `CloudSlot.downloadThumbnailURL` (CloudSlot.swift:804) and `VolumeDBCloudSlot.swift:231`, but no caller of `downloadThumbnailURL` exists in either repo.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** `Type` Int required (thumbnail type; PDCore `ThumbnailType`: 1 default, 2 photos)
- **Request body:** none
- **Response:** `Code` Int required; `ThumbnailLink` String required, must parse as a URL
- **Error codes handled:** none

### `GET /drive/shares/{shareID}/files/{fileID}/revisions`
- **Source:** ios-drive/PDClient/PDClient/GET/RevisionsEndpoint.swift:20
- **Feature:** none found. `Client.getRevisions` (Client+Legacy.swift:100) has no caller in either repo.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int required; `Revisions` [`RevisionShort`] required
- **Error codes handled:** none

### `GET /auth/modulus`
- **Source:** ios-drive/PDClient/PDClient/GET/ShareSRPEndpoint.swift:25
- **Feature:** creating or changing a public link password. `Client.getModulusSRP` (Client+Async.swift:251) from PDCore/SharingManager/PublicLinkCreator.swift:45 and PublicLinkUpdater.swift:99. Legacy `getSRPModulus` (Client+Legacy.swift:22) has no caller.
- **Auth:** the endpoint adds no `Authorization`/`x-pm-uid` itself; ProtonCore still attaches the session because `Request.isAuth` defaults to true.
- **Headers:** base headers only from the endpoint (`x-pm-appversion`, `Accept`, `Content-Type`, optional `x-pm-client-features`), plus core's additions.
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int required; `Modulus` String required; `ModulusID` String required
- **Error codes handled:** none
- **Notes:** path has no `/drive` prefix (`components.path = "/auth/modulus"`). `Modulus` is the SRP modulus used to build `SRPVerifier` for the share URL; `ModulusID` is sent back as `SRPModulusID`.

### `GET /drive/shares/{shareID}/urls`
- **Source:** ios-drive/PDClient/PDClient/GET/ShareURLEndpoint.swift:20
- **Feature:** opening an existing public link for a node. `Client.getShareUrl(shareID:)` (Client+Async.swift:46) from PDCore/SharingManager/PublicLinkProvider.swift:69. Legacy completion variant (Client+Legacy.swift:57) has no caller.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:**
  - `Code` Int required
  - `ShareURLs` [`ShareURLMeta`] required
  - `Links` object optional: map of LinkID -> `Link` (decoded, never read)
- **Error codes handled:** none

### `GET /drive/shares/{shareID}/trash`
- **Source:** ios-drive/PDClient/PDClient/GET/TrashListingEndpoint.swift:20
- **Feature:** none found. `Client.getTrash` (Client+Legacy.swift:303) has no caller in either repo; superseded by the volume trash route.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** `Page` Int, `PageSize` Int (wrapper always sends both)
- **Request body:** none
- **Response:** `Code` Int required; `Links` [Link] required; `Parents` object required: map of String -> `Link`
- **Error codes handled:** none

### `GET /drive/volumes/{volumeID}/trash`
- **Source:** ios-drive/PDClient/PDClient/GET/TrashListingEndpoint.swift:65 (`ListVolumeTrashEndpoint`)
- **Feature:** Trash screen and trash scan. `Client.listVolumeTrash` (Client+Async.swift:522) from `CloudSlot.fetchTrash` (CloudSlot.swift:358, via `TrashModel.swift:112`) and `TrashScanner.swift:45`.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** `Page` Int optional, `PageSize` Int optional (caller always sends both; page from 0, size 150)
- **Request body:** none
- **Response:** `Code` Int required; `Trash` array required, each:
  - `ShareID` String required
  - `LinkIDs` [String] required
  - `ParentIDs` [String] required
- **Error codes handled:** none
- **Notes:** no `More` flag. The client requests the next page until a page returns an empty `Trash` array, so the server must eventually return `Trash: []`. For each entry with non-empty `LinkIDs` the client calls `POST /drive/shares/{shareID}/links/fetch_metadata` with all the IDs of that entry in one request.

### `GET /drive/volumes`
- **Source:** ios-drive/PDClient/PDClient/GET/VolumesEndpoint.swift:20
- **Feature:** bootstrap and volume discovery. `Client.getVolumes()` (Client+Async.swift:69) from `CloudSlot.scanVolumes` (CloudSlot.swift:299), PDPhotos `RemotePhotosVolumeFetchResource.swift:43`, diagnostic `CloudHierarchyDumper.swift:42`. Legacy completion variant (Client+Legacy.swift:29) has no caller found.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int required; `Volumes` [`Volume`] required (see Shared models)
- **Error codes handled:** none
- **Notes:** `scanRootsAsync` picks the first volume with `State == 1` (active), then loads `Share.ShareID` of that volume through `GET /drive/shares/{shareID}` and its root link. No active volume means "main share not found" (triggers volume creation elsewhere).

### `DELETE /drive/v2/urls/{token}/bookmark`
- **Source:** ios-drive/PDClient/PDClient/Bookmarks/DeleteBookmarkEndpoint.swift:20
- **Feature:** removing a saved public-link bookmark from Shared with me. ios-drive/ProtonDrive-iOS/ProtonDrive/Sharing/Bookmarks/ListBookmark/DataSource/DeleteBookmarkDataSource.swift:28. iOS only.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int required
- **Error codes handled:** none
- **Notes:** `{token}` is the public share URL token (`Bookmarks[].Token.Token`).

### `GET /drive/v2/shared-bookmarks`
- **Source:** ios-drive/PDClient/PDClient/Bookmarks/ListBookmarksEndpoint.swift:59
- **Feature:** listing saved public-link bookmarks. ios-drive/ProtonDrive-iOS/ProtonDrive/Sharing/Bookmarks/ListBookmark/DataSource/RemoteInvitationsDataSourceProtocol.swift:24. iOS only.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none (no pagination)
- **Request body:** none
- **Response (`ListBookmarksResponse`):**
  - `Code` Int required
  - `Bookmarks` array required, each:
    - `EncryptedUrlPassword` String required
    - `CreateTime` Int required (Unix seconds; converted with `timeIntervalSince1970`)
    - `Token` object required:
      - `Token` String required
      - `LinkType` Int required
      - `LinkID` String required
      - `SharePasswordSalt` String required
      - `SharePassphrase` String required
      - `ShareKey` String required
      - `NodePassphrase` String required
      - `NodeKey` String required
      - `Name` String required
      - `ContentKeyPacket` String optional
      - `MIMEType` String optional
      - `Permissions` Int required
      - `Size` Int optional
      - `NodeHashKey` String optional
      - `ThumbnailURLInfo` object optional:
        - `Url` String optional
        - `BareURL` String optional
        - `Token` String optional
- **Error codes handled:** none
- **Notes:** the Swift property is `url`, so only wire key `Url` or `url` populates it; a key spelled `URL` is ignored by the key strategy (field stays nil, no error). `EncryptedUrlPassword` is the URL password encrypted for the user; the share key chain (`SharePasswordSalt`, `SharePassphrase`, `ShareKey`, `NodePassphrase`, `NodeKey`) is unlocked from that password. Exact derivation is in the app's bookmark decryption code, outside this slice.

### `POST /drive/shares/{shareID}/links/fetch_metadata`
- **Source:** ios-drive/PDClient/PDClient/POST/LinksMetadataEndpoint.swift:22; protocol LinksMetadata/Domain/LinksMetadataRepository.swift:18; wrappers Client+Async.swift:198 (`getLinkMetadata`, first link only) and :457 (`getLinksMetadata`)
- **Feature:** batch metadata for known link IDs: trash (CloudSlot.swift:368, TrashScanner.swift:53), ancestor resolution (CloudSlot.swift:520), public links (PublicLinkScanner.swift:70), new Proton doc (`NewProtonFileInteractor.swift:57`), root bootstrap (`bootstrapRoot`, Client+Async.swift:187); iOS only: photos (`PhotosMetadataLoadInteractor.swift:59`), shared-by-me (`SequentialSharedByMeLinksRepository.swift:73`), photo diagnostics.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:**
  - `LinkIDs` [String] required. Encoded with a plain `JSONEncoder` from a literal dictionary key, so the wire key is exactly `LinkIDs`.
- **Response (`LinksResponse`):**
  - `Code` Int required
  - `Links` [Link] required
  - `Parents` [Link] required (array, may be empty)
- **Error codes handled:** none in the wrapper. `getLinkMetadata` throws `Errors.invalidResponse` if `Links` is empty.
- **Notes:** callers chunk IDs to 150 (`CloudSlot.maxBatchSize`), except the trash path which sends a whole trash page entry at once (up to the 150 page size). `sortedLinks` orders `Parents + Links` parent-first client-side. In ancestor resolution, IDs requested but not returned are treated as deleted on the backend, so the server should omit unknown/deleted links rather than fail the batch.

---

## Shared models

All from `ios-drive/PDClient/PDClient/Model/` (identical in mac-drive). Wire names shown. "req" = non-optional in Swift: missing or null fails decoding of the enclosing response.

### `Link` (Model/Link.swift:21)

| Wire key | Type | Req | Notes |
|---|---|---|---|
| `VolumeID` | String | req on iOS only | Stored property under `#if os(iOS)`. On macOS it is a computed `""` and not decoded |
| `LinkID` | String | req | |
| `ParentLinkID` | String | opt | nil for root |
| `Type` | Int | req | `LinkType` |
| `Name` | String | req | Encrypted name (armored) |
| `NameSignatureEmail` | String | opt | |
| `Hash` | String | req | Name hash; required even for root |
| `State` | Int | req | `NodeState` |
| `ExpirationTime` | Double | opt | Deprecated, "always null" |
| `Size` | Int | req | Deprecated: encrypted size |
| `MIMEType` | String | req | |
| `Attributes` | Int | req | Deprecated, "Always returns 1" |
| `Permissions` | Int | req | Deprecated, "Always returns 7, read+write+execute" |
| `NodeKey` | String | req | Armored node private key |
| `NodePassphrase` | String | req | Encrypted node key passphrase |
| `NodePassphraseSignature` | String | req | |
| `SignatureEmail` | String | req | |
| `CreateTime` | Double | req | |
| `ModifyTime` | Double | req | |
| `Trashed` | Double | opt | Trash time |
| `SharingDetails` | object | opt | `SharingDetails` |
| `NbUrls` | Int | req | Deprecated |
| `ActiveUrls` | Int | req | Deprecated |
| `UrlsExpired` | Int | req | Deprecated |
| `XAttr` | String | opt | Encrypted extended attributes |
| `FileProperties` | object | opt | |
| `FolderProperties` | object | opt | |
| `DocumentProperties` | object | opt | |
| `PhotoProperties` | object | opt | |
| `AlbumProperties` | object | opt | |
| `OwnedBy` | object | opt | |

Nested:
- `SharingDetails`: `ShareID` String req; `ShareUrl` object opt (`ShareURL`).
- `ShareURL` (alias `ShareURLShortMeta`): `ShareUrlID` String req; `Token` String opt; `ExpireTime` number opt (`Date`); `CreateTime` number req (`Date`); `NumAccesses` Int req; `ShareID` String req (deprecated).
- `FileProperties`: `ContentKeyPacket` String req; `ContentKeyPacketSignature` String opt; `ActiveRevision` `RevisionShort` opt.
- `FolderProperties`: `NodeHashKey` String req.
- `DocumentProperties`: `Size` Int req.
- `PhotoProperties`: `Albums` array req of `{ AlbumLinkID String req }`; `Tags` [Int] opt.
- `AlbumProperties`: `Locked` Bool req; `CoverLinkID` String opt; `LastActivityTime` Double req; `NodeHashKey` String req; `PhotoCount` Int req.
- `OwnedBy`: `Email` String opt; `Organization` String opt.

Enums:
- `LinkType` (Int): 1 folder, 2 file, 3 album.
- `NodeState` (Int): 0 draft, 1 active, 2 deleted, 3 deleting. Used for link state and revision state. Any other value fails decoding.
- `PermissionMask`, `AttriburesMask`: plain `Int` typealiases (Model/Volume.swift:20), no cases defined.

`Link.emptyDeletedLink(id:)` is the client-side placeholder for delete events (type file, state deleted, everything else empty/zero).

### `RevisionShort` (Model/Revision.swift:20)

| Wire key | Type | Req | Notes |
|---|---|---|---|
| `ID` | String | req | Revision ID |
| `CreateTime` | Double | req | |
| `Size` | Int | req | |
| `ManifestSignature` | String | opt | nil for drafts |
| `SignatureAddress` | String | opt | |
| `State` | Int | req | `NodeState` |
| `ThumbnailDownloadUrl` | String (URL) | opt | Must be a valid URL when present |
| `Thumbnail` | Int | req | 0/1 flag, read as `hasThumbnail`; integer, not boolean |
| `Thumbnails` | array | opt | `Thumbnail` |
| `Photo` | object | opt | `Photo` |

### `Revision` (Model/Revision.swift:51)

| Wire key | Type | Req | Notes |
|---|---|---|---|
| `ID` | String | req | |
| `CreateTime` | Double | req | |
| `Size` | Int | req | |
| `ManifestSignature` | String | opt | |
| `SignatureAddress` | String | opt | |
| `State` | Int | req | `NodeState` |
| `Blocks` | array | req | `Block`; may be empty |
| `Thumbnail` | Int | req | 0/1 |
| `ThumbnailHash` | String | opt | SHA-256 of the thumbnail data packet is compared against it (PDCore Thumbnail+Decryption.swift:55) |
| `ThumbnailDownloadUrl` | String (URL) | opt | |
| `XAttr` | String | opt | |

- `Block`: `Index` Int req; `Hash` String req; `URL` String (absolute URL) req; `EncSignature` String opt; `SignatureEmail` String opt. No `BareURL`/`Token` fields are decoded.
- `Thumbnail`: `ThumbnailID` String req; `Type` Int req; `Hash` String req; `Size` Int req. `Type` is a bare Int in PDClient; PDCore maps it to `ThumbnailType`: 1 default, 2 photos.
- `Photo`: `LinkID` String req; `CaptureTime` Double req; `AddedTime` number opt (`Date`); `MainPhotoLinkID` String opt; `RelatedPhotosLinkIDs` [String] opt; `Hash` String req (name hash); `ContentHash` String opt; `Exif` String opt (deprecated).

### `Share` (Model/Share.swift:41) and `ShareShort` (:20)

`Share`:

| Wire key | Type | Req | Notes |
|---|---|---|---|
| `Flags` | Int | req | `Share.Flags` option set |
| `ShareID` | String | req | |
| `VolumeID` | String | req | |
| `LinkID` | String | req | Root link of the share |
| `Creator` | String | req | |
| `AddressID` | String | opt | |
| `Key` | String | req | Armored share key |
| `Passphrase` | String | req | Encrypted share passphrase |
| `PassphraseSignature` | String | req | |
| `Type` | Int | req | `Share.Type` |

`ShareShort`: `ShareID`, `VolumeID`, `Flags` (Int), `LinkID`, `Creator`, all req.

Enums:
- `Share.Flags` (OptionSet over Int): `main` = 1 (bit 0). Only bit defined; other bits decode without error.
- `Share.Type` (Int): 0 undefined, 1 main, 2 standard, 3 device, 4 photos.
- `ShareListing.Type` (GET/ListSharesEndpoint.swift:98): 1 main, 2 standard, 3 device, 4 photos (no 0).
- `ShareListing.State`: 1 active, 2 deleted, 3 restored, 6 locked.
- `ShareListing.VolumeType`: 1 regular, 2 photo.

### `ShareMember`, invitations, permissions (Model/ShareMember.swift)

`AccessPermission` (OptionSet over Int, bitmask on the wire): `write` = 2 (1<<1), `read` = 4 (1<<2), `admin` = 16 (1<<4). Derived: viewer = 4, editor = 6, admin = 22. `isViewer` = has read and not write; `isEditor` = has read+write; `isAdmin` = has read+write+admin.

`ShareMember` (:117), all req:
- `CreateTime` number (`Date`), `Email` String, `InviterEmail` String, `KeyPacket` String, `KeyPacketSignature` String, `MemberID` String, `Permissions` Int (`AccessPermission`), `SessionKeySignature` String.

`ShareMemberInvitation` (:61), all req:
- `InvitationID` String, `InviterEmail` String, `InviteeEmail` String, `Permissions` Int, `KeyPacket` String, `KeyPacketSignature` String, `CreateTime` number (`Date`).

`ExternalInvitation` (:89), all req:
- `CreateTime` number (`Date`), `ExternalInvitationID` String, `ExternalInvitationSignature` String, `InviteeEmail` String, `InviterEmail` String, `Permissions` Int, `State` Int (`ExternalInviteState`).

`ExternalInviteState` (Int): 1 pending, 2 registered.

Note `ShareMember.KeyPacketSignature` and `SessionKeySignature` are required here but optional in `BootstrapedShareResponse.Membership`.

### `ShareURLMeta` (Model/ShareURLMeta.swift:20)

| Wire key | Type | Req | Notes |
|---|---|---|---|
| `Token` | String | req | Public URL token |
| `ShareURLID` | String | req | |
| `ShareID` | String | req | |
| `ExpirationTime` | Double | opt | |
| `LastAccessTime` | Double | opt | |
| `MaxAccesses` | Int | req | |
| `NumAccesses` | Int | req | |
| `Name` | String | opt | |
| `CreatorEmail` | String | req | |
| `Permissions` | Int | req | `ShareURLMeta.Permissions` |
| `CreateTime` | Double | req | |
| `Flags` | Int | req | `ShareURLMeta.Flags` |
| `UrlPasswordSalt` | String | req | |
| `SharePasswordSalt` | String | req | |
| `SRPVerifier` | String | req | |
| `SRPModulusID` | String | req | |
| `Password` | String | req | Encrypted URL password |
| `PublicUrl` | String | req | |
| `SharePassphraseKeyPacket` | String | req | |

- `ShareURLMeta.Flags` (Int enum, not a bitmask): 0 legacyRandomPassword, 1 legacyCustomPassword, 2 newRandomPassword, 3 newCustomPassword. Custom-password set = {1, 3}; new-format set = {2, 3}. Any other value fails decoding.
- `ShareURLMeta.Permissions` (OptionSet over Int): `write` = 2, `read` = 4. `AccessPermission.toRequestPermission()` yields 6 for editors, 4 otherwise.
- Casing differs from `Link.SharingDetails.ShareUrl`: there the keys are `ShareUrl` / `ShareUrlID`; here `ShareURLID`, and list containers use `ShareURLs`.

### `Volume` (Model/Volume.swift:23)

| Wire key | Type | Req | Notes |
|---|---|---|---|
| `VolumeID` | String | req | |
| `CreateTime` | Double | opt | |
| `ModifyTime` | Double | opt | |
| `UploadedBytes` | Int | req | |
| `MaxSpace` | Int | opt | |
| `UsedSpace` | Int | opt | |
| `State` | Int | opt | `Volume.State` |
| `Share` | object | req | `ShareID` String req, `LinkID` String req (main share and its root link) |
| `RestoreStatus` | Int | opt | `Volume.RestoreStatus` |
| `Type` | Int | req | `Volume.VolumeType` |

- `Volume.State`: 1 active, 2 deleted, 3 locked, 4 restored.
- `Volume.RestoreStatus`: -1 failed, 0 done, 1 inProgress.
- `Volume.VolumeType`: 1 main, 2 photo.

### `LinksResponse` (Model/LinksResponse.swift:20)

`Code` Int req; `Links` [Link] req; `Parents` [Link] req. `sortedLinks` = `LinkHierarchySorter.sort(Parents + Links)`: links without `ParentLinkID` first, children after their parent.

`LinksMetadataParameters` (Model/LinksMetadataParameters.swift): `shareId` goes in the path, `linkIds` becomes body `LinkIDs`.

### `LegacyEvent` / `LegacyLink` (Model/LegacyModel/LegacyEvent.swift:22, :75)

Not a network response. It decodes events persisted locally by older app versions (`GenericEventSerializer.swift:52`) and maps them to `Event`. Shape, for reference:
- `LegacyEvent`: `EventID` String req; `EventType` Int req (`EventType`: 0 delete, 1 create, 2 updateContent, 3 updateMetadata); `CreateTime` Double req; `ContextShareID` String (may be missing for delete); `Link` `LegacyLink`, or `{LinkID}` for delete. No `Data`.
- `LegacyLink`: the same fields as `Link` minus `VolumeID`, `PhotoProperties`, `AlbumProperties`, `OwnedBy`. Required: `LinkID`, `Type`, `Name`, `Hash`, `State`, `Size`, `MIMEType`, `Attributes`, `Permissions`, `NodeKey`, `NodePassphrase`, `NodePassphraseSignature`, `SignatureEmail`, `CreateTime`, `ModifyTime`, `NbUrls`, `ActiveUrls`, `UrlsExpired`. Optional: `ParentLinkID`, `NameSignatureEmail`, `ExpirationTime`, `Trashed`, `SharingDetails`, `XAttr`, `FileProperties`, `FolderProperties`, `DocumentProperties`.
- Mapping sets `volumeID = ""`, `data = nil`, and drops `DocumentProperties`.

### Event types (GET/EventsEndpoint.swift, used by the above)

- `EventType` (Int): 0 delete, 1 create, 2 updateContent, 3 updateMetadata.
- `EventsResponse.More` (Int): 0 false, 1 true. `EventsResponse.Refresh` (Int): 0 false, 1 true.
- `EventID` = String typealias.

---

## Open questions

1. `URL.appendPathComponent("/folders")` etc. are called with a leading slash on a base without a trailing slash. Whether Foundation ever emits `//` in these paths was not determined from source; the paths above assume single slashes. A tolerant server should normalise duplicate slashes.
2. `Date`-typed fields (`ShareMember.CreateTime`, invitations, `ShareURL.CreateTime`/`ExpireTime`, `Photo.AddedTime`, device times) are decoded with the default strategy, i.e. as seconds since 2001. No conversion was found in PDClient; whether higher layers compensate was not checked for every field. Sending Unix seconds as numbers decodes fine either way.
3. `Link.Hash` is required even for root links, and `Link.VolumeID` is required on iOS for every link, including links embedded in events. What Proton's backend sends for a root link's `Hash` is not determined from source.
4. `BootstrapedShareResponse.Type`/`State` comments ("1=folder, 2=file", "0=draft, 1=active, 2=trashed") disagree with `Share.Type` (0...4, main/standard/device/photos) decoded from the same route. Both are source-accurate; the comments look stale.
5. `GET /drive/shares/{shareID}` and `GET /drive/shares` are each decoded by two different types. The union of required fields is what a server must send; whether Proton's backend really returns `Flags` on both was not determined from source.
6. Block download sends the session bearer token to whatever host is in `Block.URL`. Whether the app ever takes the SDK path instead of `DownloadBlockOperation` (feature-flagged in PDSDKCore) is outside this slice.
7. `ListBookmarksResponse...ThumbnailURLInfo.url` only matches wire key `Url`/`url`; if the real backend sends `URL` the field is always nil. Not determined which the backend sends.
8. Item strings in the checklist `Items` array and the meaning of `UserSettings.Layout`/`Sort` integers and `Device.SyncState` values are not defined in this slice.
9. `LinksMetadataEndpoint` lives under `POST/` and may also be documented by the POST slice; deduplicate when merging.
10. Per-call `Code` values special-cased by callers (beyond the generic handling) were not found in PDClient for this slice; callers in PDCore were only checked at the cited call sites.

## Counts

- Distinct METHOD+path calls documented: **29** (27 GET, 1 DELETE, 1 POST).
- Swift endpoint types covered: 31 (`GET /drive/shares/{shareID}` and `GET /drive/shares` each have two decoder types).
- Of the 29: 4 have no reachable caller in either repo (`GET .../revision/{revisionID}`, `GET .../revisions`, `GET .../revisions/{revisionID}/thumbnail`, `GET /drive/shares/{shareID}/trash`); 7 are called only from ios-drive (checklist, devices, members, invitations, external invitations, list bookmarks, delete bookmark); 1 only from mac-drive (`/drive/me/active`).
- Skipped as instructed: `GET/PhotosListEndpoint.swift`, `GET/GetTagsMigrationStateEndpoint.swift`.
