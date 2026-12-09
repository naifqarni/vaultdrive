# Windows client API inventory

Every backend call made by the open-source Proton Drive Windows client, and what has to change to point it at this server.

## Sources and method

| Source | Version read |
|---|---|
| `ProtonDriveApps/windows-drive` | tag `3.1.0`, commit `123f65d8` (29 Oct 2026) |
| `ProtonDriveApps/sdk`, C# client | tag `cs/v0.32.1`, commit `99a87d66`. The Windows client pins NuGet package `Proton.Drive.Sdk` `0.32.1-rust` |
| This repository | `docs/inventory/drive-api.txt` and `account-api.txt` at commit `bf45e58` |

How the list was built:

1. The Windows client declares its own calls as Refit interfaces in `sync/cs/src/Proton.Drive.Sdk.Sync.Client`. All 59 route attributes were extracted with `grep` and each interface method was traced to its call sites.
2. Hand-built requests were found by searching for `HttpRequestMessage`, `HttpClient` use and URL literals (bug report, captcha page, Sentry, update feed).
3. File transfers go through the Drive SDK. Only four SDK entry points are called (`GetFileUploaderAsync`, `GetFileRevisionUploaderAsync`, `GetFileDownloaderAsync` and the photos `GetFileUploaderAsync`). Their call graphs were followed inside the SDK source at the pinned tag to list the routes they reach.
4. Request and response fields come from the C# contract classes, using the JSON names (`JsonPropertyName`), not the C# property names.

Nothing here was verified against a running client or a live server. It is a static read of the source.

## Coverage numbers

| | Count |
|---|---:|
| Distinct calls the client can make | 76 |
| of which declared natively in the Windows client | 62 |
| of which reached only through the Drive SDK | 14 |
| Calls with a fixed route (the other 2 go to block URLs handed out by the server) | 74 |
| Fixed routes already in this repository's inventory | 54 (73%) |
| Fixed routes missing from the inventory | 20 |
| Drive routes (`/drive/...`) in the inventory | 45 of 45 |
| Account, payments, telemetry and other non-Drive routes in the inventory | 9 of 29 |
| Declared in the client but never called | 2 (A9, D12) |

All Drive routes are already known. Every gap is outside `/drive`: sign-in aliases, payments, feature flags, contacts and reporting. The Windows client uses about a quarter of the 196 Drive routes in the inventory, and it still uses the older share-based routes (`/drive/shares/{shareID}/...`) for all metadata work.

`docs/inventory/windows-api.txt` holds the 74 fixed routes, one per line, for the coverage tool.

## Hosts and base URLs

Everything goes to one host. The base URLs are in `src/Proton.Drive.App/ProtonDrive.config.json`, section `DriveApi`:

| Config key | Default | Used by |
|---|---|---|
| `AuthBaseUrl` | `https://drive-api.proton.me/auth/` | A1 to A9 |
| `CoreBaseUrl` | `https://drive-api.proton.me/core/` | C1 to C13 |
| `PaymentsBaseUrl` | `https://drive-api.proton.me/payments/` | P1 to P3 |
| `ContactsBaseUrl` | `https://drive-api.proton.me/contacts/` | O1 |
| `FeatureBaseUrl` | `https://drive-api.proton.me/feature/` | O2 |
| `DataBaseUrl` | `https://drive-api.proton.me/data/` | O3, O4 |
| `DriveBaseUrl` | `https://drive-api.proton.me/drive/` | D1 to D33 |
| `DriveSdkBaseUrl` | `https://drive-api.proton.me/` | S1 to S14. The SDK appends `drive/` itself |

Other hosts in the client:

| Host | Purpose | Needed for a custom server |
|---|---|---|
| `proton.me/download/drive/windows/x64/v1/version.json` | Update feed (`Update.UpdateUrl`), then installer download with SHA-512 check | No. Leave it, or point it somewhere that returns no newer release |
| `account.proton.me`, `drive.proton.me`, `docs.proton.me`, `proton.me/support/...` | Links opened in the browser (`Urls` section): sign-up, password reset, upgrade, trash, albums, help | Only if those buttons should work |
| Block storage hosts | Not hard-coded. The server returns a full `BareURL` per block (S4, S11) | The server chooses them |
| `https://proton.me` | Constant `RedirectURI` value sent in A6 | No, it is only a field value |

## Headers

Sent on every request by the Windows client (`HttpRequestHeadersExtensions.AddApiRequestHeaders`):

| Header | Value |
|---|---|
| `x-pm-appversion` | `windows-drive@<version>`, for example `windows-drive@3.1.0` |
| `User-Agent` | `ProtonDrive/<version> (<Windows version info>)` |
| `Accept` | `application/vnd.protonmail.api+json` |
| `Accept-Language` | `en-US,en` |
| `x-pm-locale` | UI culture, for example `en-US` |

Added per request:

| Header | When |
|---|---|
| `x-pm-uid: <session UID>` and `Authorization: Bearer <access token>` | Every call marked "bearer" below (`AuthorizationHandler`) |
| `x-pm-human-verification-token-type: captcha` and `x-pm-human-verification-token: <token>` | On the retry after a captcha was solved |
| `x-pm-drive-sdk-version: <stack>@<sdk version>` | SDK calls only (S rows and the SDK's use of D13 and D27) |
| `pm-storage-token: <Token>` | Block upload and download (S5, S12) |

JSON bodies use PascalCase names and are sent with a known `Content-Length` (the client buffers bodies rather than using chunked encoding). Booleans in query strings are sent as `1` or `0`.

Behaviour the server's responses drive:

| Response | Client reaction |
|---|---|
| Any response with a `Date` header | Used as the clock for PGP signature and key validity checks. A server with a wrong clock will cause verification failures |
| HTTP 401 | One refresh attempt (A6), then the request is retried. A second 401 ends the session |
| HTTP 422 with `Code` 9001 and `Details{HumanVerificationToken, HumanVerificationMethods: ["captcha"]}` | Opens the captcha page (C12) and retries with the two human-verification headers |
| HTTP 429 with `Retry-After` | Honoured, capped at 10 minutes, and the endpoint is blocked client-side until then |
| HTTP 408, 429, 5xx | Retried with backoff: 3 times for account calls, 7 times for Drive calls, never for O1 to O4, D1, D32, D33 |
| `Code` 5002 or 5003 | App treats itself as outdated and stops talking to the API |
| `Code` 10002, 10003 | Session ended (account deleted or disabled) |

Success is `Code` 1000, or 1001 for batch answers with a `Responses` array. Other codes the client names explicitly: 2000, 2001, 2011, 2061, 2500 (already exists), 2501 (does not exist), 2503, 2511, 8002 (wrong credentials), 10013 (invalid refresh token), 22110, 33101 to 33104, 200001 and 200002 (quota), 200101 (device quota), 200300 (too many children), 200501 (invalid verification token), 200303, 202000.

## Calls

Legend: "bearer" means `x-pm-uid` plus `Authorization: Bearer`. A trailing `?` marks an optional field. Every JSON response also carries `Code` and, on failure, `Error`. "In inventory" compares method and path with `drive-api.txt` and `account-api.txt`.

### Sign-in and session (`/auth`)

| # | Method | Path | Auth | Request | Response (besides `Code`) | Used for | In inventory |
|---|---|---|---|---|---|---|---|
| A1 | POST | `auth/v4/sessions` | none | empty body | UID, AccessToken, RefreshToken, Scopes[] | First step of password sign-in: opens an unauthenticated session. `AuthenticationService.AuthenticateWithPasswordAsync` | yes |
| A2 | POST | `auth/v4/info` | bearer (unauth session) | Username | Modulus (PGP cleartext-signed, base64 modulus inside), ServerEphemeral (base64), Version, Salt (base64), SRPSession | SRP parameters for sign-in | no |
| A3 | POST | `auth/v4` | bearer (unauth session) | Username, ClientEphemeral, ClientProof, SRPSession | UID, AccessToken, RefreshToken, Scopes[], UserID, ServerProof, PasswordMode(1 single,2 dual), 2FA?{Methods (flags: 1 TOTP, 2 FIDO2), Fido2?{AuthenticationOptions}} as named in the contract class; wire names not confirmed | SRP sign-in. Client verifies ServerProof and aborts if it is wrong | no |
| A4 | POST | `auth/v4/2fa` | bearer | TwoFactorCode? or FIDO2{AuthenticationOptions, ClientData, AuthenticatorData, Signature, CredentialID[]} | Scopes[] | Second factor (TOTP or security key via Windows WebAuthn) | no |
| A5 | GET | `auth/v4/scopes` | bearer | none | Scopes[] | On app start with a stored session, checks it is still valid and has the `full` scope | no |
| A6 | POST | `auth/v4/refresh` | explicit `x-pm-uid` + `Authorization: Bearer <old access token>` | RefreshToken, ResponseType="token", GrantType="refresh_token", RedirectURI="https://proton.me" | UID, AccessToken, RefreshToken, Scopes[], RefreshCounter | Automatic token refresh after any 401 outside `/auth/v4` (and for `/auth/v4/scopes`) | yes |
| A7 | DELETE | `auth/v4` | explicit `x-pm-uid` + bearer | none | Code | Sign-out | no |
| A8 | POST | `auth/v4/sessions/forks` | bearer | ChildClientID, Independent (0), Payload?, UserCode? | Selector | Opens account web pages already signed in: appends `#selector=<Selector>` to the web URL. `ForkingSessionUrlOpener` | other method |
| A9 | DELETE | `auth/v4/sessions/forks/{id}` | bearer | none | Code | Declared in `IAuthenticationSessionApiClient` but never called | other method |

### Account (`/core`)

| # | Method | Path | Auth | Request | Response (besides `Code`) | Used for | In inventory |
|---|---|---|---|---|---|---|---|
| C1 | GET | `core/v4/users` | bearer | none | User{ID, Name?, DisplayName?, Email, Type(1 Proton,2 managed,3 external,4 credentialless), UsedSpace, UsedDriveSpace, ProductUsedSpace{Calendar, Contact, Drive, Mail, Pass}, MaxSpace, MaxDriveSpace, Private, Subscribed, Services, Delinquent(0-4), Keys[]{ID, Active, Primary, Version, PrivateKey, Fingerprint}, Currency} | Account info, quota, user keys. Polled every 5 min and before uploads (free space check) | yes |
| C2 | GET | `core/v4/organizations` | bearer | none | Organization{Name?, DisplayName?, PlanName?} | Plan/organisation name shown in account view | no |
| C3 | GET | `core/v4/addresses` | bearer | none | Addresses[]{ID, Email, Status(0 disabled,1 enabled,2 deleting), Order, Keys[]{ID, Version, PrivateKey, Token?, Signature?, Primary, Active, Flags}} | Address keys used to sign and to unlock share keys. `AddressKeyProvider` | yes |
| C4 | GET | `core/v4/keys/all` | bearer | query: InternalOnly=1, Email | Address{Keys[]{Flags(1 not compromised,2 not obsolete), PublicKey}}, CatchAll?, Unverified?, Warnings[], ProtonMX, IsProton | Public keys of other users, to verify signatures on shared items | yes |
| C5 | GET | `core/v4/keys/salts` | bearer | none | KeySalts[]{ID, KeySalt?} | Derives key passphrases from the password right after sign-in | yes |
| C6 | GET | `core/v4/settings` | bearer | none | UserSettings{Telemetry, CrashReports, News (bit 14 = in-app notifications)} | Decides whether telemetry, crash reports and offers are allowed | yes |
| C7 | GET | `core/v4/events/latest` | bearer | none | EventID | Start anchor of the account event loop | yes |
| C8 | GET | `core/v5/events/{id}` | bearer | none | EventID, More, Refresh(0,1,2,255), Addresses[]{Action, ID}, User?, Organization?, Subscription?, UserSettings?, UsedSpace?, UsedDriveSpace?, ProductUsedSpace? | Account event loop (user, address, subscription, quota changes) | yes |
| C9 | GET | `core/v4/features/{id}` | bearer | none | Feature{Code, Type, Value} | Legacy feature flags, only used for promotional offers (`OfferService`) | no |
| C10 | POST | `core/v4/reports/tls` | none | date-time, hostname, port, validated-certificate-chain[], known-pins[] | Code | Sent when a certificate fails the pin check. This client itself does not enforce pinning | no |
| C11 | POST | `core/v4/reports/bug` | bearer | multipart/form-data fields: OS, OSVersion, Client, ClientVersion, ClientType, Title, Description, Username, Email, plus file attachments | Code | "Report a problem" dialog. Hand-built request in `BugReportClient`, not Refit | no |
| C12 | GET | `core/v4/captcha` | none (loaded in WebView2) | query: Token | HTML page that posts the solved captcha token back to the host | Human verification. Triggered by HTTP 422 with Code 9001 and `Details.HumanVerificationToken` | no |
| C13 | POST | `core/v4/reports/sentry/api/{id}/envelope` | Sentry DSN key in `X-Sentry-Auth` | Sentry envelope | Sentry response | Crash/error reports. DSN is `https://<key>@<CoreBaseUrl host>/core/v4/reports/sentry/3`; exact sub-path is chosen by the Sentry SDK | no |

### Payments (`/payments`)

| # | Method | Path | Auth | Request | Response (besides `Code`) | Used for | In inventory |
|---|---|---|---|---|---|---|---|
| P1 | GET | `payments/v4/plans/default` | bearer | none | Plans{Type, Name?, Title?} | Name of the free plan for the account view | no |
| P2 | GET | `payments/v4/subscription` | bearer | none | Subscription{ID?, InvoiceID?, External(0 Proton,1 App Store,2 Play Store), CouponCode?, Cycle, PeriodStart, PeriodEnd, Plans[]{Type, Name?, Title?}} | Current plan, upgrade prompts | no |
| P3 | GET | `payments/v4/subscription/latest` | bearer | none | LastSubscriptionEnd? | Offer eligibility (was the user subscribed before) | no |

### Contacts, feature flags, telemetry

| # | Method | Path | Auth | Request | Response (besides `Code`) | Used for | In inventory |
|---|---|---|---|---|---|---|---|
| O1 | GET | `contacts/v4/emails` | bearer | none | ContactEmails[]{Name, Email}, Total | Shows display names of people who shared items | no |
| O2 | GET | `feature/v2/frontend` | bearer | none | toggles[]{name, enabled} | Unleash-style feature flags, refreshed every 10 min. See flag list below | no |
| O3 | POST | `data/v1/stats/multiple` | bearer | EventInfo[]{MeasurementGroup, Event, Values{}, Dimensions{}} | Code | Usage telemetry, every 30 min | no |
| O4 | POST | `data/v1/metrics` | bearer | Metrics[]{Name, Version, Timestamp, Data{Value, Labels{}}} | Code | Observability metrics, every 10 s when there is something to send | no |

### Drive, declared in the Windows client (`/drive`)

| # | Method | Path | Auth | Request | Response (besides `Code`) | Used for | In inventory |
|---|---|---|---|---|---|---|---|
| D1 | GET | `drive/me/active` | bearer | none | Active (0/1) | Asks whether the user is an active Drive user, every 6 h | yes |
| D2 | GET | `drive/volumes` | bearer | none | Volumes[]{VolumeID, UsedSpace, State(1 active,3 locked), Type(1 main,2 photo), Share{ShareID, LinkID}} | Finds the main and photo volumes at start-up | yes |
| D3 | GET | `drive/volumes/{id}` | bearer | none | Volume{same fields as above} | Volume state checks during setup and device creation | yes |
| D4 | POST | `drive/volumes` | bearer | AddressID, AddressKeyID, ShareKey, SharePassphrase, SharePassphraseSignature, FolderName, FolderKey, FolderPassphrase, FolderPassphraseSignature, FolderHashKey | Volume{...} | Creates the main volume on first run of a new account | yes |
| D5 | POST | `drive/photos/volumes` | bearer | Share{AddressID, AddressKeyID, Key, Passphrase, PassphraseSignature}, Link{NodeKey, NodePassphrase, NodePassphraseSignature, NodeHashKey, Name} | Volume{...} | Creates the photo volume on first photo import | yes |
| D6 | GET | `drive/volumes/{id}/events/latest` | bearer | none | EventID | Start anchor of the per-volume event loop | yes |
| D7 | GET | `drive/volumes/{id}/events/{id}` | bearer | none | EventID, Events[]{EventID, EventType(0 delete,1 create,2 update,3 update metadata), CreateTime, Link{...}, ContextShareID?, FromContextShareID?}, More, Refresh | Remote change detection for sync, every 90 s (own volume) or 10 min (other volumes). Note this is the v1 path, not `v2/volumes/.../events` | yes |
| D8 | GET | `drive/devices` | bearer | none | Devices[]{Device{DeviceID, VolumeID, Type(1 Windows,2 macOS), SyncState}, Share{ShareID, LinkID, Name}} | Lists computers (this one and "Other computers") | yes |
| D9 | POST | `drive/devices` | bearer | Device{VolumeID, Type, SyncState}, Share{AddressID, AddressKeyID, Key, Passphrase, PassphraseSignature}, Link{NodeKey, NodePassphrase, NodePassphraseSignature, NodeHashKey, Name} | Device{DeviceID, ShareID, LinkID} | Registers this computer on first sync-folder setup | yes |
| D10 | PUT | `drive/devices/{id}` | bearer | Device{SyncState?}, Share{Name?} | Code | Enables/disables sync state. Sends empty legacy `Share.Name`; the real rename goes through D22 | yes |
| D11 | DELETE | `drive/devices/{id}` | bearer | none | Code | Removes a computer | yes |
| D12 | GET | `drive/shares` | bearer | none | Shares[]{ShareID, Type(1 main,2 standard,3 device,4 photos), State, LinkID, VolumeID, Creator?, Flags, Locked, VolumeSoftDeleted} | Declared in `IShareApiClient` but never called | yes |
| D13 | GET | `drive/shares/{id}` | bearer | none | ShareID, VolumeID, Type, State, LinkType, LinkID, Creator, Locked, Key, Passphrase, PassphraseSignature, AddressID?, AddressKeyID?, Memberships[]{MemberID, ShareID, AddressID, Inviter, CreateTime, Permissions(2 write,4 read), State, KeyPacket, Unlockable?} | Share key bootstrap for every sync root. Also called by the SDK (`ShareOperations.GetShareAsync`) | yes |
| D14 | DELETE | `drive/shares/{id}` | bearer | none | Code | Deletes a device's share during teardown of a sync folder | yes |
| D15 | GET | `drive/v2/sharedwithme` | bearer | query: AnchorID? | Links[]{VolumeID, ShareID, LinkID, ShareTargetType(0 root,1 folder,2 file,3 album,4 photo,5 Proton vendor)}, AnchorID?, More | "Shared with me" list and sync | yes |
| D16 | DELETE | `drive/v2/shares/{id}/members/{id}` | bearer | none | Code | "Remove me" from an item shared with the user | yes |
| D17 | GET | `drive/shares/{id}/events/latest` | bearer | none | EventID | Legacy per-share event anchor, still used until the account is migrated to volume events | yes |
| D18 | GET | `drive/shares/{id}/events/{id}` | bearer | none | same as D7 | Legacy per-share event loop | yes |
| D19 | POST | `drive/shares/{id}/links/fetch_metadata` | bearer | LinkIDs[] | Links[]{Link}, Parents[]{Link} | Batch metadata fetch before multi-item moves and for file metadata | yes |
| D20 | GET | `drive/shares/{id}/links/{id}` | bearer | none | Link{...} (full shape below) | Single node metadata. The most frequent call; made before every move, rename, delete, upload and download | yes |
| D21 | PUT | `drive/shares/{id}/links/{id}/move` | bearer | ParentLinkID, NodePassphrase, NodePassphraseSignature?, SignatureEmail?, Name, Hash, NameSignatureEmail, OriginalHash? | Code | Move (and move+rename) of a file or folder | yes |
| D22 | PUT | `drive/shares/{id}/links/{id}/rename` | bearer | Name, Hash, NameSignatureEmail, MIMEType?, OriginalHash? | Code | Rename of a file, folder or device root | yes |
| D23 | GET | `drive/shares/{id}/folders/{id}/children` | bearer | query: Page, PageSize, ShowAll (0/1) | Links[]{Link} | Folder listing for initial sync and full re-scan. Offset paging, not anchor paging | yes |
| D24 | POST | `drive/shares/{id}/folders` | bearer | Name, ParentLinkID, Hash, NodePassphrase, NodePassphraseSignature, SignatureAddress, NodeKey, NodeHashKey | Folder{ID} | Create folder | yes |
| D25 | POST | `drive/shares/{id}/folders/{id}/trash_multiple` | bearer | LinkIDs[] | Code 1001, Responses[]{LinkID, Response{Code, Error?}} | Delete in the sync folder moves the remote item to trash. Path carries the parent folder ID | yes |
| D26 | DELETE | `drive/shares/{id}/files/{id}/revisions/{id}` | bearer | none | Code | Cleans up a failed/abandoned draft revision | yes |
| D27 | POST | `drive/v2/volumes/{id}/links` | bearer | LinkIDs[] | Links[]{Link{LinkID, Type, ParentLinkID, State, CreateTime, ModifyTime, TrashTime?, Name, NameHash, NodeKey, NodePassphrase, NodePassphraseSignature?, SignatureEmail?, NameSignatureEmail?}, Folder?{NodeHashKey, XAttr?}, File?{MediaType, TotalEncryptedSize, ContentKeyPacket, ContentKeyPacketSignature?, ActiveRevision{RevisionID, CreateTime, EncryptedSize, ChecksumVerified?, ManifestSignature?, XAttr?, Thumbnails[], SignatureEmail?}}, Photo?, Album?{Locked, LastActivityTime, PhotoCount, NodeHashKey}, Sharing?{ShareID, ShareURLID?}, Membership?} | Native: album details for photo import. SDK: node metadata and keys for every upload and download | yes |
| D28 | GET | `drive/photos/volumes/{id}/albums` | bearer | query: AnchorID? | Albums[]{Locked, LastActivityTime, PhotoCount, LinkID, VolumeID, ShareID?}, AnchorID?, More | Photo import: finds existing albums to avoid duplicates | yes |
| D29 | POST | `drive/photos/volumes/{id}/albums` | bearer | Locked, Link{Name, Hash, NodePassphrase, NodePassphraseSignature, SignatureEmail, NodeKey, NodeHashKey} | Album{Link{LinkID}} | Photo import: creates an album per imported folder | yes |
| D30 | POST | `drive/photos/volumes/{id}/albums/{id}/add-multiple` | bearer | AlbumData[]{LinkID, Hash, Name, NameSignatureEmail, NodePassphrase, ContentHash} | Responses[]{LinkID, Response{Code, Error?, Details{NewLinkID?}}} | Photo import: adds uploaded photos to the album | yes |
| D31 | POST | `drive/volumes/{id}/photos/duplicates` | bearer | NameHashes[] | DuplicateHashes[]{Hash?, ContentHash?, LinkState?, ClientUID?, LinkID?, RevisionID?} | Photo import: skips photos already uploaded | yes |
| D32 | GET | `drive/health/hash-check` | bearer | query: ClientUID | Check (0/1) | File consistency guard: asks whether this install must re-verify its files | yes |
| D33 | POST | `drive/health/hash-check` | bearer | ClientUID, InspectedItemCount, RefreshedItemCount, FailedItemCount, State(1 ongoing,2 finished,3 failed) | Code | File consistency guard progress report | yes |

### Drive, reached through the SDK (`/drive`)

These are made by `Proton.Drive.Sdk` on behalf of the Windows client. The SDK contains many more routes, but the Windows client never reaches them because it only uses the SDK for transfers.

| # | Method | Path | Auth | Request | Response (besides `Code`) | Used for | In inventory |
|---|---|---|---|---|---|---|---|
| S1 | POST | `drive/v2/volumes/{id}/files` | bearer | Name, Hash, ParentLinkID, NodePassphrase, NodePassphraseSignature, NodeKey, MIMEType, ContentKeyPacket, ContentKeyPacketSignature, SignatureAddress, ClientUID?, IntendedUploadSize? | File{ID, RevisionID}. On name clash: Code 2500 with Details{ConflictLinkID, ConflictRevisionID?, ConflictDraftRevisionID?, ConflictDraftClientUID?} | Upload of a new file (creates the draft) | yes |
| S2 | POST | `drive/v2/volumes/{id}/files/{id}/revisions` | bearer | CurrentRevisionID, ClientUID?, IntendedUploadSize? | Revision{ID}. Conflict details as in S1 | Upload of a new version of an existing file | yes |
| S3 | GET | `drive/v2/volumes/{id}/links/{id}/revisions/{id}/verification` | bearer | none | VerificationCode (base64, 32 bytes), ContentKeyPacket | Upload verification input, fetched once per revision | yes |
| S4 | POST | `drive/blocks` | bearer | AddressID, VolumeID, LinkID, RevisionID, BlockList[]{Index, Size, EncSignature, Hash, Verifier{Token}}, ThumbnailList[]{Size, Type(1 thumbnail,2 preview), Hash} | UploadLinks[]{BareURL, Token}, ThumbnailLinks[]{BareURL, Token, ThumbnailType} | Requests upload URLs for a batch of encrypted blocks | yes |
| S5 | POST | `BareURL` returned by the API | header `pm-storage-token: <Token>`, plus bearer and `x-pm-uid` | multipart/form-data, one part named `Block` (filename `blob`, application/octet-stream) | Code | Uploads one encrypted block or thumbnail to the URL from S4 | n/a |
| S6 | PUT | `drive/v2/volumes/{id}/files/{id}/revisions/{id}` | bearer | ManifestSignature, SignatureAddress, ChecksumVerified, XAttr?, Photo?{CaptureTime, ContentHash, MainPhotoLinkID?, Tags[]} | Code | Commits the revision (draft becomes active) | yes |
| S7 | DELETE | `drive/v2/volumes/{id}/files/{id}/revisions/{id}` | bearer | none | Code | Deletes the draft revision when an upload of a new version fails | yes |
| S8 | POST | `drive/v2/volumes/{id}/delete_multiple` | bearer | LinkIDs[] | Code 1001, Responses[]{LinkID, Response} | Deletes the draft file when a new-file upload fails, or a stale conflicting draft | yes |
| S9 | POST | `drive/v2/volumes/{id}/files/small` | bearer | multipart/form-data parts: `Metadata` (JSON: Name, NameHash, ParentLinkID, NodePassphrase, NodePassphraseSignature, NodeKey, MIMEType, ContentKeyPacket, ContentKeyPacketSignature?, ManifestSignature, ChecksumVerified, SignatureEmail?, ContentBlockEncSignature?, ContentBlockVerificationToken?, XAttr?, Photo?), `ContentBlock`?, `ThumbnailBlockType_<n>`* | LinkID, RevisionID | One-request upload of a new file under ~116 KiB. Only when flag `DriveSmallFileUpload` is on | yes |
| S10 | POST | `drive/v2/volumes/{id}/files/{id}/revisions/small` | bearer | multipart/form-data parts: `Metadata` (JSON: CurrentRevisionID, ManifestSignature, ChecksumVerified, SignatureEmail?, ContentBlockEncSignature?, ContentBlockVerificationToken?, XAttr?), `ContentBlock`?, `ThumbnailBlockType_<n>`* | LinkID, RevisionID | One-request upload of a small new version. Same flag | yes |
| S11 | GET | `drive/v2/volumes/{id}/files/{id}/revisions/{id}` | bearer | query: FromBlockIndex?, PageSize? (10), NoBlockUrls (0/1) | Revision{ID, ClientUID?, CreateTime, Size, ManifestSignature?, SignatureEmail?, State(0 draft,1 active,2 obsolete), XAttr?, Thumbnails[]{ThumbnailID, Type, Hash, Size}, Blocks[]{Index, BareURL, Token}} | Download: block list, paged 10 blocks at a time. Also used to resume an upload | yes |
| S12 | GET | `BareURL` returned by the API | header `pm-storage-token: <Token>` | none | raw encrypted block bytes | Download of one block | n/a |
| S13 | GET | `drive/volumes/{id}/links/{id}/context` | bearer | none | ContextShareID | Finds which share (and so which address key) signs an upload | yes |
| S14 | GET | `drive/v2/shares/photos` | bearer | none | Volume{VolumeID, UsedSpace}, Share{ShareID, CreatorEmail, Key, Passphrase, PassphraseSignature, AddressID}, Link{Link{...}, Folder{NodeHashKey}} | Photo import: locates the photo root before uploading | yes |

### Routes missing from this repository's inventory

| # | Route | In inventory |
|---|---|---|
| A2 | `POST /auth/v4/info` | no |
| A3 | `POST /auth/v4` | no |
| A4 | `POST /auth/v4/2fa` | no |
| A5 | `GET /auth/v4/scopes` | no |
| A7 | `DELETE /auth/v4` | no |
| A8 | `POST /auth/v4/sessions/forks` | other method |
| A9 | `DELETE /auth/v4/sessions/forks/{id}` | other method |
| C2 | `GET /core/v4/organizations` | no |
| C9 | `GET /core/v4/features/{id}` | no |
| C10 | `POST /core/v4/reports/tls` | no |
| C11 | `POST /core/v4/reports/bug` | no |
| C12 | `GET /core/v4/captcha` | no |
| C13 | `POST /core/v4/reports/sentry/api/{id}/envelope` | no |
| P1 | `GET /payments/v4/plans/default` | no |
| P2 | `GET /payments/v4/subscription` | no |
| P3 | `GET /payments/v4/subscription/latest` | no |
| O1 | `GET /contacts/v4/emails` | no |
| O2 | `GET /feature/v2/frontend` | no |
| O3 | `POST /data/v1/stats/multiple` | no |
| O4 | `POST /data/v1/metrics` | no |

Notes on these:

- **A2, A3, A5, A7** are the same operations the web client calls through other paths. The inventory has `POST /core/v4/auth/info`, `POST /core/v4/auth` and `DELETE /core/v4/auth`; the Windows client calls `POST /auth/v4/info`, `POST /auth/v4`, `DELETE /auth/v4` and `GET /auth/v4/scopes`. The server needs both spellings.
- **A4** is the second-factor step. It is only called for accounts with two-factor sign-in.
- **A8** is `POST /auth/v4/sessions/forks`. The inventory only has the `GET` forms used by the receiving side.
- **C12** returns an HTML page, not JSON. It can be left out if the server never answers with code 9001.
- **C10, C13, O3, O4** are reporting. The client ignores failures on all four, so a stub that returns `{"Code":1000}` is enough. C13 can also be switched off by the user setting `CrashReports` in C6.
- **P1 to P3, C2, C9, O1** feed the account view, upgrade prompts and offers. The app keeps working when they fail, but the account panel will show errors or blanks, so stubs with plausible data are better.
- **O2** matters. Flags that are absent count as off. See the flag list below.

## What each feature needs

| Feature | Calls, in order |
|---|---|
| Password sign-in | A1, A2, A3, (A4 if two-factor), C5, C1, C3 |
| Start with a stored session | A5, C1, C3, then C7 and the Drive bootstrap |
| Drive bootstrap | D2 (D4 if no main volume), D13, D20, D8 (D9 on first run), O2, C6, P2, C2 |
| Remote change detection | D6 then D7 in a loop per volume; D17 and D18 for accounts not yet on volume events; C7 then C8 for the account |
| Initial listing of a synced folder | D23 paged, D20 |
| Create folder | D20 (parent), D24 |
| Rename, move | D20, then D22 or D21. Multi-item moves use D19 first |
| Delete locally | D20, D25 (trash, not permanent delete) |
| Upload a new file | D20, D27, D13, S13, C1 (free space), S1, S3, then per batch S4 and S5, then S6. On failure S8 |
| Upload a new version | D20, D27, D13, S13, S2, S3, S4, S5, S6. On failure S7 or D26 |
| Small file upload (flag on) | D20, D27, S13, then a single S9 or S10 |
| Download or hydrate a placeholder | D20, D27, D13, S11 paged, S12 per block |
| Shared with me | D15, D13, D20, O1, C4; "remove me" is D16 |
| Other computers | D8, D13, D20; rename D22; remove D11 and D14 |
| Photo import | D2 (D5 if no photo volume), S14, D31, upload as above with `Photo` in S6, D28, D27, D29, D30 |
| Open account pages in the browser | A8 |
| Report a problem | C11 |
| Sign out | A7 |

## Link shape returned by the share-based routes

D19, D20, D23 and the events in D7 and D18 all return the older link shape:

```
Link {
  LinkID, ParentLinkID?, Type (1 folder, 2 file, 3 album),
  Name, NameSignatureEmail?, Hash?, State (0 draft, 1 active, 2 trashed, 3 deleted, 4 restoring),
  MIMEType?, Attributes, NodeKey, NodePassphrase, NodePassphraseSignature, SignatureEmail?,
  CreateTime, ModifyTime, Trashed?,
  FileProperties? { ContentKeyPacket (base64), ContentKeyPacketSignature?,
                    ActiveRevision? { ID, CreateTime, Size, SignatureEmail?, ChecksumVerified,
                                      ManifestSignature, State, Thumbnails[] { ThumbnailID, Type, Size } } },
  FolderProperties? { NodeHashKey },
  AlbumProperties? { Locked, NodeHashKey, LastActivityTime, PhotoCount, CoverLinkID? },
  SharingDetails? { ShareID },
  XAttr?
}
```

This differs from the newer shape in D27 (`Link`, `Folder`, `File`, `Photo`, `Album`, `Sharing`, `Membership` as siblings; `NameHash` instead of `Hash`; `TrashTime` instead of `Trashed`). The server has to serve both shapes for the same nodes.

## Feature flags read from O2

The client looks for these names in `toggles[]`. Missing means disabled.

`DriveAlbumsDisabled`, `DriveCryptoEncryptBlocksWithPgpAead`, `DriveCryptoEncryptBlocksWithPgpAeadDisabled`, `DriveDownloadVerificationDisabled`, `DrivePhotosUploadDisabled`, `DriveSmallFileUpload`, `DriveSharingDisabled`, `DriveSharingEditingDisabled`, `DriveUploadVerificationDisabled`, `DriveWindowsBulkDeletionSquashingDisabled`, `DriveWindowsDeviceEventHandlingDisabled`, `DriveWindowsFileConsistencyGuard`, `DriveWindowsFileConsistencyGuardDownloadWave1`, `DriveWindowsFileConsistencyGuardDownloadWave2`, `DriveWindowsFileConsistencyGuardSanitization`, `DriveWindowsForceMigrationToVolumeEvents`, `DriveWindowsOffers`, `DriveWindowsOffersSystemNotificationPopup`, `DriveWindowsStorageOptimizationDisabled`, `DriveWindowsTwoPassUpdateDetectionDisabled`.

Useful consequences for a first server:

- Leave `DriveSmallFileUpload` off and S9 and S10 are never called.
- Turn `DriveWindowsForceMigrationToVolumeEvents` on and the legacy share events (D17, D18) should not be needed. This is an inference from the flag name and was not traced to the end.
- Leave `DriveWindowsFileConsistencyGuard` off and D32 and D33 stay quiet.
- Leave `DriveWindowsOffers` off and C9 and P3 are not used for offers.

## Protocol and cryptography details

### SRP sign-in

- Library: `Proton.Cryptography.Srp` (the .NET wrapper over Proton's Go crypto).
- Flow: A1 gives an unauthenticated session. A2 returns `Modulus`, `ServerEphemeral`, `Salt`, `Version`, `SRPSession`. The client computes the handshake with a fixed 2048-bit length and sends `ClientEphemeral`, `ClientProof`, `SRPSession` in A3.
- The client checks `ServerProof` from A3 and abandons the session if it does not match. The server must compute a correct proof.
- **The modulus must be signed by Proton.** `SrpClientFactory` passes `SrpClient.GetDefaultModulusVerificationKey()`, a public key compiled into the library, and the `Modulus` field must be a PGP cleartext-signed message that verifies against it. A custom server cannot sign new moduli. The options are to serve a modulus that Proton has already signed (the signature covers only the modulus, so a published one can be reused for every account) or to rebuild the client with a different verification key. This is the one place where configuration alone may not be enough, and it needs to be tested first.
- `PasswordMode` 2 (separate mailbox password) makes the client ask for a second password before deriving key passphrases.
- After two-factor sign-in the client requires the `full` scope in `Scopes`.

### Key passphrases and account keys

- C5 returns one salt per key. The passphrase is `bcrypt(password, salt)` in Proton's variant, with the first 29 characters of the output (algorithm, cost, salt) removed (`CryptographyService.DeriveSecretFromPassword`).
- User keys (C1 `Keys[].PrivateKey`) are armored and unlocked with that passphrase.
- Address keys (C3) use the token scheme: `Token` is a PGP message encrypted to the user key and `Signature` is a detached signature over it; the decrypted token is the passphrase for the address key. Keys with no `Token` fall back to the password-derived passphrase.
- The password itself is not kept. The session (`UID`, tokens, scopes) and the derived key passphrases are stored in `Session.json` and `KeyPassphrases.json`, protected with Windows DPAPI.

### Drive key hierarchy, as this client builds it

| Item | How it is made |
|---|---|
| Share or node key | New PGP key, user ID `Drive key <no-reply@proton.me>`, default algorithm of the library |
| Key passphrase | 32 random bytes, base64 encoded, encrypted to the parent key (address key for a root share, share key for a root folder, parent node key otherwise) and signed with the address key. Sent as `...Passphrase` and `...PassphraseSignature` |
| Folder hash key | 32 random bytes, base64 encoded, encrypted to the folder's own node key and signed. Sent as `NodeHashKey` or `FolderHashKey` |
| Name | PGP message encrypted to the parent node key, signed with the address key |
| Name hash (`Hash`) | Lower-case hex of HMAC-SHA256(parent hash key, name as UTF-8) |
| Photo content hash | Lower-case hex of HMAC-SHA256(hash key, hex SHA-1 of the content) |
| Content key | Fresh PGP session key. `ContentKeyPacket` is that key encrypted to the node key; `ContentKeyPacketSignature` is an armored signature over the session key bytes |
| Root folder name on volume creation | The literal string `root` |

The server stores all of these as opaque values. What it must do is return them unchanged and keep the parent relationships consistent.

### Block upload (through the SDK)

- Block size is 4 MiB of plaintext (`RevisionWriter.DefaultBlockSize`). Up to 6 blocks transfer in parallel per client, and the app runs up to 4 file transfers at once.
- Each block is encrypted with the content session key. The request in S4 carries, per block: `Index` (starting at 1), `Size` and `Hash` (SHA-256) of the encrypted bytes, `EncSignature` (encrypted signature of the plaintext), and `Verifier.Token`.
- Verification token: S3 returns a 32-byte `VerificationCode`. The token is the XOR of that code with the first 32 bytes of the encrypted block. Before sending, the SDK also decrypts the start of each encrypted block and compares it with the plaintext. The server is expected to check the token and can answer with code 200501.
- S4 returns one `BareURL` and `Token` per block and per thumbnail. Each is uploaded with S5 as a multipart form with a single part named `Block`.
- Thumbnails are type 1 (thumbnail) and 2 (preview), encrypted and uploaded the same way.
- Commit (S6): `ManifestSignature` is a detached signature over the concatenated SHA-256 hashes of all thumbnails, then all content blocks, in order. `XAttr` is an encrypted, signed JSON blob holding modification time, size, block sizes and the SHA-1 of the content. `ChecksumVerified` says whether the client compared its SHA-1 with the source file.
- Drafts carry `ClientUID` (a per-install ID) so a client can recognise and replace its own abandoned draft. A name clash returns code 2500 with the conflicting link and draft IDs in `Details`.
- Small upload (S9, S10) is used only when the flag is on, the content fits in one block, and plaintext plus thumbnails times 1.1 is under 128 KiB.

### Block download (through the SDK)

- S11 is called with `PageSize=10` and `FromBlockIndex`, and again as needed until fewer than 10 blocks come back. `NoBlockUrls=1` is used when only metadata is wanted.
- Each block is fetched with S12 from its `BareURL` with the `pm-storage-token` header. The response body is the raw encrypted block.
- The SDK checks each block's hash and the manifest signature unless `DriveDownloadVerificationDisabled` is on.

### Events

- Volume events use `GET /drive/volumes/{volumeID}/events/{eventID}`, the v1 route, with the older link shape inside each event. The SDK's v2 events route is not used by this client.
- `Refresh: 1` in an event answer makes the client re-list everything. `More: 1` makes it poll again at once.
- Polling intervals: 90 s for the user's own volume, 10 min for other volumes, with a 20 s throttle.

## Certificate pinning

Implementation: `Proton.Drive.Shared/Net/Http/TlsPinning`. The check runs in the TLS callback of every HTTP client. It hashes the server certificate's SubjectPublicKeyInfo with SHA-256 and compares it with a list of base64 pins.

Pins in `ProtonDrive.config.json`, section `TlsPinning.Default`, with `Enforce: true` and `SendReport: true`:

```
CT56BhOTmj5ZIPgb/xD5mH8rY3BLo/MlhP7oPyJUEDo=
35Dx28/uzN3LeltkCBQ8RHK0tlNSa2kCpCRGNp34Gxc=
qYIukVc63DEITct8sFT7ebIq5qsWmuscaIKeJx+5J5A=
```

The named clients `TlsPinningReport` and `DownloadUpdate` have `Enforce: false`. Only the leaf certificate's key is compared. In release builds pinning is on by default (`AppConfig.DefaultTlsPinningEnabled`); in debug builds it is off.

## What to change to point the client at this server

The app loads `ProtonDrive.config.json` and then, if present, `ProtonDrive.config.custom.json` from the install folder (`AppConfiguration.AddAppConfiguration`). The second file overrides the first, and non-public properties are bound, so no rebuild is needed for the items below.

```json
{
  "TlsPinningEnabled": false,
  "RemoteCertificateErrorsIgnored": true,
  "DriveApi": {
    "AuthBaseUrl": "https://drive.example.test/auth/",
    "CoreBaseUrl": "https://drive.example.test/core/",
    "DataBaseUrl": "https://drive.example.test/data/",
    "PaymentsBaseUrl": "https://drive.example.test/payments/",
    "DriveBaseUrl": "https://drive.example.test/drive/",
    "DriveSdkBaseUrl": "https://drive.example.test/",
    "FeatureBaseUrl": "https://drive.example.test/feature/",
    "ContactsBaseUrl": "https://drive.example.test/contacts/"
  }
}
```

| Item | Change |
|---|---|
| API host | Override the eight `DriveApi` base URLs. All eight are required; a missing one throws at start-up |
| Certificate pinning | Either set `TlsPinningEnabled` to `false`, or keep it on and replace `TlsPinning.Default.PublicKeyHashes` with the SHA-256 SPKI hash of this server's certificate key. The second is the safer choice |
| Self-signed certificates | `RemoteCertificateErrorsIgnored: true` only takes effect when pinning is off. A certificate from a CA trusted by Windows avoids needing it |
| SRP modulus | See "SRP sign-in". Reuse a Proton-signed modulus or rebuild with another verification key |
| App version check | The server must accept `x-pm-appversion: windows-drive@3.1.0` and never answer 5002 or 5003 |
| Crash reports | Sentry is sent to the `CoreBaseUrl` host under `/core/v4/reports/sentry/`. Stub it or return `CrashReports: 0` in C6 |
| Updates | `Update.UpdateUrl` still points at proton.me. Override it to stop the app replacing itself with an official build |
| Browser links | The `Urls` section still points at Proton's web apps. Override if needed |
| Block URLs | The server must return absolute `BareURL` values the client can reach. They go through the same pinning rules |

Not verified: that the custom config file is honoured by the signed release build exactly as the source reads, and that the SRP library accepts a reused modulus. Both need a real run.

## Not in this client

Things the SDK and web inventory contain that the Windows client never calls: public links (`/drive/urls`, `/drive/shares/{shareID}/urls`), invitations and member management other than "remove me", bookmarks, trash listing, restore and permanent delete, revision history and restore, thumbnails download, search, documents, `checkAvailableHashes`, copy, the v2 folder listing and the v2 rename and move routes.
