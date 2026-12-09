# Android client API inventory

Every backend call made by the open-source Proton Drive Android app, extracted from source. Machine-readable route list: [android-api.txt](android-api.txt).

## Sources and method

| Source | Revision | What it gives |
|---|---|---|
| [ProtonDriveApps/android-drive](https://github.com/ProtonDriveApps/android-drive) | `51fa6fe` (tag 3.4.0, 2026-11-27) | Drive Retrofit interfaces, SDK bridge, network config |
| [ProtonMail/protoncore_android](https://github.com/ProtonMail/protoncore_android) | `1b87f94` (36.3.1) | Account, auth, keys, events, payments, flags. The app pins 36.8.1, which is not published on GitHub yet, so 36.8.1 may have a few routes more or less |
| [ProtonDriveApps/sdk](https://github.com/ProtonDriveApps/sdk) | `f62d643` (2026-12-02) | Routes behind the SDK operations the app calls. The app ships the binary `drive-sdk 0.33.0-rust` |

How it was produced: a script parsed every Retrofit interface (`@GET/@POST/@PUT/@DELETE/@HTTP`) and resolved each request and response class down to its `@SerialName` JSON fields, recursively. Nothing in the tables of sections 3 and 6 was typed by hand except the Feature column. Sections 4 and 5 were traced by reading call sites. No traffic was captured from a running app, so runtime-only behaviour (redirects, server-driven URLs) is not verified.

Field notation: `Name?` is optional or nullable, `[]` is an array, `→Type` points to section 9 (shared types). `str`, `int`, `bool`, `num` are JSON scalars. Every JSON response also carries `Code` (1000 = success, 1001 = multi-status with per-item codes).

## 1. Coverage numbers

Counted as unique `METHOD path` routes, path parameters ignored. "In inventory" means the route is in `drive-api.txt` or `account-api.txt` (211 routes).

| Group | Unique routes | In inventory | Not in inventory |
|---|---:|---:|---:|
| Drive routes called directly (section 3) | 74 | 74 | 0 |
| Drive and account event polling (section 4) | 4 | 4 | 0 |
| Drive routes reached through the SDK (section 5) | 34 | 34 | 0 |
| Account, auth, keys, payments and other non-Drive routes (section 6) | 103 | 9 | 94 |
| **All Android routes (deduplicated)** | **202** | **108** | **94** |
| of which under `/drive/` | 97 | 97 | 0 |
| of which outside `/drive/` | 105 | 11 | 94 |

The Drive inventory has 196 routes; Android uses 97 of them (49%). The account inventory has 15 routes; Android uses 11 of them.

One naming difference matters for the server: Android signs in through `/auth/v4`, `/auth/v4/info`, `/auth/v4/2fa`, `/auth/v4/modulus` and `/auth/v4/scopes`, while `account-api.txt` lists the same operations under `/core/v4/auth...`. The server needs both spellings.

Not counted as routes: block and thumbnail transfer URLs returned by the server (section 5), the closed-source payments library (section 7), DNS-over-HTTPS lookups and web views (section 2).

## 2. Pointing the app at a custom server

### Hosts

| What | Value in production build | Where it is set |
|---|---|---|
| API base URL | `https://drive-api.proton.me` (`apiPrefix = "drive-api"`, `host = "proton.me"`) | `app/build.gradle.kts` `protonEnvironment { }`; read through `EnvironmentConfiguration.baseUrl` and `ConfigurationProvider.baseUrl` |
| All API paths | relative to the base URL with no extra prefix: `/drive/...`, `/core/v4/...`, `/auth/v4/...`, `/payments/...` | Retrofit interfaces |
| SDK base URL | same base URL plus `/`; the SDK appends `drive/` itself | `AppProtonDriveClientProvider`, `AppProtonPhotosClientProvider` |
| Human verification web view | `https://verify.<host>` | core `hv3Host` |
| Proton Docs web view | `https://docs.<host>`, with session fork via `https://account.<host>` | `GetProtonDocumentUriStringImpl`, `ProtonDocumentPreview` |
| Public link URLs shown to users | `https://drive.<host>/urls/<token>#<password>` | `DriveUrlBuilderImpl` |
| Android App Links | `proton.me` asset links | `setAssetLinksResValue("proton.me")` |
| DNS over HTTPS fallback | `dns11.quad9.net`, `dns.google` | core `Constants.DOH_PROVIDERS_URLS`. Disabled in Drive: `DriveApiClient.shouldUseDoh()` returns false |
| Crash reporting | Sentry DSN from build env `DRIVE_SENTRY_DSN`, `ACCOUNT_SENTRY_DSN` | empty in a source build |
| Metric schema IDs | `https://proton.me/drive_*.schema.json` | names only, never fetched |

The simplest way to retarget: build the `dev` flavor with `HOST=<your domain>` in `private.properties`. The app then calls `https://drive-api.<your domain>`. A host starting with `10.0.2.2` switches to plain `http://<host>` (emulator loopback). Debug builds also have a settings screen that changes host and base URL at runtime (`DebugSettings`). So the server must answer on a `drive-api.` subdomain, or the build must set `baseUrl` explicitly.

### Certificate pinning

- Pins are applied only when the flavor is `prod` (`NetworkModule.provideCertificatePins`). `dev`, `alpha` and `beta` flavors return an empty pin list, which disables pinning.
- Production pins are SPKI SHA-256 hashes for the Proton API hosts (`drtmcR2k…`, `YRGlaY0j…`, `AfMENBVv…`, `CT56BhOT…`, `35Dx28/u…`, `qYIukVc6…`) plus four leaf pins for alternative routing (`EU6TS9MO…`, `iKPIHPnD…`, `MSlVrBCd…`, `C2UxW0T1…`), all in core `network/data/di/Constants.kt`.
- For a custom server either use a non-prod flavor, or replace `Constants.DEFAULT_SPKI_PINS` with the SPKI hash of your own certificate chain. A normal publicly trusted certificate is enough once pinning is off. For plain HTTP the Android network security config must allow cleartext.

### Headers on every request

Added by core `ProtonApiBackend`:

| Header | Value | Server must |
|---|---|---|
| `x-pm-appversion` | `android-drive@3.4.0` (`-dev+<git>`, `-alpha.NN`, `-beta` suffixes per flavor) | accept it. Answering code 5003 or 5005 forces an update screen |
| `x-pm-uid` | session UID | identify the session |
| `Authorization` | `Bearer <access token>` | validate; HTTP 401 triggers `POST /auth/v4/refresh` |
| `x-pm-locale` | device language | ignore or localise errors |
| `User-Agent` | `ProtonDrive/<version> (Android <release>; <brand> <model>)` | ignore |
| `Accept` | `application/vnd.protonmail.v1+json` unless the call sets another | answer JSON |
| `x-pm-human-verification-token`, `x-pm-human-verification-token-type` | after a code 9001 challenge | only if the server issues 9001 |
| `x-pm-dv` | device verification answer after code 9002 | only if the server issues 9002 |
| `x-pm-payment-info-token` | payments flows | optional |
| `X-atlas-secret` | only when a proxy token is built in (Proton test envs) | ignore |

Added by the SDK on its own calls: `x-pm-drive-sdk-version: <stack>@<version>` on every request, and `pm-storage-token: <token>` on block upload and download.

### Error and retry contract the app depends on

- Error body: `{"Code": int, "Error": "text", "Details": {...}}` with a 4xx or 5xx status. Codes the client reacts to: 1000 ok, 1001 multi, 2000/2001/2011/2501 validation and not-found, 2028 banned, 2032 feature disabled, 5003/5005 force update, 8002 wrong password, 9001 human verification, 9002 device verification, 9101/9102 re-authentication for locked and password scopes, 10002/10003 account deleted or disabled.
- HTTP 401 refreshes the session; a failed refresh logs the user out. HTTP 403 with missing scope opens the password prompt.
- HTTP 429 and 503 are retried honouring `Retry-After`; other calls retry up to 10 times (`maxApiAutoRetries`). SDK calls are not retried by the app; the SDK retries 429 and 5xx itself.
- Timeouts: write 90 s, no overall call timeout.

## 3. Drive routes called directly

Defined in the app's own Retrofit interfaces. "Legacy path" rows are still compiled in and used whenever the matching Unleash flag is off, so a compatible server needs both the legacy route and the SDK route.

### UserInvitationApi

`drive/share-user/data/src/main/kotlin/me/proton/core/drive/share/user/data/api/UserInvitationApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /drive/v2/shares/invitations` | Shared with me: list pending invitations | AnchorID? | – | `Invitations: {VolumeID: str, ShareID: str, InvitationID: str, ShareTargetType?: int}[], AnchorID?: str, More?: bool` | yes | `UserInvitationApi.getInvitations` |
| `GET /drive/v2/shares/invitations/{invitationId}` | Shared with me: load one invitation | – | – | `Code: int, Invitation: {InvitationID: str, InviterEmail: str, InviteeEmail: str, Permissions: int, KeyPacket: str, KeyPacketSignature: str, CreateTime: int}, Share: {ShareID: str, VolumeID: str, Passphrase: str, ShareKey: str, CreatorEmail: str}, Link: {Type: int, LinkID: str, Name: str, MIMEType?: str}` | yes | `UserInvitationApi.getInvitation` |
| `POST /drive/v2/shares/invitations/{invitationId}/accept` | Accept a share invitation (sends session key signature) | – | `SessionKeySignature: str` | none read | yes | `UserInvitationApi.acceptInvitation` |
| `POST /drive/v2/shares/invitations/{invitationId}/reject` | Decline a share invitation | – | – | none read | yes | `UserInvitationApi.rejectInvitation` |

### SharedApi

`drive/share-user/data/src/main/kotlin/me/proton/core/drive/share/user/data/api/SharedApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /drive/v2/sharedwithme` | Shared with me tab listing | AnchorID? | – | `Code: int, Links: {VolumeID: str, ShareID: str, LinkID: str, ShareTargetType?: int}[], AnchorID?: str, More: bool` | yes | `SharedApi.getSharedWithMeListings` |
| `GET /drive/v2/volumes/{volumeID}/shares` | Shared by me tab listing | AnchorID? | – | `Code: int, Links: {ContextShareID: str, ShareID: str, LinkID: str}[], AnchorID?: str, More: bool` | yes | `SharedApi.getSharedByMeListings` |

### ShareInvitationApi

`drive/share-user/data/src/main/kotlin/me/proton/core/drive/share/user/data/api/ShareInvitationApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /drive/v2/shares/{shareId}/invitations` | Manage access: list invited Proton users | – | – | `Invitations: {InvitationID: str, InviterEmail: str, InviteeEmail: str, Permissions: int, KeyPacket: str, KeyPacketSignature: str, CreateTime: int}[]` | yes | `ShareInvitationApi.getInvitations` |
| `POST /drive/v2/shares/{shareId}/invitations` | Invite a Proton user to a share | – | `Invitation: {InviterEmail: str, InviteeEmail: str, Permissions: int, KeyPacket: str, KeyPacketSignature: str, ExternalInvitationID?: str}, EmailDetails?: {Message?: str, ItemName?: str}` | `Invitation: {InvitationID: str, InviterEmail: str, InviteeEmail: str, Permissions: int, KeyPacket: str, KeyPacketSignature: str, CreateTime: int}` | yes | `ShareInvitationApi.postInvitation` |
| `PUT /drive/v2/shares/{shareId}/invitations/{invitationId}` | Change permissions of a pending invitation | – | `Permissions: int` | none read | yes | `ShareInvitationApi.updateInvitation` |
| `DELETE /drive/v2/shares/{shareId}/invitations/{invitationId}` | Cancel a pending invitation | – | – | none read | yes | `ShareInvitationApi.deleteInvitation` |
| `POST /drive/v2/shares/{shareId}/invitations/{invitationId}/sendemail` | Resend invitation email | – | – | none read | yes | `ShareInvitationApi.sendEmail` |

### ShareExternalInvitationApi

`drive/share-user/data/src/main/kotlin/me/proton/core/drive/share/user/data/api/ShareExternalInvitationApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /drive/v2/shares/{shareId}/external-invitations` | Manage access: list invited non-Proton emails | – | – | `ExternalInvitations: {ExternalInvitationID: str, InviterEmail: str, InviteeEmail: str, Permissions: int, ExternalInvitationSignature: str, State: int, CreateTime: int}[]` | yes | `ShareExternalInvitationApi.getExternalInvitations` |
| `POST /drive/v2/shares/{shareId}/external-invitations` | Invite a non-Proton email | – | `ExternalInvitation: {InviterAddressID: str, InviteeEmail: str, Permissions: int, ExternalInvitationSignature: str}, EmailDetails?: {Message?: str, ItemName?: str}` | `ExternalInvitation: {ExternalInvitationID: str, InviterEmail: str, InviteeEmail: str, Permissions: int, ExternalInvitationSignature: str, State: int, CreateTime: int}` | yes | `ShareExternalInvitationApi.postExternalInvitation` |
| `PUT /drive/v2/shares/{shareId}/external-invitations/{invitationId}` | Change permissions of an external invitation | – | `Permissions: int` | none read | yes | `ShareExternalInvitationApi.updateExternalInvitation` |
| `DELETE /drive/v2/shares/{shareId}/external-invitations/{invitationId}` | Cancel an external invitation | – | – | none read | yes | `ShareExternalInvitationApi.deleteExternalInvitation` |
| `POST /drive/v2/shares/{shareId}/external-invitations/{invitationId}/sendemail` | Resend external invitation email | – | – | none read | yes | `ShareExternalInvitationApi.sendExternalEmail` |

### ShareMemberApi

`drive/share-user/data/src/main/kotlin/me/proton/core/drive/share/user/data/api/ShareMemberApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /drive/v2/shares/{shareId}/members` | Manage access: list members | – | – | `Members: {MemberID: str, Email: str, InviterEmail: str, Permissions: int, KeyPacket: str, KeyPacketSignature: str, SessionKeySignature: str, CreateTime: int}[]` | yes | `ShareMemberApi.getMembers` |
| `PUT /drive/v2/shares/{shareId}/members/{shareMemberId}` | Change a member's permissions | – | `Permissions: int` | none read | yes | `ShareMemberApi.updateMember` |
| `DELETE /drive/v2/shares/{shareId}/members/{shareMemberId}` | Remove a member, or leave a share (legacy path) | – | – | none read | yes | `ShareMemberApi.deleteMember`; replaced by SDK when flag `DriveAndroidSDKLeaveSharedNode` is on |

### ShareApi

`drive/share/data/src/main/kotlin/me/proton/core/drive/share/data/api/ShareApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /drive/shares` | Bootstrap: list the user's shares (main, photos, devices) | ShareType | – | `Code: int, Shares: {ShareID: str, Type: int, State: int, LinkID: str, VolumeID: str, VolumeType: int, Creator: str, Flags: int, Locked: bool, Key?: str, Passphrase?: str, PassphraseSignature?: str, AddressID?: str, CreationTime?: int, EditorsCanShare?: bool}[]` | yes | `ShareApi.getShares` |
| `GET /drive/shares/{enc_shareID}` | Load a share with its key, passphrase and memberships | – | – | `Code: int, ShareID: str, Type: int, State: int, LinkID: str, VolumeID: str, VolumeType: int, Creator: str, EditorsCanShare?: bool, Flags: int, Locked: bool, Key: str, Passphrase: str, PassphraseSignature: str, AddressID?: str, CreationTime?: int, Memberships: {MemberID: str, ShareID: str, Inviter: str, CreationTime: int, Permissions: int, AddressID: str, KeyPacket: str, KeyPacketSignature?: str, SessionKeySignature?: str}[]` | yes | `ShareApi.getShareBootstrap` |
| `POST /drive/volumes/{enc_volumeID}/shares` | Create a share for a file or folder before sharing it | – | `Type: int, AddressID: str, Name: str, RootLinkID: str, ShareKey: str, SharePassphrase: str, SharePassphraseSignature: str, PassphraseKeyPacket: str, NameKeyPacket: str` | `Code: int, Share: {ID: str}` | yes | `ShareApi.createShare` |
| `DELETE /drive/shares/{enc_shareID}` | Stop sharing (delete share) | Force | – | none read | yes | `ShareApi.deleteShare` |
| `PUT /drive/shares/{shareID}/editors-can-share` | Toggle whether editors may re-share | – | `Value: bool` | none read | yes | `ShareApi.setEditorsCanShare` |
| `GET /drive/migrations/shareaccesswithnode/unmigrated` | Key migration: find shares still encrypted to the address key only | – | – | `Code: int, ShareIDs: str[]` | yes | `ShareApi.getUnmigratedShares` |
| `POST /drive/migrations/shareaccesswithnode` | Key migration: upload passphrase node key packets | – | `PassphraseNodeKeyPackets: {ShareID: str, PassphraseNodeKeyPacket: str}[], UnreadableShareIDs: str[]` | `Code: int, ShareIDs: str[], Errors: {Code: int, ShareID: str, Error: str}[]` | yes | `ShareApi.updateUnmigratedShares` |

### DocumentApi

`drive/document/base/data/src/main/kotlin/me/proton/core/drive/document/base/data/api/DocumentApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `POST /drive/shares/{shareID}/documents` | Create a new Proton Docs document or sheet | – | `Name: str, Hash: str, ParentLinkID: str, NodeKey: str, NodePassphrase: str, NodePassphraseSignature: str, SignatureAddress: str, ContentKeyPacket: str, ContentKeyPacketSignature?: str, ManifestSignature: str, DocumentType: int` | `Code: int, Document: {VolumeID: str, LinkID: str, RevisionID: str}` | yes | `DocumentApi.createDocument` |

### PhotoApi

`drive/photo/data/src/main/kotlin/me/proton/core/drive/photo/data/api/PhotoApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `POST /drive/volumes/{enc_volumeID}/photos/share` | Create the photos share and root (legacy photos setup) | – | `Share: {AddressID: str, Key: str, Passphrase: str, PassphraseSignature: str}, Link: {NodeKey: str, NodePassphrase: str, NodePassphraseSignature: str, NodeHashKey: str, Name: str}` | `Code: int, Share: {ShareID: str, LinkID: str}` | yes | `PhotoApi.createPhotoShareWithRootLink` |
| `GET /drive/volumes/{enc_volumeID}/photos` | Photos timeline listing, also filtered by tag | Desc, PageSize, PreviousPageLastLinkID?, MinimumCaptureTime, Tag? | – | `Code: int, Photos: {LinkID: str, CaptureTime: int, Hash?: str, ContentHash?: str, RelatedPhotos?: {LinkID: str, CaptureTime: int, Hash?: str, ContentHash?: str}[]}[]` | yes | `PhotoApi.getPhotoListings` |
| `POST /drive/volumes/{enc_volumeID}/photos/duplicates` | Camera backup: de-duplicate by name hash and content hash | – | `NameHashes: str[], ClientUIDs: str[]` | `Code: int, DuplicateHashes: {Hash: str, ContentHash?: str, LinkState?: int, ClientUID?: str, LinkID?: str, RevisionID?: str}[]` | yes | `PhotoApi.findDuplicates` |
| `POST /drive/photos/volumes/{volumeID}/albums` | Create album | – | `Locked: bool, Link: {Name?: str, Hash?: str, NameSignatureEmail?: str, OriginalHash?: str, XAttr?: str}` | `Code: int, Album: {Link: {LinkID: str}}` | yes | `PhotoApi.createAlbum` |
| `PUT /drive/photos/volumes/{volumeID}/albums/{linkID}` | Rename album or set cover | – | `CoverLinkID?: str, Link?: {Name?: str, Hash?: str, NameSignatureEmail?: str, OriginalHash?: str, XAttr?: str}` | `Code: int` | yes | `PhotoApi.updateAlbum` |
| `GET /drive/photos/volumes/{volumeID}/albums` | List own albums | AnchorID? | – | `Code: int, AnchorID?: str, More: bool, Albums: {LinkID: str, VolumeID: str, ShareID?: str, Locked: bool, CoverLinkID?: str, LastActivityTime: int, PhotoCount: int}[]` | yes | `PhotoApi.getAlbumListings` |
| `GET /drive/photos/albums/shared-with-me` | List albums shared with me | AnchorID? | – | `Code: int, AnchorID?: str, More: bool, Albums: {LinkID: str, VolumeID: str, ShareID?: str, Locked: bool, CoverLinkID?: str, LastActivityTime: int, PhotoCount: int}[]` | yes | `PhotoApi.getAlbumSharedWithMeListings` |
| `GET /drive/photos/volumes/{volumeID}/albums/{linkID}/children` | List photos inside an album | AnchorID?, Sort?, Desc?, OnlyChildren, IncludeTrashed | – | `Code: int, Photos: {LinkID: str, CaptureTime: int, Hash?: str, ContentHash?: str, RelatedPhotos?: {LinkID: str, CaptureTime: int, Hash?: str, ContentHash?: str}[], AddedTime: int, IsChildOfAlbum: bool}[], AnchorID?: str, More: bool` | yes | `PhotoApi.getAlbumPhotoListings` |
| `POST /drive/photos/volumes/{volumeID}/albums/{linkID}/add-multiple` | Add photos to an album | – | `AlbumData: {LinkID: str, Hash: str, Name: str, NameSignatureEmail: str, NodePassphrase: str, NodePassphraseSignature?: str, SignatureEmail?: str, ContentHash: str}[]` | `Code: int, Responses: {LinkID: str, Response: Response}[]` | yes | `PhotoApi.addToAlbum` |
| `POST /drive/photos/volumes/{volumeID}/albums/{linkID}/remove-multiple` | Remove photos from an album | – | `LinkIDs: str[]` | `Code: int, Responses: {LinkID: str, Response: Response}[]` | yes | `PhotoApi.removeFromAlbum` |
| `DELETE /drive/photos/volumes/{volumeID}/albums/{linkID}` | Delete album | DeleteAlbumPhotos | – | `Code: int` | yes | `PhotoApi.deleteAlbum` |
| `POST /drive/photos/volumes/{volumeID}/links/{linkID}/favorite` | Mark photo as favorite (legacy path) | – | `PhotoData?: {Hash: str, Name: str, NameSignatureEmail: str, NodePassphrase: str, ContentHash: str, RelatedPhotos: {LinkID: str, Hash: str, Name: str, NameSignatureEmail: str, NodePassphrase: str, ContentHash: str, NodePassphraseSignature?: str, SignatureEmail?: str}[], NodePassphraseSignature?: str, SignatureEmail?: str}` | `Code: int` | yes | `PhotoApi.addFavorite`; replaced by SDK when flag `DriveAndroidSDKUpdatePhotos` is on |
| `POST /drive/photos/volumes/{volumeID}/links/{linkID}/tags` | Add photo tags (legacy path) | – | `Tags: int[]` | `Code: int` | yes | `PhotoApi.addTags`; replaced by SDK when flag `DriveAndroidSDKUpdatePhotos` is on |
| `DELETE /drive/photos/volumes/{volumeID}/links/{linkID}/tags` | Remove photo tags (legacy path) | – | `Tags: int[]` | `Code: int` | yes | `PhotoApi.deleteTags`; replaced by SDK when flag `DriveAndroidSDKUpdatePhotos` is on |
| `GET /drive/photos/volumes/{volumeID}/tags-migration` | Photo tags migration status | – | – | `Code: int, Finished: bool, Anchor?: {LastProcessedLinkID: str, LastProcessedCaptureTime: int, CurrentTimestamp: int, ClientUID?: str}` | yes | `PhotoApi.getTagsMigrationStatus` |
| `POST /drive/photos/volumes/{volumeID}/tags-migration` | Photo tags migration progress report | – | `Finished: bool, Anchor?: {LastProcessedLinkID: str, LastProcessedCaptureTime: int, CurrentTimestamp: int, ClientUID?: str}` | `Code: int` | yes | `PhotoApi.postTagsMigrationStatus` |

### LinkApi

`drive/link/data/src/main/kotlin/me/proton/core/drive/link/data/api/LinkApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /drive/shares/{enc_shareID}/links/{enc_linkID}` | Fetch one link's metadata | – | – | `Code: int, Link: →LinkDto` | yes | `LinkApi.getLink` |
| `POST /drive/shares/{enc_shareID}/links/{enc_linkID}/checkAvailableHashes` | Name conflict check before upload, move or create (legacy path) | – | `Hashes: str[], ClientUID?: str[]` | `Code: int, AvailableHashes: str[], PendingHashes: {ClientUID?: str, Hash: str, RevisionID: str, LinkID: str}[]` | yes | `LinkApi.checkAvailableHashes`; replaced by SDK when flag `DriveAndroidSDKAvailableName` is on |
| `PUT /drive/shares/{enc_shareID}/links/{enc_linkID}/move` | Move a file or folder (legacy path) | – | `Name: str, Hash: str, OriginalHash: str, ParentLinkID: str, NodePassphrase: str, NameSignatureEmail: str, NodePassphraseSignature?: str, SignatureEmail?: str` | `Code: int` | yes | `LinkApi.moveLink`; replaced by SDK when flag `DriveAndroidSDKMove` is on |
| `PUT /drive/shares/{enc_shareID}/links/{enc_linkID}/rename` | Rename (legacy path) | – | `Name: str, Hash: str, OriginalHash: str, MIMEType: str, SignatureAddress: str` | `Code: int` | yes | `LinkApi.renameLink`; replaced by SDK when flag `DriveAndroidSDKMove` is on |
| `POST /drive/shares/{enc_shareID}/links/fetch_metadata` | Batch metadata fetch after events and listings | – | `LinkIDs: str[]` | `Code: int, Links: →LinkDto[], Parents: →LinkDto[]` | yes | `LinkApi.getLinks` |
| `PUT /drive/volumes/{volumeID}/links/move-multiple` | Move several items (legacy path) | – | `ParentLinkID: str, Links: {LinkID: str, Name: str, NodePassphrase: str, Hash: str, OriginalHash?: str, ContentHash?: str, NodePassphraseSignature?: str}[], NameSignatureEmail?: str, SignatureEmail?: str` | `Code: int, Responses: {LinkID?: str, Response: Response}[]` | yes | `LinkApi.moveMultipleLinks`; replaced by SDK when flag `DriveAndroidSDKMove` is on |
| `PUT /drive/volumes/{volumeID}/links/transfer-multiple` | Move photos between volumes or into albums | – | `ParentLinkID: str, Links: {LinkID: str, Name: str, NodePassphrase: str, Hash: str, OriginalHash?: str, ContentHash?: str, NodePassphraseSignature?: str}[], NameSignatureEmail?: str, SignatureEmail?: str` | `Code: int, Responses: {LinkID?: str, Response: Response}[]` | yes | `LinkApi.transferMultipleLinks` |
| `POST /drive/volumes/{volumeID}/links/{linkID}/copy` | Copy a file, save a shared photo to own timeline | – | `Name: str, Hash: str, TargetVolumeID: str, TargetParentLinkID: str, NodePassphrase: str, NameSignatureEmail: str, NodePassphraseSignature?: str, SignatureEmail?: str, Photos?: {ContentHash: str, RelatedPhotos?: {LinkID: str, Name: str, Hash: str, NodePassphrase: str, ContentHash: str}[]}` | `Code: int, LinkID: str` | yes | `LinkApi.copyLink` |

### DataApi

`drive/data/data/src/main/kotlin/me/proton/core/drive/data/data/api/DataApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /drive/me/active` | Active user ping every 6 hours | – | – | `Code: int` | yes | `DataApi.pingActiveUser` |

### VolumeApi

`drive/volume/data/src/main/kotlin/me/proton/core/drive/volume/data/api/VolumeApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /drive/volumes` | Bootstrap: list volumes | – | – | `Code: int, Volumes: →VolumeDto[]` | yes | `VolumeApi.getVolumes` |
| `GET /drive/volumes/{enc_volumeId}` | Load a volume, quota | – | – | `Code: int, Volume: →VolumeDto` | yes | `VolumeApi.getVolume` |
| `POST /drive/volumes` | First run: create main volume, share and root folder | – | `AddressID: str, ShareKey: str, SharePassphrase: str, SharePassphraseSignature: str, FolderName: str, FolderKey: str, FolderPassphrase: str, FolderPassphraseSignature: str, FolderHashKey: str, AddressKeyID: str` | `Code: int, Volume: →VolumeDto` | yes | `VolumeApi.createVolume` |
| `GET /drive/volumes/{enc_volumeId}/trash` | Trash listing | Page, PageSize | – | `Code: int, Trash: {ShareID: str, LinkIDs: str[], ParentIDs: str[]}[]` | yes | `VolumeApi.getShareTrashes` |
| `GET /drive/volumes/{enc_volumeId}/urls` | List all public links of a volume | Page, PageSize | – | `Code: int, More: bool, ShareURLContexts: {ContextShareID: str, ShareURLs: →ShareUrlDto[], LinkIDs: str[]}[]` | yes | `VolumeApi.getShareUrls` |
| `DELETE /drive/volumes/{volumeId}/trash` | Empty trash (legacy path) | – | – | `Code: int` | yes | `VolumeApi.emptyTrash`; replaced by SDK when flag `DriveAndroidSDKTrashOperations` is on |
| `POST /drive/photos/volumes` | First run of Photos: create the photos volume | – | `Share: {AddressID: str, Key: str, Passphrase: str, PassphraseSignature: str, AddressKeyID: str}, Link: {NodeKey: str, NodePassphrase: str, NodePassphraseSignature: str, NodeHashKey: str, Name: str}` | `Code: int, Volume: →VolumeDto` | yes | `VolumeApi.createPhotoVolume` |

### FolderApi

`drive/folder/data/src/main/kotlin/me/proton/core/drive/folder/data/api/FolderApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /drive/shares/{enc_shareID}/folders/{enc_linkID}/children` | Folder listing | Page, PageSize, Sort, Desc | – | `Code: int, Links: →LinkDto[]` | yes | `FolderApi.getFolderChildren` |
| `POST /drive/shares/{enc_shareID}/folders` | Create folder (legacy path) | – | `Name: str, Hash: str, ParentLinkID: str, NodeKey: str, NodePassphrase: str, NodePassphraseSignature: str, NodeHashKey: str, SignatureAddress: str, XAttr: str` | `Code: int, Folder: {ID: str}` | yes | `FolderApi.createFolder`; replaced by SDK when flag `DriveAndroidSDKCreateFolder` is on |
| `POST /drive/shares/{enc_shareID}/folders/{enc_linkID}/delete_multiple` | Delete drafts and children permanently | – | `LinkIDs: str[]` | `Code: int, Responses: {LinkID?: str, Response: Response}[]` | yes | `FolderApi.deleteFolderChildren` |

### DriveTrashApi

`drive/trash/data/src/main/kotlin/me/proton/core/drive/trash/data/api/DriveTrashApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `POST /drive/v2/volumes/{volumeID}/trash_multiple` | Move to trash (legacy path) | – | `LinkIDs: str[]` | `Code: int, Responses: {LinkID?: str, Response: Response}[]` | yes | `DriveTrashApi.sendToTrash`; replaced by SDK when flag `DriveAndroidSDKTrashNode` is on |
| `PUT /drive/v2/volumes/{volumeID}/trash/restore_multiple` | Restore from trash (legacy path) | – | `LinkIDs: str[]` | `Code: int, Responses: {LinkID?: str, Response: Response}[]` | yes | `DriveTrashApi.restoreFromTrash`; replaced by SDK when flag `DriveAndroidSDKTrashOperations` is on |
| `POST /drive/v2/volumes/{volumeID}/trash/delete_multiple` | Delete permanently from trash (legacy path) | – | `LinkIDs: str[]` | `Code: int, Responses: {LinkID?: str, Response: Response}[]` | yes | `DriveTrashApi.deleteItemsFromTrash`; replaced by SDK when flag `DriveAndroidSDKTrashOperations` is on |

### DeviceApi

`drive/device/data/src/main/kotlin/me/proton/core/drive/device/data/api/DeviceApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /drive/devices` | Computers tab (legacy path) | – | – | `Code: int, Devices: {Device: {DeviceID: str, VolumeID: str, CreateTime: int, ModifyTime?: int, LastSyncTime?: int, Type: int, SyncState: int}, Share: {ShareID: str, LinkID: str, Name: str}}[]` | yes | `DeviceApi.getDevices`; replaced by SDK when flag `DriveAndroidSDKDevices` is on |
| `PUT /drive/devices/{deviceID}` | Rename a computer (legacy path) | – | `Share?: {Name?: str}` | `Code: int` | yes | `DeviceApi.updateDevice`; replaced by SDK when flag `DriveAndroidSDKDevices` is on |
| `DELETE /drive/devices/{deviceID}` | Remove a computer | – | – | `Code: int` | yes | `DeviceApi.deleteDevice` |

### ShareUrlApi

`drive/share-url/base/data/src/main/kotlin/me/proton/core/drive/shareurl/base/data/api/ShareUrlApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /drive/shares/{enc_shareID}/urls` | List public links of a share | Page, PageSize, Recursive | – | `Code: int, ShareURLs: →ShareUrlDto[], Links?: →LinkDto` | yes | `ShareUrlApi.getAllShareUrls` |
| `POST /drive/shares/{enc_shareID}/urls` | Create a public link | – | `ExpirationTime?: int, ExpirationDuration?: int, MaxAccesses?: int, CreatorEmail: str, Permissions: int, UrlPasswordSalt: str, SharePasswordSalt: str, SRPVerifier: str, SRPModulusID: str, Flags: int, SharePassphraseKeyPacket: str, Password: str, Name?: str` | `Code: int, ShareURL: →ShareUrlDto` | yes | `ShareUrlApi.createShareUrl` |
| `PUT /drive/shares/{enc_shareID}/urls/{enc_urlID}` | Change public link password, expiry or permissions (four request shapes) | – | `Flags: int, SharePassphraseKeyPacket: str, Password: str, UrlPasswordSalt: str, SharePasswordSalt: str, SRPVerifier: str, SRPModulusID: str, ExpirationDuration?: int` | `Code: int, ShareURL: →ShareUrlDto` | yes | `ShareUrlApi.updateShareUrl` |
| `PUT /drive/shares/{enc_shareID}/urls/{enc_urlID}` | Change public link password, expiry or permissions (four request shapes) | – | `Flags: int, SharePassphraseKeyPacket: str, Password: str, UrlPasswordSalt: str, SharePasswordSalt: str, SRPVerifier: str, SRPModulusID: str` | `Code: int, ShareURL: →ShareUrlDto` | yes | `ShareUrlApi.updateShareUrl` |
| `PUT /drive/shares/{enc_shareID}/urls/{enc_urlID}` | Change public link password, expiry or permissions (four request shapes) | – | `ExpirationDuration?: int` | `Code: int, ShareURL: →ShareUrlDto` | yes | `ShareUrlApi.updateShareUrl` |
| `PUT /drive/shares/{enc_shareID}/urls/{enc_urlID}` | Change public link password, expiry or permissions (four request shapes) | – | `Permissions?: int` | `Code: int, ShareURL: →ShareUrlDto` | yes | `ShareUrlApi.updateShareUrl` |
| `DELETE /drive/shares/{enc_shareID}/urls/{enc_urlID}` | Delete a public link | – | – | none read | yes | `ShareUrlApi.deleteShareUrl` |
| `POST /drive/shares/{enc_shareID}/urls` | Declared as bulk delete of public links, but posts to the create path. Looks like an upstream bug; expect `drive/shares/{id}/urls/delete_multiple` semantics | – | `ShareURLIDs: str[]` | none read | yes | `ShareUrlApi.deleteShareUrls` |

### EntitlementsApi

`drive/entitlement/data/src/main/kotlin/me/proton/core/drive/entitlement/data/api/EntitlementsApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /drive/entitlements` | Plan entitlements (upload limits, feature gating) | – | – | `Code: int, Entitlements?: map` | yes | `EntitlementsApi.getEntitlements` |

### VerifierApi

`verifier/data/src/main/kotlin/me/proton/android/drive/verifier/data/api/VerifierApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /drive/shares/{enc_shareID}/links/{enc_linkID}/revisions/{enc_revisionID}/verification` | Upload block verification code (legacy verifier module) | – | – | `Code: int, VerificationCode: str, ContentKeyPacket: str` | yes | `VerifierApi.getVerificationData` |

## 4. Event polling

The app does not use the SDK for events. It uses the core event manager, which builds the URL at runtime as `<endpoint>/latest` and `<endpoint>/<eventID>`. For Drive the endpoint is `drive/volumes/{volumeID}/events` (the v1 volume events route; the SDK uses `drive/v2/volumes/{id}/events/{id}`). A per-share variant `drive/shares/{shareID}/events` exists in core but the Drive app only starts volume loops.

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /drive/volumes/{volumeID}/events/latest` | Volume event loop: get starting cursor | – | – | `Code, EventID` | yes | `EventApi (core event-manager), endpoint built at runtime` |
| `GET /drive/volumes/{volumeID}/events/{eventID}` | Volume event loop: poll changes (own volumes continuously, shared volumes at most every 10 min) | – | – | `Code, EventID, Refresh: int, More: int, Events[]: {EventType: 0 delete \| 1 create \| 2 update content \| 3 update metadata, Link: →LinkDto (delete: {LinkID}), ContextShareID?, Data?: {DeletedUrlID[]?, ExternalInvitationSignup?}}` | yes | `EventApi (core event-manager), endpoint built at runtime` |
| `GET /core/v4/events/latest` | Account event loop: starting cursor | – | – | `Code, EventID` | yes | `EventApi (core event-manager), endpoint built at runtime` |
| `GET /core/v5/events/{eventID}` | Account event loop: user, addresses, settings, contacts, labels, pushes, notifications, DriveShareRefresh | – | – | `Code, EventID, Refresh, More, User?, UserSettings?, Addresses[]?, Contacts[]?, ContactEmails[]?, Labels[]?, Pushes[]?, Notifications[]?, DriveShareRefresh?: {Action}, UsedSpace?, UsedBaseSpace?, UsedDriveSpace?` | yes | `EventApi (core event-manager), endpoint built at runtime` |

## 5. Drive routes reached through the SDK

All file upload, file download and thumbnail traffic goes through `drive-sdk`. The SDK does not open its own connections: every request is handed back to the app through `CoreSdkHttpClient` and sent with the same OkHttp client, session, pins and headers as section 3 (`HttpSdkApi`, five generic methods taking a full URL and a header map). On Android the SDK also does not fetch user or address keys itself; the app supplies them through `CoreUserAddressResolver` and `DrivePublicAddressResolver`, which use the core routes in section 6.

SDK operations the app calls: `uploader` (files and photos), `downloader` (files and photos), `enumerateThumbnails`, `getNode`, `getAvailableName`, `createFolder`, `moveNodes`, `trashNodes`, `restoreNodes`, `deleteNodes`, `emptyTrash`, `enumerateDevices`, `renameDevice`, `updatePhotos`, `reportRecentlyAccessed`, `leaveSharedNode`. Upload and download are SDK-only. The others are behind `DriveAndroidSDK*` Unleash flags with the legacy route from section 3 as fallback.

The route mapping below was traced in the public C# SDK source, which is newer than the 0.33.0 binary in the app, so treat it as the expected set. Request and response fields are the SDK's and are covered by the SDK inventory.

| Route | SDK operation | Feature | In inventory |
|---|---|---|:-:|
| `POST /drive/v2/volumes/{volumeID}/files` | uploader | Upload: create file draft | yes |
| `POST /drive/v2/volumes/{volumeID}/files/small` | uploader | Upload: single-request small file (multipart Metadata, ContentBlock, ThumbnailBlockType_N) | yes |
| `POST /drive/v2/volumes/{volumeID}/files/{linkID}/revisions` | uploader | Upload: new revision draft when replacing | yes |
| `POST /drive/v2/volumes/{volumeID}/files/{linkID}/revisions/small` | uploader | Upload: small revision in one request | yes |
| `POST /drive/blocks` | uploader | Upload: request block and thumbnail upload URLs and tokens | yes |
| `GET /drive/v2/volumes/{volumeID}/links/{linkID}/revisions/{revisionID}/verification` | uploader | Upload: verification code XORed with each encrypted block | yes |
| `PUT /drive/v2/volumes/{volumeID}/files/{linkID}/revisions/{revisionID}` | uploader | Upload: commit revision (manifest signature, block list, XAttr, photo data) | yes |
| `DELETE /drive/v2/volumes/{volumeID}/files/{linkID}/revisions/{revisionID}` | uploader | Upload: discard failed revision draft | yes |
| `POST /drive/v2/volumes/{volumeID}/delete_multiple` | uploader | Upload: delete abandoned file draft | yes |
| `GET /drive/v2/volumes/{volumeID}/files/{linkID}/revisions/{revisionID}` | downloader, uploader | Download: revision with paged block URLs (FromBlockIndex, PageSize, NoBlockUrls); also resume check on upload | yes |
| `POST /drive/volumes/{volumeID}/thumbnails` | enumerateThumbnails | Thumbnails: resolve thumbnail IDs to download URLs | yes |
| `POST /drive/v2/volumes/{volumeID}/links` | getNode and every op needing keys | Node details and key material for parents | yes |
| `POST /drive/photos/volumes/{volumeID}/links` | getNode on the photos client | Photo node details | yes |
| `POST /drive/v2/volumes/{volumeID}/links/{linkID}/checkAvailableHashes` | getAvailableName | Name conflict resolution | yes |
| `POST /drive/v2/volumes/{volumeID}/folders` | createFolder | Create folder | yes |
| `PUT /drive/volumes/{volumeID}/links/move-multiple` | moveNodes | Move and rename (Android renames through moveNodes with a target name) | yes |
| `POST /drive/v2/volumes/{volumeID}/trash_multiple` | trashNodes | Move to trash | yes |
| `PUT /drive/v2/volumes/{volumeID}/trash/restore_multiple` | restoreNodes | Restore from trash | yes |
| `POST /drive/v2/volumes/{volumeID}/trash/delete_multiple` | deleteNodes | Delete permanently | yes |
| `DELETE /drive/volumes/{volumeID}/trash` | emptyTrash | Empty trash | yes |
| `GET /drive/devices` | enumerateDevices | Computers tab | yes |
| `PUT /drive/devices/{deviceID}` | renameDevice | Rename computer: clear legacy device name | yes |
| `PUT /drive/v2/volumes/{volumeID}/links/{linkID}/rename` | renameDevice | Rename computer: rename its root folder | yes |
| `POST /drive/photos/volumes/{volumeID}/links/{linkID}/favorite` | updatePhotos | Favorite a photo | yes |
| `POST /drive/photos/volumes/{volumeID}/links/{linkID}/tags` | updatePhotos | Add photo tags | yes |
| `DELETE /drive/photos/volumes/{volumeID}/links/{linkID}/tags` | updatePhotos | Remove photo tags | yes |
| `POST /drive/recently-accessed-items` | reportRecentlyAccessed | Recents: report opened files (flag DriveMobileRecentlyAccessed) | yes |
| `POST /drive/photos/recently-accessed-items` | reportRecentlyAccessed on the photos client | Recents: report opened photos | yes |
| `DELETE /drive/v2/shares/{shareID}/members/{memberID}` | leaveSharedNode | Leave a shared item | yes |
| `GET /drive/shares/{shareID}` | internal key resolution | Share key and passphrase for decrypting a tree | yes |
| `GET /drive/volumes/{volumeID}/links/{linkID}/context` | internal key resolution | Find the share that gives access to a node | yes |
| `GET /drive/v2/shares/my-files` | internal key resolution | Main share bootstrap | yes |
| `GET /drive/v2/shares/photos` | internal key resolution on the photos client | Photos share bootstrap | yes |
| `POST /drive/volumes/{volumeID}/photos/duplicates` | photos uploader | Photo upload de-duplication | yes |

Block transfer, not counted as routes because the URL comes from the server:

| Call | Details |
|---|---|
| `POST <BareURL from POST /drive/blocks>` | multipart form, one part named `Block` (filename `blob`, `application/octet-stream`), header `pm-storage-token`. Streamed, not buffered |
| `GET <block or thumbnail BareURL>` | header `pm-storage-token`, streamed response. The URL is whatever the revision or thumbnail response returns, so the server can keep it on the same host |

## 6. Account, auth, keys, payments and other non-Drive routes

From the Proton core modules the app bundles (`libs.bundles.core`). These are compiled into the app; the app reaches most of them through core's own login, sign-up, settings and payment screens. Routes marked with a module only (no Drive screen) may never fire in normal use, but the first-run path needs at least: auth info, auth, 2FA, refresh, users, addresses, keys/salts, settings, feature flags, events, plus sign-up routes if accounts are created in-app.

### AuthenticationApi

Sign in, sessions, 2FA, SSO, session fork (auth module). `auth/data/src/main/kotlin/me/proton/core/auth/data/api/AuthenticationApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `POST /auth/v4/info` | get auth info | – | `Username?: str, Intent?: str` | `Modulus?: str, ServerEphemeral?: str, Version?: int, Salt?: str, SRPSession?: str, 2FA?: →SecondFactorInfoResponse, SSOChallengeToken?: str` | **no** (SDK code, web code) | `AuthenticationApi.getAuthInfo` |
| `GET /auth/v4/modulus` | get random modulus | – | – | `ModulusID: str, Modulus: str` | **no** (SDK code) | `AuthenticationApi.getRandomModulus` |
| `GET /auth/v4/scopes` | get scopes | – | – | `Scopes: str[]` | **no** (SDK code) | `AuthenticationApi.getScopes` |
| `POST /auth/v4` | perform login | – | `Username: str, ClientEphemeral: str, ClientProof: str, SRPSession: str, Payload: map` | `AccessToken: str, TokenType: str, Scopes: str[], UID: str, UserID: str, RefreshToken: str, EventID: str, LocalID: int, ServerProof?: str, PasswordMode?: int, 2FA?: →SecondFactorInfoResponse, TemporaryPassword?: int` | **no** (SDK code) | `AuthenticationApi.performLogin` |
| `POST /auth/v4` | perform login sso | – | `SSOResponseToken: str` | `AccessToken: str, TokenType: str, Scopes: str[], UID: str, UserID: str, RefreshToken: str, EventID: str, LocalID: int, ServerProof?: str, PasswordMode?: int, 2FA?: →SecondFactorInfoResponse, TemporaryPassword?: int` | **no** (SDK code) | `AuthenticationApi.performLoginSso` |
| `POST /auth/v4/credentialless` | perform login less | – | `Payload: map` | `AccessToken: str, TokenType: str, Scopes: str[], UID: str, UserID: str, RefreshToken: str, EventID: str, LocalID: int, ServerProof?: str, PasswordMode?: int, 2FA?: →SecondFactorInfoResponse, TemporaryPassword?: int` | **no** | `AuthenticationApi.performLoginLess` |
| `POST /vpn/v1/business/mdm-login` | perform login token mdm | – | `MdmToken: str, Group: str, DeviceUniqId?: str` | `AccessToken: str, TokenType: str, Scopes: str[], UID: str, UserID: str, RefreshToken: str, EventID: str, LocalID: int, ServerProof?: str, PasswordMode?: int, 2FA?: →SecondFactorInfoResponse, TemporaryPassword?: int` | **no** | `AuthenticationApi.performLoginTokenMdm` |
| `POST /auth/v4/2fa` | perform second factor | – | `TwoFactorCode?: str, U2F?: {KeyHandle: str, ClientData: str, SignatureData: str}, FIDO2?: →Fido2Request` | `Scope?: str, Scopes: str[]` | **no** (SDK code, web code) | `AuthenticationApi.performSecondFactor` |
| `DELETE /auth/v4` | revoke session | AuthDevice | – | `Code: int` | **no** (SDK code) | `AuthenticationApi.revokeSession` |
| `POST /auth/v4/sessions` | request session | – | `Payload: map of {id: {id: str}, volumeId: {id: str}, rootLinkId: {shareId: {userId: {id: str}, id: str}, id: str}, type: Type, syncState: SyncState, cryptoName: CryptoProperty<String>, creationTime: {value?: int}, lastModified?: {value?: int}, lastSynced?: {value?: int}}` | `AccessToken: str, RefreshToken: str, TokenType: str, Scopes: str[], UID: str` | yes | `AuthenticationApi.requestSession` |
| `POST /auth/v4/refresh` | refresh session | – | `UID: str, RefreshToken: str, ResponseType?: str, GrantType?: str, RedirectURI?: str` | `AccessToken: str, RefreshToken: str, TokenType: str, Scopes: str[], UID: str` | yes | `AuthenticationApi.refreshSession` |
| `POST /core/v4/validate/email` | validate email | – | `Email: str` | `Code: int` | **no** | `AuthenticationApi.validateEmail` |
| `POST /core/v4/validate/phone` | validate phone | – | `Phone: str` | `Code: int` | **no** | `AuthenticationApi.validatePhone` |
| `POST /auth/v4/sessions/forks` | fork session | – | `Payload?: str, ChildClientID: str, Independent: int, UserCode?: str` | `Code: int, Selector: str` | **no** (web code) | `AuthenticationApi.forkSession` |
| `GET /auth/v4/sessions/forks` | get session forks | – | – | `Selector: str, UserCode: str` | yes | `AuthenticationApi.getSessionForks` |
| `GET /auth/v4/sessions/forks/{selector}` | get forked session | – | – | `AccessToken: str, Payload?: str, RefreshToken: str, Scopes: str[], UID: str, UserID: str` | yes | `AuthenticationApi.getForkedSession` |

### AuthDeviceApi

SSO device approval (auth module). `auth/data/src/main/kotlin/me/proton/core/auth/data/api/AuthDeviceApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `POST /auth/v4/devices` | create device | – | `Name: str, ActivationToken?: str` | `AuthDevice: {ID: str, DeviceToken: str}` | **no** (web code) | `AuthDeviceApi.createDevice` |
| `POST /auth/v4/devices/{deviceId}/associate` | associate device | – | `DeviceToken: str` | `AuthDevice: {ID: str, EncryptedSecret: Based64Encoded}` | **no** (web code) | `AuthDeviceApi.associateDevice` |
| `POST /auth/v4/devices/{deviceId}` | activate device | – | `EncryptedSecret: Based64Encoded` | `Code: int` | **no** (web code) | `AuthDeviceApi.activateDevice` |
| `DELETE /auth/v4/devices/{deviceId}` | delete device | – | – | `Code: int` | **no** (web code) | `AuthDeviceApi.deleteDevice` |
| `GET /auth/v4/devices` | get devices | – | – | `AuthDevices: {ID: str, State: int, Name: str, LocalizedClientName: str, Platform?: str, CreateTime: int, ActivateTime?: int, RejectTime?: int, LastActivityTime: int, ActivationToken?: str, ActivationAddressID?: str}[]` | **no** (web code) | `AuthDeviceApi.getDevices` |
| `GET /core/v4/members/devices/pending` | get pending member devices | – | – | `AuthDevices: {ID: str, MemberID: str, State: int, Name: str, LocalizedClientName: str, Platform?: str, CreateTime: int, ActivateTime?: int, RejectTime?: int, LastActivityTime: int, ActivationToken?: str, ActivationAddressID?: str}[]` | **no** (web code) | `AuthDeviceApi.getPendingMemberDevices` |
| `PUT /auth/v4/devices/{deviceId}/reject` | reject auth device | – | – | `Code: int` | **no** (web code) | `AuthDeviceApi.rejectAuthDevice` |
| `GET /core/v4/members/me/unprivatize` | get unprivatization info | – | – | `State: int, AdminEmail: str, OrgKeyFingerprintSignature: str, OrgPublicKey: str` | **no** (web code) | `AuthDeviceApi.getUnprivatizationInfo` |
| `PUT /auth/v4/devices/{deviceId}/admin` | ping admin for help | – | – | `Code: int` | **no** (web code) | `AuthDeviceApi.pingAdminForHelp` |

### UserApi

User profile, sign up, password scope unlock (user module). `user/data/src/main/kotlin/me/proton/core/user/data/api/UserApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /core/v4/users` | get users | – | – | `User: →UserResponse` | yes | `UserApi.getUsers` |
| `GET /core/v4/users/available` | username available | Name, ParseDomain | – | `Code: int` | **no** (web code) | `UserApi.usernameAvailable` |
| `GET /core/v4/users/availableExternal` | external email available | Name | – | `Code: int` | **no** (web code) | `UserApi.externalEmailAvailable` |
| `POST /core/v4/users` | create user | – | `Username: str, Email?: str, Phone?: str, Referrer?: str, Type: int, Auth: {Version: int, ModulusID: str, Salt: str, Verifier: str}, Domain?: str, Payload: map` | `User: →UserResponse` | **no** (web code) | `UserApi.createUser` |
| `POST /core/v4/users/external` | create external user | – | `Email: str, Referrer?: str, Type: int, Auth: {Version: int, ModulusID: str, Salt: str, Verifier: str}, Payload: map` | `User: →UserResponse` | **no** (web code) | `UserApi.createExternalUser` |
| `PUT /core/v4/users/lock` | lock password and locked scopes | – | – | `Code: int` | **no** (web code) | `UserApi.lockPasswordAndLockedScopes` |
| `PUT /core/v4/users/unlock` | unlock locked scope | – | `ClientEphemeral: str, ClientProof: str, SRPSession: str` | `Code: int, ServerProof?: ServerProof` | **no** (web code) | `UserApi.unlockLockedScope` |
| `PUT /core/v4/users/password` | unlock password scope | – | `ClientEphemeral: str, ClientProof: str, SRPSession: str, TwoFactorCode?: str, FIDO2?: →Fido2Request` | `Code: int, ServerProof?: ServerProof` | **no** (web code) | `UserApi.unlockPasswordScope` |

### AddressApi

Addresses and address keys (user module). `user/data/src/main/kotlin/me/proton/core/user/data/api/AddressApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /core/v4/addresses` | get addresses | – | – | `Addresses: →AddressResponse[]` | yes | `AddressApi.getAddresses` |
| `GET /core/v4/addresses/{id}` | get address | – | – | `Address: →AddressResponse` | **no** (SDK code, web code) | `AddressApi.getAddress` |
| `POST /core/v4/addresses/setup` | create address | – | `DisplayName: str, Domain: str` | `Address: →AddressResponse` | **no** (web code) | `AddressApi.createAddress` |
| `PUT /core/v4/addresses/{id}` | update address | – | `DisplayName?: str, Signature?: str` | none read | **no** (web code) | `AddressApi.updateAddress` |
| `PUT /core/v4/addresses/order` | update order | – | `AddressIDs: str[]` | none read | **no** (web code) | `AddressApi.updateOrder` |

### DomainApi

Sign up: available domains. `user/data/src/main/kotlin/me/proton/core/user/data/api/DomainApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /core/v4/domains/available` | get available domains | Type | – | `Domains: {rawValue: str}[]` | **no** | `DomainApi.getAvailableDomains` |

### KeyApi

Key salts, public keys of other users, key setup and password change (key module). `key/data/src/main/kotlin/me/proton/core/key/data/api/KeyApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /core/v4/keys/salts` | get salts | – | – | `KeySalts: {ID: str, KeySalt?: str}[]` | yes | `KeyApi.getSalts` |
| `GET /core/v4/keys` | get public address keys | Email | – | `RecipientType?: int, MIMEType?: str, Keys?: {Flags: PublicAddressKeyFlags, PublicKey: str, Source?: int}[], SignedKeyList?: {Data?: str, Signature?: str, MinEpochID?: int, MaxEpochID?: int, ExpectedMinEpochID?: int}, IgnoreKT?: int` | **no** | `KeyApi.getPublicAddressKeys` |
| `GET /core/v4/keys/all` | get all active public keys | Email, InternalOnly? | – | `Address: →AddressDataResponse, CatchAll?: →AddressDataResponse, Unverified?: →AddressDataResponse, Warnings: str[], ProtonMX: bool, IsProton: int` | yes | `KeyApi.getAllActivePublicKeys` |
| `POST /core/v4/keys/address` | create address key | – | `AddressID: str, PrivateKey: str, Primary?: int, Token?: str, Signature?: str, SignedKeyList: {Data: str, Signature: str}` | `Key: →AddressKeyResponse` | **no** (web code) | `KeyApi.createAddressKey` |
| `POST /core/v4/keys` | create address key old | – | `AddressID: str, PrivateKey: str, Primary?: int, Token?: str, Signature?: str, SignedKeyList: {Data: str, Signature: str}` | `Key: →AddressKeyResponse` | **no** (web code) | `KeyApi.createAddressKeyOld` |
| `POST /core/v4/keys/setup` | setup initial keys | – | `PrimaryKey: str, KeySalt: str, OrgPrimaryUserKey?: str, OrgActivationToken?: str, AddressKeys?: {AddressID: str, PrivateKey: str, Primary?: int, Token?: str, Signature?: str, SignedKeyList: {Data: str, Signature: str}}[], Auth: {Version: int, ModulusID: str, Salt: str, Verifier: str}, EncryptedSecret?: str` | `User: →UserResponse` | **no** (web code) | `KeyApi.setupInitialKeys` |
| `PUT /core/v4/keys/private` | update private keys | – | `KeySalt: str, ClientEphemeral?: str, ClientProof?: str, SRPSession?: str, TwoFactorCode?: str, FIDO2?: →Fido2Request, Auth?: {Version: int, ModulusID: str, Salt: str, Verifier: str}, Keys?: {PrivateKey: str, ID: str}[], UserKeys?: {PrivateKey: str, ID: str}[], EncryptedSecret?: Based64Encoded` | `Code: int, ServerProof?: ServerProof` | **no** (web code) | `KeyApi.updatePrivateKeys` |
| `GET /core/v4/keys/signedkeylists` | get skls after epoch | Email, AfterEpochID | – | `SignedKeyLists: {Data?: str, Signature?: str, MinEpochID?: int, MaxEpochID?: int, ExpectedMinEpochID?: int}[]` | **no** (web code) | `KeyApi.getSKLsAfterEpoch` |
| `GET /core/v4/keys/signedkeylist` | get sklat epoch | Email, EpochID | – | `SignedKeyList: {Data?: str, Signature?: str, MinEpochID?: int, MaxEpochID?: int, ExpectedMinEpochID?: int}` | **no** | `KeyApi.getSKLAtEpoch` |
| `PUT /core/v4/keys/user/{userKeyId}` | reactivate keys | – | `PrivateKey: str, AddressKeyFingerprints: str[], SignedKeyLists: map of {Data: str, Signature: str}` | `Code: int` | **no** (web code) | `KeyApi.reactivateKeys` |

### KeyTransparencyApi

Key transparency audit of public keys. `key-transparency/data/src/main/kotlin/me/proton/core/keytransparency/data/remote/KeyTransparencyApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /kt/v1/epochs/{epochID}/proof/{email}` | get proof | – | – | `Proof: {Type: int, Neighbors: str[], Verifier: str, Revision?: int, ObsolescenceToken?: str}, CatchAllProof?: {Type: int, Neighbors: str[], Verifier: str, Revision?: int, ObsolescenceToken?: str}` | **no** | `KeyTransparencyApi.getProof` |
| `GET /kt/v1/epochs/{epochID}` | get epoch | – | – | `PrevChainHash: str, Certificate: str, CertificateIssuer: int, EpochID: int, TreeHash: str, ChainHash: str, CertificateTime: int` | **no** | `KeyTransparencyApi.getEpoch` |
| `GET /kt/v1/epochs` | get last epoch | – | – | `Total: int, Epochs: {PrevChainHash: str, Certificate: str, CertificateIssuer: int, EpochID: int, TreeHash: str, ChainHash: str, CertificateTime: int}[]` | **no** | `KeyTransparencyApi.getLastEpoch` |
| `GET /kt/v1/verifiedepoch/{addressID}` | get verified epoch | – | – | `Data: str, Signature: str` | **no** | `KeyTransparencyApi.getVerifiedEpoch` |
| `PUT /kt/v1/verifiedepoch/{addressID}` | upload verified epoch | – | `Data: str, Signature: str` | `Code: int` | **no** | `KeyTransparencyApi.uploadVerifiedEpoch` |

### UserSettingsApi

Account settings, recovery, password change. `user-settings/data/src/main/kotlin/me/proton/core/usersettings/data/api/UserSettingsApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `PUT /core/v4/settings/username` | set username | – | `Username: str` | `Code: int` | **no** (web code) | `UserSettingsApi.setUsername` |
| `POST /core/v4/settings/recovery/secret` | set recovery secret | – | `RecoverySecret: Based64Encoded, Signature: {getUnarmored: {cryptoContext: CryptoContext}, encryptData: {unlockKey: {cryptoContext: CryptoContext}}, signFile: {unlockKey: {cryptoContext: CryptoContext}}, signData: {unlockedKey: {cryptoContext: CryptoContext}}}` | `Code: int` | **no** (web code) | `UserSettingsApi.setRecoverySecret` |
| `PUT /core/v4/settings/email` | update recovery email | – | `Email: str, TwoFactorCode?: str, FIDO2?: →Fido2Request, ClientEphemeral: str, ClientProof: str, SRPSession: str` | `UserSettings: →UserSettingsResponse, ServerProof: ServerProof` | **no** (web code) | `UserSettingsApi.updateRecoveryEmail` |
| `GET /core/v4/settings` | get user settings | – | – | `UserSettings: →UserSettingsResponse` | yes | `UserSettingsApi.getUserSettings` |
| `PUT /core/v4/settings/password` | update login password | – | `ClientEphemeral: str, ClientProof: str, SRPSession: str, TwoFactorCode?: str, FIDO2?: →Fido2Request, Auth: {Version: int, ModulusID: str, Salt: str, Verifier: str}` | `UserSettings: →UserSettingsResponse, ServerProof: ServerProof` | **no** (web code) | `UserSettingsApi.updateLoginPassword` |
| `PUT /core/v4/settings/crashreports` | update crash reports | – | `CrashReports: int` | `UserSettings: →UserSettingsResponse` | **no** (web code) | `UserSettingsApi.updateCrashReports` |
| `PUT /core/v4/settings/telemetry` | update telemetry | – | `Telemetry: int` | `UserSettings: →UserSettingsResponse` | **no** (web code) | `UserSettingsApi.updateTelemetry` |

### OrganizationApi

Organization info, keys and logo. `user-settings/data/src/main/kotlin/me/proton/core/usersettings/data/api/OrganizationApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /core/v4/organizations` | get organization | – | – | `Organization: {Name: str, DisplayName?: str, PlanName?: str, TwoFactorGracePeriod?: int, Theme?: str, Email?: str, MaxDomains: int, MaxAddresses: int, MaxSpace: int, MaxMembers: int, MaxVPN?: int, MaxCalendars?: int, Features: int, Flags: int, UsedDomains: int, UsedAddresses: int, UsedSpace: int, AssignedSpace: int, UsedMembers: int, UsedVPN?: int, UsedCalendars?: int, HasKeys: int, ToMigrate: int}` | **no** (web code) | `OrganizationApi.getOrganization` |
| `GET /core/v4/organizations/keys` | get organization keys | – | – | `PublicKey: str, PrivateKey: str` | **no** (web code) | `OrganizationApi.getOrganizationKeys` |
| `GET /core/v4/organizations/keys/signature` | get organization signature | – | – | `PublicKey: Armored, FingerprintSignature: {value: str}, FingerprintSignatureAddress: str` | **no** (web code) | `OrganizationApi.getOrganizationSignature` |
| `GET /core/v4/organizations/settings` | get organization settings | – | – | `LogoID?: str, AllowedProducts?: str[]` | **no** (web code) | `OrganizationApi.getOrganizationSettings` |
| `GET /core/v4/organizations/logo/{logoId}` | get organization logo | – | – | `ResponseBody` (raw) | **no** (web code) | `OrganizationApi.getOrganizationLogo`; Streaming |

### FeaturesApi

Feature flags: Unleash toggles and legacy core features. `feature-flag/data/src/main/kotlin/me/proton/core/featureflag/data/remote/FeaturesApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /feature/v2/frontend` | get unleash toggles | *(map) | – | `Code: int, toggles: {name: str, variant: {name: str, enabled: bool, payload?: {type: str, value: str}}}[]` | **no** | `FeaturesApi.getUnleashToggles` |
| `GET /core/v4/features` | get feature flags | Code, Type | – | `Code: int, Features: {Code: str, Global: bool, DefaultValue: bool, Value: bool}[]` | **no** (web code) | `FeaturesApi.getFeatureFlags` |
| `PUT /core/v4/features/{id}/value` | put feature flag | – | `Value: bool` | `Code: int, Feature: {Code: str, Global: bool, DefaultValue: bool, Value: bool}` | **no** (web code) | `FeaturesApi.putFeatureFlag` |

### ContactApi

Contacts for share-invite autocomplete. `contact/data/src/main/kotlin/me/proton/core/contact/data/api/ContactApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /contacts/v4/contacts/{id}` | get contact | – | – | `Code: int, Contact: {ID: str, Name: str, ContactEmails: →ContactEmailResource[], Cards: {Type: int, Data: str, Signature?: str}[]}` | **no** (web code) | `ContactApi.getContact` |
| `POST /contacts/v4/contacts` | create contacts | – | `Contacts: {Cards: {Type: int, Data: str, Signature?: str}[]}[], Overwrite: int, Labels: int` | `Responses: {Index: int, Response: {Code: int, Contact: →ContactResource}}[]` | **no** (web code) | `ContactApi.createContacts` |
| `GET /contacts/v4/contacts` | get contacts | Page, PageSize | – | `Total: int, Contacts: {ID: str, Name: str}[]` | **no** (web code) | `ContactApi.getContacts` |
| `GET /contacts/v4/contacts/emails` | get contact emails | Page, PageSize | – | `Total: int, ContactEmails: →ContactEmailResource[]` | **no** (web code) | `ContactApi.getContactEmails` |
| `PUT /contacts/v4/contacts/delete` | delete contacts | – | `IDs: str[]` | `Responses: {ID: str, Response: {Code: int, Error?: str}}[]` | **no** (web code) | `ContactApi.deleteContacts` |
| `PUT /contacts/v4/contacts/{id}` | update contact | – | `Cards: {Type: int, Data: str, Signature?: str}[]` | `Code: int, Contact: →ContactResource` | **no** (web code) | `ContactApi.updateContact` |

### LabelApi

Labels (bundled; no Drive screen found using it). `label/data/src/main/kotlin/me/proton/core/label/data/remote/LabelApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /core/v4/labels` | get labels | Type? | – | `Code: int, Labels: →LabelResource[]` | **no** (web code) | `LabelApi.getLabels` |
| `POST /core/v4/labels` | create label | – | `ParentID?: str, Name: str, Type: int, Color: str, Notify?: int, Expanded?: int, Sticky?: int` | `Code: int, Label: →LabelResource` | **no** (web code) | `LabelApi.createLabel` |
| `PUT /core/v4/labels/{id}` | update label | – | `ParentID?: str, Name: str, Color: str, Notify?: int, Expanded?: int, Sticky?: int` | `Code: int, Label: →LabelResource` | **no** (web code) | `LabelApi.updateLabel` |
| `DELETE /core/v4/labels/{id}` | delete label | – | – | `Code: int` | **no** (web code) | `LabelApi.deleteLabel` |

### PushApi

Push records (account recovery notifications). `push/data/src/main/kotlin/me/proton/core/push/data/remote/PushApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /core/v4/pushes/active` | get all pushes | – | – | `Pushes: {ID: str, ObjectID: str, Type: str}[]` | **no** | `PushApi.getAllPushes` |
| `DELETE /core/v4/pushes/{id}` | delete push | – | – | none read | **no** | `PushApi.deletePush` |

### ObservabilityApi

Metrics (observability). `observability/data/src/main/kotlin/me/proton/core/observability/data/api/ObservabilityApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `POST /data/v1/metrics` | post data metrics | – | `Metrics: {Name: str, Version: int, Timestamp: int, Data: JsonElement}[]` | `Code: int` | **no** | `ObservabilityApi.postDataMetrics`; headers: Priority: u=6 |

### TelemetryApi

Telemetry events. `telemetry/data/src/main/kotlin/me/proton/core/telemetry/data/api/TelemetryApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `POST /data/v1/stats/multiple` | post data metrics | – | `EventInfo: {MeasurementGroup: str, Event: str, Values: map, Dimensions: map}[]` | `Code: int` | **no** (web code) | `TelemetryApi.postDataMetrics` |

### ReportApi

Bug report form. `report/data/src/main/kotlin/me/proton/core/report/data/api/ReportApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `POST /reports/bug` | send bug report | – | `RequestBody` (raw) | `Code: int` | **no** | `ReportApi.sendBugReport` |

### PlansApi

Plans and subscription. `plan/data/src/main/kotlin/me/proton/core/plan/data/api/PlansApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /payments/v5/plans` | get dynamic plans | Vendor | – | `Code: int, DefaultCycle?: int, Plans: {Name?: str, State: int, Title: str, Decorations?: DynamicDecorationResource[], Description?: str, Entitlements?: DynamicEntitlementResource[], Features?: int, Instances?: {Cycle: int, Description: str, PeriodEnd: int, Price: {ID: str, Currency: str, Current: int, Default?: int}[], Vendors?: map of {ProductID: str, CustomerID?: str}}[], Layout?: str, ParentMetaPlanID?: str, Services?: int, Type?: int}[]` | **no** | `PlansApi.getDynamicPlans` |
| `POST /payments/v4/subscription` | create update subscription | – | `Currency: str, Cycle: int, PaymentToken?: str, Plans: map` | `Subscription: →SubscriptionItemResponse` | **no** | `PlansApi.createUpdateSubscription` |
| `POST /payments/v5/subscription` | create update subscription v5 | – | `Currency: str, Cycle: int, PaymentToken?: str, Plans: map` | `Subscription: →SubscriptionItemResponse` | **no** (web code) | `PlansApi.createUpdateSubscriptionV5` |
| `GET /payments/v4/subscription` | get current subscription | – | – | `Subscription: →SubscriptionItemResponse` | **no** (web code) | `PlansApi.getCurrentSubscription` |
| `GET /payments/v5/subscription` | get dynamic subscriptions | – | – | `Subscriptions: →DynamicSubscriptionResponse[], UpcomingSubscriptions?: →DynamicSubscriptionResponse[]` | **no** (web code) | `PlansApi.getDynamicSubscriptions` |
| `POST /payments/v4/subscription/check` | validate subscription | – | `Codes?: str[], Plans?: map, Currency?: str, Cycle: int` | `Amount: int, AmountDue: int, Proration: int, CouponDiscount: int, Credit: int, Currency: str, Cycle: int, Coupon?: {Code: str, Description: str}, Gift?: int` | **no** | `PlansApi.validateSubscription` |
| `POST /payments/v5/subscription/check` | validate subscription v5 | – | `Codes?: str[], Plans?: map, Currency?: str, Cycle: int` | `Amount: int, AmountDue: int, Proration: int, CouponDiscount: int, Credit: int, Currency: str, Cycle: int, Coupon?: {Code: str, Description: str}, Gift?: int` | **no** (web code) | `PlansApi.validateSubscriptionV5` |

### PaymentsApi

Payments: tokens, methods, status. `payment/data/src/main/kotlin/me/proton/core/payment/data/api/PaymentsApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `POST /payments/v4/tokens` | create payment token | – | `Amount?: int, Currency?: str, Payment?: {Type: str}, PaymentMethodID?: str` | `ApprovalURL?: str, Token: str, Status: int, ReturnHost?: str` | **no** | `PaymentsApi.createPaymentToken` |
| `POST /payments/v5/tokens` | create payment token v5 | – | `Amount?: int, Currency?: str, Payment?: {Type: str}, PaymentMethodID?: str` | `ApprovalURL?: str, Token: str, Status: int, ReturnHost?: str` | **no** (web code) | `PaymentsApi.createPaymentTokenV5` |
| `POST /payments/v5/tokens` | create omnichannel payment token | – | `Amount?: int, Currency?: str, Payment: {Type?: str, Details: {PackageName: str, ProductID: str, OrderID: str}}` | `ApprovalURL?: str, Token: str, Status: int, ReturnHost?: str` | **no** (web code) | `PaymentsApi.createOmnichannelPaymentToken` |
| `GET /payments/v4/status/{appVendor}` | payment status | – | – | `Card?: int, InApp?: int, Paypal?: int` | **no** | `PaymentsApi.paymentStatus` |
| `GET /payments/v5/status/{appVendor}` | payment status v5 | – | – | `VendorStates: {Card?: int, InApp?: int, Paypal?: int}` | **no** | `PaymentsApi.paymentStatusV5` |
| `GET /payments/v4/tokens/{token}` | get payment token status | – | – | `Status: int` | **no** | `PaymentsApi.getPaymentTokenStatus` |
| `GET /payments/v5/tokens/{token}` | get payment token status v5 | – | – | `Status: int` | **no** | `PaymentsApi.getPaymentTokenStatusV5` |
| `GET /payments/v4/methods` | get payment methods | – | – | `PaymentMethods: →PaymentMethod[]` | **no** | `PaymentsApi.getPaymentMethods` |
| `GET /payments/v5/methods` | get payment methods v5 | – | – | `PaymentMethods: →PaymentMethod[]` | **no** (web code) | `PaymentsApi.getPaymentMethodsV5` |

### AccountRecoveryApi

Account recovery (password reset grace period). `account-recovery/data/src/main/kotlin/me/proton/core/accountrecovery/data/api/AccountRecoveryApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `POST /account/v1/recovery/session` | start recovery | – | – | `Code: int` | **no** (web code) | `AccountRecoveryApi.startRecovery` |
| `POST /account/v1/recovery/session/abort` | cancel recovery attempt | – | `ClientEphemeral: str, ClientProof: str, SRPSession: str` | `Code: int, ServerProof: ServerProof` | **no** (web code) | `AccountRecoveryApi.cancelRecoveryAttempt` |
| `POST /account/v1/recovery/session/consume` | reset password | – | `KeySalt: str, UserKeys?: {PrivateKey: str, ID: str}[], Auth?: {Version: int, ModulusID: str, Salt: str, Verifier: str}` | `Code: int` | **no** (web code) | `AccountRecoveryApi.resetPassword` |

### PasswordPolicyApi

Password policy for sign up and change. `pass-validator/data/src/main/kotlin/me/proton/core/passvalidator/data/api/PasswordPolicyApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /auth/v4/password-policies` | get password policies | – | – | `PasswordPolicies: {PolicyName: str, State: int, RequirementMessage: str, ErrorMessage: str, Regex: str, HideIfValid: bool}[]` | **no** (web code) | `PasswordPolicyApi.getPasswordPolicies` |

### BaseRetrofitApi

Connectivity ping. `network/data/src/main/kotlin/me/proton/core/network/data/protonApi/BaseRetrofitApi.kt`

| Route | Feature | Query | Request body | Response | In inventory | Notes |
|---|---|---|---|---|:-:|---|
| `GET /tests/ping` | ping | – | – | none read | **no** (web code) | `BaseRetrofitApi.ping` |

Also in core but without a usable route in the public source: `NotificationApi.getAllNotifications` is declared with the placeholder path `TBD`, so notifications arrive only through the account event loop.

## 7. Calls that cannot be listed from open source

| Call | Why | Impact on a custom server |
|---|---|---|
| `PaymentsUfcApi.get(url)` and `.post(url, body)` | The URL is supplied at runtime by the closed library `me.proton.android.payment:payment:1.2.0` (plus `payment-billing-google`, `payment-ui`). The app only provides the HTTP transport (`HttpCapabilityImpl`) | Upgrade and subscription screens will call unknown `/payments/...` routes. Returning errors there only breaks in-app purchase |
| Google Play Billing | Google service, not Proton API | none |
| Unleash flags | `GET /feature/v2/frontend` returns all toggles; the app reads about 30 `Drive*` flags, listed in `FeatureFlagId.kt` | The server chooses legacy or SDK paths per operation by turning `DriveAndroidSDK*` flags on or off. With an empty toggle list the app uses the legacy routes for those operations |

## 8. Crypto and protocol details

Everything is OpenPGP through gopenpgp (the repo carries a combined `gopenpgp-v2-v3` build); the SDK binary uses the Rust crypto build. The server never needs to decrypt, but it must store and return these values unchanged and enforce the same shapes.

| Item | Android behaviour |
|---|---|
| Node keys | New OpenPGP key per file, folder, share and volume root, generated with user ID `Drive key <no-reply@proton.me>`, locked with a random 32-byte passphrase (base64). The passphrase is encrypted to the parent node key (or share key, or address key for a share) and signed with the user's address key: `NodeKey`, `NodePassphrase`, `NodePassphraseSignature`, `SignatureAddress` |
| Names | Encrypted to the parent key and signed (`Name`, `NameSignatureEmail`). Lookup hash `Hash` = HMAC-SHA256(parent `NodeHashKey`, clear name), hex. Max name length 255 |
| Hash key | Each folder and album has a `NodeHashKey`, random, encrypted and signed with the node key |
| File content | `ContentKeyPacket` (session key encrypted to node key) with `ContentKeyPacketSignature`. Content split in 4 MiB blocks, each block encrypted with the session key and carrying an encrypted signature; each block is identified by the SHA-256 of its encrypted bytes; the revision commit carries a `ManifestSignature` over the block hashes. Block-level details now live in the SDK, see the SDK inventory |
| Upload verification | Verification code from the `/verification` route is XORed with the start of each encrypted block to produce the per-block `Verifier.Token`. Can be turned off with flag `DriveUploadVerificationDisabled` |
| Extended attributes | `XAttr` is an encrypted, signed JSON: `Common{ModificationTime, Size, BlockSizes[], Digests{SHA1}}`, `Media{Width, Height, Duration}`, `Location{Latitude, Longitude}`, `Camera{CaptureTime, Device, Orientation, SubjectCoordinates{Top, Left, Bottom, Right}}` |
| Thumbnails | Type 1 default: max 512x512, 64 KiB. Type 2 photo: max 1920x1920, 1 MiB. Encrypted like a content block. WebP behind flag `DriveThumbnailWebP` |
| Photos | `ContentHash` is an HMAC-SHA256 with the parent hash key over the content SHA-1 digest (`GetContentHash`). Duplicate check sends name hashes. Tags are integers |
| Public links | Random URL password: 12 chars (base64 of 9 random bytes), optionally followed by a custom password (`Flags` bit 0 = custom, bit 1 = random; max custom length 50; max expiry 90 days). The share session key is encrypted with a bcrypt-salted form of the password (`SharePassphraseKeyPacket`, `SharePasswordSalt`), the password itself is encrypted to the creator's address key (`Password`), and an SRP verifier is uploaded (`SRPVerifier`, `SRPModulusID`, `UrlPasswordSalt`). Needs `GET /auth/v4/modulus` returning a modulus signed by the key the client trusts |
| Invitations | The share session key is re-encrypted to the invitee's public key (`KeyPacket`) and signed with signature context `drive.share-member.inviter` (critical). Accepting signs with `drive.share-member.member`; external invitations use `drive.share-member.external-invitation` |
| Login | SRP-6a with the Proton modulus (`/auth/v4/info`, `/auth/v4`), bcrypt key salts from `/core/v4/keys/salts` to derive the mailbox passphrase that unlocks user keys, then address keys through tokens. The SRP modulus must carry a valid signature from the modulus key hardcoded in the crypto library; a custom server must reuse Proton's published signed moduli or the library must be rebuilt with another key |
| Key transparency | The core key-transparency module is bundled. When it runs the client expects `/kt/v1/*` and signed key lists. I did not trace what activates it in Drive; a custom server should plan either to keep it inactive or to serve those five routes |
| Paging constants | API page size 150, listing page size 500, block page size 50, batch size 100, album add/remove batch 10 |
| Parallelism | 4 uploads per volume, 4 blocks per upload, 4 downloads, 6 blocks per download |
| Session identity | Sessions are per user; the SDK gets a persistent client UID from the app |

## 9. Shared types

**AddressDataResponse**: `Keys: {Flags: PublicAddressKeyFlags, PublicKey: str, Source?: int}[], SignedKeyList?: {Data?: str, Signature?: str, MinEpochID?: int, MaxEpochID?: int, ExpectedMinEpochID?: int}`

**AddressKeyResponse**: `ID: str, Version: int, Flags: int, PrivateKey: str, Token?: str, Signature?: str, Fingerprint?: str, Fingerprints?: str[], Activation?: str, Primary: int, Active: int`

**AddressResponse**: `ID: str, DomainID?: str, Email: str, Send: int, Receive: int, Status: int, Type: int, Order: int, DisplayName?: str, Signature?: str, HasKeys: int, Keys?: →AddressKeyResponse[], SignedKeyList?: {Data?: str, Signature?: str, MinEpochID?: int, MaxEpochID?: int, ExpectedMinEpochID?: int}`

**AuthenticationOptionsData**: `publicKey: →PublicKeyCredentialRequestOptionsResponse`

**ContactEmailResource**: `ID: str, Name: str, Email: str, Defaults: int, Order: int, ContactID: str, CanonicalEmail?: str, LabelIDs: str[], IsProton?: int, LastUsedTime: int`

**ContactResource**: `ID: str, Name: str, ContactEmails: →ContactEmailResource[]`

**DynamicSubscriptionResponse**: `Name?: str, Title: str, Description: str, ParentMetaPlanID?: str, Type?: int, Cycle?: int, CycleDescription?: str, Currency?: str, Amount?: int, Offer?: JsonElement, PeriodStart?: int, PeriodEnd?: int, CreateTime?: int, CouponCode?: str, Discount?: int, RenewDiscount?: int, RenewAmount?: int, Renew?: int, External?: int, Deeplink?: str, Decorations?: DynamicDecorationResource[], Entitlements?: DynamicEntitlementResource[], CustomerID?: str`

**Fido2Request**: `AuthenticationOptions: →AuthenticationOptionsData, ClientData: str, AuthenticatorData: str, Signature: str, CredentialID: UByteArray`

**Fido2Response**: `AuthenticationOptions?: →AuthenticationOptionsData, RegisteredKeys?: {AttestationFormat: str, CredentialID: UByteArray, Name: str}[]`

**LabelResource**: `ID: str, ParentID?: str, Name: str, Path?: str, Type: int, Color: str, Order: int, Notify?: int, Expanded?: int, Sticky?: int`

**LinkActiveRevisionDto**: `ID: str, CreateTime: int, Size: int, ManifestSignature: str, SignatureAddress?: str, State: int, Thumbnail: int, Photo?: {LinkID: str, CaptureTime: int, MainPhotoLinkID?: str, Hash: str, ContentHash?: str, Exif?: str, RelatedPhotosLinkIDs?: str[]}, Thumbnails: {ThumbnailID?: str, Type: int, Hash: str, Size: int}[], ChecksumVerified?: bool`

**LinkDto**: `LinkID: str, ParentLinkID?: str, Type: int, Name: str, NameSignatureEmail?: str, Hash: str, State: int, ExpirationTime?: int, Size: int, MIMEType: str, Attributes: int, Permissions: int, NodeKey: str, NodePassphrase: str, NodePassphraseSignature: str, SignatureAddress?: str, CreateTime: int, ModifyTime: int, Trashed?: int, Shared: int, NbUrls: int, ActiveUrls: int, UrlsExpired: int, FileProperties?: →LinkFilePropertiesDto, FolderProperties?: {NodeHashKey: str}, AlbumProperties?: {Locked: bool, CoverLinkID?: str, LastActivityTime: int, PhotoCount: int, NodeHashKey: str}, PhotoProperties?: {Tags?: int[], Albums?: {AlbumLinkID: str, Hash: str, ContentHash: str, AddedTime: int}[]}, XAttr?: str, SharingDetails?: {ShareID?: str, ShareUrl?: {ShareURLID: str, NumAccesses: int, ExpirationTime?: int}}, OwnedBy?: {Email?: str, Organization?: str}`

**LinkFilePropertiesDto**: `ContentKeyPacket: str, ContentKeyPacketSignature?: str, ActiveRevision: →LinkActiveRevisionDto`

**PaymentMethod**: `ID: str, Type: str, Details: →PaymentMethodDetails`

**PaymentMethodDetails**: `ExpMonth?: str, ExpYear?: str, Name?: str, Country?: str, ZIP?: str, Brand?: str, Last4?: str, BillingAgreementID?: str, Payer?: str`

**PlanResponse**: `ID?: str, Type: int, Cycle?: int, Name: str, Title: str, Currency?: str, Amount: int, MaxDomains: int, MaxAddresses: int, MaxCalendars: int, MaxSpace: int, MaxRewardsSpace?: int, MaxMembers: int, MaxVPN: int, Services?: int, Features: int, Quantity: int, MaxTier?: int, Pricing?: {1: int, 12: int, 24?: int}, DefaultPricing?: {1: int, 12: int, 24?: int}, Offers?: {Name: str, StartTime: int, EndTime?: int, Pricing: {1?: int, 12?: int, 24?: int}}[], State?: int, Vendors?: map of {Plans: map, CustomerID?: str}`

**PublicKeyCredentialRequestOptionsResponse**: `challenge: UByteArray, timeout?: ULong, rpId?: str, allowCredentials?: {type: str, id: UByteArray, transports?: str[]}[], userVerification?: str, extensions?: JsonObject`

**SecondFactorInfoResponse**: `Enabled: int, FIDO2: →Fido2Response`

**ShareUrlDto**: `ShareURLID: str, ShareID: str, Token: str, Name?: str, CreateTime: int, ExpirationTime?: int, LastAccessTime?: int, MaxAccesses?: int, NumAccesses?: int, CreatorEmail: str, Permissions: int, Flags: int, UrlPasswordSalt: str, SharePasswordSalt: str, SRPVerifier: str, SRPModulusID: str, Password: str, SharePassphraseKeyPacket: str, PublicUrl: str`

**SubscriptionItemResponse**: `ID: str, InvoiceID?: str, Cycle: int, PeriodStart: int, PeriodEnd: int, CouponCode?: str, Currency: str, Amount: int, Discount: int, RenewDiscount: int, RenewAmount: int, External?: int, Plans: →PlanResponse[], CustomerID?: str`

**UserKeyResponse**: `ID: str, Version: int, PrivateKey: str, Fingerprint?: str, Activation?: str, Primary: int, Active: int, RecoverySecret?: str, RecoverySecretSignature?: str`

**UserResponse**: `ID: str, Name?: str, UsedSpace: int, Currency: str, Credit: int, CreateTime: int, MaxSpace: int, MaxUpload: int, Type: int, Role: int, Private: int, Subscribed: int, Services: int, Delinquent: int, Email?: str, DisplayName?: str, AccountRecovery?: {State: int, StartTime: int, EndTime: int, UID: str, Reason?: int}, Keys: →UserKeyResponse[], Flags?: map, MaxBaseSpace?: int, MaxDriveSpace?: int, UsedBaseSpace?: int, UsedDriveSpace?: int`

**UserSettingsResponse**: `Email?: {Value?: str, Status: int, Notify: int, Reset: int}, Phone?: {Value?: str, Status: int, Notify: int, Reset: int}, Password: {Mode: int, ExpirationTime?: int}, 2FA?: {Enabled: int, Allowed: int, ExpirationTime?: int, RegisteredKeys?: {AttestationFormat: str, CredentialID: UByteArray, Name: str}[]}, News: int, Locale: str, LogAuth: int, Density: int, WeekStart: int, DateFormat: int, TimeFormat: int, EarlyAccess: int, DeviceRecovery: int, Telemetry: int, CrashReports: int, SessionAccountRecovery: int, Flags?: {EdmOptOut?: int}`

**VolumeDto**: `VolumeID: str, CreateTime?: int, UsedSpace: int, State: int, Share: {ShareID: str, LinkID: str}, Type: int`

## 10. Routes not in the SDK and web inventory

94 of the 202 Android routes are missing from `drive-api.txt` and `account-api.txt`. The last column says whether my own scan of the SDK source (C# and JS) or the web client source found the same route, which separates Android-only routes from routes the inventory simply has not picked up yet.

| Route | Used for | Section | Also seen in |
|---|---|---|---|
| `POST /account/v1/recovery/session` | start recovery | 6 | web code |
| `POST /account/v1/recovery/session/abort` | cancel recovery attempt | 6 | web code |
| `POST /account/v1/recovery/session/consume` | reset password | 6 | web code |
| `DELETE /auth/v4` | revoke session | 6 | SDK code |
| `POST /auth/v4` | perform login | 6 | SDK code |
| `POST /auth/v4/2fa` | perform second factor | 6 | SDK code, web code |
| `POST /auth/v4/credentialless` | perform login less | 6 | Android only |
| `GET /auth/v4/devices` | get devices | 6 | web code |
| `POST /auth/v4/devices` | create device | 6 | web code |
| `DELETE /auth/v4/devices/{deviceId}` | delete device | 6 | web code |
| `POST /auth/v4/devices/{deviceId}` | activate device | 6 | web code |
| `PUT /auth/v4/devices/{deviceId}/admin` | ping admin for help | 6 | web code |
| `POST /auth/v4/devices/{deviceId}/associate` | associate device | 6 | web code |
| `PUT /auth/v4/devices/{deviceId}/reject` | reject auth device | 6 | web code |
| `POST /auth/v4/info` | get auth info | 6 | SDK code, web code |
| `GET /auth/v4/modulus` | get random modulus | 6 | SDK code |
| `GET /auth/v4/password-policies` | get password policies | 6 | web code |
| `GET /auth/v4/scopes` | get scopes | 6 | SDK code |
| `POST /auth/v4/sessions/forks` | fork session | 6 | web code |
| `GET /contacts/v4/contacts` | get contacts | 6 | web code |
| `POST /contacts/v4/contacts` | create contacts | 6 | web code |
| `PUT /contacts/v4/contacts/delete` | delete contacts | 6 | web code |
| `GET /contacts/v4/contacts/emails` | get contact emails | 6 | web code |
| `GET /contacts/v4/contacts/{id}` | get contact | 6 | web code |
| `PUT /contacts/v4/contacts/{id}` | update contact | 6 | web code |
| `PUT /core/v4/addresses/order` | update order | 6 | web code |
| `POST /core/v4/addresses/setup` | create address | 6 | web code |
| `GET /core/v4/addresses/{id}` | get address | 6 | SDK code, web code |
| `PUT /core/v4/addresses/{id}` | update address | 6 | web code |
| `GET /core/v4/domains/available` | get available domains | 6 | Android only |
| `GET /core/v4/features` | get feature flags | 6 | web code |
| `PUT /core/v4/features/{id}/value` | put feature flag | 6 | web code |
| `GET /core/v4/keys` | get public address keys | 6 | Android only |
| `POST /core/v4/keys` | create address key old | 6 | web code |
| `POST /core/v4/keys/address` | create address key | 6 | web code |
| `PUT /core/v4/keys/private` | update private keys | 6 | web code |
| `POST /core/v4/keys/setup` | setup initial keys | 6 | web code |
| `GET /core/v4/keys/signedkeylist` | get sklat epoch | 6 | Android only |
| `GET /core/v4/keys/signedkeylists` | get skls after epoch | 6 | web code |
| `PUT /core/v4/keys/user/{userKeyId}` | reactivate keys | 6 | web code |
| `GET /core/v4/labels` | get labels | 6 | web code |
| `POST /core/v4/labels` | create label | 6 | web code |
| `DELETE /core/v4/labels/{id}` | delete label | 6 | web code |
| `PUT /core/v4/labels/{id}` | update label | 6 | web code |
| `GET /core/v4/members/devices/pending` | get pending member devices | 6 | web code |
| `GET /core/v4/members/me/unprivatize` | get unprivatization info | 6 | web code |
| `GET /core/v4/organizations` | get organization | 6 | web code |
| `GET /core/v4/organizations/keys` | get organization keys | 6 | web code |
| `GET /core/v4/organizations/keys/signature` | get organization signature | 6 | web code |
| `GET /core/v4/organizations/logo/{logoId}` | get organization logo | 6 | web code |
| `GET /core/v4/organizations/settings` | get organization settings | 6 | web code |
| `GET /core/v4/pushes/active` | get all pushes | 6 | Android only |
| `DELETE /core/v4/pushes/{id}` | delete push | 6 | Android only |
| `PUT /core/v4/settings/crashreports` | update crash reports | 6 | web code |
| `PUT /core/v4/settings/email` | update recovery email | 6 | web code |
| `PUT /core/v4/settings/password` | update login password | 6 | web code |
| `POST /core/v4/settings/recovery/secret` | set recovery secret | 6 | web code |
| `PUT /core/v4/settings/telemetry` | update telemetry | 6 | web code |
| `PUT /core/v4/settings/username` | set username | 6 | web code |
| `POST /core/v4/users` | create user | 6 | web code |
| `GET /core/v4/users/available` | username available | 6 | web code |
| `GET /core/v4/users/availableExternal` | external email available | 6 | web code |
| `POST /core/v4/users/external` | create external user | 6 | web code |
| `PUT /core/v4/users/lock` | lock password and locked scopes | 6 | web code |
| `PUT /core/v4/users/password` | unlock password scope | 6 | web code |
| `PUT /core/v4/users/unlock` | unlock locked scope | 6 | web code |
| `POST /core/v4/validate/email` | validate email | 6 | Android only |
| `POST /core/v4/validate/phone` | validate phone | 6 | Android only |
| `POST /data/v1/metrics` | post data metrics | 6 | Android only |
| `POST /data/v1/stats/multiple` | post data metrics | 6 | web code |
| `GET /feature/v2/frontend` | get unleash toggles | 6 | Android only |
| `GET /kt/v1/epochs` | get last epoch | 6 | Android only |
| `GET /kt/v1/epochs/{epochID}` | get epoch | 6 | Android only |
| `GET /kt/v1/epochs/{epochID}/proof/{email}` | get proof | 6 | Android only |
| `GET /kt/v1/verifiedepoch/{addressID}` | get verified epoch | 6 | Android only |
| `PUT /kt/v1/verifiedepoch/{addressID}` | upload verified epoch | 6 | Android only |
| `GET /payments/v4/methods` | get payment methods | 6 | Android only |
| `GET /payments/v4/status/{appVendor}` | payment status | 6 | Android only |
| `GET /payments/v4/subscription` | get current subscription | 6 | web code |
| `POST /payments/v4/subscription` | create update subscription | 6 | Android only |
| `POST /payments/v4/subscription/check` | validate subscription | 6 | Android only |
| `POST /payments/v4/tokens` | create payment token | 6 | Android only |
| `GET /payments/v4/tokens/{token}` | get payment token status | 6 | Android only |
| `GET /payments/v5/methods` | get payment methods v5 | 6 | web code |
| `GET /payments/v5/plans` | get dynamic plans | 6 | Android only |
| `GET /payments/v5/status/{appVendor}` | payment status v5 | 6 | Android only |
| `GET /payments/v5/subscription` | get dynamic subscriptions | 6 | web code |
| `POST /payments/v5/subscription` | create update subscription v5 | 6 | web code |
| `POST /payments/v5/subscription/check` | validate subscription v5 | 6 | web code |
| `POST /payments/v5/tokens` | create payment token v5 | 6 | web code |
| `GET /payments/v5/tokens/{token}` | get payment token status v5 | 6 | Android only |
| `POST /reports/bug` | send bug report | 6 | Android only |
| `GET /tests/ping` | ping | 6 | web code |
| `POST /vpn/v1/business/mdm-login` | perform login token mdm | 6 | Android only |

