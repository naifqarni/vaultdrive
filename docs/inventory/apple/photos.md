# D. Photos and Albums (Apple clients)

Sources read: `ios-drive` 3.1.0, `mac-drive` 3.2.0, `sdk` (C# + Swift bindings). Everything below is from source.

Conventions that apply to every call in this section:

- **Base path.** `APIService.url(of:)` (ios-drive/PDClient/PDClient/Infrastructure/APIService.swift:46-60, 111-113) appends the given path to `https://drive-api.<base host>/drive/`. Every path below is therefore prefixed `/drive`.
- **Auth.** `Authorization: Bearer <accessToken>` + `x-pm-uid: <UID>` (APIService.swift:39-44) merged over `baseHeaders`. Called "bearer session" below.
- **Decoding.** All responses use `JSONDecoder(strategy: .driveImplementationOfDecapitaliseFirstLetter)` (Endpoint.swift:27-31): a wire key with exactly one leading uppercase letter is lower-cased (`LinkID` -> `linkID`, `Code` -> `code`); keys starting with 2+ uppercase letters are left alone. So the server must send PascalCase keys. Date strategy is the JSONDecoder default (`deferredToDate`), see note on `AddedTime`.
- **Encoding.** Three styles are used, noted per call: (a) struct properties already PascalCase + plain `JSONEncoder()`; (b) explicit `CodingKeys`; (c) `JSONEncoder(strategy: .capitalizeFirstLetter)` which upper-cases the first letter of each camelCase property (KeyEncodingStrategy+Expension.swift:43-56). PDPhotos requests all go through `RequestFactory` (ios-drive/PDPhotos/PDPhotos/API/RequestFactory.swift:23-52) which uses (c). Optional properties that are `nil` are OMITTED from the JSON (synthesized `encodeIfPresent`), never sent as `null`.
- **Error decoding.** `PMAPIService+DriveAPIService.swift:101-106`: before decoding the typed response the client tries to decode `{Code:Int, Error:String, ErrorDescription:String}`; if all three keys are present the response is treated as a failure. A success body must not contain both `Error` and `ErrorDescription`.
- **429.** `Client.request` retries on HTTP 429 honouring `Retry-After` (Client.swift:88-121). Applies to all calls here.
- **macOS.** `mac-drive` has no `PDPhotos` package at all. The PDClient photo endpoint files are byte-identical in both repos (checked with `diff`), but in mac-drive they have no non-test caller: the only photo entry point, `CloudSlot.scanRootsAsync(isPhotosEnabled:)`, is called with `isPhotosEnabled: false` (mac-drive/ProtonDrive-macOS/ProtonDriveMac/FullResync/FullResyncService.swift:111). macOS makes no photo/album calls.

## Summary

| Method | Path | Swift type | Feature | iOS | macOS | Used |
|---|---|---|---|---|---|---|
| GET | `/drive/shares` (with `ShareType=4`) | `ListSharesEndpoint` via `Client.getActivePhotoShares` | Find the photos share at bootstrap | yes | yes | iOS yes (`RemoteFetchingPhotosRootDataSource`, `CloudSlot.scanRootsAsync`); mac-drive: defined, photo variant not reached |
| POST | `/drive/volumes/{volumeID}/photos/share` | `CreatePhotosShareEndpoint` | Create legacy photos share inside the main volume | yes | yes | iOS yes (`RemoteCreatingPhotosRootDataSource.getPhotoShare`); unused in mac-drive app |
| POST | `/drive/photos/volumes` | `CreatePhotoVolumeRequest` | Create the dedicated Photos volume | yes | no | yes (`CreatePhotoVolumeInteractor`) |
| POST | `/drive/photos/migrate-legacy` | `MigratePhotoShareRequest` | Migrate legacy photo share to photo volume | yes | no | unused (ios-drive: `Client.migratePhotoShare` has no caller) |
| GET | `/drive/photos/migrate-legacy` | `GetPhotoMigrateStatusRequest` | Poll legacy migration status | yes | no | unused (ios-drive: `Client.getMigrationStatus` has no caller) |
| GET | `/drive/volumes/{volumeID}/photos` | `PhotosListEndpoint` | Photo timeline listing (paged, optional tag filter) | yes | yes | iOS yes (`PhotosListFetchingInteractor`); unused in mac-drive |
| POST | `/drive/volumes/{volumeID}/photos/duplicates` | `FindDuplicatesEndpoint` | Duplicate check against timeline by name hash | yes | yes | iOS yes (`PhotoNameConflictsInteractor`, `SimplePhotoDuplicatesCheckInteractor`); unused in mac-drive |
| GET | `/drive/photos/volumes/{volumeID}/tags-migration` | `GetTagsMigrationStateEndpoint` | Tag migration: read state | yes | yes | iOS yes (`DefaultTagMigrationEligibilityChecker`, `TagsMigrationFinishChecker`); unused in mac-drive |
| POST | `/drive/photos/volumes/{volumeID}/tags-migration` | `SetTagsMigrationStateEndpoint` | Tag migration: write anchor / finished | yes | yes | iOS yes (`DefaultPhotoTagsMigrationStateUpdater`); unused in mac-drive |
| GET | `/drive/photos/volumes/{volumeID}/albums` | `ListOwnedAlbumsRequest` | List own albums | yes | no | yes (`ListOwnedAlbumInteractor`) |
| GET | `/drive/photos/albums/shared-with-me` | `ListSharedWithMeAlbumsRequest` | List albums shared with me | yes | no | yes (`ListSharedWithMeAlbumInteractor`) |
| POST | `/drive/photos/volumes/{volumeID}/albums` | `CreateAlbumRequest` | Create album | yes | no | yes (`CreateAlbumInteractor`) |
| PUT | `/drive/photos/volumes/{volumeID}/albums/{linkID}` | `UpdateAlbumRequest` | Rename album / set cover | yes | no | yes (`UpdateAlbumInteractor`) |
| DELETE | `/drive/photos/volumes/{volumeID}/albums/{linkID}` | `DeleteAlbumRequest` | Delete album | yes | no | yes (`DeleteAlbumInteractor`) |
| GET | `/drive/photos/volumes/{volumeID}/albums/{linkID}/children` | `ListPhotosInAlbumRequest` | List photos in an album | yes | no | yes (`PhotosListFetchingInteractor`, `DirectChildrenFetchInteractor`) |
| POST | `/drive/photos/volumes/{volumeID}/albums/{linkID}/add-multiple` | `AddExistingPhotosToAlbumRequest` | Add timeline photos to own album | yes | no | yes (`AddPhotosToOwnAlbumInteractor`) |
| POST | `/drive/photos/volumes/{volumeID}/albums/{linkID}/remove-multiple` | `RemovePhotosFromAlbumRequest` | Remove photos from album | yes | no | yes (`RemovePhotosController`) |
| POST | `/drive/photos/volumes/{volumeID}/albums/{albumID}/duplicates` | `FindDuplicatesInAlbumRequest` | Duplicate check against an album | yes | no | yes (`SimplePhotoDuplicatesCheckInteractor`) |
| POST | `/drive/photos/volumes/{volumeID}/links/{linkID}/tags` | `AssignTagToPhotoRequest` | Add tags (not favorite) | yes | no | yes (`DefaultPhotoTagBatchAssigner`) |
| DELETE | `/drive/photos/volumes/{volumeID}/links/{linkID}/tags` | `RemoveTagFromPhotoRequest` | Remove tags (used to un-favorite) | yes | no | yes (`RemoteFavoritingRepository.removeFavoriteTag`) |
| POST | `/drive/photos/volumes/{volumeID}/links/{linkID}/favorite` | `FavoritingPhotosRequest` | Mark photo favorite | yes | no | yes (`RemoteFavoritingRepository`, `DefaultPhotoTagBatchAssigner`) |
| PUT | `/drive/photos/volumes/{volumeID}/links/transfer-multiple` | `TransferMultipleEndpoint` | Move album-only photos into the photos root before album delete | yes | yes | iOS yes (`MultiplePhotoTransfer`); unused in mac-drive |
| PUT | `/drive/photos/volumes/{volumeID}/links/{linkID}/revisions/{revisionID}/xattr` | `UpdateXAttrEndpoint` | Backfill extended attributes during tag migration | yes | yes | iOS yes (`DefaultPhotoXAttrBatchBackfiller`); unused in mac-drive |
| POST | `/drive/volumes/{volumeID}/links/{linkID}/copy` | `CopyLinkToVolumeEndpoint` | Copy a photo (plus related photos) into the photos root or an album | yes | yes | iOS yes (`CopyPhotosInteractor`); unused in mac-drive |
| PUT | `/drive/shares/{shareID}/files/{linkID}/revisions/{revisionID}` | `UpdateRevisionEndpoint` (`UpdateRevisionParameters.Photo`) | Legacy revision commit with photo attributes | yes | yes | unused in both repos (`Client.putRevision` has no caller; photo upload goes through the SDK) |
| POST | `/drive/blocks` | `NewBlocksEndpoint` with `NewPhotoBlocksParameters` | Legacy request of block/thumbnail upload URLs for a photo | yes | yes | unused in both repos (`Client.postBlocks(parameters: NewPhotoBlocksParameters)` has no caller) |

Not counted as a call of its own: `Client.deletePhotosShare(deviceID:)` (Client+Photos.swift:104-107) builds `DeleteDeviceEndpoint` = `DELETE /drive/devices/{deviceID}`; it has no caller in either repo. `Client.getPhotosRoot` also issues `ShareEndpoint` and `LinkEndpoint` (generic share/link bootstrap, other slices).

---

### `GET /drive/shares` (photo share lookup)
- **Source:** ios-drive/PDClient/PDClient/GET/ListSharesEndpoint.swift:38; photo usage ios-drive/PDClient/PDClient/Photos/Client+Photos.swift:46-51
- **Feature:** photos bootstrap; `RemoteFetchingPhotosRootDataSource.swift:36,46` (via `getPhotosRoot`), `CloudSlot.swift:318` (`listPhotoShares`), `PhotosDiagnosticsMetadataRepository.swift:44`.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** `ShareType` Int = `4` (photos); `ShowAll` Int = `0` (`ShowAll.default`); `AddressID` not sent here. `ShareType` enum: main=1, standard=2, device=3, photos=4. `ShowAll`: default=0, disabled=1.
- **Request body:** none
- **Response:** `Code` Int (required); `Shares` [object] (required), each: `ShareID` String, `VolumeID` String, `Type` Int (1 main, 2 standard, 3 device, 4 photos), `State` Int (1 active, 2 deleted, 3 restored, 6 locked), `Creator` String, `Locked` Bool optional, `CreateTime` Int optional, `ModifyTime` Int optional, `LinkID` String, `VolumeType` Int (1 regular, 2 photo). All non-optional fields are required; an unknown enum raw value fails decoding of the whole response.
- **Error codes handled:** none. If no share passes the filter the client throws a local `NSError(domain: "No Photos Share found")`.
- **Notes:** client filters `State == 1 && Locked != true` and takes the FIRST element. Then fetches the share and its root link (`ShareEndpoint`, `LinkEndpoint`).

### `POST /drive/volumes/{volumeID}/photos/share`
- **Source:** ios-drive/PDClient/PDClient/POST/CreatePhotosShareEndpoint.swift:27
- **Feature:** legacy photos-share creation inside the main volume, last fallback of `PhotoShareBootstrapInteractor` (local -> remote fetch -> remote create), wired in ios-drive/ProtonDrive-iOS/ProtonDrive/Photos/Common/Injection/PhotosFactory.swift:46-56; call at ios-drive/PDCore/PDCore/Photos/Backup/Data/Repositories/PhotosBootstrapInteractor/DataSources/RemoteCreatingPhotosRootDataSource.swift:84.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** (explicit CodingKeys)
  - `Share` object, required
    - `AddressID` String, required: address of the main share creator
    - `AddressKeyID` String, required: ID of that address's key
    - `Key` String, required: armored share private key (x25519, generated)
    - `Passphrase` String, required: armored PGP message, share key passphrase encrypted to the ADDRESS key
    - `PassphraseSignature` String, required: armored detached signature of the passphrase by the address key
  - `Link` object, required
    - `NodeKey` String, required: armored root-folder private key
    - `NodePassphrase` String, required: PGP message, passphrase encrypted to the SHARE key
    - `NodePassphraseSignature` String, required: detached signature by the address key
    - `NodeHashKey` String, required: PGP message; 32 random bytes base64-encoded, encrypted to and signed with the root node key itself
    - `Name` String, required: PGP message of the literal `"PhotosRoot"`, encrypted to the SHARE key, signed by the address key
- **Response:** `Code` Int required; `Share` object required: `ShareID` String required, `LinkID` String required (root folder link).
- **Error codes handled:** none
- **Notes:** `volumeID` is the user's MAIN volume. The local `shareName` `"PhotosShare"` is never sent. Root link is stored locally with empty name hash.

### `POST /drive/photos/volumes`
- **Source:** ios-drive/PDPhotos/PDPhotos/API/Migration/CreatePhotoVolumeRequest.swift:30
- **Feature:** creating the dedicated Photos volume when `GET volumes` shows no active volume of type photo (2) and creation is allowed. `PhotoVolumeBootstrapInteractor.swift` (`createNewVolume`) -> ios-drive/PDPhotos/PDPhotos/UseCases/PhotoVolumeBootstrap/Domain/CreatePhotoVolumeInteractor.swift:56.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** (capitalizeFirstLetter)
  - `Share` object, required: `AddressID`, `AddressKeyID`, `Key`, `Passphrase`, `PassphraseSignature` (all String, required; same crypto as the legacy share above, signer is the main address)
  - `Link` object, required: `Name`, `NodeKey`, `NodePassphrase`, `NodePassphraseSignature`, `NodeHashKey` (all String, required; `Name` = `"PhotosRoot"` encrypted to share key)
- **Response:** `Code` Int required; `Volume` object required (PDClient `Volume`, ios-drive/PDClient/PDClient/Model/Volume.swift:23-63):
  - `VolumeID` String required
  - `UploadedBytes` Int required
  - `Share` object required: `ShareID` String required, `LinkID` String required
  - `Type` Int required (1 main, 2 photo)
  - `CreateTime` Number optional, `ModifyTime` Number optional, `MaxSpace` Int optional, `UsedSpace` Int optional, `State` Int optional (1 active, 2 deleted, 3 locked, 4 restored), `RestoreStatus` Int optional (-1 failed, 0 done, 1 inProgress)
- **Error codes handled:** none
- **Notes:** right after success the client calls `POST .../tags-migration` with `Finished: true` for the new volume (CreatePhotoVolumeInteractor.swift:160-168), so a new volume never needs tag migration. Response `Type` is required by the decoder even though a source TODO questions it.

### `POST /drive/photos/migrate-legacy`
- **Source:** ios-drive/PDPhotos/PDPhotos/API/Migration/MigratePhotoShareRequest.swift:30
- **Feature:** start server-side migration of a legacy photos share to a photo volume. `Client.migratePhotoShare()` (Client+Migrate.swift:29) has NO caller in ios-drive 3.1.0.
- **Auth:** bearer session. **Headers:** defaults. **Query:** none. **Request body:** none.
- **Response:** `Code` Int required (`CodeResponse`).
- **Error codes handled:** none
- **Notes:** dead code in this version; documented for completeness.

### `GET /drive/photos/migrate-legacy`
- **Source:** ios-drive/PDPhotos/PDPhotos/API/Migration/GetPhotoMigrateStatusRequest.swift:43
- **Feature:** poll migration status. `Client.getMigrationStatus()` (Client+Migrate.swift:35) has NO caller in ios-drive 3.1.0.
- **Auth:** bearer session. **Headers:** defaults. **Query:** none. **Request body:** none.
- **Response:** `Code` Int required; `OldVolumeID` String required; `NewVolumeID` String optional.
- **Error codes handled:** none in code. The `PhotoMigrateStatus` enum (scheduled, inProgress, inProgressOrDone, needsToCreateNewShare, done, unknown) is declared but never mapped from a response.

### `GET /drive/volumes/{volumeID}/photos`
- **Source:** ios-drive/PDClient/PDClient/GET/PhotosListEndpoint.swift:35
- **Feature:** photo timeline. Main: ios-drive/PDPhotos/PDPhotos/Scenes/Common/PhotosListFetching/Domain/PhotosListFetchingInteractor.swift:84 (PageSize 500, optional tag). Also: `PhotosListLoadInteractor.swift:37` (PageSize 150), `DefaultPhotoTagMigrationPager.swift:46` (tag migration paging), `TagsMigrationFinishChecker.swift:94` (PageSize 1, "does the volume have any photo"), `PhotosDiagnosticsMetadataRepository.swift:62` (PageSize 500, diagnostics).
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** `PageSize` Int, required (always sent; 1, 150 or 500 depending on caller); `PreviousPageLastLinkID` String, optional (link ID of the last photo of the previous page); `Tag` Int, optional (a `PhotoTag` raw value, see tag table).
- **Request body:** none
- **Response:** (no `Code` decoded)
  - `Photos` [object], required. Each `Photo`:
    - `LinkID` String required
    - `CaptureTime` Int required (unix seconds)
    - `Hash` String required (name hash)
    - `ContentHash` String required
    - `Tags` [Int] optional
    - `RelatedPhotos` [Photo] optional (same shape; live-photo video, burst members)
    - `AddedTime` Number optional
- **Error codes handled:** none
- **Notes:** pagination is by last link ID; the client stops when a page comes back EMPTY (`hasMore = !photos.isEmpty`), not when it is short. Order expected: newest capture time first (a capture-time threshold is derived from the page). `AddedTime` is typed `Date?` and decoded with the default strategy, so a JSON number is read as seconds since 2001-01-01, not the unix epoch; a non-numeric value (e.g. ISO string) fails decoding of the whole page. `ContentHash` is non-optional here: a null value fails the page.

### `POST /drive/volumes/{volumeID}/photos/duplicates`
- **Source:** ios-drive/PDClient/PDClient/POST/FindDuplicatesEndpoint.swift:62-64
- **Feature:** (1) backup dedup before upload, batches of 150 name hashes: ios-drive/ProtonDrive-iOS/ProtonDrive/Photos/Library/Filter/Remote/Domain/PhotoNameConflictsInteractor.swift:100; (2) duplicate check against the photos root before copy/transfer/favorite: ios-drive/PDPhotos/PDPhotos/Library/Processing/Pipeline/Domain/SimpleDuplicatesCheckInteractor.swift:141.
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** `NameHashes` [String], required.
- **Response:** `Code` Int required; `DuplicateHashes` [object] required, each:
  - `Hash` String required (name hash that matched)
  - `ContentHash` String optional
  - `LinkState` Int optional: 0 draft, 1 active, 2 trashed
  - `ClientUID` String optional
  - `LinkID` String optional
- **Error codes handled:** none
- **Notes:** a local item is a duplicate only if both `Hash` and `ContentHash` equal the locally computed values (SimpleDuplicatesCheckInteractor.swift:130-136). Both hashes are HMACs under the photos ROOT folder hash key (see crypto section). An unknown `LinkState` value fails decoding.

### `GET /drive/photos/volumes/{volumeID}/tags-migration`
- **Source:** ios-drive/PDClient/PDClient/GET/GetTagsMigrationStateEndpoint.swift:26-28
- **Feature:** background tag migration of pre-existing photos. `DefaultTagMigrationEligibilityChecker.swift:55`; also app bootstrap `TagsMigrationFinishChecker.swift:68`.
- **Auth:** bearer session. **Headers:** defaults. **Query:** none. **Request body:** none.
- **Response:** `Code` Int required; `Finished` Bool required; `Anchor` object optional:
  - `LastProcessedLinkID` String required
  - `LastProcessedCaptureTime` Int required (unix seconds)
  - `LastMigrationTimestamp` Int required (unix seconds)
  - `LastClientUID` String optional
- **Error codes handled:** none
- **Notes:** the client skips migration if `Finished` is true, or if `Anchor.LastClientUID` is set and differs from this device's upload client UID (another client is migrating).

### `POST /drive/photos/volumes/{volumeID}/tags-migration`
- **Source:** ios-drive/PDClient/PDClient/POST/SetTagsMigrationStateEndpoint.swift:28-30
- **Feature:** save migration progress or completion. ios-drive/PDPhotos/PDPhotos/PhotoTagsMigration/Adapters/PhotoTagsMigrationStateUpdater.swift:48 (anchor) and :64 (finished; also called right after creating a photo volume).
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** (capitalizeFirstLetter)
  - `Finished` Bool, required
  - `Anchor` object, optional in the type but always sent by both callers
    - `LastProcessedLinkID` String, required. When finishing, this is the ID passed to `markFinished` (the photos ROOT link ID in the volume-creation path).
    - `LastProcessedCaptureTime` Int, required (unix seconds; current time when finishing)
    - `CurrentTimestamp` Int, required (unix seconds)
    - `ClientUID` String, required (this device's upload client UID)
- **Response:** `Code` Int required.
- **Error codes handled:** none
- **Notes:** request key names differ from the GET response (`CurrentTimestamp`/`ClientUID` in, `LastMigrationTimestamp`/`LastClientUID` out).

### `GET /drive/photos/volumes/{volumeID}/albums`
- **Source:** ios-drive/PDPhotos/PDPhotos/API/Albums/ListOwnedAlbumsRequest.swift:30
- **Feature:** albums tab, own albums. ios-drive/PDPhotos/PDPhotos/UseCases/AlbumListings/Resource/ListOwnedAlbumInteractor.swift:48.
- **Auth:** bearer session. **Headers:** defaults.
- **Query:** `AnchorID` String, optional (omitted on first page).
- **Request body:** none
- **Response:** `Code` Int required; `Albums` [object] required; `AnchorID` String optional; `More` Bool required. Each album (`RemoteAlbumListing`):
  - `Locked` Bool required
  - `CoverLinkID` String optional
  - `LastActivityTime` Number required (unix seconds)
  - `PhotoCount` Int required
  - `LinkID` String required
  - `VolumeID` String required
  - `ShareID` String optional (absent when the album is not shared)
- **Error codes handled:** none
- **Notes:** client loops `while AnchorID != nil && More`. Source comment: sorted by `LastActivityTime`, most recently added-to first.

### `GET /drive/photos/albums/shared-with-me`
- **Source:** ios-drive/PDPhotos/PDPhotos/API/Albums/ListSharedWithMeAlbumsRequest.swift:30
- **Feature:** albums tab, shared albums. ios-drive/PDPhotos/PDPhotos/UseCases/AlbumListings/Resource/ListSharedWithMeAlbumInteractor.swift:41.
- **Auth:** bearer session. **Headers:** defaults.
- **Query:** `AnchorID` String, optional.
- **Request body:** none
- **Response:** identical shape to the owned-albums list (`ListAlbumsResponse`): `Code`, `Albums[]`, `AnchorID?`, `More`.
- **Error codes handled:** none

### `POST /drive/photos/volumes/{volumeID}/albums`
- **Source:** ios-drive/PDPhotos/PDPhotos/API/Albums/CreateAlbumRequest.swift:30
- **Feature:** "Create album" (also when creating a shared album or grouping a selection). ios-drive/PDPhotos/PDPhotos/UseCases/CreateOrEditAlbum/Resource/CreateAlbumInteractor.swift:64.
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** (capitalizeFirstLetter)
  - `Locked` Bool, required (client always sends `false`)
  - `Link` object, required
    - `Name` String, required: PGP message, trimmed album name encrypted to the PHOTOS ROOT node key, signed by the main address key
    - `Hash` String, required: name hash = hex HMAC-SHA256(clear name, photos-root hash key)
    - `NodePassphrase` String, required: PGP message, new album passphrase encrypted to the photos root node key
    - `NodePassphraseSignature` String, required: detached signature by the address key
    - `SignatureEmail` String, required: main address email
    - `NodeKey` String, required: armored album private key (x25519)
    - `NodeHashKey` String, required: PGP message, album hash key encrypted to and signed with the album node key
    - `XAttr` String, optional: declared but always `nil`, so omitted
- **Response:** `Code` Int required; `Album` object optional: `Link` object required: `LinkID` String required. If `Album` is missing the client throws `CreateAlbumError.emptyLinkID`.
- **Error codes handled:** none in live code. A commented-out block (Client+Albums.swift:43-48) mentions HTTP 422 with code 200300 for the 500-albums-per-volume limit; it is not handled.
- **Notes:** an album is a node whose parent is the photos root; it has its own node key and hash key like a folder. Locally stored with MIME type `CoreDataAlbum.mimeType`.

### `PUT /drive/photos/volumes/{volumeID}/albums/{linkID}`
- **Source:** ios-drive/PDPhotos/PDPhotos/API/Albums/UpdateAlbumRequest.swift:30
- **Feature:** rename album and/or set cover photo. ios-drive/PDPhotos/PDPhotos/UseCases/CreateOrEditAlbum/Resource/UpdateAlbumInteractor.swift:41 (body built in `UpdateAlbumRequestFactory`).
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** (capitalizeFirstLetter)
  - `CoverLinkID` String, optional: omitted when not changing the cover
  - `Link` object, optional: omitted when not renaming
    - `Name` String, required: new name; the client keeps the existing session key and re-signs (`renameNode`), encrypted to the parent (photos root) key
    - `Hash` String, required: new name hash under the photos-root hash key
    - `NameSignatureEmail` String, required
    - `OriginalHash` String, required: album's current name hash
    - `XAttr` String, optional: always `nil` in this client, so omitted
- **Response:** `Code` Int required.
- **Error codes handled:** none
- **Notes:** the client never sends an empty body (it returns early if neither cover nor name changes). Source comment: the four rename fields must all be present together; duplicate album names are allowed.

### `DELETE /drive/photos/volumes/{volumeID}/albums/{linkID}`
- **Source:** ios-drive/PDPhotos/PDPhotos/API/Albums/DeleteAlbumRequest.swift:30
- **Feature:** delete album (permanent, bypasses trash). ios-drive/PDPhotos/PDPhotos/UseCases/DeleteAlbum/Resource/DeleteAlbumInteractor.swift:34, orchestrated by `DeleteAlbumController.swift:33-58`.
- **Auth:** bearer session. **Headers:** defaults.
- **Query:** `DeleteAlbumPhotos` `"0"` or `"1"`, always sent, default `0`. `1` force-deletes the album together with photos that exist only in it.
- **Request body:** none
- **Response:** `Code` Int required.
- **Error codes handled:** API `Code` **200302** on a `ResponseError`: album still has direct children. The client reads `Details.ChildLinkIDs` ([String]) from the raw error body (`RemoteDeleteAlbumErrorParser.swift:27-31`). If all those IDs were already moved by this client it retries with `DeleteAlbumPhotos=1`; otherwise it surfaces `containsDirectChildren` and either asks the user or fetches the children and moves them first.
- **Notes:** before deleting, album-only photos the user wants to keep are moved to the photos root with `transfer-multiple` after a duplicates check. On success the client forces an events poll for the volume. The server must return 200302 with `Details: {ChildLinkIDs: [...]}` for the soft-delete flow to work.

### `GET /drive/photos/volumes/{volumeID}/albums/{linkID}/children`
- **Source:** ios-drive/PDPhotos/PDPhotos/API/Albums/ListPhotosInAlbumRequest.swift:35
- **Feature:** album detail grid: `PhotosListFetchingInteractor.swift:107`. Listing album-only photos before delete: ios-drive/PDPhotos/PDPhotos/UseCases/PhotoListings/Resource/DirectChildrenFetchInteractor.swift:57.
- **Auth:** bearer session. **Headers:** defaults.
- **Query:** `AnchorID` String, optional; `Sort` String, always sent: `"Captured"` (default used by every caller) or `"Added"`; `Desc` `"1"` or `"0"`, always sent, default `1`; `OnlyChildren` `"0"` or `"1"`, always sent, default `0` (`1` = only photos whose parent is the album itself).
- **Request body:** none
- **Response:** (no `Code` decoded) `Photos` [Photo] required (same `Photo` shape as the timeline listing, including required `ContentHash`); `AnchorID` String optional; `More` Bool required.
- **Error codes handled:** none
- **Notes:** paging continues while `More` is true, passing back `AnchorID`.

### `POST /drive/photos/volumes/{volumeID}/albums/{linkID}/add-multiple`
- **Source:** ios-drive/PDPhotos/PDPhotos/API/Albums/AddExistingPhotoToAlbumRequest.swift:32
- **Feature:** "Add to album" for photos in the same volume. ios-drive/PDPhotos/PDPhotos/UseCases/AddToAlbum/Domain/AddPhotosToOwnAlbumInteractor.swift:65.
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** (capitalizeFirstLetter)
  - `AlbumData` [object], required, max 10 entries per request (client batches; a main photo and its related photos always travel in the same request). Each:
    - `LinkID` String, required
    - `Hash` String, required: name hash recomputed with the ALBUM hash key
    - `Name` String, required: existing name message with only the key packet re-encrypted to the ALBUM node key (data packet and signature unchanged)
    - `NameSignatureEmail` String, required: main address email
    - `NodePassphrase` String, required: existing passphrase message with only the key packet re-encrypted to the album node key
    - `ContentHash` String, required: hex HMAC-SHA256(SHA-1 hex digest of content, album hash key)
    - `NodePassphraseSignature` String, optional: never sent by this client
    - `SignatureEmail` String, optional: never sent by this client
- **Response:** `Code` Int required; `Responses` [object] required, each: `LinkID` String required; `Response` object required: `Code` Int required, `Error` String optional, `Details` object optional: `NewLinkID` String optional.
- **Error codes handled:** per-item `Response.Code`: **1000** success (new ID = `Details.NewLinkID` or the same `LinkID`), **2500** already in album (counted as duplicate), anything else is a failure.
- **Notes:** batches are sent concurrently. Results for related (child) photos are ignored when counting. The first successful ID becomes the local cover if the album had none.

### `POST /drive/photos/volumes/{volumeID}/albums/{linkID}/remove-multiple`
- **Source:** ios-drive/PDPhotos/PDPhotos/API/Albums/RemovePhotosFromAlbumRequest.swift:35
- **Feature:** "Remove from album". ios-drive/PDPhotos/PDPhotos/UseCases/RemovePhotos/RemovePhotosController.swift:46.
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** `LinkIDs` [String], required; batches of 10 sent concurrently.
- **Response:** `Code` Int required; `Responses` [object] required, each: `LinkID` String required; `Response` object required: `Code` Int required.
- **Error codes handled:** per-item `Code == 1000` is success; everything else counts as failure. A failed batch is logged and skipped.

### `POST /drive/photos/volumes/{volumeID}/albums/{albumID}/duplicates`
- **Source:** ios-drive/PDPhotos/PDPhotos/API/Albums/FindDuplicatesInAlbumRequest.swift:31
- **Feature:** duplicate check before copying photos into an album. ios-drive/PDPhotos/PDPhotos/Library/Processing/Pipeline/Domain/SimpleDuplicatesCheckInteractor.swift:155.
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** `NameHashes` [String], required; computed with the ALBUM hash key.
- **Response:** same `FindDuplicatesResponse` as the timeline duplicates call: `Code`, `DuplicateHashes[]` with `Hash`, `ContentHash?`, `LinkState?`, `ClientUID?`, `LinkID?`.
- **Error codes handled:** none

### `POST /drive/photos/volumes/{volumeID}/links/{linkID}/tags`
- **Source:** ios-drive/PDPhotos/PDPhotos/API/Tags/AssignTagToPhotoRequest.swift:33
- **Feature:** tag migration assigns computed tags to old photos. ios-drive/PDPhotos/PDPhotos/PhotoTagsMigration/Adapters/DefaultPhotoTagBatchAssigner.swift:53.
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** `Tags` [Int], required, non-empty (client skips the call when empty). Never contains `0` (favorite); the client asserts this.
- **Response:** `Code` Int required.
- **Error codes handled:** none (any failure aborts the migration batch).
- **Notes:** source comment: volume owner only.

### `DELETE /drive/photos/volumes/{volumeID}/links/{linkID}/tags`
- **Source:** ios-drive/PDPhotos/PDPhotos/API/Tags/RemoveTagFromPhotoRequest.swift:31
- **Feature:** un-favorite a photo. ios-drive/PDPhotos/PDPhotos/Scenes/Gallery/Action/Favoriting/Resource/RemoteFavoritingRepository.swift:49.
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** this DELETE carries a JSON body: `Tags` [Int], required. The only live caller sends `[0]`.
- **Response:** `Code` Int required.
- **Error codes handled:** none
- **Notes:** source comment: removing a tag the node does not have still succeeds. The server must accept a body on DELETE.

### `POST /drive/photos/volumes/{volumeID}/links/{linkID}/favorite`
- **Source:** ios-drive/PDPhotos/PDPhotos/API/Tags/FavoritingPhotosRequest.swift:34
- **Feature:** mark favorite. `RemoteFavoritingRepository.swift:35` (photo already in the timeline, no body) and `:40` (photo that lives only in an album or a foreign volume, with body); also `DefaultPhotoTagBatchAssigner.swift:69` (migration, no body).
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** none at all for timeline photos (no HTTP body is set). For album-only photos (capitalizeFirstLetter):
  - `PhotoData` object, required
    - `Hash` String, required: name hash under the PHOTOS ROOT hash key
    - `Name` String, required: name re-encrypted to the photos root node key
    - `NameSignatureEmail` String, required
    - `NodePassphrase` String, required: passphrase with key packet re-encrypted to the photos root node key
    - `ContentHash` String, required: content hash under the photos root hash key
    - `NodePassphraseSignature` String, optional: only for anonymous nodes (passphrase re-encrypted and re-signed)
    - `SignatureEmail` String, optional: only for anonymous nodes
    - `RelatedPhotos` [object], required (may be empty); each: `LinkID` String required, then the same `Hash`, `Name`, `NameSignatureEmail`, `NodePassphrase`, `ContentHash`, `NodePassphraseSignature?`, `SignatureEmail?`
- **Response:** `Code` Int required.
- **Error codes handled:** none
- **Notes:** with a body, the server is expected to place the photo in the photos root (the client reports it as "copied to stream") and tag it favorite; source comments say all favorites must live in the root and only a main photo can be favorited. Before sending a body the client runs the timeline duplicates check and skips photos already present.

### `PUT /drive/photos/volumes/{volumeID}/links/transfer-multiple`
- **Source:** ios-drive/PDClient/PDClient/PUT/TransferMultipleEndpoint.swift:54-57; `Client.transferMultiple` Client+Async.swift:155-157
- **Feature:** move album-only photos to the photos root before deleting an album. ios-drive/PDCore/PDCore/CloudSlot/FolderCreator/MultipleNodeMover/MultiplePhotoTransfer.swift:221, from `DeleteAlbumController.swift:92`.
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** (capitalizeFirstLetter over already-PascalCase link keys)
  - `ParentLinkID` String, required: destination (photos root link ID); `{volumeID}` in the path is the destination volume
  - `Links` [object], required, up to 100 per request (main photo + its children kept together). Each (`MoveMultipleEndpoint.Link`):
    - `LinkID` String required
    - `Name` String required: name re-encrypted to the new parent key
    - `NodePassphrase` String required: passphrase re-encrypted to the new parent key
    - `Hash` String required: name hash under the new parent hash key
    - `OriginalHash` String required: current name hash
    - `ContentHash` String optional: photo content hash under the new parent hash key
    - `NodePassphraseSignature` String optional: only for anonymous links
  - `NameSignatureEmail` String, required
  - `SignatureEmail` String, optional: only sent for the anonymous batch
- **Response:** `Code` Int required. No per-link results are decoded: on HTTP success the client treats every link in the batch as moved.
- **Error codes handled:** none
- **Notes:** anonymous and non-anonymous photos are sent in separate requests.

### `PUT /drive/photos/volumes/{volumeID}/links/{linkID}/revisions/{revisionID}/xattr`
- **Source:** ios-drive/PDClient/PDClient/PUT/UpdateXAttrEndpoint.swift:27-33; `Client.updateXAttrs` ios-drive/PDPhotos/PDPhotos/API/APIService/Client+Backfill.swift:26-29
- **Feature:** during tag migration, rewrite extended attributes of an existing photo revision. ios-drive/PDPhotos/PDPhotos/PhotoTagsMigration/Adapters/DefaultPhotoXAttrBatchBackfiller.swift:87.
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** (capitalizeFirstLetter)
  - `SignatureEmail` String, required: email of the address that signs (the revision's original signature email)
  - `XAttr` String, required: armored PGP message; extended-attributes JSON, compressed, encrypted to the photo's node key and signed by that address key
- **Response:** `Code` Int required.
- **Error codes handled:** none; failures are logged per photo and do not stop the batch.

### `POST /drive/volumes/{volumeID}/links/{linkID}/copy`
- **Source:** ios-drive/PDClient/PDClient/POST/CopyLinkToVolumeEndpoint.swift:31-35; `Client.copyLinkToVolume` Client+Async.swift:578-579
- **Feature:** copy a photo into the photos root ("save to timeline") or into an album (including from a shared/foreign volume). ios-drive/PDPhotos/PDPhotos/UseCases/CopyPhotos/Interactor/CopyPhotosInteractor.swift:82. One request per main photo, sent concurrently.
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** (capitalizeFirstLetter). `{volumeID}`/`{linkID}` in the path are the SOURCE photo.
  - `Name` String, required: name encrypted to the target parent node key
  - `NodePassphrase` String, required: passphrase key packet re-encrypted to the target parent node key
  - `Hash` String, required: name hash under the target parent hash key
  - `TargetVolumeID` String, required
  - `TargetParentLinkID` String, required: album or photos root link ID
  - `NameSignatureEmail` String, required
  - `NodePassphraseSignature` String, optional: never sent by the photos caller
  - `SignatureEmail` String, optional: never sent by the photos caller
  - `Photos` object, optional (always sent by the photos caller)
    - `ContentHash` String, required: main photo content hash under the target hash key
    - `RelatedPhotos` [object], required (may be empty); each: `LinkID`, `Name`, `NodePassphrase`, `Hash`, `ContentHash` (all String, required)
- **Response:** `Code` Int required; `LinkID` String required (the new link).
- **Error codes handled:** none specific; first error is surfaced, partial success is reported.
- **Notes:** preceded by the timeline or album duplicates call to filter out photos already in the target.

### `PUT /drive/shares/{shareID}/files/{linkID}/revisions/{revisionID}` (photo fields)
- **Source:** ios-drive/PDClient/PDClient/PUT/UpdateRevisionEndpoint.swift:30-63 (parameters), :78-83 (path)
- **Feature:** legacy revision commit. `Client.putRevision` (Client+Legacy.swift:249) has NO caller in ios-drive 3.1.0 or mac-drive 3.2.0; photo uploads go through the SDK.
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** (properties are PascalCase, plain encoder)
  - `ManifestSignature` String, required
  - `SignatureAddress` String, required
  - `XAttr` String, optional
  - `Photo` object, optional (present for photos)
    - `CaptureTime` Int, required (unix seconds)
    - `MainPhotoLinkID` String, optional: set on related photos, absent on the main photo
    - `Exif` String, optional (the response-side `exif` field is marked deprecated in Revision.swift: clients keep EXIF in XAttr)
    - `ContentHash` String, required
    - `Tags` [Int], required (defaults to `[]`)
- **Response:** `Code` Int required.
- **Error codes handled:** none
- **Notes:** the SDK sends the equivalent object as `Photo` on its own commit (see SDK section): `CaptureTime`, `ContentHash`, `MainPhotoLinkID`, `Tags`.

### `POST /drive/blocks` (photo parameters)
- **Source:** ios-drive/PDClient/PDClient/POST/NewBlockEndpoint/NewPhotoBlocksParameters.swift:20-75; endpoint ios-drive/PDClient/PDClient/POST/NewBlockEndpoint/NewBlocksEndpoint.swift:35-52
- **Feature:** legacy request for upload URLs. `Client.postBlocks(parameters: NewPhotoBlocksParameters)` (Client+Legacy.swift:161) has NO caller in either repo.
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** (PascalCase properties, plain encoder)
  - `AddressID` String, `ShareID` String, `LinkID` String, `RevisionID` String: all required
  - `BlockList` [object] required: `Size` Int, `Index` Int, `EncSignature` String, `Hash` String, `Verifier` object `{ Token: String }`: all required
  - `ThumbnailList` [object] required: `Size` Int, `Type` Int, `Hash` String: all required
- **Response:** `Code` Int required; `UploadLinks` [ContentUploadLink] required; `ThumbnailLinks` [ContentUploadLink] optional (element shape belongs to the upload slice).
- **Error codes handled:** none

---

## Calls made through the SDK

The iOS app creates one `ProtonPhotosClient` (Swift bindings over the C# SDK) in ios-drive/PDSDKCore/PDSDKCore/PhotosOperationPerformer/PhotosOperationPerformer.swift:54, wired at ios-drive/ProtonDrive-iOS/ProtonDrive/Scenes/Populate/Bootstrapping/SDKBootstrapStarter.swift:43-95. HTTP goes through the app's `HttpClient` adapter, so auth/headers are the app's. SDK base route is `drive/` (sdk/client/cs/src/Proton.Drive.Sdk/ProtonDriveDefaults.cs:7). HTTP paths below are from sdk/client/cs/src/Proton.Drive.Sdk/Api and are those of the checked-out SDK, which may not be the exact build pinned by ios-drive 3.1.0.

| SDK method (Swift `ProtonPhotosClient`) | App call site | HTTP (from C# SDK, where easy to resolve) |
|---|---|---|
| `init(configuration:httpClient:accountClient:...)` | PhotosOperationPerformer.swift:54 | none by itself |
| `uploadOperation(name:fileURL:fileSize:modificationDate:captureTime:mainPhotoUid:mediaType:thumbnails:tags:additionalMetadata:expectedSHA1:cancellationToken:progressCallback:)` | PhotosOperationPerformer.swift:269, from PDSDKCoreiOS/Uploader/Domain/PhotoUploadInteractor.swift:131 | prepares the upload; requests issued in `startUpload` |
| `startUpload(operation:onRetriableErrorReceived:)` | PhotosOperationPerformer.swift:300, from PhotoUploadInteractor.swift:89 | `POST /drive/v2/volumes/{volumeId}/files`, `GET /drive/v2/volumes/{volumeId}/links/{linkId}/revisions/{revisionId}/verification`, `POST /drive/blocks`, block storage PUTs, `PUT /drive/v2/volumes/{volumeId}/files/{linkId}/revisions/{revisionId}` with the `Photo` object. Exact sequence for photos not traced further. |
| `cancelUpload(with:)` | PhotosOperationPerformer.swift:360 | none determined |
| `downloadThumbnails(photoUids:type:cancellationToken:onThumbnailDownloaded:)` | PhotosOperationPerformer.swift:109, from PDSDKCoreiOS/ThumbnailsDownloader/Domain/PhotoThumbnailsDownloadInteractor.swift:38 | `POST /drive/volumes/{volumeId}/thumbnails` then block storage GETs |
| `download(photoUid:destinationUrl:cancellationToken:progressCallback:onRetriableErrorReceived:)` | PhotosOperationPerformer.swift:165, from PDSDKCoreiOS/Downloader/Domain/PhotoDownloadInteractor.swift:61 | not resolved here (revision fetch + block downloads) |
| `cancelPhotoDownload(cancellationToken:)` | PhotosOperationPerformer.swift:208 | none determined |
| `emptyTrash(cancellationToken:)` | PhotosOperationPerformer.swift:434, from PDSDKCoreiOS/NodeOperation/NodeOperationPerformer.swift:109 (run together with the Drive client's emptyTrash) | `DELETE /drive/volumes/{photoVolumeId}/trash` |
| `enumerateTimeline(in:cancellationToken:onPhotoEnumerated:)` | wrapper at PhotosOperationPerformer.swift:69-80 ("Experimental"); no caller of the wrapper found | `GET /drive/volumes/{volumeId}/photos?PreviousPageLastLinkID=` |
| `trash` / `restore` / `delete(nodes:cancellationToken:onNodeResult:)` | wrappers at PhotosOperationPerformer.swift:393-431; `NodeOperationPerformer` routes ALL nodes (files and photos) through the Drive client's performer instead (NodeOperationPerformer.swift:88-104), so the photos-client variants have no caller | `POST /drive/v2/volumes/{id}/trash_multiple`, `PUT /drive/v2/volumes/{id}/trash/restore_multiple`, `POST /drive/v2/volumes/{id}/trash/delete_multiple` (TrashApiClient.cs) |

What the photo upload sends for the `Photo` object (sdk/client/cs/src/Proton.Drive.Sdk/Api/Files/PhotosAttributesDto.cs, Nodes/Upload/RevisionWriter.cs:253-264): `CaptureTime` (epoch seconds; falls back to last-modification time, then now), `ContentHash` (hex string), `MainPhotoLinkID` (optional), `Tags` (set of ints, `[]` when none). The app passes `tags: [Int]`, `captureTime`, `mainPhotoUid` and two thumbnails (type `.thumbnail` and `.preview`) from `PhotoAttributes`.

The SDK also exposes album/tag/favorite/duplicate/copy methods (`createAlbum`, `updateAlbum`, `deleteAlbum`, `addPhotosToAlbum`, `removePhotosFromAlbum`, `enumerateAlbum`, `findPhotoDuplicates`, `savePhotosToTimeline`, `updatePhotos`, ...). ios-drive 3.1.0 does NOT call them: albums, tags, favorites, duplicates, copy and transfer all use the Swift-declared endpoints above. The SDK's own routes for those match the Swift paths (PhotosApiClient.cs), plus three the Swift app does not declare: `GET /drive/v2/shares/photos`, `POST /drive/photos/volumes/{volumeId}/links` (photo link details), `POST /drive/photos/recently-accessed-items`.

---

## Crypto semantics

**Hash key.** `Encryptor.generateNodeHashKey` (ios-drive/PDCore/PDCore/Decryption/Encryptor.swift:317-333): 32 random bytes, base64-encoded to a string, then encrypted to and signed with the node's own key -> `NodeHashKey` (armored). The HMAC key is the DECRYPTED payload bytes used as-is, i.e. the ASCII bytes of that base64 string; it is never base64-decoded (Encryptor.swift:44-65).

**NameHash (`Hash`).** Lowercase hex of HMAC-SHA256(key = parent's decrypted hash key bytes, message = UTF-8 clear name). The parent is the photos root for timeline photos and albums, or the album for photos placed in an album.

**ContentHash.** Lowercase hex of HMAC-SHA256(key = parent's decrypted hash key bytes, message = the lowercase hex SHA-1 digest string of the file's cleartext content). The SHA-1 comes from the revision's extended attributes (`Common.Digests.SHA1`). App: `makeHmac(string: digest, hashKey:)` in AddPhotosToOwnAlbumInteractor.swift:257-266, SimpleDuplicatesCheckInteractor.swift:88-99, FavoritingAlbumPhotoParametersFactory.swift:161-173. SDK: `ContentHashing.HashContentDigest` (sdk/.../Cryptography/Implementation/ContentHashing.cs) does the same. Because the key is the PARENT's hash key, the value changes whenever a photo is placed under a different parent, which is why add-multiple, favorite, copy and transfer all carry a new `ContentHash`. Fallback: if the xattr SHA-1 cannot be read, the client resends the stored legacy `ContentHash` unchanged (`FileContentDigest.contentHash`, PhotoRevision.swift:49-66).

**Node keys (share, root, album).** `Encryptor.generateNodeKeys` (Encryptor.swift:238-275): passphrase = base64 of 32 random bytes; key = x25519 PGP key ("Drive key", noreply@protonmail.com) locked with it; `NodePassphrase`/`Passphrase` = passphrase encrypted to the PARENT key; `...Signature` = detached signature by the user's address key. Parents: share key -> address key; photos root node key -> share key; album node key -> photos root node key; photo node key -> photos root or album node key.

**Photo share / photos volume creation.** Same five `Share` fields and five `Link` fields in both calls. Root name is the literal `"PhotosRoot"` encrypted to the share key and signed by the address key. No name hash is sent for the root.

**Album.** A node under the photos root with its own `NodeKey`, `NodePassphrase` (encrypted to the photos root key), `NodePassphraseSignature`, `NodeHashKey`, `Name` (encrypted to the photos root key) and `Hash` (under the photos root hash key).

**Adding a photo to an album (add-multiple).** Per photo and per related photo: `Name` and `NodePassphrase` are the existing PGP messages with only the session-key packet re-encrypted from the old parent key to the album node key (`reencryptKeyPacket`, Encryptor.swift:166-185); data packets and embedded signatures are untouched, so the photo's node key and passphrase do not change. `Hash` and `ContentHash` are recomputed with the album hash key. `NameSignatureEmail` is the main address. `NodePassphraseSignature`/`SignatureEmail` are not sent.

**Favorite.** Timeline photo: empty POST. Album-only photo: the same re-keying toward the photos ROOT key and hash key, sent under `PhotoData` with `RelatedPhotos`. For anonymous nodes the passphrase is re-encrypted and re-signed and `NodePassphraseSignature` + `SignatureEmail` are included.

**Tags (`PhotoTag`, ios-drive/PDPhotos/PDPhotos/Common/PhotoTag.swift:20-30; identical values in sdk/.../Nodes/PhotoTag.cs):**

| Raw | Case |
|---|---|
| 0 | favorites |
| 1 | screenshots |
| 2 | videos |
| 3 | livePhotos |
| 4 | motionPhotos |
| 5 | selfies |
| 6 | portraits |
| 7 | bursts |
| 8 | panoramas |
| 9 | raw |

Tags are plaintext integers. `0` is only set through the favorite call and only removed through `DELETE .../tags` with `[0]`. The app treats videos (2), livePhotos (3), bursts (7), raw (9) as auto-detected by the backend (`autoDetectedSystemTags`).

## Open questions

- `AddedTime` is decoded as `Date?` with the default strategy (seconds since 2001-01-01). Whether the real backend sends unix seconds here (and the client then mis-reads it) is not determined from source; a number is required for decoding to succeed.
- `POST .../favorite` with a body: source only says the data must be encrypted for the photos root. Whether the server moves or copies the photo, and whether it returns a new link ID, is not determined from source (response is `Code` only; the UI wording is "copied to stream").
- `PUT .../links/transfer-multiple`: the client decodes only `Code`. Whether the real API also returns per-link `Responses` is not determined from the Swift source (the C# SDK models an aggregate response with pairs).
- `DELETE album` error: only code 200302 + `Details.ChildLinkIDs` is handled. HTTP status that accompanies it is not determined from source. The album-limit error (422 / 200300) appears only in a commented-out block.
- `POST /drive/photos/migrate-legacy` and its GET: response semantics for the declared `PhotoMigrateStatus` cases are not determined (no mapping code exists).
- `CreatePhotoVolumeResponse.Volume`: the decoder requires `UploadedBytes`, `Share{ShareID,LinkID}` and `Type`; a source TODO says the photo-volume response shape was not final when written.
- Legacy path `POST /drive/volumes/{volumeID}/photos/share` is still wired in `PhotosFactory`; whether it is reachable at runtime now that `PhotoVolumeBootstrapInteractor` creates photo volumes instead is not determined from source.
- SDK-side HTTP sequences for photo upload/download were not traced end to end, and the SDK checkout may differ from the binary pinned by ios-drive 3.1.0.
- Maximum `NameHashes` per duplicates request accepted by the real server is not determined from source; both client paths send batches of 150.

## Counts

26 distinct METHOD+path calls documented: 22 with live iOS call sites, 4 defined but unused (`POST` and `GET /drive/photos/migrate-legacy`, legacy photo revision commit, legacy photo `POST /drive/blocks`). macOS: 0 photo/album calls reachable.
