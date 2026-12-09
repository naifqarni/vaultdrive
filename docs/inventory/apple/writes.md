# B. PDClient `POST/` endpoints, `ProtonFile/`, `Thumbnails/`, `Telemetry/` (iOS 3.1.0 + macOS 3.2.0)

Sources read: `ios-drive/PDClient/PDClient/POST/**`, `ProtonFile/**`, `Thumbnails/**`, `Telemetry/**`, `Client.swift`,
`Client+Legacy.swift`, `Client+Async.swift`, `Infrastructure/{Endpoint,APIService,BaseHeadersFactory,KeyEncodingStrategy+Expension,KeyDecodingStrategy+Extension,PMAPIService+DriveAPIService}.swift`,
`Model/{Link,LinksResponse,ShareMember,ShareURLMeta,Revision}.swift`, call sites in PDCore / PDPhotos / app targets, and (for the
upload protocol that is really executed) `sdk/client/cs/src/Proton.Drive.Sdk` + `ios-drive/PDSDKCore/PDSDKCore/HttpClient`.

`diff -rq ios-drive/PDClient/PDClient mac-drive/PDClient/PDClient` shows every file in this slice is byte-identical in both repos
(only `CodeResponse.swift`, feature-flag files, `BaseHeadersFactory.swift`, `RateLimitGate.swift`, `PUT/UpdateShareURLEndpoint.swift`,
`Version.swift` differ, plus two mac-only Infrastructure files). So "iOS / macOS = yes" below means *defined* in both; call sites differ.

## 0. Conventions that apply to every call in this file

**Transport.** A PDClient `Endpoint` builds a `URLRequest`, but the request is *not* sent as built. `PMAPIService.request(from:)`
(`Infrastructure/PMAPIService+DriveAPIService.swift:28-73`) hands the endpoint to ProtonCore `apiService.perform(request:)`, which only
reads `path` (= `request.url.path` + `?query`), `method`, `header` (= `request.allHTTPHeaderFields`) and `parameters`
(= the JSON body parsed back into `[String: Any]`; `Infrastructure/Endpoint.swift:39-70`). Consequences:
- Host/scheme come from ProtonCore (DoH host), not from the URL in the endpoint. Only the path matters.
- The body is re-serialised by ProtonCore from a dictionary: key order is not preserved; a body that is not a JSON object is dropped (`parameters` returns nil).
- Endpoints that set no `httpBody` send no parameters.

**Path prefix.** `APIService.url(of:)` (`Infrastructure/APIService.swift:45-60`) = `driveApiBaseComponents` (path `/drive/`) + path
without leading slash. So `service.url(of: "/shares")` is `/drive/shares` on the wire. Exceptions in this slice: `TelemetryEndpoint`
overwrites the path (`/data/v1/stats/multiple`), `ReportsBugsEndpoint` is a raw ProtonCore `Request` (`/core/v4/reports/bug`), and the
block-upload endpoints use an absolute server-supplied URL.

**Default headers** (`Infrastructure/BaseHeadersFactory.swift:36-46`, `APIService.swift:38-43`), "defaults" below:
`x-pm-appversion: <clientVersion>`, `Accept: application/vnd.protonmail.v1+json`, `Content-Type: application/json;charset=utf-8`,
optional `x-pm-client-features: Drive.DriveiOSPaymentsV2` (iOS: when flag `driveiOSPaymentsV2` is on; mac-drive source returns `true`
under `#if os(iOS)`, never on macOS), `Authorization: Bearer <accessToken>`, `x-pm-uid: <UID>`. ProtonCore adds its own headers on top (other section).

**Auth.** "bearer session" = the two auth headers above from `ClientCredential`.

**Request JSON keys.** Three styles, stated per call: (a) Swift properties literally named in PascalCase + plain `JSONEncoder()`;
(b) explicit `CodingKeys`; (c) camelCase properties + `keyEncodingStrategy = .capitalizeFirstLetter` (upper-cases only the first
character, `Infrastructure/KeyEncodingStrategy+Expension.swift:43-56`). Optional properties that are `nil` are omitted (synthesised `Encodable`).

**Response JSON keys.** All `Endpoint` responses decode with `JSONDecoder(strategy: .driveImplementationOfDecapitaliseFirstLetter)`
(`Endpoint.swift:27-31`, `KeyDecodingStrategy+Extension.swift:44-75`): a wire key is lower-cased on its first letter only when it starts
with exactly ONE uppercase letter (`LinkID`→`linkID`, `Code`→`code`); keys starting with 2+ uppercase letters are left alone
(`ID`, `URL`, `MIMEType`, `XAttr`, `SRPVerifier`, `SRPModulusID`); keys starting with a digit get a `_` prefix. Wire names below are
derived by reversing that rule from the Swift property names. No `dateDecodingStrategy` is set, so `Date` properties use the Foundation
default (must be a JSON number).

**Error detection in PDClient** (`PMAPIService+DriveAPIService.swift:88-116`): if the response object decodes as
`ErrorResponse { Code: Int, Error: String, ErrorDescription: String }` (all three present, `Endpoint.swift:84-88`) it is turned into an
`NSError(domain: "PMAuthentication", code: Code)` *before* the typed response is tried. A success body must therefore not contain both
`Error` and `ErrorDescription` at top level. `Code` is declared (non-optional `Int`) in nearly every response type, so it must be present;
its value is not inspected by PDClient.

**429.** `Client.request` (`Client.swift:67-120`) retries on HTTP 429 up to `maxRetryCount = 6` attempts, honouring `Retry-After`,
with a rate-limit family derived from method + normalised path. ProtonCore's own retry is disabled (`retryPolicy = .userInitiated`).

**Big finding: the legacy upload endpoints are dead code.** `NewFileEndpoint`, `NewRevisionEndpoint`, `NewBlocksEndpoint`,
`UploadBlockFromDataEndpoint`, `UploadBlockFromFileEndpoint`, `AvailableHashesEndpoint`, `GetThumbnailsByIDEndpoint` and
`CreateDeviceEndpoint` have no non-test call site in either repo (grep of type names and of `postFile(`, `postRevision(`, `postBlocks(`,
`postAvailableHashes(`, `getThumbnails(with` across all of `ios-drive` and `mac-drive`). File upload in both apps goes through the Drive SDK
(`PDSDKCore/PDSDKCore/FileOperationPerformer.swift`, e.g. `uploadFile` l.73, `uploadNewRevision` l.289), which uses *different, v2,
volume-based* routes. They are still documented below as declared; the protocol that is really on the wire is in section "Appendix A".

## Summary table

| Method | Path | Swift type | Feature | iOS | macOS | Used |
|---|---|---|---|---|---|---|
| POST | `/drive/shares/{shareID}/files` | `NewFileEndpoint` | (legacy) create file draft | yes | yes | unused (both repos; only wrapper `Client.postFile`) |
| POST | `/drive/shares/{shareID}/files/{fileID}/revisions` | `NewRevisionEndpoint` | (legacy) create revision draft | yes | yes | unused (both; only wrapper `Client.postRevision`) |
| POST | `/drive/blocks` | `NewBlocksEndpoint` (+`NewPhotoBlocksParameters`, `ContentUploadLink`) | (legacy) request block upload URLs | yes | yes | unused (both; only wrapper `Client.postBlocks`) |
| POST | `{upload URL returned by the server}` | `UploadBlockFromDataEndpoint`, `UploadBlockFromFileEndpoint` | (legacy) upload one encrypted block | yes | yes | unused (both; no wrapper, no caller) |
| POST | `/drive/shares/{shareID}/links/{folderID}/checkAvailableHashes` | `AvailableHashesEndpoint` | (legacy) name-collision check | yes | yes | unused (both; wrappers `Client.postAvailableHashes` x2) |
| POST | `/drive/shares/{shareID}/folders` | `NewFolderEndpoint` | create folder | yes | yes | yes: `FolderCreator.createFolder` via `CloudSlot.createFolder` |
| POST | `/drive/volumes` | `NewVolumeEndpoint` | first-run: create main volume + main share + root folder | yes | yes | yes: `VolumeCreator.createVolume` (iOS), `CloudSlot.createVolume` (both) |
| POST | `/drive/volumes/{volumeID}/shares` | `NewShareEndpoint` | create standard share for a node (sharing) | yes | yes | yes: `ShareCreator.createShare` |
| POST | `/drive/shares/{shareID}/urls` | `NewShareURLEndpoint` | create public link | yes | yes | yes: `RemoteCachingPublicLinkCreator.createPublicLink` |
| POST | `/drive/devices` | `CreateDeviceEndpoint` | register a device (computers) | yes | yes | unused (both; no wrapper, no caller) |
| POST | `/drive/shares/{shareID}/folders/{parentLinkID}/trash_multiple` | `TrashLinkEndpoint` | move to trash (share-based) | yes | yes | yes: `NodeTrasher.trash`, `CloudSlot.trash` |
| POST | `/drive/v2/volumes/{volumeID}/trash_multiple` | `TrashVolumeLinkEndpoint` | move to trash (volume-based) | yes | yes | yes: `VolumeNodeTrasher.trash` |
| POST | `/drive/shares/{shareID}/trash/delete_multiple` | `DeleteLinkEndpoint` | delete trashed items permanently (share-based) | yes | yes | yes: `TrashedNodeDeleter.delete`, `CloudSlot.deletePermanently` |
| POST | `/drive/shares/{shareID}/folders/{folderID}/delete_multiple` | `DeleteLinkInFolderEndpoint` | delete children (drafts) permanently | yes | yes | yes: `CloudSlot.swift:654,658` |
| POST | `/drive/v2/volumes/{volumeID}/trash/delete_multiple` | `DeleteMultipleEndpoint` | delete trashed items permanently (volume-based) | yes | yes | yes: `TrashedNodeDeleter.deletePerVolume` |
| POST | `/drive/shares/{shareID}/links/fetch_metadata` | `LinksMetadataEndpoint` | batch link metadata (share-based) | yes | yes | yes: `CloudSlot`, `TrashScanner`, `PublicLinkScanner`, photos, shared-by-me |
| POST | `/drive/volumes/{volumeID}/links/fetch_metadata` | `LinksMetadataByVolumeEndpoint` | batch link metadata (volume-based) | yes | yes | yes: `MetadataScan`, shared-with-me, computers, photos |
| POST | `/drive/volumes/{volumeID}/thumbnails` | `GetThumbnailsByIDEndpoint` | thumbnail download URLs by ID | yes | yes | unused (both; wrapper `Client.getThumbnails(with:)` has no caller) |
| POST | `/drive/volumes/{volumeID}/links/{linkID}/copy` | `CopyLinkToVolumeEndpoint` | copy photo into album / photo root | yes | yes | yes (iOS only): `CopyPhotosInteractor`; no caller in mac-drive |
| POST | `/drive/v2/shares/{shareID}/invitations` | `InviteProtonUserEndpoint` | invite Proton user to a share | yes | yes | yes (iOS only): `InternalUserInviteInteractor`; no caller in mac-drive |
| POST | `/drive/v2/shares/{shareID}/external-invitations` | `InviteExternalUserEndpoint` | invite non-Proton email to a share | yes | yes | yes (iOS only): `ExternalUserInviteInteractor`; no caller in mac-drive |
| POST | `/drive/v2/shares/{shareID}/invitations/{invitationID}/sendemail` | `ResendInvitationEmailEndpoint` | resend invitation email | yes | yes | yes (iOS only): `InviteeActionInteractor.swift:69` |
| POST | `/drive/v2/shares/{shareID}/external-invitations/{invitationID}/sendemail` | `ResendExternalInvitationEmailEndpoint` | resend external invitation email | yes | yes | yes (iOS only): `InviteeActionInteractor.swift:71` |
| POST | `/drive/shares/{shareID}/documents` | `NewProtonFileEndpoint` | create Proton Doc / Sheet | yes | yes | yes (iOS app only): `NewProtonFileInteractor` built in `NewProtonFileFactory.swift:53` |
| POST | `/data/v1/stats/multiple` | `TelemetryEndpoint` | photos-backup telemetry events | yes | yes | yes: `ConcreteTelemetrySendEventsInteractor` (event producers found only in iOS app) |
| POST | `/core/v4/reports/bug` | `ReportsBugsEndpoint` | Settings > Report a problem | yes | yes | yes (iOS only): `BugReportService.reportBug`; no caller in mac-drive |

Not documented here (photos agent): `POST /drive/volumes/{volumeID}/photos/share` (`CreatePhotosShareEndpoint`),
`POST /drive/volumes/{volumeID}/photos/duplicates` (`FindDuplicatesEndpoint`),
`POST /drive/photos/volumes/{volumeID}/tags-migration` (`SetTagsMigrationStateEndpoint`). `NewPhotoBlocksParameters` is the *only*
parameter type `NewBlocksEndpoint` accepts (there is no separate non-photo struct), so it is documented under `POST /drive/blocks`.

---

### `POST /drive/shares/{shareID}/files`
- **Source:** ios-drive/PDClient/PDClient/POST/NewFileEndpoint.swift:69 (params l.30, response l.20, 70). Same in mac-drive.
- **Feature:** Legacy "create file draft". Wrapper `Client.postFile` (Client+Legacy.swift:122). **No call site** in either repo. Real uploads: Appendix A.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style a, `NewFileParameters`, all required strings):
  - `Name`: armored PGP message, file name
  - `Hash`: name hash (hex HMAC-SHA256)
  - `ParentLinkID`
  - `NodeKey`: armored locked private key
  - `NodePassphrase`: armored PGP message
  - `NodePassphraseSignature`: armored detached signature
  - `SignatureAddress`: signer email
  - `ContentKeyPacket`: base64 key packet
  - `ContentKeyPacketSignature`: armored signature
  - `MIMEType`
  - `ClientUID`
- **Response:** `Code` Int required; `File` required: `ID` String required, `RevisionID` String required.
- **Error codes handled:** none in PDClient.
- **Notes:** No caller builds these parameters in the Swift sources, so the client-side crypto for this legacy route is "not determined from
  source" beyond the field names. The same fields are produced by the SDK for `POST /drive/v2/volumes/{volumeID}/files` (Appendix A.1).

### `POST /drive/shares/{shareID}/files/{fileID}/revisions`
- **Source:** ios-drive/PDClient/PDClient/POST/NewRevisionEndpoint.swift:28. Same in mac-drive.
- **Feature:** Legacy "create new revision draft for an existing file". Wrapper `Client.postRevision` (Client+Legacy.swift:132). **No call site.**
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none (no `httpBody` set).
- **Response:** `Code` Int required; `Revision` required: `ID` String required.
- **Error codes handled:** none.
- **Notes:** Real path used today: SDK `POST /drive/v2/volumes/{volumeID}/files/{linkID}/revisions` with a body (Appendix A.2).

### `POST /drive/blocks`
- **Source:** ios-drive/PDClient/PDClient/POST/NewBlockEndpoint/NewBlocksEndpoint.swift:20; params `NewBlockEndpoint/NewPhotoBlocksParameters.swift:20`;
  link type `NewBlockEndpoint/ContentUploadLink.swift:20`. Same in mac-drive.
- **Feature:** Legacy "request upload URLs for content blocks and thumbnails of a draft revision". Wrapper `Client.postBlocks`
  (Client+Legacy.swift:161). **No call site.** The SDK calls the same path with a slightly different body (Appendix A.4).
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style a, `NewPhotoBlocksParameters`, everything required):
  - `AddressID` String
  - `ShareID` String (legacy: share-based; the SDK sends `VolumeID` instead)
  - `LinkID` String
  - `RevisionID` String
  - `BlockList` array of:
    - `Size` Int (encrypted block size, bytes)
    - `Index` Int
    - `EncSignature` String (armored PGP message: block signature encrypted to the node key)
    - `Hash` String (hash of the encrypted block)
    - `Verifier` object: `Token` String (verification token)
  - `ThumbnailList` array of:
    - `Size` Int
    - `Type` Int (thumbnail type; SDK enum: 1 = Thumbnail, 2 = Preview)
    - `Hash` String
- **Response:** `Code` Int required; `UploadLinks` required array of `ContentUploadLink` { `Token` String required, `URL` String required };
  `ThumbnailLinks` optional array of the same shape (nil treated as `[]` by the wrapper).
- **Error codes handled:** none.
- **Notes:** The legacy response type needs `URL` + `Token` per link. The SDK reads `BareURL` + `Token` (and `ThumbnailType` on thumbnail
  links) from the same endpoint, and both lists are `required` there. A compatible server should return `BareURL`, `URL` and `Token`.
  `NewPhotoBlocksParameters.Block.init` takes `verificationToken:` and wraps it as `Verifier.Token`.

### `POST {upload URL returned by the server}` (block upload)
- **Source:** ios-drive/PDClient/PDClient/POST/UploadBlockFromDataEndpoint.swift:20 and POST/UploadBlockFromFileEndpoint.swift:20. Same in mac-drive.
- **Feature:** Legacy single-block upload. Both types are `public` but **never instantiated** outside tests in either repo, so how the
  request was handed to URLSession is "not determined from source". The live equivalent is in Appendix A.5.
- **Auth:** bearer session headers are added (`Authorization`, `x-pm-uid`). In these two legacy types the per-block `Token` from
  `/drive/blocks` is **not** put in any header; the URL passed in is used as-is (so it had to be the tokenised `URL`, not `BareURL`).
- **Headers:** defaults, overridden/extended with `Content-Type: multipart/form-data; boundary=<UUID string>`,
  `Content-Length: <multipart byte count>`, `Accept-Encoding: gzip, deflate, br`, `Accept: */*` (overrides the default Accept).
- **Query:** none added.
- **Request body:** multipart/form-data with exactly ONE part, byte-exact layout (note the leading CRLF before the first boundary):
  ```
  \r\n--<boundary>\r\n
  Content-Disposition: form-data; name="Block"; filename="blob"\r\n
  Content-Type: application/octet-stream\r\n\r\n
  <raw encrypted block bytes>
  \r\n--<boundary>--\r\n
  ```
  `FromData` builds the body in memory and returns it through the `inout data` argument (the `URLRequest` itself carries no body);
  `FromFile` writes prefix + block + suffix to `<blockfile>.upload` next to the source file (`onDiskUrl`) for a file-based upload task.
- **Response:** `Code` Int required.
- **Error codes handled:** none in these types.
- **Notes:** Form field name `Block`, filename `blob`, part content type `application/octet-stream`: identical to what the SDK sends.

### `POST /drive/shares/{shareID}/links/{folderID}/checkAvailableHashes`
- **Source:** ios-drive/PDClient/PDClient/POST/AvailableHashesEndpoint.swift:42. Same in mac-drive.
- **Feature:** Legacy name-availability check before upload. Wrappers `Client.postAvailableHashes` (Client+Legacy.swift:183, returns
  `[String]`; Client+Async.swift:22, returns whole response). **No call site.** SDK uses `POST /drive/v2/volumes/{volumeID}/links/{folderID}/checkAvailableHashes`
  (`sdk/.../Api/Links/LinksApiClient.cs:72`, other section).
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style a): `Hashes` [String] required (candidate name hashes).
- **Response:** `Code` Int required; `AvailableHashes` [String] required; `Photos` optional object: `DeletedHashes` required array of { `Hash` String required }.
- **Error codes handled:** none.
- **Notes:** none.

### `POST /drive/shares/{shareID}/folders`
- **Source:** ios-drive/PDClient/PDClient/POST/NewFolderEndpoint.swift:59 (params l.28). Same in mac-drive.
- **Feature:** Create folder. `Client.createFolder` (Client+Async.swift:117) is injected into `FolderCreator` at
  ios-drive/PDCore/PDCore/CloudSlot/CloudSlot.swift:664; request built in PDCore/PDCore/CloudSlot/FolderCreator/FolderCreator.swift:46-91.
  Triggers: Files-app / Finder File Provider create-folder (`PDFileProvider/.../ItemActionsOutlet.swift:195`, conflict resolution l.51/68)
  and the iOS in-app "New folder" action. (`Client.postFolder`, Client+Legacy.swift:152, has no caller.)
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style a, `NewFolderParameters`, all required strings):
  - `Name`: armored PGP message. Clear name (validated by `NameValidations.iosName`) encrypted to the PARENT folder's node key and signed
    with the address key (`CryptoGo.HelperEncryptSignMessageArmored(parentNodeKey, addressPrivateKey, addressPassphrase, name)`,
    protoncore_ios/libraries/KeyManager/Sources/Encryptor.swift:89-100).
  - `Hash`: lowercase hex HMAC-SHA256 of the UTF-8 clear name, keyed with the parent's decrypted hash key
    (`Encryptor.hmac`, PDCore/PDCore/Decryption/Encryptor.swift:40-65).
  - `ParentLinkID`: parent folder link ID.
  - `NodeKey`: new armored x25519 private key, user ID `"Drive key" <noreply@protonmail.com>`, locked with a passphrase that is the
    base64 string of 32 random bytes (`Encryptor.generateNodeKeys`, Encryptor.swift:238-270).
  - `NodeHashKey`: armored PGP message; base64 of 32 random bytes, encrypted to the NEW node key and signed with the NEW node key
    (`generateNodeHashKey`, Encryptor.swift:317-333).
  - `NodePassphrase`: armored PGP message; the passphrase string encrypted to the parent node key, unsigned
    (`HelperEncryptMessageArmored(parentKey, passphrase)`, Encryptor.swift:279).
  - `NodePassphraseSignature`: armored detached signature of the passphrase string by the address key (Encryptor.swift:283-292).
  - `SignatureAddress`: email of the signing address. Signer = the member's address on the context share
    (`getContextShareAddressBasedSignersKit`; macOS falls back to the main address).
- **Response:** `Code` Int required; `Folder` required: `ID` String required (new link ID).
- **Error codes handled:** none specific at this call site (error is thrown to the caller).
- **Notes:** One email covers both the name signature and the passphrase signature (source comment: "BE does not yet accept two
  signatures"). Client then stores the folder locally as `state = active` without re-fetching.

### `POST /drive/volumes`
- **Source:** ios-drive/PDClient/PDClient/POST/NewVolumeEndpoint.swift:77 (params l.40). Same in mac-drive.
- **Feature:** First launch for an account with no volume: creates the main volume, main share and root folder in one call.
  iOS: `VolumeCreator.createVolume` (PDCore/PDCore/CloudSlot/FolderCreator/VolumeCreator.swift:38-63), called from
  `ProtonDrive-iOS/.../Bootstrapping/Shares/CreatingMainShareStarter.swift:36`. Both repos: `CloudSlot.createVolume(signersKit:moc:)`
  (CloudSlot.swift:700-760, callback wrapper Client+Legacy.swift:173).
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style a, `NewVolumeParameters`, all required strings):
  - `AddressID`: the main (primary) address ID (`sessionVault.make(forSigner: .main)`).
  - `AddressKeyID`: ID of that address's key.
  - `ShareKey`: new armored locked x25519 key (same generator as a node key).
  - `SharePassphrase`: armored PGP message; share passphrase encrypted to the ADDRESS key (the address private key is passed as
    `parentKey`; the helper encrypts to its public part).
  - `SharePassphraseSignature`: armored detached signature of the share passphrase by the address key.
  - `FolderName`: armored PGP message; the literal string `root` encrypted to the share key, signed with the address key.
  - `FolderKey`: new armored locked node key for the root folder.
  - `FolderPassphrase`: armored PGP message; root passphrase encrypted to the share key.
  - `FolderPassphraseSignature`: armored detached signature of the root passphrase by the address key.
  - `FolderHashKey`: armored PGP message; base64 of 32 random bytes encrypted to and signed with the root folder key.
- **Response:** `Code` Int required; `Volume` required: `ID` String required; `Share` required: `ID` String required, `LinkID` String required (root folder).
- **Error codes handled:** none specific.
- **Notes:** No `SignatureAddress`/`Hash` field is sent; locally the root gets empty `nodeHash`, `signatureEmail`, `nameSignatureEmail`.
  In `VolumeCreator` the client afterwards regenerates root keys locally (l.84-90) instead of storing the ones it sent; a server must return
  what was uploaded when the root link is next fetched.

### `POST /drive/volumes/{volumeID}/shares`
- **Source:** ios-drive/PDClient/PDClient/POST/NewShareEndpoint.swift:59 (params l.28). Same in mac-drive.
- **Feature:** Create a standard (collaborative / public-link) share rooted at a file or folder. `Client.createShare`
  (Client+Async.swift:129) injected into `ShareCreator` (PDCore/PDCore/CloudSlot/FolderCreator/ShareCreator.swift:49-121); used by
  `PublicLinkProvider.swift:108` (both repos), iOS sharing flows (`ShareMetadataController.swift:106-128`, `ShareLinkFlowCoordinator.swift:194`).
  (`Client.postShare`, Client+Legacy.swift:193, has no caller.)
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style a, `NewShareParameters`, all required strings):
  - `AddressID`: signer address ID. iOS: the current user's membership address on the context share; macOS: the main share creator's address.
  - `Name`: the literal clear string `New share` (not encrypted).
  - `RootLinkID`: link the share is rooted at.
  - `ShareKey`: new armored locked key.
  - `SharePassphrase`: armored PGP message. First encrypted to the address key, then re-wrapped with
    `Encryptor.encryptPGPMessageToAdditionalKey(..., newEncryptingKey: rootNodeKey)`: the session key is additionally encrypted to the
    ROOT LINK's node key and the two key packets are concatenated (new packet first) in front of the same data packet.
  - `SharePassphraseSignature`: armored detached signature of the share passphrase by the address key.
  - `PassphraseKeyPacket`: session key of the root link's `NodePassphrase` (decrypted with the link's parent key), re-encrypted to the new
    share key (`Node.keyPacket(_:newKey:)`, Decryption/Node+Decryption.swift:182-186). Encoding is whatever ProtonCore
    `Encryptor.encryptSessionKey(_:withKey:)` returns (base64 presumed; not determined from the files read).
  - `NameKeyPacket`: same operation for the root link's encrypted `Name`.
- **Response:** `Code` Int required; `Share` required: `ID` String required.
- **Error codes handled:** none specific.
- **Notes:** iOS refuses locally unless the user's role on the node `canAdministrate`.

### `POST /drive/shares/{shareID}/urls`
- **Source:** ios-drive/PDClient/PDClient/POST/NewShareURLEndpoint.swift:64 (params l.20); response model Model/ShareURLMeta.swift:20. Same in mac-drive.
- **Feature:** Create a public link for a share. `Client.createShareURL` (Client+Async.swift:229) from
  `RemoteCachingPublicLinkCreator.createPublicLink` (PDCore/PDCore/SharingManager/PublicLinkCreator.swift:43-108), preceded by the SRP
  modulus fetch (`client.getModulusSRP()`, other section). (`Client.postShareURL`, Client+Legacy.swift:213, has no direct caller found; mac-drive `CloudSlot.swift:234` declares a `createShareURL` wrapper whose callers were not traced.)
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style a, `NewShareURLParameters`):
  - `ExpirationTime` Int optional (omitted when nil; creator passes nil)
  - `ExpirationDuration` Int optional (omitted when nil; creator passes nil)
  - `MaxAccesses` Int required (`Constants.maxAccesses` = 0)
  - `CreatorEmail` String required (the share's creator)
  - `Permissions` Int required: bitmask `ShareURLMeta.Permissions`: write = 2 (`1<<1`), read = 4 (`1<<2`)
  - `UrlPasswordSalt` String required: base64 SRP salt (note the casing `Url`, not `URL`)
  - `SharePasswordSalt` String required: base64 bcrypt salt
  - `SRPVerifier` String required: base64 SRP verifier for the generated password
  - `SRPModulusID` String required: ID from the modulus endpoint
  - `Flags` Int required: `ShareURLMeta.Flags`: legacyRandomPassword = 0, legacyCustomPassword = 1, newRandomPassword = 2, newCustomPassword = 3 (creator sends 2)
  - `SharePassphraseKeyPacket` String required: base64 key packet = session key of the share passphrase, symmetrically encrypted with the
    bcrypt hash of the URL password (`Decryptor.encryptSessionKey(_:with:)`)
  - `Password` String required: armored PGP message; the 12-char random password (charset `A-Za-z0-9`) encrypted to the creator address public key
  - (the initialiser's `name:` argument is ignored; no `Name` key is sent)
- **Response:** `Code` Int required; `ShareURL` required object, every field non-optional unless marked:
  `Token` String, `ShareURLID` String, `ShareID` String, `ExpirationTime` Double optional, `LastAccessTime` Double optional,
  `MaxAccesses` Int, `NumAccesses` Int, `Name` String optional, `CreatorEmail` String, `Permissions` Int, `CreateTime` Double,
  `Flags` Int (must be 0..3 or decoding fails), `UrlPasswordSalt` String, `SharePasswordSalt` String, `SRPVerifier` String,
  `SRPModulusID` String, `Password` String, `PublicUrl` String, `SharePassphraseKeyPacket` String.
- **Error codes handled:** none specific.
- **Notes:** 17 required response fields; a missing one fails the whole call after the link was created server-side.

### `POST /drive/devices`
- **Source:** ios-drive/PDClient/PDClient/POST/CreateDeviceEndpoint.swift:22. Same in mac-drive.
- **Feature:** Register a synced device ("Computers"). **No call site and no `Client` wrapper** in either repo.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style b, explicit `CodingKeys`, all required):
  - `Device`: `VolumeID` String; `SyncState` Int (off = 0, on = 1); `Type` Int (windows = 1, macOS = 2, linux = 3, photos = 4)
  - `Share`: `AddressID`, `AddressKeyID`, `Key`, `Passphrase`, `PassphraseSignature` (Strings)
  - `Link`: `NodeKey`, `NodePassphrase`, `NodePassphraseSignature`, `NodeHashKey`, `Name` (Strings)
- **Response:** `Code` Int required; `Device` required: `DeviceID`, `ShareID`, `LinkID` (Strings, required).
- **Error codes handled:** none.
- **Notes:** `Parameters` has no public initialiser (`body` and nested types are internal), so it cannot be built outside PDClient: dead code.
  Crypto content of the fields: not determined from source (no builder).

### `POST /drive/shares/{shareID}/folders/{parentLinkID}/trash_multiple`
- **Source:** ios-drive/PDClient/PDClient/POST/TrashLinkEndpoint.swift:34 (response type l.79). Same in mac-drive.
- **Feature:** Move children of one folder to trash. `Client.trash(shareID:parentID:linkIDs:)` (Client+Legacy.swift:377) from
  `NodeTrasher` (PDCore/PDCore/CloudSlot/FolderCreator/NodeTrasher.swift:60) and `CloudSlot.trash` (CloudSlot.swift:1175) reached from
  `Tower+Trash` and File Provider delete (`ItemActionsOutlet.swift:268`). (`Client.trashNodes` variants have no caller.)
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style b): `LinkIDs` [String] required. IDs that parse as a UUID (local, never-uploaded drafts) are filtered out
  client-side; if none remain the endpoint throws `InvalidLinkIdError` and no request is made.
- **Response** (`MultipleLinkResponse`): `Code` Int required; `Responses` required array of
  { `LinkID` String required; `Response` required: `Code` Int required, `Error` String optional }.
- **Error codes handled:** per-item: an element is a failure iff `Response.Error` is non-null (`PartialFailure.init`, Client+Legacy.swift:431-435);
  `NodeTrasher` treats per-item `Code == 2501` (`APIErrorCodes.itemOrItsParentDeletedErrorCode`) as "already gone" and deletes the node locally.
- **Notes:** Success items must not carry an `Error` string. Items not reported as failed are trashed locally. Callers batch by
  (volume, share, parent) via `splitIntoChunks()`.

### `POST /drive/v2/volumes/{volumeID}/trash_multiple`
- **Source:** ios-drive/PDClient/PDClient/POST/TrashVolumeLinkEndpoint.swift:32. Same in mac-drive.
- **Feature:** Volume-based trash. `Client.trashVolumeNodes` (Client+Async.swift:539) from `VolumeNodeTrasher.trash`
  (PDCore/PDCore/CloudSlot/FolderCreator/VolumeNodeTrasher/VolumeNodeTrasher.swift:61), both repos.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style b): `LinkIDs` [String] required (UUID-shaped IDs filtered out as above; throws if none left).
- **Response:** `MultipleLinkResponse`, same as previous call.
- **Error codes handled:** per-item failure iff `Response.Error` non-null; first failure's error is thrown after the batch.
- **Notes:** Chunked per volume by the caller.

### `POST /drive/shares/{shareID}/trash/delete_multiple`
- **Source:** ios-drive/PDClient/PDClient/POST/DeleteLinkEndpoint.swift:20. Same in mac-drive.
- **Feature:** Permanently delete trashed links (share-based). `Client.deleteTrashed(shareID:linkIDs:)` (Client+Legacy.swift:395) from
  `TrashedNodeDeleter.delete` (PDCore/PDCore/CloudSlot/FolderCreator/TrashedNodeDeleter.swift:76); `Client.deletePermanently` (l.384) from CloudSlot.swift:1183.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style b): `LinkIDs` [String] required (no UUID filtering here).
- **Response:** `Code` Int required; `Responses` required array of `ResponseElement` (PUT/RestoreLinkEndpoint.swift:77):
  { `LinkID` String optional; `Response` optional: `Code` Int required, `Error` String optional, `ErrorDescription` String optional }.
- **Error codes handled:** per-item failure iff `LinkID`, `Response.Code` and `Response.Error` are all present (`PartialFailure.init(_ ResponseElement)`,
  Client+Legacy.swift:416-429); `ErrorDescription`, when non-empty, becomes the message.
- **Notes:** Non-failed IDs are marked "to be deleted" recursively in the local DB.

### `POST /drive/shares/{shareID}/folders/{folderID}/delete_multiple`
- **Source:** ios-drive/PDClient/PDClient/POST/DeleteLinkEndpoint.swift:83 (`DeleteLinkInFolderEndpoint`; response `MultiLinkResponse` l.68). Same in mac-drive.
- **Feature:** Permanently delete children of a folder without trashing (used for draft / failed-upload cleanup).
  `Client.deleteChildren` (Client+Async.swift:111) at PDCore/PDCore/CloudSlot/CloudSlot.swift:654; `Client.deleteLinkInFolderPermanently`
  (Client+Legacy.swift:339) at CloudSlot.swift:658.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style b): `LinkIDs` [String] required.
- **Response** (`MultiLinkResponse`): `Code` Int required; `Responses` required array of { `LinkID` String required; `Response` required: `Code` Int required, `Error` String optional }.
- **Error codes handled:** none; both callers discard the per-item results.
- **Notes:** none.

### `POST /drive/v2/volumes/{volumeID}/trash/delete_multiple`
- **Source:** ios-drive/PDClient/PDClient/POST/DeleteMultipleEndpoint.swift:45. Same in mac-drive.
- **Feature:** Permanently delete trashed links (volume-based). `Client.deleteTrashed(volumeId:linkIds:)` (Client+Async.swift:515) from
  `TrashedNodeDeleter.deletePerVolume` (TrashedNodeDeleter.swift:93); UI: Trash screen delete (`TrashViewModel.swift:173` on iOS).
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style b): `LinkIDs` [String] required.
- **Response** (`DeleteMultipleResponse`): `Code` Int required; `Responses` required array of `ResponseElement`
  { `LinkID` String optional; `Response` optional: `Code` Int required, `Error` String optional, `ErrorDescription` String optional }.
- **Error codes handled:** same per-item rule as the share-based delete.
- **Notes:** none.

### `POST /drive/shares/{shareID}/links/fetch_metadata`
- **Source:** ios-drive/PDClient/PDClient/POST/LinksMetadataEndpoint.swift:22; params Model/LinksMetadataParameters.swift:20; response Model/LinksResponse.swift:20. Same in mac-drive.
- **Feature:** Batch fetch of link metadata by ID within a share. `Client.getLinksMetadata(with:)` (Client+Async.swift:457) used by trash
  listing (CloudSlot.swift:368), ancestor resolution (CloudSlot.swift:520, chunks of `CloudSlot.maxBatchSize` = 150), `TrashScanner.swift:53`,
  `PublicLinkScanner.swift:70`, Proton-doc creation (`NewProtonFileInteractor.swift:57`), iOS photos metadata load and shared-by-me list.
  (`Client.getLinkMetadata(parameters:)`, Client+Async.swift:198, has no caller.)
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** `LinkIDs` [String] required (encoded from a `[String: [String]]` dictionary).
- **Response** (`LinksResponse`): `Code` Int required; `Links` required array of `Link`; `Parents` required array of `Link` (send `[]` if none).
  `Link` (Model/Link.swift:21), wire names:
  - `VolumeID` String: **required on iOS** (stored property under `#if os(iOS)`); on macOS it is a computed `""` and not decoded
  - `LinkID` String required; `ParentLinkID` String optional
  - `Type` Int required: folder = 1, file = 2, album = 3 (other values fail decoding)
  - `Name` String required; `NameSignatureEmail` String optional; `Hash` String required
  - `State` Int required: draft = 0, active = 1, deleted = 2, deleting = 3 (other values fail decoding)
  - `ExpirationTime` Double optional; `Size` Int required; `MIMEType` String required
  - `Attributes` required, `Permissions` required (mask typealiases, numeric)
  - `NodeKey`, `NodePassphrase`, `NodePassphraseSignature`, `SignatureEmail` Strings required
  - `CreateTime` Double required; `ModifyTime` Double required; `Trashed` Double optional
  - `SharingDetails` optional: `ShareID` String required; `ShareUrl` optional: `ShareUrlID` String required, `Token` String optional,
    `ExpireTime` Date optional, `CreateTime` Date required, `NumAccesses` Int required, `ShareID` String required
  - `NbUrls` Int required; `ActiveUrls` Int required; `UrlsExpired` Int required
  - `XAttr` String optional
  - `FileProperties` optional: `ContentKeyPacket` String required, `ContentKeyPacketSignature` String optional, `ActiveRevision` optional
    (`RevisionShort`, Model/Revision.swift:20: `ID` String required, `CreateTime` Double required, `Size` Int required, `ManifestSignature`
    String optional, `SignatureAddress` String optional, `State` Int required, `ThumbnailDownloadUrl` URL optional, `Thumbnail` Int required,
    `Thumbnails` array optional, `Photo` optional; nested `Thumbnail`/`Photo` shapes: see the revisions section)
  - `FolderProperties` optional: `NodeHashKey` String required
  - `DocumentProperties` optional: `Size` Int required
  - `PhotoProperties` optional: `Albums` required array of { `AlbumLinkID` String required }, `Tags` [Int] optional
  - `AlbumProperties` optional: `Locked` Bool required, `CoverLinkID` String optional, `LastActivityTime` Double required, `NodeHashKey` String required, `PhotoCount` Int required
  - `OwnedBy` optional: `Email` String optional, `Organization` String optional
- **Error codes handled:** none specific. IDs requested but absent from the response are treated as deleted on the backend (CloudSlot.swift:520-533).
- **Notes:** Client merges `Parents + Links` and sorts parents before children (`LinkHierarchySorter`). Max 150 IDs per request at the
  call sites that chunk.

### `POST /drive/volumes/{volumeID}/links/fetch_metadata`
- **Source:** ios-drive/PDClient/PDClient/POST/LinksMetadataByVolumeEndpoint.swift:22 (params l.40, response l.50). Same in mac-drive.
- **Feature:** Batch link metadata by volume. `Client.getMetadata(forLinks:inVolume:)` (Client+Async.swift:469) used by the full metadata
  scan (`PDCore/PDCore/RefreshingNodesService/MetadataScan.swift:191`, 150 IDs per request, chunks fetched concurrently with retry),
  iOS shared-with-me (`SharedWithMeLinksMetadataRetriever.swift:98`), iOS computers list (`ScannedDeviceDataSource.swift:42`),
  iOS photos (`RemoteMetadataFetchRepository.swift:48`), macOS photos (`NodeFetchAndCacheService.swift:37`).
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** `LinkIDs` [String] required.
- **Response** (`LinksResponseByVolume`): `Code` Int required; `Links` required array of `Link` (same shape as the previous call). No `Parents` key is read.
- **Error codes handled:** none specific; `MetadataScan` collects IDs of chunks that keep failing instead of aborting.
- **Notes:** Client sorts links parent-first.

### `POST /drive/volumes/{volumeID}/thumbnails`
- **Source:** ios-drive/PDClient/PDClient/POST/GetThumbnailsByIDEndpoint.swift:43; ios-drive/PDClient/PDClient/Thumbnails/Resource/Client+Thumbnails.swift:21;
  Thumbnails/Domain/ThumbnailsListRepository.swift:18. Same in mac-drive.
- **Feature:** Resolve thumbnail IDs to download URLs. `Client.getThumbnails(with:)` / `ThumbnailsListRepository` have **no caller** in
  either repo. The SDK calls the same route (`sdk/.../Api/Files/FilesApiClient.cs:111`, `GetThumbnailBlocksAsync`), so the route is live via SDK.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style a, private `Body`): `ThumbnailIDs` [String] required.
- **Response:** `Code` Int required; `Thumbnails` required array of `ThumbnailInfo` { `ThumbnailID` String required, `BareURL` String required, `Token` String required }.
- **Error codes handled:** none.
- **Notes:** `BareURL` + `Token` is the storage-download pair (token goes in the `pm-storage-token` header in the SDK, Appendix A.5).

### `POST /drive/volumes/{volumeID}/links/{linkID}/copy`
- **Source:** ios-drive/PDClient/PDClient/POST/CopyLinkToVolumeEndpoint.swift:22 (body l.65). Same in mac-drive.
- **Feature:** iOS Photos: add photos to an album in another volume / save shared-album photos to the photo root. `Client.copyLinkToVolume`
  (Client+Async.swift:578) from `PDPhotos/PDPhotos/UseCases/CopyPhotos/Interactor/CopyPhotosInteractor.swift:82` (one request per main
  photo, run concurrently). No caller in mac-drive.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style c, `.capitalizeFirstLetter`):
  - `Name` String required: photo name re-encrypted to the TARGET parent (album / root) node key and signed (`NameEncryptor`)
  - `NodePassphrase` String required: the photo's passphrase message with its key packet re-encrypted from the old parent key to the target
    parent node key (`reencryptKeyPacket`)
  - `Hash` String required: HMAC of the clear name with the target parent's decrypted hash key
  - `TargetVolumeID` String required
  - `TargetParentLinkID` String required
  - `NameSignatureEmail` String required: email of the main signer address
  - `NodePassphraseSignature` String optional ("required when moving an anonymous Link"); caller sends nil (omitted)
  - `SignatureEmail` String optional; caller sends nil (omitted)
  - `Photos` optional object (always sent by this caller):
    - `ContentHash` String required: HMAC of the photo's content digest with the target parent's hash key (or the stored content hash as-is)
    - `RelatedPhotos` required array of { `LinkID`, `Name`, `NodePassphrase`, `Hash`, `ContentHash` } (all Strings required), same transformations per related photo (live-photo / burst members)
- **Response:** `Code` Int required; `LinkID` String required (ID of the copy).
- **Error codes handled:** none specific; failures are collected and the first is surfaced; partial success is reported.
- **Notes:** Path `{volumeID}` / `{linkID}` are the SOURCE photo's; the target is in the body. Duplicates are filtered before the call
  (photos duplicate endpoint, other section).

### `POST /drive/v2/shares/{shareID}/invitations`
- **Source:** ios-drive/PDClient/PDClient/POST/InviteProtonUserEndpoint.swift:22 (body l.52, `ShareInviteEmailDetails` l.88); response model Model/ShareMember.swift:61. Same in mac-drive.
- **Feature:** iOS sharing: invite a Proton user to a share. `Client.inviteProtonUser` (Client+Async.swift:342) from
  `PDCore/PDCoreIOS/Sharing/SharingMember/InvitationView/Domain/InvitationInteractor/InternalUserInviteInteractor.swift:53`. No caller in mac-drive.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style c):
  - `EmailDetails` optional: `ItemName` String required, `Message` String required
  - `Invitation` required:
    - `InviteeEmail` String required
    - `InviterEmail` String required
    - `KeyPacket` String required: base64 key packet = the share passphrase session key encrypted to the invitee's public key
    - `KeyPacketSignature` String required: base64 of a binary detached signature over the key packet bytes, by the inviter's address
      key, with critical signing context `drive.share-member.inviter`
    - `Permissions` Int required: `AccessPermission` bitmask: write = 2, read = 4, admin = 16 (viewer 4, editor 6, admin 22)
    - `ExternalInvitationID` String optional (set when converting an external invitation)
- **Response:** `Code` Int required; `Invitation` required (`ShareMemberInvitation`): `InvitationID`, `InviterEmail`, `InviteeEmail` Strings
  required; `Permissions` Int required; `KeyPacket`, `KeyPacketSignature` Strings required; `CreateTime` Date required (JSON number).
- **Error codes handled:** API `Code` 2500 (`InvitationErrors.alreadyInvited`) is swallowed and treated as "nothing to do" (returns nil).
  Other codes mapped for UI by `InvitationErrors.init(code:)` (PDCoreIOS/Sharing/SharingMember/Domain/InvitationErrors.swift:41-99):
  2000 missingInviteeAddressOrKey, 2001 invalidAddress, 2008 invalidInviterAddress, 2011 and 2026 notAllowed, 2032 temporarilyDisabled,
  2501 noExists, 200201 invitedWithDifferentEmail, 200202 groupNotYetSupported, 200501 invalidKeyPacket, 200502 invalidKeyPacketSignature,
  200600 insufficientInvitationQuota, 200602 insufficientShareJoinedQuota.
- **Notes:** none.

### `POST /drive/v2/shares/{shareID}/external-invitations`
- **Source:** ios-drive/PDClient/PDClient/POST/InviteExternalUserEndpoint.swift:22 (body l.52); response model Model/ShareMember.swift:89. Same in mac-drive.
- **Feature:** iOS sharing: invite a non-Proton email. `Client.inviteExternalUser` (Client+Async.swift:355) from
  `.../InvitationInteractor/ExternalUserInviteInteractor.swift:39`. No caller in mac-drive.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style c):
  - `ExternalInvitation` required:
    - `InviterAddressID` String required
    - `InviteeEmail` String required
    - `Permissions` Int required (`AccessPermission` bitmask as above)
    - `ExternalInvitationSignature` String required: base64 of a detached signature over the text
      `"<inviteeEmail>|<base64(share passphrase session key)>"` by the inviter address key, signing context `drive.share-member.external-invitation`
  - `EmailDetails` optional: `ItemName`, `Message`
- **Response:** `Code` Int required; `ExternalInvitation` required: `CreateTime` Date required (JSON number), `ExternalInvitationID` String,
  `ExternalInvitationSignature` String, `InviteeEmail` String, `InviterEmail` String, `Permissions` Int, `State` Int (pending = 1,
  registered = 2; other values fail decoding), all required.
- **Error codes handled:** `Code` 2500 swallowed (already invited); others as in the previous call.
- **Notes:** none.

### `POST /drive/v2/shares/{shareID}/invitations/{invitationID}/sendemail`
- **Source:** ios-drive/PDClient/PDClient/POST/ResendInvitationEmailEndpoint.swift:22. Same in mac-drive.
- **Feature:** iOS share settings: "resend invitation". `Client.resendInvitationEmail` (Client+Async.swift:320) from
  `PDCore/PDCoreIOS/Sharing/SharingMember/ShareConfig/Domain/InviteeActionInteractor.swift:69`. No caller in mac-drive.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none.
- **Response:** `Code` Int required.
- **Error codes handled:** none specific at the call site.
- **Notes:** none.

### `POST /drive/v2/shares/{shareID}/external-invitations/{invitationID}/sendemail`
- **Source:** ios-drive/PDClient/PDClient/POST/ResendExternalInvitationEmailEndpoint.swift:22. Same in mac-drive.
- **Feature:** iOS share settings: resend to an external invitee. `Client.resendExternalInvitationEmail` (Client+Async.swift:331) from `InviteeActionInteractor.swift:71`. No caller in mac-drive.
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body:** none.
- **Response:** `Code` Int required.
- **Error codes handled:** none specific.
- **Notes:** none.

### `POST /drive/shares/{shareID}/documents`
- **Source:** ios-drive/PDClient/PDClient/POST/NewProtonFileEndpoint.swift:27; ios-drive/PDClient/PDClient/ProtonFile/Domain/NewProtonFileRepository.swift:18-77;
  ProtonFile/Resource/Client+NewProtonFileRepository.swift:21. Same in mac-drive.
- **Feature:** Create an empty Proton Doc or Proton Sheet. `Client.create(with:)` from
  `PDCore/PDCore/ProtonFile/NewProtonFile/Domain/NewProtonFileInteractor.swift:54`; payload built in
  `.../NewProtonFile/Resource/NewProtonFilePayloadFactory.swift`. Interactor is only instantiated in the iOS app
  (`ProtonDrive-iOS/ProtonDrive/Scenes/NewProtonFile/Injection/NewProtonFileFactory.swift:53`); PDCore code exists in mac-drive but has no
  instantiation there (and `APIErrorCodes` names 200701 `protonDocumentCannotBeCreatedFromMacOSApp`).
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style c, `NewProtonFilePayload`, all required):
  - `Name`: armored PGP message; name encrypted to the parent folder node key, signed with the address key
  - `Hash`: hex HMAC-SHA256 of the clear name with the parent hash key
  - `ParentLinkID`
  - `NodeKey`: new armored locked node key
  - `NodePassphrase`: armored PGP message, passphrase encrypted to the parent node key
  - `NodePassphraseSignature`: armored detached signature by the address key
  - `SignatureAddress`: signer email
  - `ContentKeyPacket`: base64 key packet; fresh AES-256 session key encrypted to the new node key (`generateContentKeys`, PDCore/PDCore/Decryption/Encryptor.swift:341-365)
  - `ContentKeyPacketSignature`: armored detached signature over the raw session key bytes, made with the NEW NODE key
  - `ManifestSignature`: armored detached signature over EMPTY data by the address key ("proton document doesn't have content")
  - `DocumentType` Int: document = 1, sheet = 2
- **Response:** `Code` Int required; `Document` required: `VolumeID`, `LinkID`, `RevisionID` (Strings, required).
- **Error codes handled:** none at this call site.
- **Notes:** Immediately followed by `POST /drive/shares/{shareID}/links/fetch_metadata` with the returned `LinkID`; the result is written to the local DB.
  The server must therefore return the new link (type file, with `DocumentProperties`) from fetch_metadata straight away.

### `POST /data/v1/stats/multiple`
- **Source:** ios-drive/PDClient/PDClient/POST/TelemetryEndpoint.swift:40; ios-drive/PDClient/PDClient/Telemetry/Resource/Client+Telemetry.swift:21;
  Telemetry/Domain/TelemetryRepository.swift:20. Same in mac-drive.
- **Feature:** Product telemetry. `Client.saveTelemetry` from `ConcreteTelemetrySendEventsInteractor.execute`
  (PDCore/PDCore/Telemetry/Common/Domain/TelemetrySendEventsInteractor.swift:37). `TelemetryData` producers were found only in the iOS app
  (`ProtonDrive-iOS/ProtonDrive/Photos/Telemetry/**`: backup stop / update / background start+update, setting toggles, upload done, upsell).
- **Auth:** bearer session
- **Headers:** defaults
- **Query:** none
- **Request body** (style a):
  - `EventInfo` required array of:
    - `MeasurementGroup` String (only value in source: `drive.any.photos`)
    - `Event` String: one of `backup.stopped`, `setting.enabled`, `setting.disabled`, `backup.update`, `backup.background.start`,
      `backup.background.update`, `upload.done`, `upsell_photos` (`TelemetrySerializer.swift`)
    - `Values` object String → Double
    - `Dimensions` object String → String
- **Response:** `Code` Int required.
- **Error codes handled:** none; fire-and-forget (`Task { _ = try? await request(endpoint) }`), errors are discarded.
- **Notes:** The endpoint replaces the URL path with `/data/v1/stats/multiple`, so there is **no `/drive` prefix**; the source comment says
  `[domain]/api/data/v1/stats/multiple`. A server can answer `{"Code":1000}` and ignore the payload.

### `POST /core/v4/reports/bug`
- **Source:** ios-drive/PDClient/PDClient/POST/ReportBugEndpoint.swift:47 (`ReportsBugsEndpoint`, a ProtonCore `Request`, not an `Endpoint`; model `BugReport` l.21). Same in mac-drive.
- **Feature:** iOS Settings > report a problem. `BugReportService.reportBug`
  (ios-drive/ProtonDrive-iOS/ProtonDrive/Scenes/Settings/BugReport/Services/BugReportService.swift:34-52) calls ProtonCore
  `apiService.performUpload(request:files:...)`. No caller in mac-drive.
- **Auth:** ProtonCore default for a `Request` (`isAuth` not overridden here; bearer session when signed in). Exact default: see the ProtonCore section.
- **Headers:** ProtonCore defaults only (the PDClient base headers are NOT applied: this type has no `header` override). Content type is multipart/form-data, set by Alamofire.
- **Query:** none
- **Request body:** `multipart/form-data` built by ProtonCore (`protoncore_ios/libraries/Networking/Sources/Session+Alamofire.swift:388-413`):
  one text part per parameter, part name = key, value UTF-8:
  `OS`, `OSVersion`, `Client`, `ClientVersion`, `ClientType` (the Int rendered as a string), `Title`, `Description`, `Username`, `Email`;
  then one file part per attachment, part name = the file's `lastPathComponent` (`files` dictionary key), content read from the file URL
  (filename / MIME of the part are chosen by Alamofire's `append(_:withName:)`; not determined from these repos).
- **Response:** JSON object; only `Code` / error message are looked at. `performUpload` reports failure when the body has both a `Code` and
  an error message (`APIService.swift:665-667`) or the task errored; nothing else is decoded.
- **Error codes handled:** none specific.
- **Notes:** `retryPolicy = .userInitiated`. Part order follows Swift dictionary iteration (unordered).

---

## Appendix A. The upload protocol that is actually on the wire (via the Drive SDK)

Not part of the PDClient `POST/` folder, but the task asked for the exact upload protocol and the PDClient upload endpoints are unused.
Derived from `sdk/client/cs/src/Proton.Drive.Sdk` (C#) and the Swift HTTP bridge
`ios-drive/PDSDKCore/PDSDKCore/HttpClient/MetadataUpdaterAwareHttpCallExecutor.swift`. Which SDK commit the 3.1.0 / 3.2.0 binaries embed is
not determined from source; another section may cover the SDK in full. Base route: `drive/` (`ProtonDriveDefaults.BaseRoute`), so paths
below are full wire paths. JSON here is produced by System.Text.Json with explicit `JsonPropertyName`s as listed.

Byte encodings: properties typed `ReadOnlyMemory<byte>` without a converter (ContentKeyPacket, block `Hash`, `Verifier.Token`,
`VerificationCode`) use the serializer's default byte encoding (base64; serializer options in `DriveApiSerializerContext` not inspected);
properties with `ForgivingBytesToHexJsonConverter` (`Hash` name hash, `NameHash`, photo `ContentHash`) are hex. `PgpArmored*` types are ASCII-armored strings.

1. **Create file draft** `POST /drive/v2/volumes/{volumeID}/files` (`FilesApiClient.cs:18-24`, body `FileCreationRequest` + `NodeCreationRequest`, built in `Nodes/Upload/NewFileDraftProvider.cs:46-73`, crypto in `Cryptography/Implementation/NodeCreation.cs`):
   - `Name` armored message: name encrypted with a fresh session key to the parent folder key, signed with the address key (`NameEncryption.EncryptAndHash`)
   - `Hash` hex: name hash digest keyed with the parent hash key
   - `ParentLinkID`
   - `NodePassphrase` armored message: random passphrase encrypted to the parent folder key (signature produced detached)
   - `NodePassphraseSignature` armored detached signature by the address key
   - `NodeKey` armored secret key: new key `"Drive key" <no-reply@proton.me>` (AEAD profile for files), locked with the passphrase
   - `MIMEType`
   - `ContentKeyPacket` bytes: fresh AEAD session key encrypted to the new node key
   - `ContentKeyPacketSignature` armored signature over the exported session key, made with the NODE key
   - `ClientUID` optional string (the SDK client's UID)
   - `IntendedUploadSize` optional integer (plaintext size)
   - `SignatureAddress` email of the membership address
   - Response: `Code`; `File` { `ID`, `RevisionID` } required.
   - Conflict handling: on `Code` 2500 the error body's `Details` is read as `RevisionConflict` { `ConflictLinkID`, `ConflictRevisionID`,
     `ConflictDraftRevisionID`, `ConflictDraftClientUID` }. If it names a draft (`ConflictLinkID` set, `ConflictRevisionID` null,
     `ConflictDraftRevisionID` set) owned by the same `ClientUID` (or override requested), the SDK deletes that draft link and retries (max 3);
     otherwise it raises "node with same name exists". The server must send that `Details` object for resumable uploads to work.
2. **Create revision draft** `POST /drive/v2/volumes/{volumeID}/files/{linkID}/revisions` (`FilesApiClient.cs:27-40`): body
   `CurrentRevisionID` (optional), `ClientUID` (optional), `IntendedUploadSize` (optional). Response `Code`; `Revision` { `ID` } required.
   On 2500 with `ConflictDraftRevisionID` and matching `ConflictDraftClientUID` the SDK deletes that draft revision and retries (max 3).
3. **Verification input** `GET /drive/v2/volumes/{volumeID}/links/{linkID}/revisions/{revisionID}/verification`
   (`Api/BlockVerification/BlockVerificationApiClient.cs:21`). Response: `VerificationCode` bytes required, `ContentKeyPacket` bytes required.
   Client decrypts the session key from that `ContentKeyPacket` with the node key, then for each block decrypts the start of its own
   ciphertext and compares up to 16 plaintext bytes (`MaxPlainDataVerificationLength`); the token is
   `VerificationCode XOR first len(VerificationCode) bytes of the encrypted block` (zero-padded if the block is shorter)
   (`Nodes/Upload/Verification/VerificationToken.cs`, `RevisionCryptography.VerifyBlock`).
4. **Request upload URL** `POST /drive/blocks` (`FilesApiClient.cs:43-47`; built in `Api/Files/RegularRevisionUploadBackend.cs:48-66,95-110`).
   One request per block or per thumbnail (never both; asserted). Body: `AddressID`, `VolumeID`, `LinkID`, `RevisionID`,
   `BlockList` [{ `Index` (1-based), `Size` (encrypted bytes), `EncSignature` (armored message: detached block signature by the address key,
   encrypted to the node key), `Hash` (SHA-256 of the encrypted block, bytes), `Verifier`: { `Token` (bytes) } }],
   `ThumbnailList` [{ `Size`, `Type` (1 = Thumbnail, 2 = Preview), `Hash` (SHA-256 of the encrypted thumbnail) }]; the unused list is sent as `[]`.
   Response: `Code`; `UploadLinks` required [{ `BareURL`, `Token` }]; `ThumbnailLinks` required [{ `BareURL`, `Token`, `ThumbnailType` }].
5. **Upload the block** `POST {BareURL}` (`Api/Storage/StorageApiClient.cs:14-36`): `multipart/form-data`, boundary
   `-----------------------------<32 hex chars>`, single part `name="Block"; filename="blob"`, `Content-Type: application/octet-stream`,
   body = raw encrypted block (binary PGP data packet, no armor, no compression). The per-block token is sent in request header
   **`pm-storage-token: <Token>`**. The Swift bridge (`MetadataUpdaterAwareHttpCallExecutor.swift:361-388`) adds `x-pm-appversion`,
   `x-pm-locale`, `User-Agent`, `x-pm-uid` and `Authorization: Bearer ...`, and sends it with `URLSession.uploadTask(withStreamedRequest:)`
   (`SDKURLSessionStreamingUploader.swift:50`) to the absolute URL. Response: JSON `Code`. HTTP 404 = "token expired": the SDK re-requests
   step 4 once and re-uploads; other retriable errors get one retry; 429 honours `Retry-After`.
   Block size: 4 MiB plaintext (`RevisionWriter.DefaultBlockSize = 1 << 22`). Thumbnails are uploaded the same way, before content blocks.
6. **Commit** `PUT /drive/v2/volumes/{volumeID}/files/{linkID}/revisions/{revisionID}` (`FilesApiClient.cs:50-63`, `RevisionUpdateRequest`):
   `ManifestSignature` (armored detached signature by the address key over the concatenation of SHA-256 digests: thumbnails first, then
   content blocks in index order), `SignatureAddress`, `ChecksumVerified` Bool, `XAttr` (armored message: extended-attributes JSON
   encrypted to the node key, signed with the address key, compressed), `Photo` optional. On `Code` 2511 the SDK GETs the revision and
   treats state Active/Obsolete as success. (PDClient's `PUT/UpdateRevisionEndpoint.swift` is the legacy share-based counterpart, other section.)
7. **Small-file path** (only when feature flag `DriveSmallFileUpload` is on, content seekable, and (size + thumbnails) x 1.1 < 128 KiB;
   `Nodes/Upload/RevisionUploadBackendFactory.cs`): single multipart request `POST /drive/v2/volumes/{volumeID}/files/small` or
   `POST /drive/v2/volumes/{volumeID}/files/{linkID}/revisions/small` (`FilesApiClient.cs:118-213`). Parts: `Metadata` (filename `Metadata`,
   `application/json`), optional `ContentBlock` (filename `ContentBlock`, octet-stream), `ThumbnailBlockType_<type>` per thumbnail.
   Metadata for a new file: `Name`, `NameHash` (hex), `ParentLinkID`, `NodePassphrase`, `NodePassphraseSignature`, `NodeKey`, `MIMEType`,
   `ContentKeyPacket`, `ContentKeyPacketSignature`, `ManifestSignature`, `ChecksumVerified`, `SignatureEmail`, `ContentBlockVerificationToken`,
   `XAttr`, `Photo` (null), `ContentBlockEncSignature`; for a revision: `CurrentRevisionID`, `ManifestSignature`, `ChecksumVerified`,
   `SignatureEmail`, `ContentBlockEncSignature`, `ContentBlockVerificationToken`, `XAttr`. Response: `Code`, `LinkID`, `RevisionID`.
   Here the verification code is the last 32 bytes of the `ContentKeyPacket` (no GET in step 3).

## Open questions

- Which SDK revision is embedded in iOS 3.1.0 / macOS 3.2.0 (Appendix A was read from the cloned `sdk` repo HEAD, not from the binary).
- Legacy upload routes (`/drive/shares/{shareID}/files`, `.../revisions`, `checkAvailableHashes`, legacy `/drive/blocks` body with `ShareID`):
  dead in the Swift apps at these tags. Whether a server needs them depends on other clients; the Swift sources give no builder for their crypto fields.
- How the legacy `UploadBlockFrom*Endpoint` requests were dispatched (URLSession upload task vs ProtonCore) cannot be determined: no caller remains.
- `URL.appendPathComponent("/folders")` with a leading slash: paths above assume Foundation collapses it to a single `/` (not executed here).
- Encoding returned by ProtonCore `Encryptor.encryptSessionKey(_:withKey:)` for `PassphraseKeyPacket` / `NameKeyPacket` in share creation (base64 presumed, not read).
- `Attributes` / `Permissions` mask types on `Link` (`AttriburesMask`, `PermissionMask`) were not opened; treated as numeric.
- Filename and MIME type of file parts in the bug-report multipart are decided inside Alamofire (not in the cloned repos).
- ProtonCore's own handling of `Code` values, default auth for `ReportsBugsEndpoint`, and whether a custom-domain environment prepends
  `/api` (`protoncore_ios/libraries/Environment/Sources/Environment.swift:155-157` sets `defaultPath: "/api"` for custom domains, `""` for production Drive) belong to the ProtonCore section.
- `Date` fields (`CreateTime` on invitations, `ShareUrl.CreateTime` / `ExpireTime`): decoded with the default Foundation strategy; the
  client-side interpretation of the number's epoch is not set anywhere in PDClient.

## Counts

- Distinct METHOD+path calls documented in this slice: **26** (block upload counted once for its two Swift types).
  - Used (at least one non-test call site): 19. Unused / dead code: 7 paths (`NewFileEndpoint`, `NewRevisionEndpoint`, `NewBlocksEndpoint`,
    block upload (2 Swift types), `AvailableHashesEndpoint`, `CreateDeviceEndpoint`, `GetThumbnailsByIDEndpoint`).
- Mentioned only, left to the photos agent: 3 (`CreatePhotosShareEndpoint`, `FindDuplicatesEndpoint`, `SetTagsMigrationStateEndpoint`).
- Appendix A adds 7 SDK steps for cross-reference (not counted).
