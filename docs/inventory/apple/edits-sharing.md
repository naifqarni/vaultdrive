# Section C: PUT / DELETE / CollaborativeSharing endpoints (PDClient)

Slice: `PDClient/PDClient/PUT/`, `PDClient/PDClient/DELETE/`, `PDClient/PDClient/CollaborativeSharing/{Domain,Resource}` in ios-drive (3.1.0) and mac-drive (3.2.0).

## Conventions that apply to every call below

- **Path prefix.** `APIService.url(of:)` (ios-drive/PDClient/PDClient/Infrastructure/APIService.swift:45) appends the given path to `driveApiBaseComponents`, whose path is `/drive/`. Every endpoint in this slice therefore goes to `/drive/...`. Host is `drive-api.<base host>`.
- **How the request is really sent.** Each endpoint builds a `URLRequest`, but ProtonCore does not send that object. `EndpointWithRawResponse` (Infrastructure/Endpoint.swift:38-69) exposes `path` (= `url.path` + `?query`), `method`, `header` (= `allHTTPHeaderFields`) and `parameters` (= the `httpBody` re-parsed with `JSONSerialization` into `[String: Any]`), and ProtonCore's `perform(request:)` (protoncore_ios/libraries/Services/Sources/APIService.swift:516-530) sends `route.path`, `route.calculatedParameters`, `route.header`. Consequence: body is a JSON object re-serialised by ProtonCore; key order is not preserved; `nil` Swift optionals are omitted (synthesized `Codable`), except where noted.
- **"defaults" headers** = `DriveBaseHeadersFactory` (Infrastructure/BaseHeadersFactory.swift:36) + `authHeaders`: `x-pm-appversion`, `Accept: application/vnd.protonmail.v1+json`, `Content-Type: application/json;charset=utf-8`, `Authorization: Bearer <accessToken>`, `x-pm-uid: <UID>`; iOS only and only when the `driveiOSPaymentsV2` flag is on: `x-pm-client-features: Drive.DriveiOSPaymentsV2`. ProtonCore may add its own headers on top (outside this slice).
- **Auth** = bearer session for all 29 calls (`Authorization` + `x-pm-uid`).
- **Request keys.** Most bodies use plain `JSONEncoder()` with Swift property names that are already PascalCase. Five endpoints use `JSONEncoder(strategy: .capitalizeFirstLetter)` (Infrastructure/KeyEncodingStrategy+Expension.swift:43), which upper-cases the first character of every key: TransferMultiple, PutDriveUserSettings, UpdateShareEditorsCanShare, UpdateXAttr, AcceptInvitation.
- **Response keys.** All responses are decoded with `.driveImplementationOfDecapitaliseFirstLetter` (Infrastructure/KeyDecodingStrategy+Extension.swift:37-73): a wire key starting with exactly one uppercase letter has that letter lower-cased (`LinkID` -> `linkID`, `Code` -> `code`); keys starting with 2+ uppercase letters are left alone (`SRPVerifier`, `MIMEType`). Wire keys below are given as the server must send them.
- **Error detection quirk.** Before decoding the typed response, the client tries to decode `ErrorResponse {Code:Int, Error:String, ErrorDescription:String}` from the top-level object (Infrastructure/PMAPIService+DriveAPIService.swift:103-107). If all three keys are present at top level the call fails, whatever the HTTP status. A success body must not contain top-level `Error` + `ErrorDescription`.
- **429.** `Client.request` (PDClient/Client.swift:71-121) handles 429 itself: reads `Retry-After`, gates the endpoint family, retries up to `maxRetryCount`. ProtonCore retry is disabled for these endpoints (`retryPolicy = .userInitiated`).
- **iOS vs macOS.** All files in the slice are byte-identical between the two repos except `PUT/UpdateShareURLEndpoint.swift` (macOS lacks the `UpdateShareURLEndpoint` struct, keeps the parameter structs). `Client+Async.swift` and `Client+Legacy.swift` are identical too, so line numbers apply to both. `PDCoreIOS`, `PDPhotos` and `ProtonDrive-iOS` do not exist in mac-drive, so anything only called from there has no macOS caller.

## Summary

| Method | Path | Swift type | Feature | iOS | macOS | Used |
|---|---|---|---|---|---|---|
| PUT | `/drive/shares/{shareID}/files/{linkID}/revisions/{revisionID}` | `UpdateRevisionEndpoint` | Commit (seal) an uploaded revision, legacy path | yes | yes | unused in both repos (wrapper `Client.putRevision` has no caller; commit is done by the SDK on a v2 path) |
| PUT | `/drive/shares/{shareID}/links/{linkID}/move` | `MoveEntryEndpoint` | Move one node (optionally with rename) | yes | yes | yes, both: `NodeMover` via `CloudSlot.move` (File Provider, `MoveModel`) |
| PUT | `/drive/volumes/{volumeID}/links/move-multiple` | `MoveMultipleEndpoint` | Batch move in the iOS move picker | yes | yes | yes iOS: `MultipleNodeMover` from `MoveFinderScene`; macOS: no caller |
| PUT | `/drive/photos/volumes/{volumeID}/links/transfer-multiple` | `TransferMultipleEndpoint` | Move photos out of an album to the photo root | yes | yes | yes iOS: `MultiplePhotoTransfer`; macOS: no caller |
| PUT | `/drive/shares/{shareID}/links/{linkID}/rename` | `RenameNodeEndpoint` | Rename file/folder; rename device root | yes | yes | yes, both: `NodeRenamer` via `CloudSlot.rename`; iOS also `DeviceRenamer` |
| PUT | `/drive/shares/{shareID}/trash/restore_multiple` | `RestoreLinkEndpoint` | Restore from trash, legacy share-scoped | yes | yes | wrappers exist (`Client.retoreTrashNode`), reached only from `TrashedNodeRestorer.restore(_:)` and `CloudSlot.restore`, neither of which has a caller in either repo |
| PUT | `/drive/v2/volumes/{volumeID}/trash/restore_multiple` | `RestoreVolumeLinkEndpoint` | Restore from trash, volume-scoped | yes | yes | yes iOS: `TrashModel.restoreTrashed` when SDK trash flag is off; macOS: no caller |
| PUT | `/drive/shares/{shareID}/urls/{shareURLID}` | `EditShareURLEndpoint<P>` (also `UpdateShareURLEndpoint`, iOS only) | Edit public link password / expiration / permissions | yes | yes (`EditShareURLEndpoint` only) | yes iOS: `RemoteCachingPublicLinkUpdater`; macOS: code present in PDCore, no app caller. `UpdateShareURLEndpoint`: unused (ios-drive) |
| PUT | `/drive/v2/shares/{shareID}/invitations/{invitationID}` | `UpdateInvitationPermissionsEndpoint` | Change role of a pending Proton invitee | yes | yes | yes iOS: `InviteeActionInteractor`; macOS: no caller |
| PUT | `/drive/v2/shares/{shareID}/external-invitations/{invitationID}` | `UpdateExternalInvitationPermissionsEndpoint` | Change role of a pending external invitee | yes | yes | yes iOS: `InviteeActionInteractor`; macOS: no caller |
| PUT | `/drive/v2/shares/{shareID}/members/{memberID}` | `UpdateShareMemberPermissionsEndpoint` | Change role of an accepted member | yes | yes | yes iOS: `InviteeActionInteractor`; macOS: no caller |
| PUT | `/drive/shares/{shareID}/editors-can-share` | `UpdateShareEditorsCanShareEndpoint` | "Editors can share" toggle | yes | yes | yes iOS: `ShareEditorsCanShareInteractor`; macOS: no caller |
| PUT | `/drive/me/settings` | `PutDriveUserSettingsEndpoint` | Toggle B2B photos setting | yes | yes | yes iOS: `PhotosSettingsViewModel`; macOS: no caller |
| PUT | `/drive/photos/volumes/{volumeID}/links/{linkID}/revisions/{revisionID}/xattr` | `UpdateXAttrEndpoint` | Backfill photo extended attributes | yes | yes | yes iOS: `DefaultPhotoXAttrBatchBackfiller`; macOS: no caller |
| DELETE | `/drive/devices/{deviceID}` | `DeleteDeviceEndpoint` | Remove a computer (device) | yes | yes | yes iOS: `ComputerRemover`; macOS: no caller |
| DELETE | `/drive/shares/{shareID}/trash` | `EmptyTrashEndpoint` | Empty trash, legacy share-scoped | yes | yes | wrappers exist; reached only from `TrashCleaner.emptyTrash(_:)` and `CloudSlot.emptyTrash`, neither has a caller in either repo |
| DELETE | `/drive/volumes/{volumeID}/trash` | `EmptyVolumeTrashEndpoint` | Empty trash, volume-scoped | yes | yes | yes iOS: `TrashModel.emptyTrash` when SDK trash flag is off; macOS: no caller |
| DELETE | `/drive/shares/{shareID}/files/{linkID}/revisions/{revisionID}` | `DeleteRevisionEndpoint` | Delete a revision | yes | yes | unused in both repos (`Client.deleteRevision` has no caller) |
| DELETE | `/drive/shares/{shareID}` | `DeleteShareEndpoint` | Stop sharing / clean up empty share | yes | yes | yes iOS: `RemoteCachingShareDeleter`; macOS: code present in PDCore, no app caller |
| DELETE | `/drive/shares/{shareID}/urls/{shareURLID}` | `DeleteSecureLinkEndpoint` | Delete public link | yes | yes | yes iOS: `RemoteCachingPublicLinkDeleter`; macOS: code present in PDCore, no app caller |
| DELETE | `/drive/v2/shares/{shareID}/invitations/{invitationID}` | `DeleteInvitationEndpoint` | Revoke pending Proton invitation | yes | yes | yes iOS: `InviteeActionInteractor`; macOS: no caller |
| DELETE | `/drive/v2/shares/{shareID}/external-invitations/{invitationID}` | `DeleteExternalInvitationEndpoint` | Revoke pending external invitation | yes | yes | yes iOS: `InviteeActionInteractor`; macOS: no caller |
| DELETE | `/drive/v2/shares/{shareID}/members/{memberID}` | `RemoveShareMemberEndpoint` | Remove a member / leave a shared item or album | yes | yes | yes iOS: `InviteeActionInteractor`, `FinderActionHandler`, `FinderViewModel`, `AlbumLeaveFlowController`; macOS: `VolumeDBCloudSlot.removeMember` exists, no app caller |
| GET | `/drive/v2/shares/invitations` | `ListUserInvitationsEndpoint` | List my pending invitations | yes | yes | yes iOS: `PendingInvitationsScanner`, `RemoteInvitationsIdentifiersRepository`; macOS: unused |
| GET | `/drive/v2/shares/invitations/{invitationID}` | `ReturnInvitationInformationEndpoint` | Fetch one pending invitation | yes | yes | yes iOS: `PendingInvitationsScanner`; macOS: unused |
| POST | `/drive/v2/shares/invitations/{invitationID}/accept` | `AcceptInvitationEndpoint` | Accept invitation | yes | yes | yes iOS: `PendingInvitationDetailsRepository`; macOS: unused |
| POST | `/drive/v2/shares/invitations/{invitationID}/reject` | `RejectInvitationEndpoint` | Decline invitation | yes | yes | yes iOS: `PendingInvitationDetailsRepository`; macOS: unused |
| GET | `/drive/v2/volumes/{volumeID}/shares` | `SharedByMeEndpoint` | "Shared by me" listing | yes | yes | yes iOS: `SequentialSharedByMeLinksRepository`; macOS: unused |
| GET | `/drive/v2/sharedwithme` | `SharedWithMeEndpoint` | "Shared with me" listing | yes | yes | yes iOS: `SynchronizingInMemorySharedWithMeStarter`; macOS: unused |

Non-endpoint files in the slice: `CollaborativeSharing/Domain/LinksMetadataDataSource.swift` and `SharedByMeLinkIdsDataSource.swift` are protocols only; `Domain/ShareTargetType.swift` is the enum used as a query value (see `GET /drive/v2/shares/invitations`); `Resource/Client+CollaborativeSharing.swift` is the `getSharedByMeLinks` wrapper.

---

## PUT

### `PUT /drive/shares/{shareID}/files/{linkID}/revisions/{revisionID}`
- **Source:** ios-drive/PDClient/PDClient/PUT/UpdateRevisionEndpoint.swift:65 (mac-drive same path/line)
- **Feature:** Revision commit, legacy. Only wrapper is `Client.putRevision` (PDClient/Client+Legacy.swift:249); it has no caller in ios-drive or mac-drive. `UpdateRevisionParameters` is constructed nowhere outside the endpoint file. **Unused in both apps.**
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (`UpdateRevisionParameters`, plain encoder):
  - `ManifestSignature` String, required
  - `SignatureAddress` String, required
  - `XAttr` String, optional
  - `Photo` object, optional
    - `CaptureTime` Int, required
    - `MainPhotoLinkID` String, optional
    - `Exif` String, optional
    - `ContentHash` String, required
    - `Tags` [Int], required (defaults to `[]`)
- **Response:** `Code` Int, required.
- **Error codes handled:** none at this call site. `APIErrorCodes` (PDClient/APIErrorCodes.swift) defines 2000 (commit-policy meaning on commit), 2511 `currentRevisionIsNotUpToDate`, 200502 `invalidManifestSignature`, but nothing in this slice reads them.
- **Notes:**
  - There is **no block list in this body**. A struct `UpdateRevisionBlocks {Index:Int, Token:String}` is declared in the same file (line 20) but is not a member of `UpdateRevisionParameters` and is referenced nowhere else.
  - Crypto content of the fields cannot be traced in the Swift apps because nothing builds the parameters. Not determined from Swift source.
  - The live commit path is the SDK: `PUT v2/volumes/{volumeId}/files/{linkId}/revisions/{revisionId}` (sdk/client/cs/src/Proton.Drive.Sdk/Api/Files/FilesApiClient.cs:49-63) with `RevisionUpdateRequest` = `ManifestSignature` (armored PGP signature), `SignatureAddress`, `ChecksumVerified` (bool, required, absent from the Swift struct), `XAttr` (armored PGP message, optional), `Photo` optional `{CaptureTime (epoch seconds), ContentHash (hex), MainPhotoLinkID?, Tags?}` (Api/Files/RevisionUpdateRequest.cs, Api/Files/PhotosAttributesDto.cs, Nodes/Upload/RevisionWriter.cs:236-262). That call belongs to the SDK section, listed here only so the server implementer does not rely on the legacy shape.

### `PUT /drive/shares/{shareID}/links/{linkID}/move`
- **Source:** ios-drive/PDClient/PDClient/PUT/MoveEntryEndpoint.swift:20
- **Feature:** Move a single node, with optional new name. `Client.moveEntry` (Client+Async.swift:143) is passed as a closure into `NodeMover` at PDCore/PDCore/CloudSlot/CloudSlot.swift:676; request built in PDCore/PDCore/CloudSlot/FolderCreator/NodeMover.swift:200-296. Reached from `Tower.move` (PDCore/PDCore/TowerExtensions/Tower+Nodes.swift:149), which is called by the File Provider (PDFileProvider/.../ItemActionsOutlet.swift:504, 562; ItemActionsOutlet+ConflictResolution.swift:113) on both platforms and by `MoveModel` (PDCore/PDCore/FinderModels/SceneModels/MoveModel.swift:90). `NodeMover.move(photo:from:to:)` also uses it to move a photo from an album to the photo root.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (`MoveEntryEndpoint.Parameters`, plain encoder):
  - `Name` String, required. Armored PGP message, new name encrypted to the NEW parent's node key and signed with the signer address key.
  - `NodePassphrase` String, required. Armored PGP message, see notes.
  - `Hash` String, required. Lowercase hex HMAC-SHA256 of the cleartext new name (UTF-8), keyed with the NEW parent's decrypted `NodeHashKey` bytes (PDCore/PDCore/Decryption/Encryptor.swift:48-64).
  - `ParentLinkID` String, required. New parent link ID.
  - `NameSignatureEmail` String, required. Email of the signer address.
  - `OriginalHash` String, required. The node's current `Hash` as known locally (optimistic concurrency guard).
  - `NewShareID` String, optional. Always `nil` in both apps (never sent).
  - `NodePassphraseSignature` String, optional. Armored detached signature; sent only for anonymous nodes.
  - `SignatureEmail` String, optional. Sent only for anonymous nodes.
  - `ContentHash` String, optional. Sent only for photos.
- **Response:** `Code` Int, required.
- **Error codes handled:** HTTP 422 with `Code` 2000 = "item out of sync" (`ResponseError.isDriveItemOutOfSync`, PDCore/PDCore/Utilities/ResponseError+Extension.swift:45). macOS only: `performWithOutOfSyncRetry` (PDCore/PDCore/CloudSlot/FolderCreator/ItemOutOfSyncError.swift:49) re-fetches the node's metadata and retries exactly once if the move is still needed. On iOS the refresher is `nil` (CloudSlot.swift:684-691) so the error just propagates.
- **Notes:**
  - Signer = `node.getContextShareAddressBasedSignersKit` (address tied to the context share; macOS adds `fallbackSigner: .main`).
  - **Normal node** (`node.signatureEmail` non-empty), NodeMover.swift:266-296:
    - `NodePassphrase`: only the key packet is replaced. The session key is decrypted with the OLD parent key and re-encrypted to the NEW parent key; the data packet (and the embedded/separate signature) is untouched (`Encryptor.reencryptKeyPacket`, Encryptor.swift:166-184; comment in File+Folder+Decryption.swift:193 "BE only needs the new NodePassphrase KeyPacket").
    - `Name`: the session key of the old name message is recovered with the old parent key and REUSED; new cleartext is encrypted with it, key packet is for the new parent key, signed by the signer address key (`renameNode`, File+Folder+Decryption.swift:153-171).
    - `NodePassphraseSignature`, `SignatureEmail`: not sent.
  - **Anonymous node** (`signatureEmail` empty, i.e. uploaded via a public link), NodeMover.swift:221-264:
    - `Name`: freshly encrypted to the new parent key and signed (`Encryptor.encryptAndSign`).
    - `NodePassphrase`: the decrypted passphrase is re-encrypted from scratch to the new parent key (`Encryptor.updateNodeKeys`, Encryptor.swift:276-299), new session key.
    - `NodePassphraseSignature` = armored detached signature of the cleartext passphrase by the signer address key, and `SignatureEmail` = signer email. Both are sent whenever the old `signatureEmail` is empty (the two branches at NodeMover.swift:245-251 do the same thing).
  - `ContentHash` (photos only): lowercase hex HMAC-SHA256 of the photo's SHA1 digest string (from decrypted XAttr `Common.Digests.SHA1`), keyed with the NEW parent's hash key. If XAttr cannot be decrypted the client falls back to sending the revision's existing `ContentHash` unchanged (NodeMover.swift:298-310, PDCore/PDCore/CoreData/PhotoRevision/PhotoRevision.swift:49-58).
  - The node key itself, the content key packet and file contents are never re-encrypted on move.
  - After success the client writes `Name`, `Hash`, `NodePassphrase` (and for anonymous nodes the new signature and emails) to its DB from the request it sent, not from the response.

### `PUT /drive/volumes/{volumeID}/links/move-multiple`
- **Source:** ios-drive/PDClient/PDClient/PUT/MoveMutipleEndpoint.swift:20 (file name has the typo "Mutiple")
- **Feature:** Batch move from the iOS move picker. `Client.moveMultiple` (Client+Async.swift:149) injected at ProtonDrive-iOS/ProtonDrive/Scenes/FFinder/Scene/Move/MoveFinderScene.swift:103; executed in PDCore/PDCore/CloudSlot/FolderCreator/MultipleNodeMover/MultipleNodeMover.swift:134; links built in MultipleNodeMoveRequestFactory.swift:126-195. macOS: `MultipleNodeMover` is compiled but never instantiated.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (`MoveMultipleEndpoint.Parameters`, plain encoder):
  - `ParentLinkID` String, required
  - `Links` array, required; each (`MoveMultipleEndpoint.Link`):
    - `LinkID` String, required
    - `Name` String, required (armored PGP message)
    - `NodePassphrase` String, required (armored PGP message)
    - `Hash` String, required (hex HMAC-SHA256, new parent hash key)
    - `OriginalHash` String, required (current hash)
    - `ContentHash` String, optional (photos)
    - `NodePassphraseSignature` String, optional (anonymous nodes only)
  - `NameSignatureEmail` String, required
  - `SignatureEmail` String, optional. Sent only when the FIRST link in the batch has a `NodePassphraseSignature` (MultipleNodeMover.swift:160-167).
  - `NewShareID` String, optional. Always `nil`.
- **Response** (`MoveMultipleResponse`):
  - `Code` Int, required
  - `Responses` array, required; each:
    - `LinkID` String, required
    - `Response` object, required
      - `Code` Int, required
      - `Error` String, optional
      - `Details` object, optional: `ConflictLinkID`, `ConflictRevisionID`, `ConflictDraftRevisionID`, `ConflictDraftClientUID`, `RevisionID`, all String optional
- **Error codes handled:** per-link `Response.Code == 1000` is the only success test (MultipleNodeMover.swift:63). The first non-nil per-link `Error` string is thrown as a plain message. `Details` is decoded but not read.
- **Notes:**
  - Crypto per link is identical to the single move above (normal vs anonymous), except an anonymous link always carries `NodePassphraseSignature`.
  - Batches of at most 100 links, sent concurrently. Node and target must be in the same volume (client-side check).
  - One `NameSignatureEmail` per request, taken from the first prepared link's signer. A batch mixing anonymous and normal links is sent as one request, with `SignatureEmail` decided by the first link only.
  - The name is not changed: the client re-encrypts the node's current decrypted name.

### `PUT /drive/photos/volumes/{volumeID}/links/transfer-multiple`
- **Source:** ios-drive/PDClient/PDClient/PUT/TransferMultipleEndpoint.swift:22
- **Feature:** Move photos from an album to the photo root (e.g. when deleting an album and keeping its photos). `Client.transferMultiple` (Client+Async.swift:155), called at PDCore/PDCore/CloudSlot/FolderCreator/MultipleNodeMover/MultiplePhotoTransfer.swift:221; wired in PDPhotos/PDPhotos/Scenes/AlbumGallery/Injection/AlbumGalleryFactory.swift:183 and used by `DeleteAlbumController`. macOS: no caller.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (`.capitalizeFirstLetter` encoder):
  - `ParentLinkID` String, required
  - `Links` array, required; same element shape as `move-multiple` (`MoveMultipleEndpoint.Link`: `LinkID`, `Name`, `NodePassphrase`, `Hash`, `OriginalHash`, `ContentHash?`, `NodePassphraseSignature?`)
  - `NameSignatureEmail` String, required
  - `SignatureEmail` String, optional (anonymous batches only)
- **Response:** `Code` Int, required. No per-link results are decoded; on success every link in the request is treated as moved.
- **Error codes handled:** none specific.
- **Notes:** Same link crypto as `move-multiple` (uses the same `MultipleMovingNodeLinkFactory`). The client separates normal and anonymous photos into different batches (max 100 each, a main photo stays with its related photos), so `SignatureEmail` is consistent within a request. `volumeID` is the destination parent's volume. Photos carry `ContentHash`.

### `PUT /drive/shares/{shareID}/links/{linkID}/rename`
- **Source:** ios-drive/PDClient/PDClient/PUT/RenameNodeEndpoint.swift:37 (parameters struct at :20)
- **Feature:** Rename. `Client.renameEntry` (Client+Async.swift:123) is injected into:
  - `NodeRenamer` at PDCore/PDCore/CloudSlot/CloudSlot.swift:670 (both platforms; reached via `Tower.rename`, File Provider ItemActionsOutlet.swift:557/569/604 and the iOS rename sheet) and ProtonDrive-iOS/.../ProtonFilePreviewFactory.swift:96. Request built at PDCore/PDCore/CloudSlot/FolderCreator/Renamer/NodeRenamer.swift:82.
  - `DeviceRenamer` at ProtonDrive-iOS/.../DC+Populated.swift:273 (rename a computer/device root), request at PDCore/.../Renamer/DeviceRenamer.swift:81. Skipped when flag `driveiOSSDKDevicesOperations` is on (SDK path instead).
  - `Client.putRenameNode` (Client+Legacy.swift:259, completion-handler variant) has no caller.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (`RenameNodeParameters`, plain encoder):
  - `Name` String, required. Armored PGP message.
  - `Hash` String, optional. Sent by `NodeRenamer`; omitted by `DeviceRenamer`.
  - `MIMEType` String, optional. New MIME type if the caller supplies one; omitted for devices.
  - `SignatureAddress` String, required. Signer address email (becomes the node's `NameSignatureEmail`).
  - `OriginalHash` String, optional. Current hash; sent by `NodeRenamer`, omitted by `DeviceRenamer`.
- **Response:** `Code` Int, required.
- **Error codes handled:** HTTP 422 + `Code` 2000 (item out of sync): same macOS-only refresh-and-retry-once as move.
- **Notes:**
  - `NodeRenamer`: `Name` = new cleartext encrypted with the SAME session key as the old name message (recovered with the parent node key), key packet for the same parent key, signed with the signer address key (`renameNode`). `Hash` = hex HMAC-SHA256(new name, parent hash key).
  - `DeviceRenamer`: the "parent" key is the device share's key (`share.key`, passphrase from `share.decryptPassphrase()`); the name is re-encrypted to the share key the same way. No hash because a share root has no parent hash key.
  - Node passphrase and keys are not touched by rename.

### `PUT /drive/shares/{shareID}/trash/restore_multiple`
- **Source:** ios-drive/PDClient/PDClient/PUT/RestoreLinkEndpoint.swift:20
- **Feature:** Legacy share-scoped restore from trash. Wrappers: `Client.retoreTrashNode(shareID:linkIDs:)` async (Client+Async.swift:565, marked "Legacy, todo ... can be removed") and completion variant (Client+Legacy.swift:360). Callers: `TrashedNodeRestorer.restore(volumeID:shareID:linkIDs:)` (PDCore/.../TrashedNodeRestorer/TrashedNodeRestorer.swift:79) and `CloudSlot.restore` (CloudSlot.swift:1191); neither of those has a caller in ios-drive or mac-drive. Effectively dead.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** `LinkIDs` [String], required.
- **Response:**
  - `Code` Int, required
  - `Responses` array, required; each (`ResponseElement`):
    - `LinkID` String, optional
    - `Response` object, optional: `Code` Int (required if the object is present), `Error` String optional, `ErrorDescription` String optional
- **Error codes handled:** an entry is a failure only if `LinkID`, `Response.Code` and `Response.Error` are all present (`PartialFailure.init`, Client+Legacy.swift:415). Entries without `Error` count as restored.
- **Notes:** No crypto.

### `PUT /drive/v2/volumes/{volumeID}/trash/restore_multiple`
- **Source:** ios-drive/PDClient/PDClient/PUT/RestoreVolumeLinkEndpoint.swift:20
- **Feature:** Restore from trash, volume-scoped. `Client.restoreVolumeTrashedNodes` (Client+Async.swift:547) <- `TrashedNodeRestorer.restoreVolume` (TrashedNodeRestorer.swift:90) <- `TrashModel.restoreTrashed` (PDCore/PDCore/FinderModels/SceneModels/TrashModel.swift:150), only when flag `driveiOSSDKTrashOperations` is off (otherwise the SDK does it). Wired in ProtonDrive-iOS/.../TrashViewCoordinator.swift:29. macOS: no caller.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** `LinkIDs` [String], required.
- **Response:** same shape as the share-scoped restore (`Code`, `Responses[{LinkID?, Response?{Code, Error?, ErrorDescription?}}]`).
- **Error codes handled:** same `PartialFailure` rule; the first partial failure is thrown after restored items are updated locally.
- **Notes:** One request per volume; link IDs are not chunked by this code path (`splitIntoChunksByVolume`; chunk size not determined from this slice). No crypto.

### `PUT /drive/shares/{shareID}/urls/{shareURLID}`
- **Source:** ios-drive/PDClient/PDClient/PUT/EditShareURLEndpoint.swift:104 (`EditShareURLEndpoint<Parameters>`); second type on the same route: ios-drive/PDClient/PDClient/PUT/UpdateShareURLEndpoint.swift:73 (`UpdateShareURLEndpoint`, **iOS only**; mac-drive keeps only `UpdateShareURLParameters` and `ShareUrlCustomPasswordInfo`).
- **Feature:** Edit a public link (password, expiration, permissions). `Client.updateShareURL` (Client+Async.swift:245) <- `RemoteCachingPublicLinkUpdater.updateShareURL` (PDCore/PDCore/SharingManager/PublicLinkUpdater.swift:73) <- `SharingManager.updatePublicLink` <- iOS view models (PDCoreIOS/.../PublicShareLinkViewModel.swift:203, PublicLinkSettingViewModel.swift:96, ProtonDrive-iOS/.../ShareLinkModel.swift:94). macOS: `PublicLinkUpdater` compiles in PDCore, `SharingManager` is never instantiated. `Client.putShareURL` (Client+Legacy.swift:269) has no caller. `UpdateShareURLEndpoint` is never instantiated.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body (as sent by `EditShareURLUpdateParameters`).** The endpoint overrides `parameters`, so the wire body is the merged dictionary from `EditShareURLUpdateParameters.parameters` (EditShareURLEndpoint.swift:92-100), NOT the `Codable` encoding of the struct. Each group is present only if that aspect is being changed:
  - Expiration group: `ExpirationDuration` Int or null. Seconds from now. For "never expires" the dictionary holds a nil optional boxed as `Any` (line 66-68); this is expected to serialise as JSON `null`, exact wire form not determined from source.
  - Password group (`EditShareURLPassword`), all required when the group is present:
    - `UrlPasswordSalt` String. Base64 of 10 random bytes (80 bits), the SRP salt.
    - `SharePasswordSalt` String. Base64 of 16 random bytes (128 bits), the bcrypt salt.
    - `SRPVerifier` String. Base64 SRP verifier, 2048 bit.
    - `SRPModulusID` String. ID returned by the SRP modulus endpoint (`client.getModulusSRP()`).
    - `Flags` Int. `ShareURLMeta.Flags` raw value.
    - `SharePassphraseKeyPacket` String. Base64 key packet.
    - `Password` String. Armored PGP message.
  - Permissions group: `Permissions` Int (`ShareURLMeta.Permissions` raw value).
- **Request body (`UpdateShareURLEndpoint`, unused):** `ExpirationDuration` Int?, `Flags` Int?, `Password` String?, `SharePassphraseKeyPacket` String?, `SRPModulusID` String?, `SRPVerifier` String?, `UrlPasswordSalt` String?, `SharePasswordSalt` String? (all optional, nil omitted).
- **Response:** `Code` Int required; `ShareURL` object required (`ShareURLMeta`, PDClient/PDClient/Model/ShareURLMeta.swift):
  - `Token` String, required
  - `ShareURLID` String, required
  - `ShareID` String, required
  - `ExpirationTime` Number, optional (epoch seconds)
  - `LastAccessTime` Number, optional
  - `MaxAccesses` Int, required
  - `NumAccesses` Int, required
  - `Name` String, optional
  - `CreatorEmail` String, required
  - `Permissions` Int, required
  - `CreateTime` Number, required
  - `Flags` Int, required; must be 0..3 or decoding fails
  - `UrlPasswordSalt` String, required
  - `SharePasswordSalt` String, required
  - `SRPVerifier` String, required
  - `SRPModulusID` String, required
  - `Password` String, required
  - `PublicUrl` String, required
  - `SharePassphraseKeyPacket` String, required
- **Error codes handled:** none specific.
- **Notes:**
  - Enum `ShareURLMeta.Flags` (Int): `legacyRandomPassword = 0`, `legacyCustomPassword = 1`, `newRandomPassword = 2`, `newCustomPassword = 3`. On update the client sends 2 if the full password is exactly 12 characters, else 3 (PublicLinkUpdater.swift:127).
  - OptionSet `ShareURLMeta.Permissions` (Int bitmask): `write = 2` (1<<1), `read = 4` (1<<2). Client sends 4 (viewer) or 6 (editor).
  - Password crypto (PublicLinkUpdater.swift:112-138, PDCore/PDCore/Decryption/Decryptor.swift:461-510):
    - `Password` = the full URL password string PGP-encrypted (not signed) to the public address key of the share's address, so the owner can read it back.
    - `SRPVerifier` / `UrlPasswordSalt` = SRP verifier for the password against the fetched modulus, with a fresh 80-bit salt (`SrpNewAuthForVerifier(...).generateVerifier(2048)`).
    - `SharePassphraseKeyPacket` = the session key of the share's `Passphrase` message (decrypted with the share creator's address keys), symmetrically re-encrypted with a password = bcrypt(URL password, `SharePasswordSalt`) with the first 29 characters (algorithm, cost, salt) stripped (`SrpMailboxPassword`, then `CryptoEncryptSessionKeyWithPassword`).
  - Client-side password length limits: 12 to 62 characters.
  - The client stores the returned `ShareURL` object, so the server must echo the full, updated object.

### `PUT /drive/v2/shares/{shareID}/invitations/{invitationID}`
- **Source:** ios-drive/PDClient/PDClient/PUT/UpdateInvitationPermissionsEndpoint.swift:22
- **Feature:** Change the role of a pending invitation to a Proton user. `Client.updateInvitationPermissions` (Client+Async.swift:368) <- PDCore/PDCoreIOS/Sharing/SharingMember/ShareConfig/Domain/InviteeActionInteractor.swift:147. macOS: no caller.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** `Permissions` Int, required (`AccessPermission` raw value).
- **Response:** `Code` Int, required.
- **Error codes handled:** none specific.
- **Notes:** OptionSet `AccessPermission` (PDClient/PDClient/Model/ShareMember.swift:20), Int bitmask: `write = 2` (1<<1), `read = 4` (1<<2), `admin = 16` (1<<4). Viewer = 4, editor = 6, admin = 22 (`isAdmin` requires read+write+admin). Only permissions change; the key packet and its signature are not re-sent. The client updates its local model from the request, not the response.

### `PUT /drive/v2/shares/{shareID}/external-invitations/{invitationID}`
- **Source:** ios-drive/PDClient/PDClient/PUT/UpdateExternalInvitationPermissionsEndpoint.swift:22
- **Feature:** Change the role of a pending invitation to a non-Proton email. `Client.updateExternalInvitationPermissions` (Client+Async.swift:384) <- InviteeActionInteractor.swift:172. macOS: no caller.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** `Permissions` Int, required (`AccessPermission` bitmask, values above).
- **Response:** `Code` Int, required.
- **Error codes handled:** none specific.
- **Notes:** `invitationID` here is the `ExternalInvitationID`. No crypto.

### `PUT /drive/v2/shares/{shareID}/members/{memberID}`
- **Source:** ios-drive/PDClient/PDClient/PUT/UpdateShareMemberPermissionsEndpoint.swift:21
- **Feature:** Change the role of a member who already accepted. `Client.updateShareMemberPermissions` (Client+Async.swift:422) <- InviteeActionInteractor.swift:121. macOS: no caller.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** `Permissions` Int, required (`AccessPermission` bitmask).
- **Response:** `Code` Int, required.
- **Error codes handled:** none specific.
- **Notes:** No crypto. Member's `KeyPacket`, `KeyPacketSignature`, `SessionKeySignature` are kept locally unchanged.

### `PUT /drive/shares/{shareID}/editors-can-share`
- **Source:** ios-drive/PDClient/PDClient/PUT/UpdateShareEditorsCanShareEndpoint.swift:21
- **Feature:** Sharing settings toggle that lets editors re-share. `Client.updateShareEditorsCanShare` (Client+Async.swift:438) <- PDCore/PDCoreIOS/Sharing/SharingMember/ShareConfig/Domain/ShareEditorsCanShareInteractor.swift:33. macOS: no caller.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (`.capitalizeFirstLetter`): `Value` Bool, required.
- **Response:** `Code` Int, required.
- **Error codes handled:** none specific.
- **Notes:** Not under `/v2`. No crypto.

### `PUT /drive/me/settings`
- **Source:** ios-drive/PDClient/PDClient/PUT/PutDriveUserSettingsEndpoint.swift:48 (request model `DriveUserSettingsUpdateRequest` at :20)
- **Feature:** Photos settings, "B2B photos enabled" toggle. `Client.updateB2BUserSettings(to:)` (Client+Async.swift:614) <- ProtonDrive-iOS/ProtonDrive/Scenes/Settings/Photos/Settings/Presentation/PhotosSettingsViewModel.swift:168. macOS: no caller.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (`.capitalizeFirstLetter`; all optional, nil omitted):
  - `Layout` Int
  - `Sort` Int
  - `RevisionRetentionDays` Int
  - `B2BPhotosEnabled` Bool
  - `DocsCommentsNotificationsEnabled` Bool
  - `DocsCommentsNotificationsIncludeDocumentName` Bool
  - `PhotoTags` [Int]
  
  The only call site sends just `B2BPhotosEnabled`.
- **Response** (`DriveUserSettingsResponse`, defined in GET/GetDriveUserSettingsEndpoint.swift:22):
  - `Code` Int, required
  - `UserSettings` object, required; every member optional: `Layout` Int, `Sort` Int, `RevisionRetentionDays` Int, `B2BPhotosEnabled` Bool, `DocsCommentsNotificationsEnabled` Bool, `DocsCommentsNotificationsIncludeDocumentName` Bool, `PhotoTags` [Int]
  - `Defaults` object, required; every member REQUIRED: `RevisionRetentionDays` Int, `B2BPhotosEnabled` Bool, `DocsCommentsNotificationsEnabled` Bool, `DocsCommentsNotificationsIncludeDocumentName` Bool, `PhotoTags` [Int]
- **Error codes handled:** none specific.
- **Notes:** The response is decoded then discarded, but decoding must succeed, so the PUT must return the full settings object including `Defaults`. No crypto.

### `PUT /drive/photos/volumes/{volumeID}/links/{linkID}/revisions/{revisionID}/xattr`
- **Source:** ios-drive/PDClient/PDClient/PUT/UpdateXAttrEndpoint.swift:21
- **Feature:** Background backfill of photo extended attributes (photo tags migration, and video metadata backfill from the preview screen). `Client.updateXAttrs` (PDPhotos/PDPhotos/API/APIService/Client+Backfill.swift:26) <- PDPhotos/PDPhotos/PhotoTagsMigration/Adapters/DefaultPhotoXAttrBatchBackfiller.swift:87; wired in PhotoTagsMigrationFactory.swift:125 and PhotosPreviewFactory.swift:117. macOS: no caller.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (`.capitalizeFirstLetter`):
  - `SignatureEmail` String, required
  - `XAttr` String, required
- **Response:** `Code` Int, required (`CodeResponse`).
- **Error codes handled:** none; all errors are logged and swallowed per photo.
- **Notes:** `XAttr` = the extended-attributes JSON, compressed, PGP-encrypted to the photo's node public key and signed with the address key of the revision's existing `SignatureEmail` (`encryptAndSignWithCompression`). `SignatureEmail` is that same address. Requests are sent concurrently, one per photo.

---

## DELETE

All DELETE calls send no body.

### `DELETE /drive/devices/{deviceID}`
- **Source:** ios-drive/PDClient/PDClient/DELETE/DeleteDeviceEndpoint.swift:20
- **Feature:** Remove a computer from the Computers tab. `Client.deleteDevice(id:)` (ProtonDrive-iOS/ProtonDrive/Computers/ComputerRemover/DeviceDeleteDataSourceProtocol.swift:26) <- `ComputerRemover.delete` (ComputerRemover.swift:32). A second wrapper `Client.deletePhotosShare(deviceID:)` (PDClient/PDClient/Photos/Client+Photos.swift:104) exists in both repos with no caller. macOS: no caller.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int, required.
- **Error codes handled:** none specific.
- **Notes:** After success the client deletes the device, its share and the share root locally.

### `DELETE /drive/shares/{shareID}/trash`
- **Source:** ios-drive/PDClient/PDClient/DELETE/EmptyTrashEndpoint.swift:20
- **Feature:** Legacy share-scoped empty trash. Wrappers `Client.emptyTrash(shareID:)` async (Client+Legacy.swift:390) and completion variant (:350). Callers `TrashCleaner.emptyTrash(_:)` (PDCore/PDCore/CloudSlot/FolderCreator/TrashCleaner.swift:37) and `CloudSlot.emptyTrash` (CloudSlot.swift:1187) have no caller in either repo; the UI uses the volume endpoint or the SDK. Effectively dead.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int, required.
- **Error codes handled:** none (unlike the volume variant, there is no 202 workaround here).
- **Notes:** none.

### `DELETE /drive/volumes/{volumeID}/trash`
- **Source:** ios-drive/PDClient/PDClient/DELETE/EmptyVolumeTrashEndpoint.swift:22 (the source comment says "POST" but the method set is DELETE)
- **Feature:** Empty trash. `Client.emptyVolumeTrash` (Client+Async.swift:500) <- `TrashCleaner.emptyTrashPerVolume` (TrashCleaner.swift:55) <- `TrashModel.emptyTrash` (TrashModel.swift:139) when flag `driveiOSSDKTrashOperations` is off. macOS: no caller.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int, required (`CodeResponse`) when a 200 body is returned.
- **Error codes handled:** HTTP **202** is treated as success: ProtonCore surfaces a non-200 as an error and the wrapper catches `error.httpCode == 202` and returns (Client+Async.swift:503-512, comment: "this API actually returns 202 in success case").
- **Notes:** A server may answer either 200 with `{"Code":1000}` or 202; both are accepted. One request per volume, sent concurrently. Path is NOT under `/v2`.

### `DELETE /drive/shares/{shareID}/files/{linkID}/revisions/{revisionID}`
- **Source:** ios-drive/PDClient/PDClient/DELETE/DeleteRevisionEndpoint.swift:20
- **Feature:** Delete a revision (e.g. abandon a draft). Only wrapper `Client.deleteRevision` (Client+Legacy.swift:142) has no caller in ios-drive or mac-drive. **Unused.**
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int, required.
- **Error codes handled:** none.
- **Notes:** none.

### `DELETE /drive/shares/{shareID}`
- **Source:** ios-drive/PDClient/PDClient/DELETE/DeleteShareEndpoint.swift:20
- **Feature:** Delete a share. `Client.deleteShare(id:force:)` (Client+Async.swift:235) <- `RemoteCachingShareDeleter.deleteShare` (PDCore/PDCore/SharingManager/ShareDeleter.swift:35). Called with:
  - `force: true` for "Stop sharing" (PDCoreIOS/.../ShareMoreActionSheetViewModel.swift:42).
  - `force: false`, errors ignored (`try?`), as best-effort cleanup after deleting the public link (PDCore/PDCore/SharingManager/PublicLinkDeleter.swift:40) and after removing the last invitee/member (InviteeActionInteractor.swift:59).
  
  Completion variant `Client.deleteShare(id:completion:)` (Client+Legacy.swift:203, always `force: false`) has no caller. macOS: PDCore code present, no app caller.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** `Force` = `1`, optional; sent only when `force == true`, otherwise the query is absent.
- **Request body:** none
- **Response:** `Code` Int, required.
- **Error codes handled:** none specific; the `force: false` calls rely on the server refusing while members, invitations or URLs remain ("Will fail if there are more members & invitations etc on BE").
- **Notes:** Server must reject a non-forced delete of a share that still has members/invitations/links, and accept a forced one.

### `DELETE /drive/shares/{shareID}/urls/{shareURLID}`
- **Source:** ios-drive/PDClient/PDClient/DELETE/DeleteSecureLinkEndpoint.swift:20
- **Feature:** Delete a public link. `Client.deleteShareURL(id:shareID:)` async (Client+Async.swift:240) <- `RemoteCachingPublicLinkDeleter` (PublicLinkDeleter.swift:44) <- `SharingManager.deletePublicLink`. Completion variant (Client+Legacy.swift:223) has no caller. macOS: PDCore code present, no app caller.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response:** `Code` Int, required.
- **Error codes handled:** none.
- **Notes:** Followed immediately by a non-forced `DELETE /drive/shares/{shareID}` whose failure is ignored.

### `DELETE /drive/v2/shares/{shareID}/invitations/{invitationID}`
- **Source:** ios-drive/PDClient/PDClient/DELETE/DeleteInvitationEndpoint.swift:22
- **Feature:** Revoke a pending invitation to a Proton user. `Client.deleteInvitation` (Client+Async.swift:298) <- InviteeActionInteractor.swift:52. macOS: no caller.
- **Auth / Headers / Query / Body:** bearer session / defaults / none / none
- **Response:** `Code` Int, required.
- **Error codes handled:** none.
- **Notes:** none.

### `DELETE /drive/v2/shares/{shareID}/external-invitations/{invitationID}`
- **Source:** ios-drive/PDClient/PDClient/DELETE/DeleteExternalInvitationEndpoint.swift:22
- **Feature:** Revoke a pending external invitation. `Client.deleteExternalInvitation` (Client+Async.swift:309) <- InviteeActionInteractor.swift:54. macOS: no caller.
- **Auth / Headers / Query / Body:** bearer session / defaults / none / none
- **Response:** `Code` Int, required.
- **Error codes handled:** none.
- **Notes:** none.

### `DELETE /drive/v2/shares/{shareID}/members/{memberID}`
- **Source:** ios-drive/PDClient/PDClient/DELETE/RemoveShareMemberEndpoint.swift:20
- **Feature:** Remove a member, or remove myself ("leave"). `Client.removeMember` (Client+Async.swift:449). Callers: owner removing a member (InviteeActionInteractor.swift:50); the invitee leaving a shared item via `Tower.removeMember` -> `VolumeDBCloudSlot.removeMember` (PDCore/PDCore/CloudSlot/VolumeDBCloudSlot.swift:286) from ProtonDrive-iOS/.../FinderActionHandler.swift:158 and FinderViewModel.swift:406; leaving a shared album (PDPhotos/.../AlbumLeaveFlowController.swift:87). macOS: `Tower.removeMember` exists, no app caller.
- **Auth / Headers / Query / Body:** bearer session / defaults / none / none
- **Response:** `Code` Int, required.
- **Error codes handled:** none.
- **Notes:** The same route serves both "owner removes member" and "member removes self" (the member passes their own `MemberID` from the share membership). The legacy `CloudSlot.removeMember` is a `fatalError`; only `VolumeDBCloudSlot` implements it.

---

## CollaborativeSharing

### `GET /drive/v2/shares/invitations`
- **Source:** ios-drive/PDClient/PDClient/CollaborativeSharing/Resource/ListUserInvitationsEndpoint.swift:47
- **Feature:** List the current user's pending invitations. `Client.getPaginatedInvitations` (PDCore/PDCoreIOS/Invitations/PendingInvitationsList/DataSource/PaginatedInvitationsIdentifiersListDataSourceProtocol.swift:26). Callers: `PendingInvitationsScanner.fetchPendingInvitationIds` (.../Repository/PendingInvitationsScanner.swift:69, full paging) and `RemoteInvitationsIdentifiersRepository.getInvitations` (PDCoreIOS/Invitations/InvitationsStatus/Repository/RemoteInvitationsIdentifiersRepository.swift:31, first page only, for the badge/status). macOS: unused.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:**
  - `AnchorID` String, optional. Sent only when continuing.
  - `PageSize` Int, optional. Scanner sends none; status check sends 11 (default config) or 1 (albums config).
  - `ShareTargetTypes[]` Int, repeated once per type (key literally includes `[]`). Always at least one. Default config sends `0,1,2,5,4` (set order not stable); albums config sends `3`.
- **Request body:** none
- **Response** (`ListUserInvitationsResponse`):
  - `Code` Int, required
  - `Invitations` array, required; each: `VolumeID` String, `ShareID` String, `InvitationID` String, all required
  - `AnchorID` String, optional
  - `More` Bool, required
- **Error codes handled:** none.
- **Notes:**
  - Enum `ShareTargetType` (Int): `root = 0`, `folder = 1`, `file = 2`, `album = 3`, `photo = 4`, `document = 5`.
  - Pagination: loop while `More == true`, passing the last response's `AnchorID`. If `More` is true and `AnchorID` is absent the client restarts from the beginning (infinite loop), so always send `AnchorID` with `More: true`.
  - After listing, local invitations not in the result are deleted, then each ID is fetched individually (next call).

### `GET /drive/v2/shares/invitations/{invitationID}`
- **Source:** ios-drive/PDClient/PDClient/CollaborativeSharing/Resource/ReturnInvitationInformationEndpoint.swift:87
- **Feature:** Fetch full details of one pending invitation. `Client.fetchInvitationMetadata` (PDCoreIOS/.../DataSource/InvitationsMetadatasDataSourceProtocol.swift:25) <- PendingInvitationsScanner.swift:79. macOS: unused.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none
- **Response** (`ReturnInvitationInformationResponse`), every field required unless marked:
  - `Code` Int
  - `Invitation` object
    - `InvitationID` String
    - `InviterEmail` String
    - `InviteeEmail` String
    - `Permissions` Int (`AccessPermission` bitmask: 2 write, 4 read, 16 admin)
    - `KeyPacket` String
    - `KeyPacketSignature` String
    - `CreateTime` Int (epoch seconds)
  - `Share` object
    - `ShareID` String
    - `VolumeID` String
    - `Passphrase` String
    - `ShareKey` String
    - `CreatorEmail` String
  - `Link` object
    - `Type` Int
    - `LinkID` String
    - `Name` String
    - `MIMEType` String, optional (wire key is `MIMEType`, not decapitalised)
- **Error codes handled:** none; a failure for one invitation is logged and the scan continues.
- **Notes (how the client uses the crypto fields, PDCore/PDCore/Decryption/Invitation+decrypt.swift):**
  - `Invitation.KeyPacket`: base64 PKESK. Must be decryptable with the invitee's address private key (address looked up by `InviteeEmail`); yields the session key of the share passphrase.
  - `Share.Passphrase`: armored PGP message. The client decrypts it with the invitee's address keys (`memberDecryptedPassphrase`), so the passphrase message the server returns here must be readable by the invitee (i.e. carry the invitee's key packet).
  - `Share.ShareKey`: armored private key, unlocked with that passphrase.
  - `Link.Name`: armored PGP message decrypted with `ShareKey` to show the item name.
  - `KeyPacketSignature` is stored; it is not verified in this slice.
  - `Link.Type` drives the MIME fallback when `MIMEType` is absent (folders and albums).

### `POST /drive/v2/shares/invitations/{invitationID}/accept`
- **Source:** ios-drive/PDClient/PDClient/CollaborativeSharing/Resource/AcceptInvitationEndpoint.swift:40
- **Feature:** Accept an invitation. `Client.acceptInvitation(id:signature:)` (PDCoreIOS/.../DataSource/InvitationAcceptanceDataSource.swift:25) <- `PendingInvitationDetailsRepository.acceptPendingInvitation` (.../Repository/PendingInvitationDetailsRepositoryProtocol.swift:67). macOS: unused.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (`.capitalizeFirstLetter`): `SessionKeySignature` String, required.
- **Response:** `Code` Int, required.
- **Error codes handled:** none.
- **Notes:** `SessionKeySignature` = base64 of a binary (non-armored) detached OpenPGP signature. Signed data = the raw session key obtained by decrypting the invitation's `KeyPacket` with the invitee's address key. Signing key = the invitee's first active address key for `InviteeEmail`. Signature context = `drive.share-member.member`, marked critical (Invitation+decrypt.swift:48-60, PDCore/PDCore/Decryption/DriveCrypto.swift:49-80). On success the client deletes the local invitation record; the share appears through "shared with me".

### `POST /drive/v2/shares/invitations/{invitationID}/reject`
- **Source:** ios-drive/PDClient/PDClient/CollaborativeSharing/Resource/RejectInvitationEndpoint.swift:34
- **Feature:** Decline an invitation. `Client.rejectInvitation` (PDCoreIOS/.../DataSource/InvitationRejectionDataSource.swift:26) <- `PendingInvitationDetailsRepository.rejectPendingInvitation` (:72). macOS: unused.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none (no `httpBody` is set; POST with empty body).
- **Response:** `Code` Int, required.
- **Error codes handled:** none.
- **Notes:** none.

### `GET /drive/v2/volumes/{volumeID}/shares`
- **Source:** ios-drive/PDClient/PDClient/CollaborativeSharing/Resource/SharedByMeEndpoint.swift:45 (the doc comment there says "Get Revision", which is a copy-paste error)
- **Feature:** "Shared by me" listing. `Client.getSharedByMeLinks` (CollaborativeSharing/Resource/Client+CollaborativeSharing.swift:21) <- ProtonDrive-iOS/ProtonDrive/Sharing/SharedByMe/Platform/SequentialSharedByMeLinksRepository.swift:69. macOS: unused.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** `AnchorID` String, optional (continuation only). No page-size parameter.
- **Request body:** none
- **Response** (`SharedByMeListResponse`):
  - `Code` Int, required
  - `Links` array, required; each: `ContextShareID` String, `ShareID` String, `LinkID` String, all required
  - `AnchorID` String, optional
  - `More` Bool, required
- **Error codes handled:** none.
- **Notes:** Called once per volume ID the app knows, looping while `More == true` with the returned `AnchorID` (same infinite-loop hazard if `AnchorID` is missing while `More` is true). Entries are filtered client-side by `ContextShareID` (`iOSSupportedSharesValidator`), then link metadata is fetched through the links-metadata endpoint (outside this slice).

### `GET /drive/v2/sharedwithme`
- **Source:** ios-drive/PDClient/PDClient/CollaborativeSharing/Resource/SharedWithMeEndpoint.swift:20
- **Feature:** "Shared with me" listing and its sync bootstrap. `Client.getSharedWithMeLinks(lastPageId:)` (Client+Legacy.swift:404) <- ProtonDrive-iOS/ProtonDrive/Sharing/CollaborativeSharing/SharedLinkIdListing/Platform/SynchronizingInMemorySharedWithMeStarter.swift:83. macOS: unused.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** `AnchorID` String, optional (continuation only). No page-size or type filter.
- **Request body:** none
- **Response** (`SharedWithMeEndpoint.Response`):
  - `Code` Int, required
  - `Links` array, required; each: `VolumeID` String, `ShareID` String, `LinkID` String, all required
  - `AnchorID` String, optional
  - `More` Bool, required
- **Error codes handled:** none.
- **Notes:** Loop continues only while `More == true` AND `AnchorID` is non-nil (`lastPageId = response.more ? response.anchorID : nil`), so a missing anchor ends paging here (unlike the two loops above). The client diffs the full result against local shares: local items whose `ShareID` is absent are deleted, and `VolumeID`s not yet known are added to the shared-volumes event polling. The listing must therefore be complete and stable across pages.

---

## Open questions

1. **Path joining with leading slashes.** Many endpoints call `url.appendPathComponent("/links")`, `("/urls")`, `("/trash")` etc. with a leading slash after a component without a trailing slash. The paths above assume Foundation collapses this to a single `/` (the source doc comments, e.g. `PUT /drive/v2/shares/{shareID}/members/{memberID}`, agree). Not verified by running code; a tolerant server could also normalise `//`.
2. **`ExpirationDuration: null`.** For "never expires", `EditShareURLExpiration.parameters` puts a nil `Int?` cast to `Any` into the dictionary. Whether ProtonCore serialises this as JSON `null` (expected) or drops/fails it was not determined from source.
3. **Empty edit.** If the user changes nothing, `EditShareURLUpdateParameters.parameters` is `[:]`. Whether ProtonCore sends `{}` or no body was not determined.
4. **Legacy revision commit body.** `UpdateRevisionParameters` has no block list and no `ChecksumVerified`; since nothing calls it, the expected server behaviour for this legacy route cannot be derived from the Swift apps. The SDK route (`/drive/v2/volumes/{volumeID}/files/{linkID}/revisions/{revisionID}`) is the one that matters and should be specified from the SDK section.
5. **`DELETE /drive/volumes/{volumeID}/trash` success status.** The client comment says the real API returns 202. Whether a body is expected with the 202 is not determined; the client ignores it.
6. **`Share.Passphrase` in invitation details.** The client decrypts it with the invitee's address keys while also receiving `Invitation.KeyPacket` separately. Whether the server is expected to splice the invitation `KeyPacket` onto the share passphrase message, or return the original message, is not determined from the client; the client only works if the returned message is decryptable by the invitee.
7. **Mixed anonymous/normal batch in `move-multiple`.** `SignatureEmail` is decided by the first link only. How the backend treats a batch where only some links carry `NodePassphraseSignature` is not determined.
8. **macOS reachability.** "No caller" for macOS is from grepping mac-drive at tag 3.2.0 excluding tests; the macOS app performs most node operations through the SDK and the File Provider, and only move and rename from this slice are reachable there.
9. **Chunk sizes for restore.** `splitIntoChunksByVolume` / `splitIntoChunks` sizes were not read (outside the slice), so the maximum `LinkIDs` count per restore request is not stated.

## Counts

- Distinct METHOD+path calls documented: **29**.
  - PUT: 14
  - DELETE: 9
  - CollaborativeSharing: 6 (4 GET, 2 POST)
- Swift endpoint types covered: 30 (`EditShareURLEndpoint` and `UpdateShareURLEndpoint` share one route).
- Routes with a reachable caller in ios-drive: 25.
- Routes with no reachable caller in either repo: 4 (`UpdateRevisionEndpoint`, `DeleteRevisionEndpoint`, `RestoreLinkEndpoint`, `EmptyTrashEndpoint`). The extra type `UpdateShareURLEndpoint` is also never instantiated, but its route is live through `EditShareURLEndpoint`.
- Routes with a reachable caller in the mac-drive app: 2 (`move`, `rename`).
