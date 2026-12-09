# E. Other calls: feature flags, events, core/account, contacts, telemetry, updater, web links

Scope: every network call the Apple Drive apps make that is declared outside
`PDClient/PDClient/{GET,POST,PUT,DELETE,CollaborativeSharing,Photos,Bookmarks,Activity}`,
plus the event system and iOS/macOS differences. Sources: ios-drive 3.1.0, mac-drive 3.2.0,
protoncore_ios 37.3.0. Rows marked "(core)" are declared in ProtonCore but invoked directly
by Drive app code; only the Drive-side trigger and what Drive reads is documented here, the
ProtonCore section owns the full wire contract.

## Transport facts that apply to everything below

- Two request styles:
  1. PDClient `Endpoint` structs build a `URLRequest` against
     `https://drive-api.{base}/drive/...`, but only `url.path + "?" + query` is handed to ProtonCore
     (`EndpointWithRawResponse.path`, ios-drive/PDClient/PDClient/Infrastructure/Endpoint.swift:39).
     The host is discarded.
  2. ProtonCore `Request` types give a bare path (`/core/v4/...`).
  In both cases `PMAPIService` prepends the DoH host plus `defaultPath`. For `.driveProd`
  `defaultPath` is `""`; for `.custom(domain)` environments ProtonCore uses
  `defaultHost = "https://{domain}"` and `defaultPath = "/api"`
  (protoncore_ios/libraries/Environment/Sources/Environment.swift:155-157). A self-hosted server
  reached through a custom environment therefore sees every path below prefixed with `/api`.
- Header set written by ProtonCore on every request, in this order, later wins
  (protoncore_ios/libraries/Services/Sources/ProtonMailAPIService+Request.swift:697-758):
  DoH headers, `serviceDelegate.additionalHeaders` (Drive: nil), `x-atlas-secret` (only when a proxy
  token exists), the request's own `header` dictionary, then `Authorization: Bearer {accessToken}`,
  `x-pm-uid: {sessionUID}`, `Accept: application/vnd.protonmail.v1+json`, `x-pm-appversion`,
  `x-pm-locale`, `User-Agent`. So a request-supplied `Authorization` is overwritten when a session exists.
- `x-pm-appversion`: iOS `ios-drive[-fileprovider]@{version}[-{identifier}][+{build}]`
  (ios-drive/ProtonDrive-iOS/Constants.swift:91-118); macOS `macos-drive[-fileprovider]@...`
  (mac-drive/ProtonDrive-macOS/ProtonDriveSharedMac/Constants.swift:31-57).
- `User-Agent`: iOS `ProtonDrive/{major} ({systemName} {systemVersion}; {deviceName})`; macOS
  `ProtonDrive/{major} ({osVersion}; {DarwinVersion})` (PDCore/PDCore/Networking/PMAPIClient.swift:94).
- PDClient endpoints additionally set `Content-Type: application/json;charset=utf-8` and
  `x-pm-client-features: Drive.DriveiOSPaymentsV2` (iOS only, see differences)
  (PDClient/PDClient/Infrastructure/BaseHeadersFactory.swift:33-60).
- Response headers the client parses on every PDClient call (`Client.performRequestHandling429`,
  PDClient/PDClient/Client.swift:95): `Retry-After` on HTTP 429 (up to 6 attempts total, shared
  `RateLimitGate` keyed by `RateLimitFamily.from(method:path:)`), `x-pm-drive-requirements`
  (e.g. `drive=7 photos=4 docs=0`; product `drive` is a bitmask, only bit 0 "album" is known, any
  unknown bit or any other product name raises an "update recommended" banner) and
  `x-pm-drive-platform-requirements` (e.g. `suggested=0.0.2 required=0.0.1`, compared with the
  `DRIVE_SDK_VERSION` Info.plist value) (PDClient/PDClient/UpgradeRequirementsParser/UpgradeRequirementsParser.swift).
  A server that does not send these headers triggers nothing.
- Decoders: PDClient endpoints and ProtonCore `Decodable` completions both lower-case the first
  letter of wire keys unless the key starts with 2+ capitals (`UID`, `TOTP`) or a digit (`2FA` becomes
  `_2FA`). Wire keys are therefore PascalCase. ProtonCore's decoder uses
  `dateDecodingStrategy = .secondsSince1970` and `dataDecodingStrategy = .deferredToData`
  (protoncore_ios/libraries/Utilities/Sources/KeyDecodingStrategy+Extension.swift:55-62). PDContacts
  uses a plain `JSONDecoder()` with explicit PascalCase CodingKeys.
- PDClient error detection: any response body that decodes as `{Code:Int, Error:String, ErrorDescription:String}`
  (all three present) is treated as a failure even on HTTP 200
  (PDClient/PDClient/Infrastructure/PMAPIService+DriveAPIService.swift:103).

## Summary

| Method | Path | Swift type | Feature | iOS | macOS | Used |
|---|---|---|---|---|---|---|
| GET | `/feature/v2/frontend` | `UnleashEndpoint` (wraps Unleash `Poller` request) | Feature flags (Unleash) | yes | yes | yes; `UnleashPollerSession.perform` |
| GET | `/core/v4/features/RatingIOSDrive` | `GetLegacyRatingIOSEndpoint` | Legacy rating flag poll | yes | yes | yes; `LegacyFeatureFlagsResource.getLegacyFF` |
| PUT | `/core/v4/features/RatingIOSDrive/value` | `DisableLegacyRatingIOSEndpoint` | Turn rating prompt off after shown | yes | yes | iOS yes (`DisableLegacyRatingRepository`); macOS unused (checked mac-drive) |
| GET | `/core/v4/events/latest` | `EventAPIRoutes.Router.getLatestEventID` | Core events loop anchor | yes | yes | yes; `GeneralEventsLoop.initialEventUnknown` |
| GET | `/core/v5/events/{eventID}` | `EventAPIRoutes.Router.getEvent` | Core events loop poll | yes | yes | yes; `GeneralEventsLoop.poll` |
| GET | `/drive/volumes/{volumeID}/events/latest` | `LatestEventEndpoint` (PDClient/GET) | Drive events anchor | yes | yes | yes; `DriveEventsLoop.initialEventUnknown` |
| GET | `/drive/volumes/{volumeID}/events/{eventID}` | `EventsEndpoint` (PDClient/GET) | Drive events poll | yes | yes | yes; `DriveEventsLoop.poll` |
| GET | `/core/v4/settings` | `GeneralSettings.UserSettingsAPIRoutes.Router.getGeneralSettings` | Account user settings (telemetry / crash opt-out) | yes | yes | yes; `GeneralSettings.fetchUserSettings`, `.bootstrap` |
| GET | `/core/v4/organizations` | `OrganizationsRequest` (core) | B2B detection (hide Photos tab) | yes | yes | yes; `TabbarSettingUpdater`, iOS `B2BUserStatusStarter` |
| GET | `/contacts/v4/contacts` | `ContactRequest` | Sharing: invitee autocomplete | yes | yes | iOS yes (`ContactsManager.fetchAllContacts`); macOS unused (no `ContactsManager(` in mac-drive) |
| GET | `/contacts/v4/contacts/emails` | `EmailRequest` | Sharing: invitee autocomplete | yes | yes | iOS yes; macOS unused |
| GET | `/core/v4/labels` | `GroupLabelRequest` | Sharing: contact groups | yes | yes | iOS yes; macOS unused |
| GET | `/core/v4/keys/all` | `PublicKeyRequest` | Sharing: invitee public keys | yes | yes | iOS yes; macOS unused |
| HEAD | `/core/v4/tests/ping` | `HostPingInteractor` (raw `URLSession.shared`) | Connectivity check | yes | yes | yes; `MonitorConnectionStateResource.isReachable` |
| HEAD | `https://status.proton.me` | `HostPingInteractor` (raw `URLSession.shared`) | Connectivity fallback | yes | yes | yes; same |
| POST | `/auth/v4/sessions/forks` | `AuthService.ForkSessionEndpoint` (core) | Child session for File Provider extension; web hand-off (Docs, account, web Drive) | yes | yes | yes; `SessionRelatedCommunication.fetchNewChildSession`, `ChildSessionSelectorRepository.execute` |
| GET | `/auth/v4/sessions/forks/{selector}` | `AuthService.ChildSessionEndpoint` (core) | Child session for File Provider extension | yes | yes | yes; `authenticator.performForkingAndObtainChildSession` |
| DELETE | `/auth/v4` | `AuthService.EndSessionEndpoint` (core) | Sign out | yes | yes | yes; `Tower.removeSessionInBE`, iOS `DriveSignOutManager` |
| GET | `/users` | `AuthService.UserEndpoint` (core) | User info at boot; credential-refresh kick for SDK | yes | yes | yes; `AddressManager.fetchUserInfo`, `PMAPIService.performRequestToRefreshCredentials` |
| GET | `/addresses` | `AuthService.AddressesEndpoint` (core) | Addresses and keys at boot | yes | yes | yes; `AddressManager.fetchAddresses` |
| POST | `/core/v4/reports/bug` | `ReportsBugsEndpoint` (PDClient/POST) | In-app bug report | yes | yes | iOS yes (`BugReportService`); macOS unused (opens web form) |
| POST | `/data/v1/stats/multiple` | `TelemetryEndpoint` (PDClient/POST) | Photos telemetry | yes | yes | yes; `Client.saveTelemetry` from `ConcreteTelemetrySendEventsInteractor` |
| POST | `/data/v1/metrics` | `ObservabilityEndpoint` (core) | Observability counters/histograms | yes | yes | yes; `ObservabilityEnv.report` (many sites) |
| POST | `/core/v4/devices` | `DeviceRegistrationEndpoint` (core) | APNs registration | yes | no | iOS only; `PushNotificationService` created in `InitialServices` under `#if os(iOS)` |
| POST | Sentry DSN `https://drive-api.proton.me/core/v4/reports/sentry/{15\|40}` | `SentryClient` (Sentry SDK) | Crash and error reports | yes | yes | yes; `SentryClient.start` |
| GET | `https://proton.me/download/drive/macos/appcast.xml` | Sparkle `SPUUpdater` | macOS auto-update | no | yes | yes; `SparkleAppUpdateService` |
| GET | `/internal-api/quark/raw::jail:unban` | inline in `QASettingsViewModel` | QA builds only | no | yes | QA only (`#if HAS_QA_FEATURES`) |
| POST | `/internal-api/system/env` | inline in `QASettingsViewModel` | QA builds only | no | yes | QA only |
| GET | `/drive/volumes` | `RetryingControlledVolumesEndpoint` (local struct) | QA "jail" probe | no | yes | QA only |
| GET | arbitrary URL | `NSItemProviderURLUsecase.downloadRemoteURL` | Share extension / picker receiving a web URL | yes | no | yes; `NSItemProviderLoadResource` |

Not in this table because Drive code never calls them directly (grep of both app repos finds no
reference): `/auth/modulus`, `/core/v4/auth/info`, `/auth/v4`, `/auth/v4/2fa`, `/core/v4/keys/salts`,
payments routes, account deletion, password change, human verification. They are reached only through
ProtonCore UI/flow modules (`LoginAndSignup`, `LoginService`, `PasswordChangeModule`,
`AccountDeletionService`, `Payments`, `HumanCheckHelper`), listed under "ProtonCore flows started by Drive".
`/drive/me/devices` appears only inside a doc comment in `RateLimitFamily.swift:35`; the real device
routes are `/drive/devices` in PDClient GET/POST/DELETE. `/drive/shares/{shareID}/documents` is
`NewProtonFileEndpoint` in PDClient/POST (called via `PDClient/ProtonFile/Resource/Client+NewProtonFileRepository.swift`).

---

### `GET /feature/v2/frontend`
- **Source:** ios-drive/PDClient/PDClient/FeatureFlags/Resource/ExternalFeatureFlagConfigurationResolver.swift:43 (URL), UnleashPollerSession.swift:31 (send), UnleashFeatureFlagsResource.swift:60 (client setup). Same paths in mac-drive.
- **Feature:** Drive feature flags. Started by `DefaultDriveFeatureFlagsProvider.start` (PDCore/PDCore/FeatureFlags/Domain/DriveFeatureFlagsProvider.swift:107), first awaited in `Tower.onFirstBoot` (`try? await featureFlags.startAsync()`, PDCore/PDCore/Tower.swift:634). Failure is ignored; cached values are used.
- **Auth:** bearer session. The Unleash client sets `Authorization: {apiKey}` but ProtonCore replaces it with `Bearer {accessToken}` when a session exists (see transport facts). `UnleashEndpoint` does not override `isAuth`, so it is `true`.
- **Headers:** from the Unleash `Poller` (unleash-proxy-client-swift 2.4.0, not vendored in the repos; read from the public tag): `Content-Type: application/json`, `If-None-Match: {etag, "" on first call}`, `unleash-appname: Proton Drive`, `unleash-connection-id: {UUID}`, `unleash-sdk: unleash-client-swift:{version}`; plus ProtonCore defaults. API key constant `8a70ae0ecfe71c50100d667afd0ad72c079064296b92df0a4529011e` (overwritten on the wire as noted).
- **Query:** percent-encoded Unleash context (`Context.toURIMap()`). The client is built with `environment` = `atlas-dev` for `.black`/`.blackPayment`, `atlas-{scientist}` for `.custom(scientist)`, otherwise nil; `UnleashClient` default `appName` is `unleash-swift-client` (Drive passes none to `UnleashClient`) and a random numeric `sessionId`. Exact key list: not determined from source (the `Context` type is in the unvendored library).
- **Request body:** none.
- **Response:** passed through `JSONSerialization` then decoded by the library as `FeatureResponse`. Fields the Drive code relies on: `toggles[]` with `name` (String), `enabled` (Bool), `impressionData` (Bool), `variant` with `name` and optional `payload.value` (String). Full required-field list: not determined from source. Keys are lower camel case here (Unleash format, not Proton PascalCase). The response must be a JSON object: ProtonCore delivers a dictionary and `UnleashPollerSession` re-serialises it.
- **Error codes handled:** HTTP 304 = no change (macOS 3.2.0 guards against a second `start` because a 304 never posts `ready`/`update`); 400-598 = `.network`; non-200 otherwise = `.unhandledStatusCode`. `Etag` response header is stored and replayed.
- **Notes:**
  - Polling interval: 600 s in production builds, 300 s when `Constants.buildType.isQaOrBelow` (DriveFeatureFlagsProviderFactory.swift:103-109). iOS also forces a refetch on every `UIApplication.didBecomeActiveNotification`.
  - Metrics are disabled (`disableMetrics: true`), so no `/client/metrics` posts.
  - Defaults: a flag absent from the response is `false` (`client?.isEnabled(name:) ?? false`; library returns `toggle?.enabled ?? false`). After each update every `ExternalFeatureFlag` case is written to UserDefaults via `FeatureFlagCatalog`; before the first successful fetch the persisted value is used, default `false` (`PersistedFeatureFlag.wrappedValue`). A flag with no `@PersistedFeatureFlag` entry always reads `false`. Unknown flags sent by the server are ignored. A server returning `{"toggles":[]}` yields: all rollout flags off, all `...Disabled` kill switches off.
  - DEBUG iOS UI/unit tests only: `ExternalFeatureFlagsOverrideResource` returns `true` for every flag not ending in `Disabled`.
  - Only `DriveMobileUpsellPlan` reads a variant payload (`hasPayload`).
  - ProtonCore's own `FeatureFlagsRepository.shared.fetchFlags()` hits the same path with ProtonCore's client (`DefaultRemoteFeatureFlagsDataSource`, core); Drive triggers it from `PMAPIClient.refreshFeatureFlags` (PDCore/PDCore/Networking/PMAPIClient.swift:296) and `InitialServices`. Core flags Drive reads: `CoreFeatureFlagType.dynamicPlan`, `.accountRecovery`, `.easyDeviceMigrationDisabled`, `.changePassword` (iOS settings).
  - `ExternalFeatureFlag` raw values (iOS 3.1.0, PDClient/PDClient/FeatureFlags/Domain/ExternalFeatureFlag.swift): `DrivePhotosUploadDisabled`, `DriveLogsCompressionDisabled`, `DriveDomainReconnectionEnabled`, `DrivePostMigrationJunkFilesCleanup`, `PushNotifications`, `DriveiOSDebugMode`, `DriveOneDollarPlanUpsell`, `DriveDisablePhotosForB2B`, `DriveMacFullResyncAlwaysVisibleDisabled`, `DriveMacPromoBannerDisabled`, `DriveMacGradualRolloutChannelEnabled`, `DriveMacAbnormalExitRelaunchDisabled`, `DriveSharingMigration`, `DriveSharingExternalInvitations`, `DriveSharingDisabled`, `DriveSharingExternalInvitationsDisabled`, `DriveSharingAdminPermissions`, `DrivePublicShareEditMode`, `DrivePublicShareEditModeDisabled`, `DriveShareURLBookmarking`, `DriveShareURLBookmarksDisabled`, `RatingIOSDrive` (legacy, not from Unleash), `DriveRatingBooster`, `DriveDynamicEntitlementConfiguration`, `DriveCopyDisabled`, `DrivePhotosTagsMigrationDisabled`, `DocsSheetsEnabled`, `DocsSheetsDisabled`, `DocsCreateNewSheetOnMobileEnabled`, `DriveiOSPaymentsV2`, `DriveMobileUpsellPlan`, `DriveCryptoEncryptBlocksWithPgpAead`, `DriveMacFileProviderBatchingDisabled`, `DriveMacDecryptPassphraseIterativeDisabled`, `DriveiOSSDKNodeOperations`, `DriveDownloadVerificationDisabled`, `DriveUploadVerificationDisabled`, `DriveiOSSDKCreateFolder`, `DriveiOSSDKTrashNode`, `DriveiOSSDKTrashOperations`, `DriveiOSSDKDevicesOperations`, `DriveSyncMetadataScanV2Enabled`, `DriveClientTestsEnabled`, `DriveiOSUnlimitedPickerSelection`, `DriveiOSDownloadMultiple`, `DriveiOSPhotosGridZoom`.
  - macOS 3.2.0 differences in the enum: adds `DriveMacRefreshEventResyncDisabled`, `DriveSmallFileUpload`, `DriveiOSSDKDevices`, `DriveiOSSDKLeaveSharedNode`, `DriveiOSSDKPhotosUpdate`, `DriveiOSSDKPhotosSaveToTimeline`, `DriveiOSAudioRecording`; replaces `DriveiOSPaymentsV2` with `DriveiOSPaymentsSDK`.

### `GET /core/v4/features/RatingIOSDrive`
- **Source:** ios-drive/PDCore/PDCore/FeatureFlags/Resource/Legacy/GetLegacyRatingIOSEndpoint.swift:27; caller LegacyFeatureFlagsResource.swift:87. Same in mac-drive.
- **Feature:** legacy per-user "may show App Store rating prompt" flag. Fetched at `start` and then on a repeating timer with the same interval as Unleash (600 s / 300 s QA).
- **Auth:** bearer session. **Headers:** defaults. **Query:** none. **Request body:** none.
- **Response:** `Code` Int required; `Feature` object required with `Value` Bool required. Decode failure is swallowed (value stays `false`).
- **Error codes handled:** on failure the update publisher still fires; error code `111222333` (servers unreachable) is not reported to Sentry.
- **Notes:** result is stored as `ExternalFeatureFlag.ratingIOSDrive`. The request is sent on macOS too although nothing there consumes the flag.

### `PUT /core/v4/features/RatingIOSDrive/value`
- **Source:** ios-drive/PDCore/PDCore/FeatureFlags/Resource/Legacy/DisableLegacyRatingIOSEndpoint.swift:25 (defined in mac-drive too, never called there).
- **Feature:** after the rating flow runs, `RatingBoosterFlowController` calls `repository.disableRatingIOS()` (ios-drive/ProtonDrive-iOS/ProtonDrive/Scenes/Upsell/RatingBooster/Application/RatingBoosterFlowController.swift:63).
- **Auth:** bearer session. **Headers:** defaults. **Query:** none.
- **Request body:** `Value` Bool, always `false`.
- **Response:** ignored (`{ _, _ in }`). **Error codes handled:** none.

### `GET /core/v4/events/latest`
- **Source:** ios-drive/PMEventsManager/Sources/PMEventsManager/GeneralEventsLoop/EventAPIRoutes.swift:30; caller GeneralEventsLoop.swift:61. Identical in mac-drive.
- **Feature:** obtains the starting cursor for the core (account) events loop when none is stored (`EventsLoopError.missingLatestLoopEventID` in `LoopOperation`).
- **Auth:** bearer session. **Headers:** defaults. **Query:** none. **Request body:** none.
- **Response:** `Code` Int required, `EventID` String required (`EventLatestIDResponse`).
- **Error codes handled:** none specific; network-type errors are not logged.
- **Notes:** the cursor is stored in the app-group UserDefaults under the key `"GeneralEventsLoop<GeneralEventsLoopProcessor>"`-style type description (`@UserDefaultsStore("\(GeneralEventsLoop.self)")`).

### `GET /core/v5/events/{eventID}`
- **Source:** ios-drive/PMEventsManager/Sources/PMEventsManager/GeneralEventsLoop/EventAPIRoutes.swift:32; caller GeneralEventsLoop.swift:72; processing in ios-drive/PDCore/PDCore/CoreEvents/GeneralEventsLoopProcessor.swift:69.
- **Feature:** core events loop; keeps user, addresses, settings, subscription, contacts in sync. See "Event system".
- **Auth:** bearer session. **Headers:** defaults. **Query:** none. **Request body:** none.
- **Response** (`GeneralLoopResponse`; the whole page fails to decode if a present object lacks a required field):
  - `Code` Int required
  - `EventID` String required: next cursor
  - `Refresh` Int required: `1` means cache outdated
  - `More` Int required: `1` means poll again immediately
  - `User` optional: ProtonCore `User` (ID, Name?, UsedSpace, UsedBaseSpace?, UsedDriveSpace?, Currency, Credit, CreateTime?, MaxSpace, MaxBaseSpace?, MaxDriveSpace?, MaxUpload, Role, Private, Subscribed, Services, Delinquent, OrgPrivateKey?, Email?, DisplayName?, Keys[], AccountRecovery?, LockedFlags?, Flags?). Stored only if different from the cached one.
  - `UsedSpace` Double optional: patched into the cached user.
  - `Addresses[]` optional, each `ID` String required, `Action` Int required, `Address` optional (ProtonCore `Address`). Merged by ID (nil address removes), then sorted by `Order`.
  - `UserSettings` optional; when present all of these are required unless marked `?`:
    `Password {Mode Int, ExpirationTime String?}`, `2FA {Enabled Int, Allowed Int, ExpirationTime String?, U2FKeys [{Label, KeyHandle, Compromised Int}], RegisteredKeys [{AttestationFormat, CredentialID (bytes), Name}]}`, `News` Int, `Locale` String, `LogAuth` Int, `InvoiceText` String, `Density` Int, `Theme` String?, `ThemeType` Int, `WeekStart` Int, `DateFormat` Int, `TimeFormat` Int, `Welcome` Int, `WelcomeFlag` Int, `EarlyAccess` Int, `Flags {Welcomed Int, EdmOptOut Int?}`, `Referral {Link String, Eligible Bool}`, `Telemetry` Int, `CrashReports` Int, `PasswordMode` Int, `DeviceRecovery` Int, `TOTP` Int.
    Drive uses only `Telemetry` (0 = opted out) and `CrashReports` (0 = opted out).
  - `Subscription` optional: `ID`, `InvoiceID?`, `Cycle` Int, `PeriodStart` Int, `PeriodEnd` Int, `CouponCode?`, `Currency`, `Amount` Int, `Plans[]` (ProtonCorePayments `Plan`), `Renew` Int. Triggers `entitlementsManager.updateEntitlements()`.
  - `Organization` optional (ProtonCorePayments `Organization`): decoded, not processed.
  - `Contacts[]` optional: `ID` required, `Action` required, `Contact` optional `{ID, Name, UID, ModifyTime (unix seconds), ContactEmails [{Email, IsProton Int, Defaults Int, LastUsedTime (unix seconds), ContactID, Order Int}], LabelIDs [String]}` (all required when `Contact` present).
  - `Labels[]` optional: `ID`, `Action`, `Label` optional `{ID, Name, Path, Type Int, Color, Order Int}`. `Type` enum `LabelType`: 1 messageLabel, 2 contact, 3 messageFolder; only type 2 is used. An unknown `Type` value fails the whole page.
  - `DriveShareRefresh` optional: `{Action Int}`. Only `Action = 2` expected; it is a no-op in both apps.
  - `Action` enum (`UInt8`): 0 delete, 1 create, 2 update. Any other value fails decoding of the page.
  - Not decoded: `Pushes`, `Notices`, `Invoices`.
- **Error codes handled:** none specific.
- **Notes:** `RegisteredKeys[].CredentialID` is a Swift `Data` decoded with `.deferredToData`, i.e. a JSON array of byte integers, not base64. The safest server behaviour is to omit `UserSettings` from event pages unless every required field is populated.

### `GET /drive/volumes/{volumeID}/events/latest`
- **Source:** ios-drive/PDClient/PDClient/GET/LatestEventEndpoint.swift:28 (covered in the GET section); used by `CloudSlot.fetchInitialEvent(ofVolumeID:)` (PDCore/PDCore/CloudSlot/CloudSlot.swift:789) from `DriveEventsLoop.initialEventUnknown` (PDCore/PDCore/CoreEvents/DriveEventsLoop.swift:88) and, macOS only, `Tower.captureMainVolumeEventCursorForFullResync`.
- **Auth:** bearer session. **Headers:** PDClient defaults. **Query/body:** none.
- **Response:** `Code` Int required, `EventID` String required.
- **Notes:** see "Event system".

### `GET /drive/volumes/{volumeID}/events/{eventID}`
- **Source:** ios-drive/PDClient/PDClient/GET/EventsEndpoint.swift:107 (covered in the GET section); used by `CloudSlot.scanEventsFromRemote` from `DriveEventsLoop.poll` (DriveEventsLoop.swift:103).
- **Auth:** bearer session. **Headers:** PDClient defaults. **Query/body:** none.
- **Response:** `Code` Int required; `Events[]` required; `EventID` String required; `More` Int required (0/1 only); `Refresh` Int required (0/1 only). Each event: `EventID` String required, `EventType` Int required, `CreateTime` number required, `ContextShareID` String (required except for delete events), `Link` required (full `Link` for create/update; for delete only `{LinkID}` is needed), `Data` optional `{ExternalInvitationSignup String?}`.
- **Error codes handled:** API `Code` 2011 ("no share memberships in this volume"): iOS removes that shared-volume loop; `Code` 2000 with `Error == "Volume is locked."` (exact string match): triggers a volume-lock check. Network errors are silent.
- **Notes:** `EventType` raw values: 0 delete, 1 create, 2 updateContent, 3 updateMetadata. Any value outside 0-3, or `More`/`Refresh` outside 0-1, fails decoding of the whole page.

### `GET /core/v4/settings`
- **Source:** ios-drive/PDCore/PDCore/User/GeneralSettings.swift:96 (route), :48 and :62 (calls). Same in mac-drive.
- **Feature:** reads account settings to learn telemetry and crash-report opt-out. Called from `Tower.onFirstBoot` (Tower.swift:635, fire and forget) and `GeneralSettings.bootstrap()` (blocking on first launch, background afterwards).
- **Auth:** bearer session. **Headers:** defaults. **Query:** none. **Request body:** `parameters` is `[:]` on a GET, nothing meaningful is sent.
- **Response:** `Code` Int required; `UserSettings` object required, same shape and required fields as in `/core/v5/events` above. A missing required field fails the decode; in `fetchUserSettings` the failure is ignored, in first-launch `bootstrap()` it throws.
- **Error codes handled:** none. Skipped with `NetworkStateError.deviceIsOffline` when unreachable (iOS checks `currentState.isReachable`, macOS `await isConfirmedReachable`).
- **Notes:** the decoded settings are stored encrypted (`@SecureStorage(label: "userSettings")`) and mirrored to `localSettings.optOutFromTelemetry` / `optOutFromCrashReports`. Opt-out from telemetry suppresses all `/data/v1/metrics` posts (`ObservabilityConstrainedRequestPerformer`).

### `GET /core/v4/organizations` (core)
- **Source:** request type protoncore_ios/libraries/Payments/Sources/DataServices/APIService/Requests/OrganizationsRequest.swift:34; callers ios-drive/PDCore/PDCore/TabbarSettingUpdater/TabbarSettingUpdater.swift:56 (both repos) and ios-drive/ProtonDrive-iOS/ProtonDrive/Scenes/Populate/Bootstrapping/B2BUserStatusStarter.swift:83 (iOS only).
- **Feature:** decides whether the user is B2B so the Photos tab/backup is hidden. Only sent when flag `DriveDisablePhotosForB2B` is enabled.
- **Auth:** bearer session. **Headers:** defaults.
- **Response (fields Drive reads from the raw dictionary):** `Organization.PlanName` String. B2B if it is one of `mailpro2022`, `mailbiz2024`, `bundlepro2024`, `drivebiz2024`, `bundlepro2022`, `enterprise2022`.
- **Error codes handled:** API code 2501 is treated as "not B2B" without error (`B2BUserStatusStarter`); any other failure also falls back to not B2B.

### `GET /contacts/v4/contacts`
- **Source:** ios-drive/PDContacts/Sources/PDContacts/Models/ContactRequest.swift:21; caller ContactsManager.swift:226. Identical file in mac-drive, never instantiated there.
- **Feature:** sharing screen invitee suggestions: `ContactsController` calls `fetchIntegralContacts()` (ios-drive/PDCore/PDCoreIOS/Sharing/SharingMember/Application/ContactsController.swift:73).
- **Auth:** bearer session. **Headers:** defaults.
- **Query:** `Page` Int required (starts at 0), `PageSize` Int required (always 1000). Appended to the path string.
- **Response:** `Code` Int, `Total` Int, `Contacts[]` each `{ID, Name, UID, CreateTime, ModifyTime, LabelIDs [String]}`; all required.
- **Error codes handled:** none.
- **Notes:** pagination loops until the accumulated count equals `Total` exactly; a server whose `Total` never matches causes an endless loop. `CreateTime`/`ModifyTime` are decoded with Foundation's default date strategy (a number, interpreted as seconds since 2001-01-01), so send a JSON number. Result is cached in memory for the process lifetime and then kept current by `Contacts`/`Labels` core events.

### `GET /contacts/v4/contacts/emails`
- **Source:** ios-drive/PDContacts/Sources/PDContacts/Models/EmailRequest.swift:21; caller ContactsManager.swift:248.
- **Feature:** same as above, fetched in parallel with contacts.
- **Auth:** bearer session. **Query:** `Page`, `PageSize` (0-based, 1000).
- **Response:** `Code` Int, `Total` Int, `ContactEmails[]` each `{ContactID String, Email String, Defaults Int (1 = true), Order Int, IsProton Int (1 = true), LastUsedTime number}`; all required.
- **Notes:** same `Total` loop condition. Emails are attached to contacts by `ContactID` and sorted by `LastUsedTime` descending.

### `GET /core/v4/labels`
- **Source:** ios-drive/PDContacts/Sources/PDContacts/Models/GroupLabelRequest.swift:21; caller ContactsManager.swift:252.
- **Feature:** contact groups for the sharing screen.
- **Auth:** bearer session. **Query:** `Type=2` (constant).
- **Response:** `Code` Int, `Labels[]` each `{ID, Name, Order Int, Color}`; all required. No pagination.

### `GET /core/v4/keys/all`
- **Source:** ios-drive/PDContacts/Sources/PDContacts/Models/PublicKeyRequest.swift:21; caller ContactsManager.swift:139.
- **Feature:** look up an invitee's public keys before sending a share invitation and to tell internal from external users. Call sites: `InvitationInteractor.swift:140`, `ContactsController.swift:80`, `ExternalInvitationConverter.swift:88`, `FFinderViewModel.swift:269` (all iOS).
- **Auth:** bearer session.
- **Query:** `Email` String required (interpolated without explicit percent-encoding), `InternalOnly` Int required (1 or 0; every Drive call site uses 1).
- **Response:** `Code` Int required; `IsProton` Int required (1 = true); `ProtonMX` Bool required; `Warnings` [String] required; `Address` required `{Keys [{Flags Int, PublicKey String (armored), Source Int}]}`; `Unverified` optional, same shape as `Address`.
- **Error codes handled:** none in PDContacts; callers treat failure (`try?`) as "no keys, external user".
- **Notes:** `Flags` bits: 1 = not compromised (can verify), 2 = not obsolete (can encrypt). Successful responses are cached 5 minutes per (email, internalOnly). The share key packet for the invitee is encrypted to these keys.

### `HEAD /core/v4/tests/ping`
- **Source:** ios-drive/PDCore/PDCore/Networking/Domain/HostPingInteractor.swift:64. Same in mac-drive.
- **Feature:** `MonitorConnectionStateResource` runs it on every `NWPathMonitor` update when the path uses Wi-Fi, Ethernet or cellular, and again with exponential backoff while offline.
- **Auth:** unauthenticated. Sent with `URLSession.shared`, not through ProtonCore, so no Proton headers at all. URL is `{doh.getCurrentlyUsedHostUrl()}/core/v4/tests/ping`.
- **Response:** body ignored. Any completed HTTP exchange counts as reachable, whatever the status; a "too many redirects" error (-1007) also counts. Timeout 3 s.
- **Notes:** if this fails the client tries `HEAD https://status.proton.me`. If both fail the app considers itself offline and skips several bootstrap calls. A self-hosted server only needs to answer the HEAD with anything.

### `HEAD https://status.proton.me`
- **Source:** HostPingInteractor.swift:72. Fallback described above; hard-coded third-party host, unauthenticated, 3 s timeout.

### `POST /auth/v4/sessions/forks` (core)
- **Source:** protoncore_ios/libraries/Authentication/Sources/Endpoints/ForkSessionEndpoint.swift:56. Drive callers: ios-drive/PDCore/PDCore/SpecificForFileProvider/SessionRelatedCommunication.swift:187 and ios-drive/PDCore/PDCore/AuthenticatedWebSession/Resource/ChildSessionSelectorRepository.swift:56 (both repos).
- **Feature:**
  1. The main app forks a child session for its File Provider extension (`fetchNewChildSession`), then immediately redeems it with `GET /auth/v4/sessions/forks/{selector}`.
  2. Web hand-off: `AuthenticatedWebSessionInteractor.execute(type:)` forks a session whose selector is placed in a URL fragment opened in a web view or browser (Proton Docs, account lite checkout, web Drive volume recovery).
- **Auth:** bearer session (parent).
- **Request body:** `ChildClientID` String required; `Independent` Int required (Drive always 0); `Payload` String optional (base64).
  - `ChildClientID` values sent by Drive: `iOSDrive` (iOS extension), `macOSDrive` (macOS extension), `web-docs`, `WebAccountLite`, `WebDrive` (`ForkSessionType`).
  - `Payload`: omitted for the extension fork. For web hand-off it is the AES-GCM encryption of the JSON `{"type":"default","keyPassword":"{user key passphrase}"}`; the random AES key never reaches the server, it travels in the URL fragment as `sk` (base64url).
- **Response:** `Selector` String required.
- **Notes:** the server must store `Payload` opaquely and return it when the web client redeems the selector.

### `GET /auth/v4/sessions/forks/{selector}` (core)
- **Source:** protoncore_ios/libraries/Authentication/Sources/Endpoints/ChildSessionEndpoint.swift:44; reached through `authenticator.performForkingAndObtainChildSession` (SessionRelatedCommunication.swift:187).
- **Feature:** the main app obtains credentials for the extension's child session and stores them for the extension (`storeNewChildSessionCredential`). Response contract: see the ProtonCore section.

### `DELETE /auth/v4` (core)
- **Source:** protoncore_ios/libraries/Authentication/Sources/Endpoints/EndSessionEndpoint.swift:33; callers ios-drive/PDCore/PDCore/Tower.swift:512 (`removeSessionInBE`, both repos) and ios-drive/ProtonDrive-iOS/ProtonDrive/DependencyContainer/DriveSignOutManager.swift:122.
- **Feature:** sign out. Failure is logged and ignored; local data is wiped regardless.

### `GET /users` and `GET /addresses` (core)
- **Source:** protoncore_ios/libraries/Authentication/Sources/Endpoints/UserEndpoint.swift:34 and AddressesEndpoint.swift:37 (paths exactly as written there); callers ios-drive/PDCore/PDCore/User/AddressManager.swift (`fetchAddresses` then `fetchUserInfo`).
- **Feature:** at boot (`Tower.getAddress`) when user or addresses are not cached: addresses first, then user; the mailbox passphrase is validated against the returned keys, then both are stored.
- **Notes:** `GET /users` is also used as a deliberate dummy authenticated request to force ProtonCore's synchronised token refresh after the SDK HTTP layer sees a 401 (ios-drive/PDSDKCore/PDSDKCore/HttpClient/MetadataUpdaterAwareHttpCallExecutor.swift:195).

### `POST /core/v4/reports/bug`
- **Source:** ios-drive/PDClient/PDClient/POST/ReportBugEndpoint.swift:47 (covered in the POST section); caller ios-drive/ProtonDrive-iOS/ProtonDrive/Scenes/Settings/BugReport/Services/BugReportService.swift:40.
- **Feature:** iOS Settings, Report a problem (`BugReportViewModel.swift:89`). macOS never calls it; it opens `https://proton.me/support/contact`.
- **Auth:** bearer session. Sent with `apiService.performUpload(request:files:)`, i.e. multipart form data.
- **Request body (form fields):** `OS`, `OSVersion`, `Client`, `ClientVersion`, `ClientType` (Int rendered as String), `Title`, `Description`, `Username`, `Email`; plus one file part per attached log file, keyed by the file's last path component.
- **Response:** ignored apart from error.

### `POST /data/v1/stats/multiple`
- **Source:** ios-drive/PDClient/PDClient/POST/TelemetryEndpoint.swift:51 (covered in the POST section); caller `Client.saveTelemetry` (PDClient/PDClient/Telemetry/Resource/Client+Telemetry.swift:21) from `ConcreteTelemetrySendEventsInteractor` (PDCore/PDCore/Telemetry/Common/Domain/TelemetrySendEventsInteractor.swift:37).
- **Feature:** photos telemetry, gated by the telemetry setting. Failures are ignored (`try?`).
- **Auth:** bearer session. Path is absolute (not under `/drive`).
- **Request body:** `EventInfo[]` each `{MeasurementGroup String, Event String, Values {String: Double}, Dimensions {String: String}}`.
  - `MeasurementGroup` is always `drive.any.photos`.
  - `Event` values: `backup.stopped`, `setting.enabled`, `setting.disabled`, `backup.update`, `backup.background.start`, `backup.background.update`, `upload.done`, `upsell_photos` (PDCore/PDCore/Telemetry/Common/Resource/TelemetrySerializer.swift).
- **Response:** `Code` Int required.
- **Notes:** ProtonCore's separate single-event `POST /data/v1/stats` (`TelemetryService`) is only configured by Drive (`setApiService`, `setTelemetryEnabled` in `InitialServices`); events on it come from ProtonCore's own login/signup screens.

### `POST /data/v1/metrics` (core)
- **Source:** protoncore_ios/libraries/Observability/Sources/Network/ObservabilityEndpoint.swift:27; Drive reports through `ObservabilityEnv.report(...)` in PDCore, PDFileProvider, PDSDKCore and (macOS) PDLogin-macOS.
- **Feature:** counters and histograms (upload/download success rates, integrity errors, full-resync outcomes, SDK verification). Batched by ProtonCore.
- **Auth:** bearer session when available (ProtonCore-defined).
- **Request body (as read back by Drive's own interceptor, ios-drive/PDCore/PDCore/Telemetry/Dumper/ObservabilityInterceptingRequestPerformer.swift):** `Metrics[]` each `{Name String, Version Int, Data {Value number, Labels {String: String}}}`.
- **Notes:** all posts are dropped client-side when the user opted out of telemetry (`ObservabilityConstrainedRequestPerformer`, PDCore/PDCore/Observability/ObservabilityConstrainedRequestPerformer.swift). The interceptor that mirrors metrics to a local file is compiled for macOS only. The server can answer with any success body.

### `POST /core/v4/devices` (core, iOS only)
- **Source:** protoncore_ios/libraries/PushNotifications/Sources/DeviceRegistrationEndpoint.swift:24; `PushNotificationService(apiService:)` is created and `setup()` called in ios-drive/PDCore/PDCore/SpecificForFileProvider/InitialServices.swift:242 under `#if os(iOS)`, main app only, not in UI tests.
- **Feature:** APNs device-token registration. `AppDelegate` forwards the token (`didRegisterForRemoteNotifications(withDeviceToken:)`), `OnboardingObserver` calls `registerForRemoteNotifications(uid:)`.
- **Request body:** `DeviceToken` String, `Environment` Int (APNs environment), `PublicKey` String.
- **Notes:** see Open questions; the instance handed to the rest of the app appears to be nil.

### Sentry: DSN `https://drive-api.proton.me/core/v4/reports/sentry/{15|40}`
- **Source:** ios-drive/PDCore/PDCore/Logging/Sentry/SentryClient.swift:44-46 (same in mac-drive).
- **Feature:** crash and error reporting through the Sentry Cocoa SDK (9.15.0 iOS, 9.35.0 macOS). Project 15 with public key `d673e48788724e299a2dc4cd2cf004f5` on iOS, project 40 with `6d203fc5b3a5403b8c95d6100be9994e` on macOS.
- **Auth:** Sentry DSN key, no Proton session. Host is hard-coded to production and does not follow the configured environment.
- **Notes:** `environment` is `production` (or `dev_001` in DEBUG); crash handler disabled when the user opted out of crash reports; `event.user.id` is the Proton user ID. Exact envelope path under the DSN: not determined from source (inside the Sentry SDK). A self-hosted deployment cannot redirect this without rebuilding the app.

### `GET https://proton.me/download/drive/macos/appcast.xml` (macOS only)
- **Source:** mac-drive/ProtonDrive-macOS/ProtonDriveMac/Info.plist:97-100 (`SUFeedURL`, `SUPublicEDKey = vzrx5ghGCQDN3aMiABJ5eKylqSKzgXumHXqJxgBym7M=`, `SUEnableAutomaticChecks = true`); logic in mac-drive/ProtonDrive-macOS/ProtonDriveMac/Scenes/Settings/AppUpdateService.swift.
- **Feature:** Sparkle auto-update. Check interval 24 h, 1 h after an update was found; automatic download enabled. Channels: `stable` always, plus `gradual-rollout` when flag `DriveMacGradualRolloutChannelEnabled` is on. Disabled in debug builds unless overridden.
- **Auth:** none. Hard-coded host; QA builds can override the feed URL in QA settings.

### QA-only calls (macOS, `#if HAS_QA_FEATURES`)
- **Source:** mac-drive/ProtonDrive-macOS/ProtonDriveMac/QA Settings/QASettingsViewModel.swift:348-394. The whole file is wrapped in `#if HAS_QA_FEATURES`, so these are absent from release builds.
- `GET {host without /api}/internal-api/quark/raw::jail:unban`, `POST {host}/internal-api/system/env?JAILS_ENABLED=1&DOCS_JAIL_SERVICE_LEVEL=4&DRIVE_SERVICE_LEVEL=4` and the same with `JAILS_ENABLED=0&DOCS_JAIL_SERVICE_LEVEL=1&DRIVE_SERVICE_LEVEL=1`: sent with an ephemeral `URLSession`, no auth, results ignored. They toggle rate-limit "jails" on Proton test environments.
- `GET /drive/volumes` via a local `RetryingControlledVolumesEndpoint` (response `{Code}`): hammered to provoke HTTP 429.
- Nothing in ios-drive references `/internal-api`.

### Arbitrary URL download (iOS only)
- **Source:** ios-drive/PDCore/PDCoreIOS/Picker/Usecase/NSItemProviderURLUsecase.swift:80.
- **Feature:** when another app shares a web URL into Drive (share extension or picker), `URLSession.shared.downloadTask` fetches that URL and uploads the result. Not a Proton API call; if the response is HTML inside the extension a `.txt` with the URL is saved instead.

### ProtonCore flows started by Drive (no Drive-declared requests)
| Trigger in Drive | ProtonCore entry point | Platform |
|---|---|---|
| Login / signup UI | `LoginAndSignup` via `DriveLoginAndSignupAuthenticator` (ios-drive/ProtonDrive-iOS/ProtonDrive/Scenes/Authenticate/View/) | iOS |
| Login UI | `LoginService.login`, `provide2FACode` / `provideFido2Signature`, `finishLoginFlow(mailboxPassword:passwordMode:)` (mac-drive/PDLogin-macOS/PDLogin-macOS/) | macOS |
| Unauthenticated session before login | `apiService.acquireSessionIfNeeded` (`InitialServices`, `PMAPIClient`, macOS `UnauthSessionProvider`) | both |
| Human verification | `HumanCheckHelper(apiService:clientApp: .drive)` | both |
| Subscriptions / in-app purchase | `Payments(...)` in ios-drive/PDCore/PDCoreIOS/Subscriptions/Injection/SubscriptionsFactory.swift:46 | iOS |
| Delete account | `AccountDeletionService(api:)` (ios-drive/ProtonDrive-iOS/ProtonDrive/Scenes/Settings/DeleteAccountViewModel.swift:41) | iOS |
| Change password, account recovery, security keys | `PasswordChangeModule`, `AccountRecoveryModule`, `SecurityKeysViewController` (iOS settings) | iOS |
| Core feature flags | `FeatureFlagsRepository.shared.fetchFlags()` | both |
| Token refresh | automatic in `PMAPIService` (`/auth/v4/refresh`) | both |

---

## Event system

Two kinds of loops share one serial `OperationQueue` (`EventPeriodicScheduler`,
PMEventsManager/Sources/PMEventsManager/EventPeriodicScheduler.swift): one general (core) loop and
any number of "special" Drive loops, one per volume ID.

**Scheduling.** A repeating main-run-loop timer fires every `timingController.getInterval()`
seconds and refills the queue: the general loop is enqueued whenever it is not already queued; Drive
loops are enqueued if not queued and the timing controller says they are ready. `start()` also
refills immediately.
- macOS: `SingleVolumeEventLoopsTimingController(interval:)`; interval is
  `RuntimeConfiguration.shared.eventLoopInterval`, default 90 s
  (mac-drive/ProtonDrive-macOS/ProtonDriveSharedMac/RuntimeConfiguration.swift:56). Every enabled
  loop runs on every tick. So both `/core/v5/events` and the main volume's events are polled every 90 s.
- iOS: `MultipleVolumesEventLoopsTimingController`. Timer tick 30 s (10 s in DEBUG)
  (PDCore/PDCore/EventsProcessor/Timing/Domain/EventLoopTimingConstants.swift). The core loop
  therefore polls every 30 s. Per-volume minimum spacing: own volumes (main, photos) 30 s foreground /
  30 min background; shared volume currently open by the user 30 s; other shared volumes 10 min;
  any shared volume in background 24 h. Per tick: every due own volume plus at most one shared volume
  (the most overdue). The `eventLoopInterval: 90` passed by the iOS app is unused on iOS.
- `forcePolling(volumeIDs:)` resets the history so the named volumes (or all) are due immediately.

**Per-volume, not per-share.** The only Drive event routes used are
`/drive/volumes/{volumeID}/events/latest` and `/drive/volumes/{volumeID}/events/{eventID}`. No
`/drive/shares/{shareID}/events` or `/drive/v2/...events` request exists in either repo. "Legacy" in the
code (`LegacyEventsConveyor`, `LegacyEventsReferenceStorage`, `LegacyEvent`) refers to local storage
of events from before links carried a `VolumeID`, not to a different endpoint.
- iOS loops: main volume always; photos volume and every other known (shared) volume when not
  running in an extension (`Tower.intializeEventsSystem`). Shared-volume loops are added/removed as
  shares appear; error code 2011 removes one.
- macOS loops: main volume only. The app polls and records (`.pollAndRecord`); the File Provider
  extension only processes recorded events (`.processRecords`) and makes no event requests. iOS app
  and iOS File Provider both run `.full`.

**One iteration (`LoopOperation.main`).**
1. No stored cursor: call the `latest` route, store `EventID` as cursor, stop. No events are
   requested in that iteration.
2. Otherwise `poll(since: cursor)`.
3. If `Refresh == 1`: `nukeCache()` and stop (the cursor is not advanced from this page).
   - Core loop: posts the `nukeCache` notification; the app wipes its metadata cache and re-bootstraps.
   - Drive loop: clears recorded events and all cursors for that loop; the next tick refetches `latest`.
     macOS additionally calls `volumeRequiresFullRefresh` which starts a full resync (unless
     `DriveMacRefreshEventResyncDisabled`). iOS does not rebuild the tree on a Drive `Refresh`.
4. Else process the page, then store `EventID` as the new cursor.
5. If `More == 1`: enqueue another operation for the same loop at once, without waiting for the timer.
- The server must always return `EventID`; when there is nothing new it returns the same ID with an
  empty `Events` array.

**Drive event processing** (PDCore/PDCore/CoreEvents/DriveEventsLoopProcessor.swift). Events are
first persisted, then applied in order:
- `create` (1): applied if the node exists with a different state, or its parent exists, or it is a
  photo from a volume that is not the user's photo volume; an existing node with the same state is disregarded.
- `updateMetadata` (3): applied if the node or the new parent is known (moves, renames, trash state).
- `delete` (0): node removed if known.
- `updateContent` (2): if the active revision ID differs, cached revision data and thumbnails are dropped and the link re-applied.
- Ignored events flip `finishedFetchingShareURLs` / `finishedFetchingTrash` to false so those lists are refetched.
- An `updateMetadata` on a link with no `ParentLinkID` (a share root) triggers a volume-lock check.
- iOS only: `Data.ExternalInvitationSignup` on a create/updateMetadata event starts conversion of that
  external invitation to an internal one (needs `Link.SharingDetails.ShareID`).
- The `Link` inside events is the same model as the links endpoints; `Link.VolumeID` is used to build identifiers.

**Core loop fields used:** `User`, `UsedSpace`, `Addresses`, `UserSettings`, `Subscription`,
`Labels` (processed before `Contacts`), `Contacts`, `DriveShareRefresh` (no-op). `Organization` is
decoded and ignored. See the `/core/v5/events/{eventID}` section for shapes.

---

## iOS vs macOS differences

Method: `diff -rq` of PDClient, PDCore, PMEventsManager, PDContacts, PDFileProvider, PDSDKCore
between the two repos, then reading every differing file that touches networking.

**Packages identical on the wire:** PMEventsManager and PDContacts differ only in build files.

**PDClient**
- `PUT /drive/shares/{shareID}/urls/{urlID}`: `UpdateShareURLEndpoint` exists in ios-drive
  (PDClient/PDClient/PUT/UpdateShareURLEndpoint.swift:73) and is removed in mac-drive (only the
  parameter types remain).
- `x-pm-client-features`: iOS 3.1.0 sends `Drive.DriveiOSPaymentsV2` only when flag
  `DriveiOSPaymentsV2` is on. In mac-drive's copy the iOS branch is unconditionally `true` and the
  macOS branch `false`, so the macOS app never sends this header.
- `ExternalFeatureFlag`: macOS adds 7 cases and renames one (listed under `/feature/v2/frontend`).
- Unleash library: iOS `unleash-proxy-client-swift` 2.4.0; macOS `unleash-ios-sdk` 2.5.2. macOS
  refuses a second `start` after a successful fetch and maps the library's `.noResponse` to
  `URLError(.notConnectedToInternet)`.
- ProtonCore: iOS 37.3.0, macOS 38.0.0. Sentry 9.15.0 vs 9.35.0.
- `Version` parsing of `x-pm-drive-platform-requirements`: macOS strips a `-suffix`
  (`0.25.0-rust` reads as `0.25.0`); iOS does not.
- `RateLimitGate`: same behaviour, injectable clock on macOS.

**Event system**
- Loops: iOS polls main + photos + shared volumes with tiered timing; macOS polls only the main
  volume every 90 s (configurable in QA builds).
- Storage: iOS `VolumeEventsConveyor` per volume; macOS `LegacyEventsConveyor`.
- `Refresh == 1` on a Drive loop: macOS triggers a full metadata resync; iOS only resets the cursor.
- macOS-only extra use of `GET /drive/volumes/{volumeID}/events/latest`: captured before a full
  resync snapshot (`captureMainVolumeEventCursorForFullResync`).
- iOS-only: reacts to event `Data.ExternalInvitationSignup`; removes a shared-volume loop on code 2011;
  deletes File Provider cached files on `updateContent`.

**SDK transport (PDSDKCore/HttpClient)**
- macOS adds `requestSmallUpload`: SDK routes `POST /drive/v2/volumes/{volumeID}/files/small` and
  `POST /drive/v2/volumes/{volumeID}/files/{linkID}/revisions/small` (paths from
  sdk/client/cs/src/Proton.Drive.Sdk/Api/Files/FilesApiClient.cs:126,143), gated by flag
  `DriveSmallFileUpload`. Sent with a plain `URLSession` upload to `{DoH host}{path}`, POST only,
  60 s timeout, redirects refused, headers `Authorization`, `x-pm-uid`, `x-pm-appversion`,
  `x-pm-locale`, `User-Agent`, `Accept: application/vnd.protonmail.v1+json`, optional `x-atlas-secret`.
  A 2xx response without a JSON object body is an error; `Date` response header updates server time.
  iOS 3.1.0 has no small-upload path.
- Both: SDK Drive API calls go through `PMAPIService.request` with a 604800 s timeout; storage
  (block) uploads/downloads use raw `URLSession` with `Authorization: Bearer`, `x-pm-uid`,
  `x-pm-appversion`, `x-pm-locale`, `User-Agent` added by the app. macOS takes `x-pm-uid` from the
  fetched credential's `sessionID`; iOS from `PMAPIService.sessionUID`.
- Both: retries up to 6 tries for Drive API calls, 2 for storage; 401 triggers a `GET /users` to
  force token refresh; 429 feeds the shared gate; 5xx backs off.

**Calls only the macOS app makes**
- Sparkle appcast `https://proton.me/download/drive/macos/appcast.xml`.
- QA-build `/internal-api/...` and the `/drive/volumes` jail probe.
- Login through `PDLogin-macOS` using ProtonCore `LoginService` directly (username/password, TOTP,
  FIDO2 security key via `ASAuthorization`, mailbox password). No signup, no SSO (an SSO challenge is
  treated as an invalid state).
- Small-file upload routes (above).
- Core feature flags are fetched again once the extension's child session or the unauth session is ready
  (`InitialServices`).
- Observability metrics from the login screen (`PDLogin-macOS`).

**Calls only the iOS app makes**
- All PDContacts requests (`/contacts/v4/contacts`, `/contacts/v4/contacts/emails`,
  `/core/v4/labels`, `/core/v4/keys/all`).
- `PUT /core/v4/features/RatingIOSDrive/value`.
- `POST /core/v4/reports/bug`.
- `POST /core/v4/devices` (push registration).
- `GET /core/v4/organizations` from `B2BUserStatusStarter` (the `TabbarSettingUpdater` call exists in
  both, driven by `FirstBootConfiguration.isTabSettingsRequested`).
- Fork-session web hand-off with `ChildClientID` `WebAccountLite` (upsell coupon checkout) and
  `WebDrive` (volume recovery); `web-docs` is available on both.
- ProtonCore payments, account deletion, password change, account recovery, security keys, signup.
- Arbitrary URL download for shared web links (share extension / picker).
- Shared-volume and photo-volume event polling.
- PMSettings and PMSideMenu declare no requests (PMSettings only opens the legal URLs below).

---

## Web URLs opened (not API)

`{base}` is `APIService.Configuration.baseHost`, i.e. the API host with a leading `drive-api.` removed.

| URL | Where | Platform |
|---|---|---|
| `https://docs.{base}/doc?mode=open&volumeId=&linkId=&email=` and `/sheet?...` | `ProtonFileNonAuthenticatedURLFactory` (PDCore/PDCore/ProtonFile/NonAuthenticated/Resource/) | both |
| `https://docs.{base}/login#selector={selector}&sk={key}&returnUrl={encoded /doc or /sheet URL}` | `ProtonFileAuthenticatedURLFactory`; loaded in a web view on iOS (allowed hosts `{base}`, `docs.{base}`, `docs-editor.{base}`, `account.{base}`) | both |
| `https://account.{base}/lite?action=subscribe-account&redirect=protondrive://&start=checkout&disablePlanSelector=true&disableCycleSelector=true&hideClose=true&plan=&cycle=&coupon=&currency=#selector={selector}` | `UpsellCouponURLFactory` (PDCore/PDCoreIOS/Upsell/Common/Resource/) | iOS |
| `https://drive.{base}/login#selector={selector}&sk={key}` | `VolumeLockRecoveryInteractor` (SFSafariViewController) | iOS |
| `https://drive.{base}/{volumeID}/{linkID}?invitation={invitationID}&email={invitee}` | `InvitationLinkAssemblePolicy` (copied/shared invitation link) | iOS |
| `https://drive.{base}/urls/{token and password}` | `BookmarkUrlConstructorInteractor` (open a saved public link) | iOS |
| `https://account.proton.me/drive/dashboard` | `LockedStateBannerVisibility.swift:98`; macOS `UserActions.storageUpgradeURL` (`?email=&ref=`) | both |
| `https://proton.me/support/free-plan-limits` | `LockedStateBannerVisibility.swift:94` | iOS |
| `https://proton.me/support/contact?topic=Proton+Drive&product=drive` | `BugReportViewModel.swift:61` | iOS |
| `https://protonmail.com/support-form` | `Constants.reportBugURL` | iOS |
| `https://protonmail.com/support/knowledge-base/update-required` | `Constants.forceUpgradeLearnMoreURL` | iOS |
| `https://protonmail.com/support/knowledge-base/human-verification/` | `DriveDependencyContainer.swift:79`, `ProtectViewControllerFactory.swift:69` | iOS |
| `https://proton.me/legal/privacy`, `https://proton.me/legal/terms` | PMSettings `PMAboutConfiguration+Defaults.swift` | iOS |
| App Store page from Info.plist key `APPSTORE_PAGE_LINK` | `UpgradeRequirementBannerController`, force-upgrade screen | iOS |
| `https://account.proton.me/u/0/settings/recovery` | localized help text (PDLocalization) | iOS |
| `protondrive://signin`, `protondrive://share-extension`, `protondrive://` | app URL scheme (share extension hand-off, checkout redirect) | iOS |
| `https://drive.proton.me` (`?email=`), `https://drive.proton.me/{shareID}/folder/{linkID}?email=` | `UserActions.LinkActions.openOnlineDriveFolder`; Finder "Open in browser" action | macOS |
| `https://drive.proton.me/trash` | `DeleteAlerter.swift:31` | macOS |
| `https://account.proton.me/drive/account-password?email=` | `UserActions.manageAccount` | macOS |
| `https://proton.me/legal/terms-ios` | `UserActions`, `PDLogin-macOS/ExternalLinks.swift` | macOS |
| `https://proton.me/support/contact` | `UserActions.reportBug`, `ExternalLinks.support` | macOS |
| `https://proton.me/support/drive` | `SettingsViewModel.supportWebsiteURL` | macOS |
| `https://proton.me/support/drive-macos-guide#access` | `AppCoordinator.swift:1910` | macOS |
| `https://account.proton.me/reset-password`, `https://account.proton.me/`, `https://account.proton.me/forgot-username` | `PDLogin-macOS/ExternalLinks.swift` | macOS |
| `https://proton.me/support/common-login-problems`, `https://proton.me/support/two-factor-authentication-2fa` | `PDLogin-macOS/ExternalLinks.swift` | macOS |
| `protondrive://testrunner/` | `TestRunner.swift:50` (test hook) | macOS |

Note: the macOS web links use hard-coded production hosts (`drive.proton.me`,
`account.proton.me`); the iOS Docs, account-lite, web-Drive and invitation links follow the
configured environment.

---

## Open questions

- Unleash query string: the exact context keys (`appName`, `environment`, `sessionId`, possibly
  `userId`) come from `Context.toURIMap()` in the unvendored Unleash library; only `Poller.swift` and the
  client file of tag 2.4.0 were read. macOS uses a different package (`unleash-ios-sdk` 2.5.2) that was not read.
- Unleash `FeatureResponse`/`Toggle` required fields were inferred from usage, not from the model file.
- Push notifications: in `InitialServices.makeServices` the `PushNotificationService` instance is
  created inside an `if` block and a separate `let pushNotificationService: PushNotificationServiceProtocol? = nil`
  is what gets returned (ios-drive/PDCore/PDCore/SpecificForFileProvider/InitialServices.swift:241-246).
  As read, later calls through `initialServices.pushNotificationService?` are no-ops and only
  `setup()` on the local instance runs. Whether `/core/v4/devices` is actually sent in 3.1.0 is not determined from source.
- `GET /users` and `GET /addresses` are reported with the literal path strings in ProtonCore's
  `UserEndpoint`/`AddressesEndpoint`; whether ProtonCore rewrites them to `/core/v4/...` elsewhere was not checked here.
- Sentry envelope path below the DSN is inside the Sentry SDK.
- `/core/v4/keys/all`: the `Email` value is interpolated into the path without visible encoding; whether
  ProtonCore/Alamofire percent-encodes `+` or `@` was not traced.
- `RegisteredKeys[].CredentialID` decoding as a byte array follows from `.deferredToData`; no test in the repos confirms the wire form.
- `DriveShareRefresh` is decoded but both apps ignore it; whether the server is expected to send it is unknown.

## Counts

- Distinct METHOD + path calls documented: **29**
  - Drive-declared in this slice: 12 (`/feature/v2/frontend`, 2 x RatingIOSDrive, 2 x core events,
    `/core/v4/settings`, 4 x PDContacts, 2 x ping HEAD)
  - Drive events routes explained here (declared in PDClient/GET): 2
  - ProtonCore-declared, called directly by Drive code: 8 (`/core/v4/organizations`,
    `POST` and `GET` session forks, `DELETE /auth/v4`, `/users`, `/addresses`, `/data/v1/metrics`,
    `/core/v4/devices`)
  - PDClient/POST endpoints explained for call-site context: 2 (`/core/v4/reports/bug`, `/data/v1/stats/multiple`)
  - Third-party / fixed hosts: 2 (Sentry DSN, Sparkle appcast)
  - QA-only macOS: 3 (`/internal-api/quark/raw::jail:unban`, `/internal-api/system/env`, `/drive/volumes` probe)
- Plus one non-API arbitrary-URL download (iOS) and 27 rows of browser/web-view URLs.
