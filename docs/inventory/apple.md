# Proton Drive iOS and macOS client: backend API inventory

Sources read: [ProtonDriveApps/ios-drive](https://github.com/ProtonDriveApps/ios-drive) at tag **3.1.0** and [ProtonDriveApps/mac-drive](https://github.com/ProtonDriveApps/mac-drive) at tag **3.2.0** (they share PDClient, PDCore, PDSDKCore and the event code), the account library they link, [ProtonMail/protoncore_ios](https://github.com/ProtonMail/protoncore_ios) **37.3.0** (iOS pins 37.3.0; macOS pins 38.0.0, which was not read), and the [Drive SDK](https://github.com/ProtonDriveApps/sdk) C# source (`cs/v0.34.0`) for calls the apps make through the SDK. iOS pins SDK 0.24.0 and macOS pins 0.32.1-rust, so SDK-routed rows should be rechecked against those versions.

Everything below was read from source; nothing was run against a live server. Statements that could not be settled from source are marked "not determined from source" in the detail files.

Machine-readable list: [`apple-api.txt`](apple-api.txt), one `METHOD /path/{param}` per line, live calls only (both apps), wire paths exactly as the client sends them.

## Coverage numbers

| | Count |
|---|---:|
| Distinct live calls (METHOD + path), either app | **170** |
| ... made by iOS | 167 |
| ... made by macOS | 71 |
| ... made by both | 68 |
| ... iOS only / macOS only | 99 / 3 |
| ... made through the Drive SDK bridge (16 only that way) | 23 |
| Declared in source but dead code | 22 |
| QA builds only (`/internal-api/...`) | 2 |
| Live calls also in the SDK + account inventory (`drive-api.txt`, `account-api.txt`) | **109 of 170** |
| Live calls also in the web inventory (`web-drive-api.txt`) | 43 of 170 |
| Live calls in SDK, web, Android or Windows inventories | 145 of 170 |
| Live calls in no other inventory | 25 |

Every one of the 100 live `/drive/...` routes is already in the SDK inventory. All 61 calls missing from the SDK and web inventories are account, auth, payments, telemetry or core routes issued by ProtonCore or by app code outside the Drive SDK. Comparison ignores parameter names, as `make coverage` does.

Not counted as routes (no fixed path): block upload `POST {BareURL}` and block download `GET {Block.URL}` to server-issued storage URLs, the Sentry DSN, the macOS Sparkle appcast, `HEAD https://status.proton.me`, and the share extension loading arbitrary URLs.

## What a compatible server must know first

1. **Path prefix.** Production uses `https://drive-api.proton.me` with no prefix. `Environment.custom("example.com")` in ProtonCore sends every API call to `https://example.com/api/...`, and uses `https://verify.example.com` for human verification, `https://account.example.com` for account web flows and `https://api.example.com` as the captcha host. Serve the whole API under `/api`, or edit `buildCustomDoh` in ProtonCore. Details: [transport-crypto.md](apple/transport-crypto.md#hosts-and-environments).
2. **Pointing the apps elsewhere** takes one line each: `ios-drive/ProtonDrive-iOS/Constants.swift:167` and `mac-drive/ProtonDrive-macOS/ProtonDriveSharedMac/Constants.swift:163`, replacing `Environment.driveProd` with `Environment.custom("example.com")`. A `DYNAMIC_DOMAIN` environment variable also works for the macOS main app (not its File Provider extension).
3. **Certificate pinning is not a blocker** for a DNS host name. TrustKit pins only Proton domains and declines other hosts, so the OS validates the chain; a private CA must be trusted by the device. An IP-literal host fails (catch-all pin). Do not use `noTrustKit`, which turns off certificate validation entirely.
4. **DoH / alternative routing** is off in both apps as shipped and can't activate for a custom host.
5. **The SRP modulus is the hard blocker.** Login and public-link passwords verify the server's signed modulus against a Proton key embedded in the compiled Go library (`proton@srp.modulus`). A custom server must replay moduli Proton already signed (what `internal/srpmod` does) or ship a rebuilt GoLibs.
6. **Legacy, unversioned account paths.** ProtonCore calls `/users`, `/addresses`, `/keys/salts`, `/keys/setup`, `/keys/address`, `/keys/private`, `/settings/password`, `/users/available`, `/users/availableExternal`, `/users/code`, `/users/check`, `/users/external`, `/v4/users` and `/auth/modulus` without the `/core/v4` (or `/auth/v4`) prefix the SDK and web use. The server must register these aliases.
7. **Envelope rules.** Only HTTP 200 with `Code` 1000 or 1001 counts as success. A body that has `Code`, `Error` and `ErrorDescription` together is treated as an error even on 200. 401 triggers `POST /auth/v4/refresh`; a 400 or 422 refresh logs out. 5003/5005 force an upgrade; 9001 opens human verification; 9101 (missing scope) hangs Drive because no handler is wired. Headers `x-pm-drive-requirements` and `x-pm-drive-platform-requirements` raise upgrade banners: never send them.
8. **Strict decoding.** Swift `Codable` fails the whole response on a missing required field or an unknown enum raw value. `Bool` fields must be JSON booleans, but events `More`/`Refresh` and revision `Thumbnail` are integers. `Date` fields (invitation and member `CreateTime`, `ShareURL.CreateTime`, photo `AddedTime`, device times) are decoded with Foundation's default strategy: a JSON number of **seconds since 2001-01-01**, not Unix time. The Proton API still sends Unix seconds there and the apps only sort by these fields, so the server sends Unix seconds too (see [server-behavior.md 1.11](../server-behavior.md)); what matters is that they are numbers. Many deprecated `Link` fields are still required. See [reads.md, Shared models](apple/reads.md#shared-models).
9. **Two route families at once.** Uploads, downloads and thumbnails always go through the Drive SDK on `/drive/v2/volumes/...` routes. Rename, create folder, trash, restore, delete, empty trash and device operations use either the legacy share-scoped Swift endpoints or the SDK, depending on Unleash flags (`DriveiOSSDK*`). With no flag server, all flags read false, so both families are needed. SDK traffic goes through the app's ProtonCore session (same host, auth, headers, pinning) and its responses also feed the app's CoreData store through `MetadataUpdater`.
10. **Upload protocol** (from the SDK): create draft, `GET .../verification`, `POST /drive/blocks` per block, multipart `POST {BareURL}` with one part `name="Block"; filename="blob"` and header `pm-storage-token`, then commit. Block hash is SHA-256 of the ciphertext, the verifier token is `VerificationCode XOR` the first bytes of the encrypted block, and `ManifestSignature` signs the concatenated digests with thumbnails first. HTTP 404 on a block means "token expired". macOS adds a single-request small-file upload behind `DriveSmallFileUpload`. Details: [writes.md, Appendix A](apple/writes.md#appendix-a-the-upload-protocol-that-is-actually-on-the-wire-via-the-drive-sdk).
11. **Block download** on the legacy path GETs `Revision.Blocks[].URL` verbatim with the session `Authorization` and `x-pm-uid` and no storage-token header, accepts only HTTP 200, and uses the URL as a database key, so it must be unique per block.
12. **Events** are per volume only: `/drive/volumes/{volumeID}/events/latest` and `/events/{eventID}`. iOS polls main, photos and shared volumes on tiers; macOS polls the main volume every 90 s. Event types are 0 delete, 1 create, 2 update content, 3 update metadata.
13. **Things to switch off or stub:** Sentry (DSN hardcoded to `drive-api.proton.me`), Unleash (`GET /feature/v2/frontend`, authenticated like any call), telemetry (`/data/v1/stats`, `/data/v1/stats/multiple`, `/data/v1/metrics`), push registration (`POST /core/v4/devices`), StoreKit payments (cannot complete), the macOS Sparkle updater (would replace a patched build), and Proton Docs, which open `https://docs.<domain>` in a web view.

## Detail files

Each file has a summary table and one section per call with source file and line, feature and call site, auth, headers, query, request and response fields as on the wire, handled error codes and crypto notes.

| File | Covers | Calls documented |
|---|---|---:|
| [apple/reads.md](apple/reads.md) | PDClient GET endpoints, bookmarks, activity, plus every shared response model field by field | 29 |
| [apple/writes.md](apple/writes.md) | PDClient POST endpoints, telemetry, bug report, Proton Docs; Appendix A: the SDK upload protocol | 26 |
| [apple/edits-sharing.md](apple/edits-sharing.md) | PUT and DELETE endpoints, invitations, members, shared-with-me and shared-by-me | 29 |
| [apple/photos.md](apple/photos.md) | Photos volume, timeline, albums, tags, favorites, duplicates, ContentHash; SDK photo calls | 26 |
| [apple/other.md](apple/other.md) | Feature flags, event loops, core settings, contacts, connectivity probe, forks; iOS vs macOS differences; web URLs | 29 |
| [apple/protoncore.md](apple/protoncore.md) | ProtonCore login, SRP, 2FA, session forks, account bootstrap, signup, human verification, payments, push, account management, in call order | 59 live + 26 unused |
| [apple/transport-crypto.md](apple/transport-crypto.md) | Hosts and environments, DoH, certificate pinning, headers, error handling, block transfer, crypto, the SDK bridge, other blockers | n/a |

Files overlap where a call belongs to two slices; the table below is deduplicated.

## All calls

"Status" is `called` when at least one non-test call site was found, `dead code` when the type exists but nothing calls it in either repo. The inventory columns compare against the other files in this folder with parameter names ignored. `sdk` in the Detail column means the call is issued by the Drive SDK on the app's behalf (routes from the SDK C# source).

| Method | Path | Area | iOS | macOS | Status | In SDK/account inv. | In web inv. | In any other client inv. | Detail |
|---|---|---|:-:|:-:|---|:-:|:-:|:-:|---|
| POST | `/account/v1/recovery/session/abort` | Account and core | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| GET | `/addresses` | Account and core | yes | yes | called | – | – | – | [other](apple/other.md), [protoncore](apple/protoncore.md) |
| POST | `/core/v4/auth/info` | Account and core | yes | yes | called | yes | – | yes | [protoncore](apple/protoncore.md) |
| POST | `/core/v4/devices` | Account and core | yes | – | called | – | – | – | [other](apple/other.md), [protoncore](apple/protoncore.md) |
| GET | `/core/v4/domains/available` | Account and core | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| GET | `/core/v4/features/RatingIOSDrive` | Account and core | yes | yes | called | – | – | – | [other](apple/other.md) |
| PUT | `/core/v4/features/RatingIOSDrive/value` | Account and core | yes | – | called | – | – | – | [other](apple/other.md) |
| GET | `/core/v4/keys/all` | Account and core | yes | – | called | yes | – | yes | [other](apple/other.md), [protoncore](apple/protoncore.md) |
| GET | `/core/v4/labels` | Account and core | yes | – | called | – | – | yes | [other](apple/other.md) |
| GET | `/core/v4/members/devices/pending` | Account and core | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| GET | `/core/v4/members/me/unprivatize` | Account and core | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| POST | `/core/v4/reports/bug` | Account and core | yes | – | called | – | – | yes | [writes](apple/writes.md), [other](apple/other.md), [protoncore](apple/protoncore.md) |
| GET | `/core/v4/settings` | Account and core | yes | yes | called | yes | – | yes | [other](apple/other.md), [protoncore](apple/protoncore.md) |
| HEAD | `/core/v4/tests/ping` | Account and core | yes | yes | called | – | – | – | [other](apple/other.md) |
| GET | `/core/v4/users/delete` | Account and core | yes | – | called | – | – | – | [protoncore](apple/protoncore.md) |
| POST | `/core/v4/validate/email` | Account and core | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| POST | `/core/v4/validate/phone` | Account and core | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| POST | `/keys/address` | Account and core | yes | yes | called | – | – | – | [protoncore](apple/protoncore.md) |
| PUT | `/keys/private` | Account and core | yes | – | called | – | – | – | [protoncore](apple/protoncore.md) |
| GET | `/keys/salts` | Account and core | yes | yes | called | – | – | – | [protoncore](apple/protoncore.md) |
| POST | `/keys/setup` | Account and core | yes | yes | called | – | – | – | [protoncore](apple/protoncore.md) |
| PUT | `/settings/password` | Account and core | yes | – | called | – | – | – | [protoncore](apple/protoncore.md) |
| GET | `/users` | Account and core | yes | yes | called | – | – | – | [other](apple/other.md), [protoncore](apple/protoncore.md) |
| GET | `/users/available` | Account and core | yes | – | called | – | – | – | [protoncore](apple/protoncore.md) |
| GET | `/users/availableExternal` | Account and core | yes | – | called | – | – | – | [protoncore](apple/protoncore.md) |
| PUT | `/users/check` | Account and core | yes | – | called | – | – | – | [protoncore](apple/protoncore.md) |
| POST | `/users/code` | Account and core | yes | – | called | – | – | – | [protoncore](apple/protoncore.md) |
| POST | `/users/external` | Account and core | yes | – | called | – | – | – | [protoncore](apple/protoncore.md) |
| POST | `/v4/users` | Account and core | yes | – | called | – | – | – | [protoncore](apple/protoncore.md) |
| GET | `/auth/modulus` | Auth and sessions | yes | yes | called | – | – | – | [reads](apple/reads.md), [protoncore](apple/protoncore.md) |
| DELETE | `/auth/v4` | Auth and sessions | yes | yes | called | – | – | yes | [other](apple/other.md), [protoncore](apple/protoncore.md) |
| POST | `/auth/v4` | Auth and sessions | yes | yes | called | – | – | yes | [protoncore](apple/protoncore.md) |
| POST | `/auth/v4/2fa` | Auth and sessions | yes | yes | called | – | – | yes | [protoncore](apple/protoncore.md) |
| GET | `/auth/v4/devices` | Auth and sessions | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| POST | `/auth/v4/devices` | Auth and sessions | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| DELETE | `/auth/v4/devices/{deviceID}` | Auth and sessions | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| POST | `/auth/v4/devices/{deviceID}` | Auth and sessions | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| PUT | `/auth/v4/devices/{deviceID}/admin` | Auth and sessions | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| POST | `/auth/v4/devices/{deviceID}/associate` | Auth and sessions | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| PUT | `/auth/v4/devices/{deviceID}/reject` | Auth and sessions | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| GET | `/auth/v4/password-policies` | Auth and sessions | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| POST | `/auth/v4/refresh` | Auth and sessions | yes | yes | called | yes | – | yes | [protoncore](apple/protoncore.md) |
| POST | `/auth/v4/sessions` | Auth and sessions | yes | yes | called | yes | – | yes | [protoncore](apple/protoncore.md) |
| GET | `/auth/v4/sessions/forks` | Auth and sessions | yes | – | called (QR sign-in; reachable only if Drive exposes LoginUI QR (unconfirmed)) | yes | – | yes | [protoncore](apple/protoncore.md) |
| POST | `/auth/v4/sessions/forks` | Auth and sessions | yes | yes | called | – | – | yes | [other](apple/other.md), [protoncore](apple/protoncore.md) |
| GET | `/auth/v4/sessions/forks/{selector}` | Auth and sessions | yes | yes | called | yes | – | yes | [other](apple/other.md), [protoncore](apple/protoncore.md) |
| GET | `/auth/v4/sessions/uuid` | Auth and sessions | yes | – | called | – | – | – | [protoncore](apple/protoncore.md) |
| GET | `/contacts/v4/contacts` | Contacts | yes | – | called | – | – | yes | [other](apple/other.md) |
| GET | `/contacts/v4/contacts/emails` | Contacts | yes | – | called | – | – | yes | [other](apple/other.md) |
| GET | `/drive/devices` | Drive | yes | – | called | yes | – | yes | [reads](apple/reads.md) |
| DELETE | `/drive/devices/{deviceID}` | Drive | yes | – | called | yes | – | yes | [edits-sharing](apple/edits-sharing.md) |
| PUT | `/drive/devices/{deviceID}` | Drive | yes | yes | called | yes | – | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| GET | `/drive/entitlements` | Drive | yes | yes | called | yes | – | yes | [reads](apple/reads.md) |
| GET | `/drive/me/active` | Drive | – | yes | called | yes | yes | yes | [reads](apple/reads.md) |
| GET | `/drive/me/settings` | Drive | yes | yes | called | yes | yes | yes | [reads](apple/reads.md) |
| PUT | `/drive/me/settings` | Drive | yes | – | called | yes | yes | yes | [edits-sharing](apple/edits-sharing.md) |
| GET | `/drive/shares` | Drive | yes | yes | called | yes | yes | yes | [reads](apple/reads.md), [photos](apple/photos.md) |
| DELETE | `/drive/shares/{shareID}` | Drive | yes | – | called | yes | yes | yes | [edits-sharing](apple/edits-sharing.md) |
| GET | `/drive/shares/{shareID}` | Drive | yes | yes | called | yes | yes | yes | [reads](apple/reads.md), [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| POST | `/drive/shares/{shareID}/documents` | Drive | yes | – | called | yes | yes | yes | [writes](apple/writes.md) |
| PUT | `/drive/shares/{shareID}/editors-can-share` | Drive | yes | – | called | yes | – | yes | [edits-sharing](apple/edits-sharing.md) |
| GET | `/drive/shares/{shareID}/files/{fileID}/revisions/{revisionID}` | Drive | yes | yes | called | yes | yes | yes | [reads](apple/reads.md) |
| POST | `/drive/shares/{shareID}/folders` | Drive | yes | yes | called | yes | – | yes | [writes](apple/writes.md) |
| GET | `/drive/shares/{shareID}/folders/{folderID}/children` | Drive | yes | yes | called | yes | yes | yes | [reads](apple/reads.md) |
| POST | `/drive/shares/{shareID}/folders/{folderID}/delete_multiple` | Drive | yes | yes | called | yes | yes | yes | [writes](apple/writes.md) |
| POST | `/drive/shares/{shareID}/folders/{parentLinkID}/trash_multiple` | Drive | yes | yes | called | yes | – | yes | [writes](apple/writes.md) |
| POST | `/drive/shares/{shareID}/links/fetch_metadata` | Drive | yes | yes | called | yes | yes | yes | [reads](apple/reads.md), [writes](apple/writes.md) |
| GET | `/drive/shares/{shareID}/links/{linkID}` | Drive | yes | yes | called | yes | yes | yes | [reads](apple/reads.md) |
| PUT | `/drive/shares/{shareID}/links/{linkID}/move` | Drive | yes | yes | called | yes | yes | yes | [edits-sharing](apple/edits-sharing.md) |
| PUT | `/drive/shares/{shareID}/links/{linkID}/rename` | Drive | yes | yes | called | yes | – | yes | [edits-sharing](apple/edits-sharing.md) |
| POST | `/drive/shares/{shareID}/trash/delete_multiple` | Drive | yes | yes | called | yes | – | yes | [writes](apple/writes.md) |
| GET | `/drive/shares/{shareID}/urls` | Drive | yes | yes | called | yes | – | yes | [reads](apple/reads.md) |
| POST | `/drive/shares/{shareID}/urls` | Drive | yes | yes | called | yes | – | yes | [writes](apple/writes.md) |
| DELETE | `/drive/shares/{shareID}/urls/{shareURLID}` | Drive | yes | – | called | yes | – | yes | [edits-sharing](apple/edits-sharing.md) |
| PUT | `/drive/shares/{shareID}/urls/{shareURLID}` | Drive | yes | – | called | yes | – | yes | [edits-sharing](apple/edits-sharing.md) |
| GET | `/drive/v2/checklist/get-started` | Drive | yes | – | called | yes | – | yes | [reads](apple/reads.md) |
| GET | `/drive/v2/shared-bookmarks` | Drive | yes | – | called | yes | yes | yes | [reads](apple/reads.md) |
| GET | `/drive/v2/sharedwithme` | Drive | yes | – | called | yes | yes | yes | [edits-sharing](apple/edits-sharing.md) |
| GET | `/drive/v2/shares/invitations` | Drive | yes | – | called | yes | yes | yes | [edits-sharing](apple/edits-sharing.md) |
| GET | `/drive/v2/shares/invitations/{invitationID}` | Drive | yes | – | called | yes | yes | yes | [edits-sharing](apple/edits-sharing.md) |
| POST | `/drive/v2/shares/invitations/{invitationID}/accept` | Drive | yes | – | called | yes | yes | yes | [edits-sharing](apple/edits-sharing.md) |
| POST | `/drive/v2/shares/invitations/{invitationID}/reject` | Drive | yes | – | called | yes | yes | yes | [edits-sharing](apple/edits-sharing.md) |
| GET | `/drive/v2/shares/{shareID}/external-invitations` | Drive | yes | – | called | yes | yes | yes | [reads](apple/reads.md) |
| POST | `/drive/v2/shares/{shareID}/external-invitations` | Drive | yes | – | called | yes | yes | yes | [writes](apple/writes.md) |
| DELETE | `/drive/v2/shares/{shareID}/external-invitations/{invitationID}` | Drive | yes | – | called | yes | yes | yes | [edits-sharing](apple/edits-sharing.md) |
| PUT | `/drive/v2/shares/{shareID}/external-invitations/{invitationID}` | Drive | yes | – | called | yes | yes | yes | [edits-sharing](apple/edits-sharing.md) |
| POST | `/drive/v2/shares/{shareID}/external-invitations/{invitationID}/sendemail` | Drive | yes | – | called | yes | yes | yes | [writes](apple/writes.md) |
| GET | `/drive/v2/shares/{shareID}/invitations` | Drive | yes | – | called | yes | yes | yes | [reads](apple/reads.md) |
| POST | `/drive/v2/shares/{shareID}/invitations` | Drive | yes | – | called | yes | yes | yes | [writes](apple/writes.md) |
| DELETE | `/drive/v2/shares/{shareID}/invitations/{invitationID}` | Drive | yes | – | called | yes | yes | yes | [edits-sharing](apple/edits-sharing.md) |
| PUT | `/drive/v2/shares/{shareID}/invitations/{invitationID}` | Drive | yes | – | called | yes | yes | yes | [edits-sharing](apple/edits-sharing.md) |
| POST | `/drive/v2/shares/{shareID}/invitations/{invitationID}/sendemail` | Drive | yes | – | called | yes | yes | yes | [writes](apple/writes.md) |
| GET | `/drive/v2/shares/{shareID}/members` | Drive | yes | – | called | yes | – | yes | [reads](apple/reads.md) |
| DELETE | `/drive/v2/shares/{shareID}/members/{memberID}` | Drive | yes | – | called | yes | – | yes | [edits-sharing](apple/edits-sharing.md) |
| PUT | `/drive/v2/shares/{shareID}/members/{memberID}` | Drive | yes | – | called | yes | – | yes | [edits-sharing](apple/edits-sharing.md) |
| DELETE | `/drive/v2/urls/{token}/bookmark` | Drive | yes | – | called | yes | – | yes | [reads](apple/reads.md) |
| POST | `/drive/v2/volumes/{volumeID}/delete_multiple` | Drive | yes | yes | called | yes | – | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| POST | `/drive/v2/volumes/{volumeID}/files` | Drive | yes | yes | called | yes | – | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| POST | `/drive/v2/volumes/{volumeID}/files/small` | Drive | – | yes | called | yes | – | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| POST | `/drive/v2/volumes/{volumeID}/files/{linkID}/revisions` | Drive | yes | yes | called | yes | – | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| POST | `/drive/v2/volumes/{volumeID}/files/{linkID}/revisions/small` | Drive | – | yes | called | yes | – | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| DELETE | `/drive/v2/volumes/{volumeID}/files/{linkID}/revisions/{revisionID}` | Drive | yes | yes | called | yes | – | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| GET | `/drive/v2/volumes/{volumeID}/files/{linkID}/revisions/{revisionID}` | Drive | yes | yes | called | yes | – | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| PUT | `/drive/v2/volumes/{volumeID}/files/{linkID}/revisions/{revisionID}` | Drive | yes | yes | called | yes | – | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| POST | `/drive/v2/volumes/{volumeID}/folders` | Drive | yes | yes | called | yes | – | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| GET | `/drive/v2/volumes/{volumeID}/folders/{folderID}/children` | Drive | yes | yes | called | yes | – | yes | [reads](apple/reads.md) |
| POST | `/drive/v2/volumes/{volumeID}/links` | Drive | yes | yes | called | yes | – | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| POST | `/drive/v2/volumes/{volumeID}/links/{linkID}/checkAvailableHashes` | Drive | yes | yes | called | yes | – | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| PUT | `/drive/v2/volumes/{volumeID}/links/{linkID}/rename` | Drive | yes | yes | called | yes | – | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| GET | `/drive/v2/volumes/{volumeID}/links/{linkID}/revisions/{revisionID}/verification` | Drive | yes | yes | called | yes | – | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| GET | `/drive/v2/volumes/{volumeID}/shares` | Drive | yes | – | called | yes | yes | yes | [edits-sharing](apple/edits-sharing.md) |
| POST | `/drive/v2/volumes/{volumeID}/trash/delete_multiple` | Drive | yes | yes | called | yes | yes | yes | [writes](apple/writes.md), [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| PUT | `/drive/v2/volumes/{volumeID}/trash/restore_multiple` | Drive | yes | yes | called | yes | yes | yes | [edits-sharing](apple/edits-sharing.md), [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| POST | `/drive/v2/volumes/{volumeID}/trash_multiple` | Drive | yes | yes | called | yes | yes | yes | [writes](apple/writes.md), [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| GET | `/drive/volumes` | Drive | yes | yes | called | yes | yes | yes | [reads](apple/reads.md), [other](apple/other.md) |
| POST | `/drive/volumes` | Drive | yes | yes | called | yes | yes | yes | [writes](apple/writes.md) |
| GET | `/drive/volumes/{volumeID}/events/latest` | Drive | yes | yes | called | yes | yes | yes | [reads](apple/reads.md), [other](apple/other.md) |
| GET | `/drive/volumes/{volumeID}/events/{eventID}` | Drive | yes | yes | called | yes | – | yes | [reads](apple/reads.md), [other](apple/other.md) |
| POST | `/drive/volumes/{volumeID}/links/fetch_metadata` | Drive | yes | yes | called | yes | yes | yes | [writes](apple/writes.md) |
| PUT | `/drive/volumes/{volumeID}/links/move-multiple` | Drive | yes | – | called | yes | – | yes | [edits-sharing](apple/edits-sharing.md) |
| GET | `/drive/volumes/{volumeID}/links/{linkID}/context` | Drive | yes | yes | called | yes | yes | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| POST | `/drive/volumes/{volumeID}/links/{linkID}/copy` | Drive | yes | – | called | yes | – | yes | [writes](apple/writes.md), [photos](apple/photos.md) |
| POST | `/drive/volumes/{volumeID}/shares` | Drive | yes | yes | called | yes | yes | yes | [writes](apple/writes.md) |
| POST | `/drive/volumes/{volumeID}/thumbnails` | Drive | yes | yes | called | yes | – | yes | [writes](apple/writes.md), [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| DELETE | `/drive/volumes/{volumeID}/trash` | Drive | yes | yes | called | yes | yes | yes | [edits-sharing](apple/edits-sharing.md), [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| GET | `/drive/volumes/{volumeID}/trash` | Drive | yes | yes | called | yes | yes | yes | [reads](apple/reads.md) |
| GET | `/drive/volumes/{volumeID}/urls` | Drive | yes | yes | called | yes | yes | yes | [reads](apple/reads.md) |
| GET | `/core/v4/events/latest` | Events | yes | yes | called | yes | – | yes | [other](apple/other.md) |
| GET | `/core/v5/events/{eventID}` | Events | yes | yes | called | yes | – | yes | [other](apple/other.md) |
| GET | `/feature/v2/frontend` | Feature flags | yes | yes | called | – | – | yes | [other](apple/other.md), [protoncore](apple/protoncore.md) |
| POST | `/drive/blocks` | Files and blocks | yes | yes | called | yes | – | yes | [writes](apple/writes.md), [photos](apple/photos.md), [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| GET | `/core/v4/organizations` | Organizations (SSO) | yes | yes | called | – | – | yes | [other](apple/other.md), [protoncore](apple/protoncore.md) |
| GET | `/core/v4/organizations/keys/signature` | Organizations (SSO) | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| GET | `/core/v4/organizations/logo/{logoId}` | Organizations (SSO) | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| GET | `/core/v4/organizations/settings` | Organizations (SSO) | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| GET | `/payments/v5/methods` | Payments | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| GET | `/payments/v5/plans` | Payments | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| GET | `/payments/v5/resources/icons/{iconName}` | Payments | yes | – | called | – | – | – | [protoncore](apple/protoncore.md) |
| GET | `/payments/v5/status/apple` | Payments | yes | – | called | – | – | – | [protoncore](apple/protoncore.md) |
| GET | `/payments/v5/subscription` | Payments | yes | yes | called | – | – | yes | [protoncore](apple/protoncore.md) |
| POST | `/payments/v5/subscription` | Payments | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| POST | `/payments/v5/subscription/check` | Payments | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| PUT | `/payments/v5/subscription/renew` | Payments | yes | – | called | – | – | – | [protoncore](apple/protoncore.md) |
| POST | `/payments/v5/tokens` | Payments | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| GET | `/payments/v5/tokens/{token}` | Payments | yes | – | called | – | – | yes | [protoncore](apple/protoncore.md) |
| GET | `/payments/v6/status/apple` | Payments | yes | – | called | – | – | – | [protoncore](apple/protoncore.md) |
| GET | `/drive/photos/albums/shared-with-me` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| POST | `/drive/photos/volumes` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| GET | `/drive/photos/volumes/{volumeID}/albums` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| POST | `/drive/photos/volumes/{volumeID}/albums` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| POST | `/drive/photos/volumes/{volumeID}/albums/{albumID}/duplicates` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| DELETE | `/drive/photos/volumes/{volumeID}/albums/{linkID}` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| PUT | `/drive/photos/volumes/{volumeID}/albums/{linkID}` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| POST | `/drive/photos/volumes/{volumeID}/albums/{linkID}/add-multiple` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| GET | `/drive/photos/volumes/{volumeID}/albums/{linkID}/children` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| POST | `/drive/photos/volumes/{volumeID}/albums/{linkID}/remove-multiple` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| POST | `/drive/photos/volumes/{volumeID}/links` | Photos | yes | – | called | yes | – | yes | [sdk](apple/transport-crypto.md#drive-sdk-bridge) |
| PUT | `/drive/photos/volumes/{volumeID}/links/transfer-multiple` | Photos | yes | – | called | yes | – | yes | [edits-sharing](apple/edits-sharing.md), [photos](apple/photos.md) |
| POST | `/drive/photos/volumes/{volumeID}/links/{linkID}/favorite` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| PUT | `/drive/photos/volumes/{volumeID}/links/{linkID}/revisions/{revisionID}/xattr` | Photos | yes | – | called | yes | – | yes | [edits-sharing](apple/edits-sharing.md), [photos](apple/photos.md) |
| DELETE | `/drive/photos/volumes/{volumeID}/links/{linkID}/tags` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| POST | `/drive/photos/volumes/{volumeID}/links/{linkID}/tags` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| GET | `/drive/photos/volumes/{volumeID}/tags-migration` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| POST | `/drive/photos/volumes/{volumeID}/tags-migration` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| GET | `/drive/volumes/{volumeID}/photos` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| POST | `/drive/volumes/{volumeID}/photos/duplicates` | Photos | yes | – | called | yes | – | yes | [photos](apple/photos.md) |
| POST | `/drive/volumes/{volumeID}/photos/share` | Photos | yes | – | called | yes | yes | yes | [photos](apple/photos.md) |
| POST | `/data/v1/metrics` | Telemetry | yes | yes | called | – | – | yes | [other](apple/other.md), [protoncore](apple/protoncore.md) |
| POST | `/data/v1/stats` | Telemetry | yes | – | called | – | – | – | [protoncore](apple/protoncore.md) |
| POST | `/data/v1/stats/multiple` | Telemetry | yes | yes | called | – | – | yes | [writes](apple/writes.md), [other](apple/other.md) |
| GET | `/internal-api/quark/raw::jail:unban` | Other |  |  | QA builds only |  |  |  | [other](apple/other.md) |
| POST | `/internal-api/system/env` | Other |  |  | QA builds only |  |  |  | [other](apple/other.md) |
| POST | `/addresses/setup` | Account and core |  |  | dead code |  |  |  | [protoncore](apple/protoncore.md) |
| POST | `/keys` | Account and core |  |  | dead code |  |  |  | [protoncore](apple/protoncore.md) |
| PUT | `/settings/username` | Account and core |  |  | dead code |  |  |  | [protoncore](apple/protoncore.md) |
| PUT | `/users/lock` | Account and core |  |  | dead code |  |  |  | [protoncore](apple/protoncore.md) |
| PUT | `/users/password` | Account and core |  |  | dead code |  |  |  | [protoncore](apple/protoncore.md) |
| PUT | `/users/unlock` | Account and core |  |  | dead code |  |  |  | [protoncore](apple/protoncore.md) |
| POST | `/auth/v4/credentialless` | Auth and sessions |  |  | dead code |  |  |  | [protoncore](apple/protoncore.md) |
| POST | `/drive/devices` | Drive |  |  | dead code |  |  |  | [writes](apple/writes.md) |
| POST | `/drive/shares/{shareID}/files` | Drive |  |  | dead code |  |  |  | [writes](apple/writes.md) |
| GET | `/drive/shares/{shareID}/files/{fileID}/revision/{revisionID}` | Drive |  |  | dead code |  |  |  | [reads](apple/reads.md) |
| GET | `/drive/shares/{shareID}/files/{fileID}/revisions` | Drive |  |  | dead code |  |  |  | [reads](apple/reads.md) |
| POST | `/drive/shares/{shareID}/files/{fileID}/revisions` | Drive |  |  | dead code |  |  |  | [writes](apple/writes.md) |
| GET | `/drive/shares/{shareID}/files/{fileID}/revisions/{revisionID}/thumbnail` | Drive |  |  | dead code |  |  |  | [reads](apple/reads.md) |
| DELETE | `/drive/shares/{shareID}/files/{linkID}/revisions/{revisionID}` | Drive |  |  | dead code |  |  |  | [edits-sharing](apple/edits-sharing.md) |
| PUT | `/drive/shares/{shareID}/files/{linkID}/revisions/{revisionID}` | Drive |  |  | dead code |  |  |  | [edits-sharing](apple/edits-sharing.md), [photos](apple/photos.md) |
| POST | `/drive/shares/{shareID}/links/{folderID}/checkAvailableHashes` | Drive |  |  | dead code |  |  |  | [writes](apple/writes.md) |
| DELETE | `/drive/shares/{shareID}/trash` | Drive |  |  | dead code |  |  |  | [edits-sharing](apple/edits-sharing.md) |
| GET | `/drive/shares/{shareID}/trash` | Drive |  |  | dead code |  |  |  | [reads](apple/reads.md) |
| PUT | `/drive/shares/{shareID}/trash/restore_multiple` | Drive |  |  | dead code |  |  |  | [edits-sharing](apple/edits-sharing.md) |
| GET | `/vpn/countries/count` | Other |  |  | dead code |  |  |  | [protoncore](apple/protoncore.md) |
| GET | `/drive/photos/migrate-legacy` | Photos |  |  | dead code |  |  |  | [photos](apple/photos.md) |
| POST | `/drive/photos/migrate-legacy` | Photos |  |  | dead code |  |  |  | [photos](apple/photos.md) |

## Method

The client was split into seven slices (PDClient reads, writes, edits and sharing, photos, everything outside PDClient, ProtonCore, and transport and crypto). Each slice was read in full by a separate agent working from the same brief: source only, wire names exactly as encoded, file and line for every claim, and "not determined from source" instead of guesses. The summary tables were then parsed, paths normalised (`\(x)` to `{x}`, query strings dropped), deduplicated, and corrected where the slice text showed a platform split. SDK-routed calls were added by mapping each SDK operation the apps invoke (`client.<op>(` in PDSDKCore) to the SDK API client method it reaches. Each detail file ends with its own open questions; the most important are which SDK build the shipped apps embed, macOS's ProtonCore 38.0.0, and whether the SDK node-details lookup (`POST /drive/v2/volumes/{volumeID}/links`) and context lookup (`GET /drive/volumes/{volumeID}/links/{linkID}/context`) are hit for every operation or only some.
