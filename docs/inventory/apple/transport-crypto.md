# G. Transport, configuration, protocol and crypto (iOS 3.1.0 / macOS 3.2.0)

Scope: everything outside the endpoint list that must be known or changed to point the Proton Drive Apple apps at a self-hosted server. All statements come from the sources named in the brief; anything not provable there is marked **not determined from source**.

Version caveats that affect every section:

- `ios-drive` pins `protoncore_ios` **37.3.0** (ios-drive/PDCore/Package.swift:23), which matches the clone. `mac-drive` pins **38.0.0** (mac-drive/third_party/Package.swift:19, Package.resolved:51-54), which is **not** the cloned version. ProtonCore citations below are from 37.3.0; behaviour in 38.0.0 is not determined from source.
- iOS pins Drive SDK `sdk-swift` branch `0.24.0` (ios-drive/PDSDKCore/Package.swift:17-19, Package.resolved:67-72; Info.plist `DRIVE_SDK_VERSION` = `0.24.0`, ios-drive/ProtonDrive-iOS/ProtonDrive/Info.plist:73-74). macOS pins `0.32.1-rust` (mac-drive/third_party/Package.swift:15, Package.resolved:66-72; mac-drive/ProtonDrive-macOS/ProtonDriveMac/Info.plist:60-61). The `sdk` checkout is `cs/v0.34.0` (git describe). SDK internals cited from `sdk/` may differ from the pinned binaries, and the macOS binary is a `-rust` build whose source is not in the checkout.
- The Go crypto library (gopenpgp + go-srp) ships only as a binary xcframework (protoncore_ios/vendor/*/GoLibs.xcframework); there is no Go source in the repos.

---

## Hosts and environments

### Where the API host comes from

Both apps build a `PDClient.APIService.Configuration(environment:clientVersion:)` from a ProtonCore `Environment`:

- iOS: `Constants.clientApiConfig = loadConfiguration()` (ios-drive/ProtonDrive-iOS/Constants.swift:27, 154-193). Default `Environment.driveProd` (:167).
- macOS: `Constants.loadConfiguration()` / `loadExtensionConfiguration()` (mac-drive/ProtonDrive-macOS/ProtonDriveSharedMac/Constants.swift:106-134, 162-205), called from the app (mac-drive/ProtonDrive-macOS/ProtonDriveMac/AppDelegate.swift:109) and the File Provider extension (mac-drive/ProtonDrive-macOS/ProtonDriveFileProviderMac/FileProviderExtension.swift:111). Default `Environment.driveProd` (:163).

`Environment` cases (protoncore_ios/libraries/Environment/Sources/Environment.swift:26-49): `mailProd, vpnProd, driveProd, calendarProd, passProd, walletProd, meetProd, black, blackPayment, custom(String), customHttp(String)`.

Production Drive (`ProductionDrive`, protoncore_ios/libraries/Environment/Sources/ProductionDrive.swift:255-269 in the concatenated listing; class `ProductionDrive`) uses `ProductionHosts` (protoncore_ios/libraries/Doh/Sources/DoHConstants.swift:29-51):

| Role | Value | Source |
|---|---|---|
| `defaultHost` (API) | `https://drive-api.proton.me` | DoHConstants.swift:42; ProductionDrive `defaultHost` |
| `defaultPath` | `""` (no `/api` prefix) | ProductionDrive `defaultPath` |
| `captchaHost` | `https://drive-api.proton.me` | ProductionDrive `captchaHost` |
| `accountHost` | `https://account.proton.me` | DoHConstants.swift:47 |
| `humanVerificationV3Host` | `https://verify.proton.me` | DoHConstants.swift:50 |
| `signupDomain` | `proton.me` | ProductionDrive `signupDomain` |
| DoH TXT name (`apiHost`) | `dMRZGS5TFFVQXA2JOOBZG65DPNYXG2ZI.protonpro.xyz` | DoHConstants.swift:64, 78 |
| APNs environment | `.production` (raw 6) | DoHConstants.swift:81-83; DoHInterface.swift:49-52 |

Other `ProductionHosts` raw values (same file :31-51): `api.protonmail.ch`, `api.protonvpn.ch`, `account.protonmail.com`, `verify.protonmail.com`, `verify-api.protonmail.com`, `verify.protonvpn.com`, `verify-api.protonvpn.com`, `mail-api.proton.me`, `calendar-api.proton.me`, `vpn-api.proton.me`, `pass-api.proton.me`, `wallet-api.proton.me`, `meet-api.proton.me`, `account-api.proton.me`, `verify-api.proton.me`.

### How a request URL is actually formed (important)

1. Every ProtonCore request URL is `dohInterface.getCurrentlyUsedHostUrl() + path` (protoncore_ios/libraries/Services/Sources/ProtonMailAPIService+Request.swift:226), where `getCurrentlyUsedHostUrl()` = `defaultHost + defaultPath` when DoH is inactive (protoncore_ios/libraries/Doh/Sources/DoH.swift:103-105, 111-119).
2. PDClient `Endpoint`s build a full `URLRequest` with `service.url(of:)` (ios-drive/PDClient/PDClient/Infrastructure/APIService.swift:45-59), but when sent through `PMAPIService` only **`url.path` + query** is used (`EndpointWithRawResponse.path`, ios-drive/PDClient/PDClient/Infrastructure/Endpoint.swift:39-48; `PMAPIService.perform(request:)` passes `route.path`, `route.header`, protoncore_ios/libraries/Services/Sources/APIService.swift:460-467). The host inside the endpoint's own URL is discarded. So Drive routes go to `<defaultHost><defaultPath>/drive/...`.
3. `APIService.Configuration` (ios-drive/PDClient/PDClient/Infrastructure/APIService.swift:78-124, identical in mac-drive) derives:
   - `apiOrigin = environment.doh.defaultHost` (:110)
   - `baseOrigin` = `apiOrigin` with the literal `drive-api.` removed (:112-116)
   - `driveApiBaseComponents` = `baseOrigin` with `drive-api.` inserted in front of the host and path `/drive/` (:118-122)
   - `driveApiHost` = `scheme://drive-api.<baseHost>/` (:97-99), passed to the SDK as `baseURL`.

### Does a custom environment already exist? Yes

`Environment.custom(domain)` → `buildCustomDoh(customDomain:)` (protoncore_ios/libraries/Environment/Sources/Environment.swift:121-122, 149-161):

| Role | `Environment.custom("example.com")` |
|---|---|
| `defaultHost` | `https://example.com` |
| `defaultPath` | `/api` |
| API base actually used | `https://example.com/api` → e.g. `https://example.com/api/drive/v2/volumes/...`, `https://example.com/api/auth/v4/...`, `https://example.com/api/core/v4/...` |
| `captchaHost` | `https://api.example.com` |
| `humanVerificationV3Host` | `https://verify.example.com` |
| `accountHost` | `https://account.example.com` |
| `signupDomain` | `example.com` |
| `apiHost` (DoH TXT name) | the mail-API name `dNVQWS3BNMFYGSLTQOJXXI33OFZWWK.protonpro.xyz` (unused, see DoH section) |
| `apnEnvironment` | `.development` (raw 16) |
| `proxyToken` | `nil` (so no `x-atlas-secret` header; ProtonMailAPIService+Request.swift:721-723) |

`Environment.customHttp(domain)` is the same with `http://` (Environment.swift:163-175). `.black` = `custom("proton.black")`, `.blackPayment` = `custom("payments.proton.black")` (:47-48).

Derived values in the Drive apps for `custom("example.com")`:

- `apiOrigin` = `baseOrigin` = `https://example.com`; `driveApiHost` = `https://drive-api.example.com/` (given to the SDK only; see SDK section, the host part is not used for API calls).
- Unleash: `apiOrigin + "/feature/v2/frontend"` (ios-drive/PDClient/PDClient/FeatureFlags/Resource/ExternalFeatureFlagConfigurationResolver.swift:43), sent through `PMAPIService` via `UnleashPollerSession` (ios-drive/PDClient/PDClient/FeatureFlags/Resource/UnleashPollerSession.swift:28-48), so the wire URL is `https://example.com/api/feature/v2/frontend` (prod: `https://drive-api.proton.me/feature/v2/frontend`). Unleash environment name becomes `atlas-example.com` (`"atlas-\(scientist)"`, same file :56-65); `.black` → `atlas-dev`; prod → nil. Client key hardcoded: `8a70ae0ecfe71c50100d667afd0ad72c079064296b92df0a4529011e` (:50). App name `"Proton Drive"`, metrics disabled (UnleashFeatureFlagsResource.swift:60-61).
- Proton Docs web host: `docs.<baseOrigin host>` → `https://docs.example.com/login#selector=...&sk=...&returnUrl=...` and `/doc` or `/sheet?mode=open&volumeId=&linkId=&email=` (ios-drive/PDCore/PDCore/ProtonFile/Authenticated/Resource/ProtonFileAuthenticatedURLFactory.swift:40-64; ios-drive/PDCore/PDCore/ProtonFile/NonAuthenticated/Resource/ProtonFileNonAuthenticatedURLFactory.swift:38-62). Prod: `docs.proton.me`.
- Share-URL SRP modulus: `GET /auth/modulus` (ios-drive/PDClient/PDClient/GET/ShareSRPEndpoint.swift:35-38) → `https://example.com/api/auth/modulus`.
- Connectivity probe: `HEAD <host>/core/v4/tests/ping` and `HEAD https://status.proton.me` (ios-drive/PDCore/PDCore/Networking/Domain/HostPingInteractor.swift:63-76). Reachability host: `clientConfig.apiOrigin` (ios-drive/PDCore/PDCore/SpecificForFileProvider/InitialServices.swift:207).

### Environment switching mechanisms

iOS (ios-drive/ProtonDrive-iOS/Constants.swift):

- Only build config present: `Config-Release-Store.xcconfig` with `DEFAULT_API_HOST = drive-api.proton.me`, `APP_VERSION_IDENTIFIER =` (empty), `SWIFT_ACTIVE_COMPILATION_CONDITIONS = $(inherited) SSL_PINNING HAS_SIGNUP HAS_PAYMENTS NO_DOH` (ios-drive/ProtonDrive-iOS/SharedBuildConfigs/Config-Release-Store.xcconfig:12-22). `SSL_PINNING` is defined but never read by any Swift source (grep over both repos: only `NO_DOH` is used, Constants.swift:183).
- `#if HAS_QA_FEATURES` only: reads `DEFAULT_API_HOST` from the app-group `UserDefaults(suiteName: "group.ch.protonmail.protondrive")` then Info.plist (:121-136, 169-181; Settings.bundle key `DEFAULT_API_HOST`, ios-drive/ProtonDrive-iOS/ProtonDrive/Settings.bundle/Root.plist:67-78). Accepted values: `proton.black` / `drive.proton.black` → `.black`; `payments.proton.black` → `.blackPayment`; anything with suffix `.black` → `.custom(host)`; everything else is ignored (stays prod). `HAS_QA_FEATURES` is not set in the Store config.
- `#if DEBUG` and UI test only (`--uitests` launch argument or `IS_UI_TEST` plist value): Info.plist `DYNAMIC_DOMAIN` → `.custom(dynamicDomain)` (:155-163, 195-225); `--persist_dynamic_domain` writes it to the shared defaults (:243-250).
- `#if NO_DOH`: `environment.updateDohStatus(to: .off)` for prod/black (:183-190).

macOS (mac-drive/ProtonDrive-macOS/ProtonDriveSharedMac/Constants.swift):

- Process environment variable `DYNAMIC_DOMAIN` → `.custom(domain)`; **not gated by DEBUG** for the main app (:106-108, 127-134, 210-216). The File Provider extension in non-DEBUG builds calls the same function but reads its own process environment (:112-119), which the app does not control; in DEBUG it falls back to a `UITestSessionStore` in the app group (:121-125).
- `#if HAS_QA_FEATURES` only: app-group defaults key `DEFAULT_API_HOST` (suite `2SB5Z68H26.ch.protonmail.protondrive`, :79-91, 95-104, 165-193). Accepted: the `.black` hosts as on iOS, `*.black/`, IPv4 literal with optional scheme and port (→ `.customHttp` for `http://`, else `.custom`), anything containing `localhost` (same scheme rule). Any other value logs an error and stays prod (:189-191). QA UI writes this key (mac-drive/ProtonDrive-macOS/ProtonDriveMac/QA Settings/QASettingsViewModel.swift:214, 264).
- Store build defines only `SSL_PINNING HAS_BUILTIN_UPDATER PRODUCTION_LEVEL_LOGS` and substitutes `$(DEFAULT_API_HOST)` = `drive-api.proton.me` (mac-drive/build_defs/macos_release_variants.bzl:8-12, 52).
- Info.plist `SHARE_LINK_API_HOST` sets the public share link host (Constants.swift:197-204); the value in the store plist is not determined from source.

### Minimal edits to point each app at `https://example.com`

iOS:
1. ios-drive/ProtonDrive-iOS/Constants.swift:167: replace `Environment.driveProd` with `Environment.custom("example.com")` (the `NO_DOH` switch at :184-189 already skips custom).
2. Serve the whole API under `https://example.com/api/...` (prefix comes from `defaultPath: "/api"`, Environment.swift:157). To avoid the `/api` prefix or the `api.`/`verify.`/`account.` sub-hosts, edit `buildCustomDoh` in ProtonCore (Environment.swift:149-161).
3. If human verification, account deletion or web sign-in flows are needed, also serve `verify.example.com`, `account.example.com`, `api.example.com` (captcha). For Docs, `docs.example.com`.
4. ios-drive/PDCore/PDCore/Logging/Sentry/SentryClient.swift:44-46: change or blank the DSN (it is hardcoded to `drive-api.proton.me`, see below).
5. No certificate-pinning change is needed if `example.com` has a certificate the OS trusts (see pinning section). Do not use an IP literal as host.
6. SRP: see crypto section; login will not work unless the signed-modulus check is satisfied.

macOS:
1. mac-drive/ProtonDrive-macOS/ProtonDriveSharedMac/Constants.swift:163: replace `Environment.driveProd` with `Environment.custom("example.com")` (covers app and extension). Launching the app with `DYNAMIC_DOMAIN=example.com` only moves the main app, not the release File Provider extension.
2-6 as for iOS (Sentry file is mac-drive/PDCore/PDCore/Logging/Sentry/SentryClient.swift:44-46). Also `SUFeedURL` = `https://proton.me/download/drive/macos/appcast.xml` (mac-drive/ProtonDrive-macOS/ProtonDriveMac/Info.plist:97-98) for Sparkle updates.

### Other hardcoded hosts

- Sentry DSN (acts as the tunnel through the API host): macOS `https://6d203fc5b3a5403b8c95d6100be9994e@drive-api.proton.me/core/v4/reports/sentry/40`, iOS `https://d673e48788724e299a2dc4cd2cf004f5@drive-api.proton.me/core/v4/reports/sentry/15` (ios-drive/PDCore/PDCore/Logging/Sentry/SentryClient.swift:42-48). Not derived from the environment. Sentry environment `dev_001` (DEBUG) or `production` (:50-56).
- TrustKit report URI `https://reports.proton.me/reports/tls` (protoncore_ios/libraries/Environment/Sources/TrustKitConfiguration.swift:114).
- DoH resolvers `https://8.8.8.8/resolve`, `https://9.9.9.9:5053/dns-query`, `https://1.1.1.1/dns-query` (protoncore_ios/libraries/Doh/Sources/DoHProviderGoogle.swift:35, DoHProviderQuad.swift:35, DoHProviderCloudflare.swift:32).
- Support and marketing links (open in browser, not API): `https://protonmail.com/support-form`, `https://protonmail.com/support/knowledge-base/update-required` (ios-drive/ProtonDrive-iOS/Constants.swift:44, 48); `https://protonmail.ch` HV support URL (ios-drive/PDCore/PDCore/Constants/Constants.swift:44); `https://account.proton.me/u/0/settings/recovery` (ios-drive/PDLocalization/Sources/iOS-Localization.swift:270); `https://account.proton.me/drive/dashboard`, `https://proton.me/support/free-plan-limits` (ios-drive/ProtonDrive-iOS/ProtonDrive/Scenes/LockedStateTopBanner/LockedStateTopBanner/LockedStateBannerVisibility.swift:94, 98); macOS `https://account.proton.me/reset-password`, `/`, `/forgot-username` (mac-drive/PDLogin-macOS/PDLogin-macOS/ExternalLinks.swift:21-27), `https://drive.proton.me`, `https://account.proton.me/drive/account-password`, `https://account.proton.me/drive/dashboard` (mac-drive/ProtonDrive-macOS/ProtonDriveMac/StatusWindow/UserActions.swift:387-390, 427), `https://drive.proton.me/trash` (mac-drive/ProtonDrive-macOS/ProtonDriveMac/Syncing/DeleteAlerter.swift:31).
- App Store link `itms-apps://apple.com/app/id1509667851` (Config-Release-Store.xcconfig:14-15).
- Storage/block hosts: fully server-provided. Legacy download uses the revision block's `URL` field verbatim (ios-drive/PDCore/PDCore/CloudSlot/CoreData+PDClient.swift:144; ios-drive/PDCore/PDCore/Downloader/DownloadFileOperation.swift:352-357). The SDK uses `BareURL` + `Token` from the API (sdk/client/cs/src/Proton.Drive.Sdk/Api/Files/BlockDto.cs:9-10, BlockUploadTarget.cs:7-8). No storage host is hardcoded in the apps.

### App group and keychain identifiers

- iOS app group `group.ch.protonmail.protondrive` (ios-drive/ProtonDrive-iOS/Constants.swift:26; entitlements ios-drive/ProtonDrive-iOS/ProtonDrive/ProtonDrive.entitlements:15-17); keychain access group `$(AppIdentifierPrefix)group.ch.protonmail.protondrive` (:19-21).
- macOS app group `2SB5Z68H26.ch.protonmail.protondrive` (mac-drive/ProtonDrive-macOS/ProtonDriveSharedMac/Constants.swift:102; legacy `group.ch.protonmail.protondrive` :100); keychain group `2SB5Z68H26.group.ch.protonmail.protondrive` (ios-drive/PDCore/PDCore/Constants/Constants.swift:36; entitlements mac-drive/ProtonDrive-macOS/ProtonDriveMac/ProtonDrive.entitlements:37-39). Team id `2SB5Z68H26` is hardcoded in PDCore, so a re-signed build with another team id must change these.
- Keychain service name `ch.protonmail` (ios-drive/PDCore/PDCore/SecureStorage/Keychain.swift:51-54).
- Bundle ids: macOS `ch.protonmail.drive`, `ch.protonmail.drive.fileprovider` (mac-drive/build_defs/macos_release_variants.bzl:41-42). iOS BGTask ids `ch.protonmail.protondrive.processing`, `.checkNewPhotoInGallery`, `.photosProcessing` (ios-drive/ProtonDrive-iOS/ProtonDrive/Info.plist:9-14).

---

## DNS over HTTPS / alternative routing

Mechanism (protoncore_ios/libraries/Doh/Sources/DoH.swift):

- `DoH.status` defaults to `.off` (:30). Values: `.on`, `.off`, `.forceAlternativeRouting`, deprecated `.auto` (DoHInterface.swift:41-47). Active only when `status != .off && config.enableDoh` (:126-128); `enableDoh` defaults to true (DoHInterface.swift:101-103).
- When active and a request to a known `ProductionHosts` host fails with one of: `NSURLErrorBadURL`, `DNSLookupFailed`, `TimedOut`, `CannotConnectToHost`, `NetworkConnectionLost`, `CannotFindHost`, `SecureConnectionFailed`, `ServerCertificateHasUnknownRoot`, `ServerCertificateUntrusted`, code `3500` (TLS), `451`, `310` (:346-377), the client queries all three resolvers in parallel (:40-44, 469-491) for a TXT record (`defaultRecordType = .txt`, DoHProvider.swift:62-64) named `[<sessionUID>.]<dohHost>` (`query(host:type:sessionId:)`, DoHProvider.swift:67-83) with `Accept: application/dns-json` (:101). `dohHost` = `"d" + <encoded name> + ".protonpro.xyz"` (DoHConstants.swift:57-79; Drive API: `MRZGS5TFFVQXA2JOOBZG65DPNYXG2ZI`).
- Answers (`Answer[].data`, `TTL`) become proxy hosts (DoHProvider.swift:133-162), filtered to hosts covered by the TrustKit pinning config (`populateCache` → `hostIsPinned`, DoH.swift:256-258; DoHInterface.swift:147-162), cached 90 minutes (`dohLifeTime`, DoH.swift:27). Requests then go to `https://<proxy>` with header `x-pm-doh-host: <original host>` (DoH.swift:136-152; DoHConstants.swift:26). Cookies are synchronised between proxy and original host (DoH.swift:72-91).
- A final failure that looks DoH-solvable is reported as error code `111_222_333` (`potentiallyBlocked`) (ProtonMailAPIService+Request.swift:301-308; protoncore_ios/libraries/Services/Sources/APIService+Error.swift:96).
- `PMAPIService` default timeout is 60 s when `status == .off`, else 30 s (ProtonMailAPIService+Request.swift:706-707).

What the Drive apps configure:

- No code in either app sets `status` to `.on` or `.forceAlternativeRouting` (grep for `updateDohStatus|doh.status|forceAlternativeRouting` over both repos finds only ios-drive/ProtonDrive-iOS/Constants.swift:186, which sets `.off`, plus two log statements). With the default `.off`, alternative routing is inactive in both apps as shipped.
- For `.custom` environments: `updateDohStatus` asserts (Environment.swift:96-97), status stays `.off`, and even if turned on, `productionHostIfExists` returns nil for a non-Proton host (DoH.swift:114, 130-134), so no proxying can occur.

To disable: nothing to do for a custom environment. For prod-like environments call `environment.updateDohStatus(to: .off)` (as iOS does under `NO_DOH`).

---

## Certificate pinning

Definition: `TrustKitWrapper.configuration(hardfail:ignoreMacUserDefinedTrustAnchors:)` (protoncore_ios/libraries/Environment/Sources/TrustKitConfiguration.swift:32-78). `kTSKSwizzleNetworkDelegates: false` (:34), so pinning applies only where a delegate explicitly calls TrustKit.

Pinned domains (:47-77), all with `kTSKIncludeSubdomains: true`:

| Domain key | Hash set | Enforce | Extra flags |
|---|---|---|---|
| `protonmail.ch`, `protonvpn.ch` | main | `hardfail` param | `ForceSubdomainMatch`, `NoSSLValidation` (:80-90) |
| `verify.protonmail.com`, `verify-api.protonmail.com`, `verify.protonvpn.com`, `verify-api.protonvpn.com`, `account.protonmail.com` | main | `hardfail` | (:92-100) |
| `account.protonvpn.com`, `protonmail.com`, `protonvpn.com` | vpn | `hardfail` | (:92-100) |
| `proton.me` | protonMe | `hardfail` | `ForceSubdomainMatch`, `NoSSLValidation` (:102-112) |
| `.compute.amazonaws.com` | external | `true` | `ForceSubdomainMatch`, `NoSSLValidation` (:59-67) |
| `kTSKCatchallPolicy` | external | `true` | `NoSSLValidation`, `NoHostnameValidation`, `AllowIPsOnly` (:68-76) |

SPKI hashes (base64 SHA-256):

- main (:122-130): `drtmcR2kFkM8qJClsuWgUzxgBkePfRCkRpqUesyDmeE=`, `YRGlaY0jyJ4Jw2/4M8FIftwbDIQfh8Sdro96CeEel54=`, `AfMENBVvOS8MnISprtvyPsjKlPooqh8nMB/pvCrpJpw=`
- vpn (:132-140): `8joiNBdqaYiQpKskgtkJsqRxF7zN0C0aqfi8DacknnI=`, `JMI8yrbc6jB1FYGyyWRLFTmDNgIszrNEMGlgy972e7w=`, `Iu44zU84EOCZ9vx/vz67/MRVrxF1IO4i4NIa8ETwiIY=`
- protonMe (:142-150): `CT56BhOTmj5ZIPgb/xD5mH8rY3BLo/MlhP7oPyJUEDo=`, `35Dx28/uzN3LeltkCBQ8RHK0tlNSa2kCpCRGNp34Gxc=`, `qYIukVc63DEITct8sFT7ebIq5qsWmuscaIKeJx+5J5A=`
- external / alternative routing (:165-173): `EU6TS9MO0L/GsDHvVc9D5fChYLNy5JdGYpJw0ccgetM=`, `iKPIHPnDNqdkvOnTClQ8zQAIKG0XavaPkcEo0LBAABA=`, `MSlVrBCdL0hKyczvgYVSRNm88RicyY04Q2y5qrBt0xA=`, `C2UxW0T1Ckl9s+8cXfjXxlEqwAfPM4HiW2y3UdtBeCw=`

Catch-all semantics: with `kTSKAllowIPsOnly` the catch-all policy is selected only when the hostname parses as an IPv4/IPv6 literal (vendored TrustKit copy, protoncore_ios/fastlane/UsedOnlyForLintingAndNotForTheActualWork/TrustKit/configuration_utils.m:102-119). The apps use `github.com/ProtonMail/TrustKit` 1.0.3 (ios-drive/PDCore/Package.swift:25; protoncore_ios/Package.resolved:133-137); whether the vendored lint copy is byte-identical to 1.0.3 is not determined from source.

How the challenge is handled: `handleAuthenticationChallenge` (protoncore_ios/libraries/Networking/Sources/Session.swift:104-135):

- `noTrustKit == true` → `.useCredential` with the server trust, **without any evaluation** (:112-118). This accepts any certificate.
- else TrustKit `pinningValidator.handle`; if TrustKit returns false ("not for server trust or the domain was not pinned") → `.performDefaultHandling`, i.e. normal OS validation (:124-128).

Application per channel (same code in both apps unless noted):

| Channel | Pinning | Source |
|---|---|---|
| Main API session (`PMAPIService`, Alamofire `SessionDelegate`, ephemeral config, redirects not followed) | TrustKit via `setChallenge` | protoncore_ios/libraries/Networking/Sources/Session+Alamofire.swift:31-51, 64-79; set in ios-drive/PDCore/PDCore/SpecificForFileProvider/InitialServices.swift:212-214 with `isHardfail: true` |
| TrustKit instance creation | `TrustKitFactory.make`; QA-or-below builds pass `ignoreMacUserDefinedTrustAnchors: true`; in an extension the TrustKit instance uses `sharedContainerIdentifier` = app group | ios-drive/PDCore/PDCore/Networking/TrustKitWrapper.swift:29-52 |
| File Provider extension | same `InitialServices` path, so same pinning | InitialServices.swift:186-214 |
| SDK storage upload/download `URLSession` (ephemeral, 7-day timeouts, 256 connections/host, no cache) | `SSLPinningDelegate` reading `PMAPIService.trustKit` / `noTrustKit` | ios-drive/PDSDKCore/PDSDKCore/HttpClient/URLSessionProvider.swift:34-76; SSLPinningDelegate.swift:36-69 |
| SDK regular API calls | go through `PMAPIService` (see SDK section) | ios-drive/PDSDKCore/PDSDKCore/HttpClient/MetadataUpdaterAwareHttpCallExecutor.swift:226-237 |
| Legacy block download (`URLSession.forDownloading()`) | **no delegate, no TrustKit**; OS default validation only | ios-drive/PDCore/PDCore/Extensions/URLSession+SSLPinningIgnoring.swift:34-44; Downloader/BinaryDownload/DownloadBinaryOperation.swift:28 |
| Unleash | uses `PMAPIService` through `UnleashPollerSession`, so same as main session | ios-drive/PDClient/PDClient/FeatureFlags/Resource/UnleashPollerSession.swift:28-48; PDCore/PDCore/FeatureFlags/Injection/DriveFeatureFlagsProviderFactory.swift:54-57 |
| macOS login module | if `PMAPIService.trustKit == nil`, installs an empty `TrustKit()` with a default validator | mac-drive/PDLogin-macOS/PDLogin-macOS/Helpers/Container.swift:47-51 |
| DoH resolver queries | `URLSession.shared`, no pinning | protoncore_ios/libraries/Doh/Sources/DoH.swift:60 |
| Docs web view (`ProtonFileWebViewController`) | no TrustKit or challenge handling found by grep | ios-drive/ProtonDrive-iOS/ProtonDrive/ProtonFile/View/ProtonFileWebViewController.swift |
| ProtonCore HV / account web views | not determined from source |  |

Failure UX: non-IP, non-AWS host failure → `.failed` → alert offering to continue, which re-creates TrustKit with `hardfail: false` (`downgradeTrustKitRestrictions`, ios-drive/PDCore/PDCore/Networking/PMAPIClient.swift:123-126; ios-drive/ProtonDrive-iOS/ProtonDrive/Scenes/Launch/ViewModel/LaunchViewModel.swift:82-88). IP or `.compute.amazonaws.com` host failure → `.hardfailed`, no bypass (protoncore_ios/libraries/Environment/Sources/TrustKitWrapper.swift:58-71).

Alternative routing differs in that proxy hosts are IPs or AWS names validated only against the external hash set with hostname validation disabled (catch-all policy), and DoH discards proxy hosts not covered by the pin configuration (DoHInterface.swift:147-162; TrustKitWrapper.swift:31-49).

For a custom certificate:

- Host name not under any pinned domain (e.g. `example.com`): **no change needed**; TrustKit declines and the OS validates the chain. A private CA must be trusted by the OS (profile on iOS, keychain on macOS).
- IP-literal host: falls into the catch-all (enforced, external hashes) and fails. Use a DNS name, or remove the `kTSKCatchallPolicy` entry (TrustKitConfiguration.swift:68-76), or pass a custom configuration (`TrustKitWrapper.setUp(customConfiguration:)`, TrustKitWrapper.swift:51-54, called from ios-drive/PDCore/PDCore/Networking/TrustKitWrapper.swift:37-48).
- To pin your own key: add your domain with your SPKI hashes in `makeConfiguration` (ios-drive/PDCore/PDCore/Networking/TrustKitWrapper.swift:37-43).
- Do not set `PMAPIService.noTrustKit = true` as a shortcut: it disables certificate validation entirely for the API session and the SDK storage session (Session.swift:112-118).

---

## Default headers and request conventions

### Headers on every `PMAPIService` request (`createRequest`, protoncore_ios/libraries/Services/Sources/ProtonMailAPIService+Request.swift:697-759)

Applied in this order (later wins):

1. DoH headers: `x-pm-doh-host: <original host>` only when a proxy domain is in use (:710-713).
2. `serviceDelegate.additionalHeaders` (:715-719); Drive returns nil (ios-drive/PDCore/PDCore/Networking/PMAPIClient.swift:41).
3. `x-atlas-secret: <proxyToken>` if the environment has one (:721-723); nil for prod and custom.
4. The route's own headers (:725-729).
5. `Authorization: Bearer <accessToken>` if a credential exists (:731-733).
6. `x-pm-uid: <session UID>` (:735-737).
7. `Accept: application/vnd.protonmail.v1+json` (:743).
8. `x-pm-appversion: <serviceDelegate.appVersion>` (fallback `iOS_<majorVersion>`) (:739-744).
9. `x-pm-locale: <serviceDelegate.locale>` (fallback `en_US`) (:746-750); Drive uses `Locale.autoupdatingCurrent.identifier` (PMAPIClient.swift:102-104).
10. `User-Agent: <serviceDelegate.userAgent>` (fallback ProtonCore UA `<CFBundleName without spaces>/<short version> (<system>/<version>; <machine>)`, protoncore_ios/libraries/Networking/Sources/UserAgent.swift:79-92) (:752-756).

Drive values:

- `x-pm-appversion` (ios-drive/ProtonDrive-iOS/Constants.swift:83-119): `ios-drive[-fileprovider]@<CFBundleShortVersionString>[-<APP_VERSION_IDENTIFIER>][+<first dot-component of CFBundleVersion>]`; the `+build` part is omitted when `CFBundleVersion` is `debug`. Store build: `ios-drive@3.1.0+<build>`; File Provider: `ios-drive-fileprovider@3.1.0+<build>`. No Info.plist → `ios-drive@0.0.0`. macOS (mac-drive/ProtonDrive-macOS/ProtonDriveSharedMac/Constants.swift:24-58): `macos-drive[-fileprovider]@<version>[-<identifier>][+<build>]`, e.g. `macos-drive@3.2.0+<build>`. `-fileprovider` is appended when the bundle path ends in `.appex` (ios-drive/PDCore/PDCore/Constants/Constants.swift:25).
- `User-Agent` (PMAPIClient.swift:94-100): iOS `ProtonDrive/<Bundle.main.majorVersion> (<systemName> <systemVersion>; <deviceName>)`; macOS `ProtonDrive/<majorVersion> (<operatingSystemVersion.description>; <DarwinVersion()>)`. Exact formatting of `majorVersion`, `deviceName()`, `DarwinVersion()` is not determined from source.

Headers added by PDClient endpoints (`DriveBaseHeadersFactory.makeHeaders`, ios-drive/PDClient/PDClient/Infrastructure/BaseHeadersFactory.swift:33-43) and `authHeaders` (APIService.swift:38-43): `x-pm-appversion`, `Accept: application/vnd.protonmail.v1+json`, `Content-Type: application/json;charset=utf-8`, `Authorization: Bearer ...`, `x-pm-uid`, and optionally `x-pm-client-features: Drive.DriveiOSPaymentsV2`. iOS 3.1.0 sends that header only when flag `DriveiOSPaymentsV2` is on (:45-62); the mac-drive copy of the same file returns `true` unconditionally on iOS and `false` on macOS (mac-drive/PDClient/PDClient/Infrastructure/BaseHeadersFactory.swift:56-64). These pass through as route headers (step 4) and are then overwritten by steps 5-10.

Other headers:

- `x-pm-human-verification-token-type` / `x-pm-human-verification-token` (value `<token>` or `<destination>:<token>`): added to the retried request after human verification (route header from protoncore_ios/libraries/APIClient/Sources/TestAPI.swift:55-56, passed as `.verification(header:)` in protoncore_ios/libraries/HumanVerification/Sources/iOS/HumanCheckHelper.swift:67, 126).
- `X-PM-DV: <solved challenge>` after device verification (protoncore_ios/libraries/Services/Sources/DeviceVerification/ProtonMailAPIService+DV.swift:123).
- `x-pm-apiversion`: only defined in PaymentsV2 (protoncore_ios/libraries/PaymentsV2/Sources/RemoteManager/APIHeader.swift:30); not sent on Drive calls.
- `x-enforce-unauthsession`: no occurrence in ios-drive, mac-drive or protoncore_ios 37.3.0.
- SDK-originated requests carry `x-pm-drive-sdk-version: <stack>@<version>` (sdk/client/cs/src/Proton.Drive.Sdk/Http/SdkHttpClientFactoryDecorator.cs:29) and are forwarded with the SDK's header list (MetadataUpdaterAwareHttpCallExecutor.swift:225-230, 418-428).
- Cookies: the API session uses `URLSessionConfiguration.af.ephemeral` (Session+Alamofire.swift:64-69), so cookies live in memory only; the DoH layer mirrors them between proxy and origin (ProtonMailAPIService.swift:340). No code sets a cookie header explicitly.
- Server `Date` response header is parsed on every response and fed to the crypto clock (`updateServerTime` → `onUpdate(serverTime:)` → `CryptoGo.CryptoUpdateTime`, ProtonMailAPIService+Request.swift:761-770; PMAPIClient.swift:60, 79-86, 106-108). The server must send a correct `Date` header or signature time checks will be skewed.

Response headers the client reads: `Retry-After`, `x-pm-drive-requirements`, `x-pm-drive-platform-requirements`, `Date`.

### Timeouts

- Default 60 s (DoH off) (ProtonMailAPIService+Request.swift:706-707; Session.swift:102).
- SDK regular API calls: `nonDefaultTimeout: 604_800` s (MetadataUpdaterAwareHttpCallExecutor.swift:234). SDK storage session: request and resource timeout 604 800 s (URLSessionProvider.swift:59-66); per-request 604 800 s (MetadataUpdaterAwareHttpCallExecutor.swift:396).
- DoH resolver queries: `ServerConfig.timeout` default 20 s (DoHInterface.swift:105-107).

### JSON envelope and success

- Envelope keys `Code` (Int), `Error` (String), `Details` (object) (protoncore_ios/libraries/Networking/Sources/APIResponse.swift:34-58).
- Success response codes: `1000` and `1001` (ProtonMailAPIService+Request.swift:490; Route.swift:109-111). A JSON response with no `Code` is an error "Unable to parse successful response" (:482-487).
- Alamofire validates HTTP `200..<300` (Session+Alamofire.swift:233), but JSON completions additionally require the status to be in `successStatusCodes`, default `[.ok]` = 200 (protoncore_ios/libraries/Networking/Sources/SuccessStatusCode.swift:34-36; ProtonMailAPIService.swift:351-383). A 201/204 with a JSON body is turned into an error. Return **HTTP 200**.
- Non-2xx with JSON body: `ResponseError(httpCode:, responseCode: body["Code"], userFacingMessage: body["Error"])` (Session.swift:47-76).
- PDClient: after ProtonCore success, the body is first decoded as `ErrorResponse { code, error, errorDescription }` (all three required; wire keys `Code`, `Error`, `ErrorDescription` under the decapitalising decoder) and, if that decodes, treated as an error; otherwise decoded as the endpoint's `Response` (ios-drive/PDClient/PDClient/Infrastructure/PMAPIService+DriveAPIService.swift:87-117; Endpoint.swift:27-31, 83-98). A success body must therefore not contain all three of those keys.
- `Details` parsing: code 9001 needs `HumanVerificationToken`-style fields `token`, `title`, `methods`; 9002 needs `type` (Int), `payload` (String); HTTP-code 403 with `missingScopes` (APIResponse.swift:60-80). Exact uppercase key spellings come from `CodingKeys.*.uppercased` in protoncore_ios/libraries/Networking/Sources/APIResponseDetails/*.swift (not expanded here).

### Status and code handling

- **401** with no credential sent → acquire an unauthenticated session (`POST /auth/v4/sessions`, `isAuth = false`, protoncore_ios/libraries/Services/Sources/SessionsRequest.swift:34-46) and retry once (ProtonMailAPIService+Request.swift:372-377, 501-506, 639-690).
- **401** with a credential, `authRetry` true and `authRetryRemains > 0` (starts at 10, :67) → refresh (`/auth/v4/refresh`, body `ResponseType: "token"`, `GrantType: "refresh_token"`, `RefreshToken`, `RedirectURI: "http://protonmail.ch"`, protoncore_ios/libraries/Services/Sources/Endpoints/RefreshEndpoint.swift:49-61) then retry once with `authRetry: false` and empty extra headers (:380-406, 509-534). Refresh failure → logout path: `onAuthenticatedSessionInvalidated` clears the credential and posts logout (main app) or asks the main app for a new child session (extension) (PMAPIClient.swift:152-173).
- **Code 9001** (HTTP 422 in practice; ProtonCore keys on the `Code`, not the status) → human verification (protoncore_ios/libraries/Services/Sources/ProtonMailResponseCodeHandler.swift:36-38). iOS app: ProtonCore `HumanCheckHelper` opens the web view at `humanVerificationV3Host` with query `token, methods, theme, locale, defaultCountry, embed=true` (protoncore_ios/libraries/HumanVerification/Sources/Shared/HumanVerifyViewModel.swift:74-98; helper installed in ios-drive/ProtonDrive-iOS/ProtonDrive/DependencyContainer/DriveDependencyContainer.swift:77). Extensions and the macOS sync client use `PMAPIClient.onHumanVerify`, which sets an activity and immediately retries with empty headers (PMAPIClient.swift:216-229).
- **Code 9002** → device verification (ProtonMailResponseCodeHandler.swift:39-40); Drive's delegate returns nil (PMAPIClient.swift:219-221).
- **Code 9101** → missing-scopes (locked scope) handler (:41-47).
- **Codes 5003 (`badAppVersion`), 5005 (`badApiVersion`)** → `forceUpgradeDelegate.onForceUpgrade(message: Error)` once (:49-51; protoncore_ios/libraries/Services/Sources/ProtonMailAPIService+FU.swift:32-39); Drive sets activity `forceUpgrade` (PMAPIClient.swift:236-241). Other ProtonCore codes: 5098, 5099, 8100, 8101, 2011, 10200, 10300-10303, 2501, 10401, 12087, 12214, 85131, 2001 (protoncore_ios/libraries/Services/Sources/APIService+Error.swift:69-92).
- **429** (legacy PDClient path): `Client.performRequestHandling429` (ios-drive/PDClient/PDClient/Client.swift:88-121) waits on `RateLimitGate` for the endpoint's family, performs the request, and on HTTP 429 records `Retry-After` and retries, at most `maxRetryCount = 6` attempts (:41). Only 429 is special-cased here; 503 is not.
- **RateLimitGate** (ios-drive/PDClient/PDClient/Infrastructure/RateLimitGate.swift:25-129): per-family `blockedUntil`; `Retry-After` accepted as seconds or HTTP-date (:91-121); default 30 s when missing (:36); adds random jitter up to 20% (:37, 124-128); a shorter value never shrinks an existing window (:73-79). Family = `"<METHOD> /<path with ID segments removed>"` where a segment is kept only if all-lowercase letters, or contains `-`/`_`, or matches `<letter><digits>`; any segment with an uppercase letter is dropped (RateLimitFamily.swift:37-61). The same gate instance is shared with the SDK path (`tower.rateLimitGate`); storage uses families `storageUpload` / `storageDownload` (MetadataUpdaterAwareHttpCallExecutor.swift:62-65).
- **SDK path resilience** (ios-drive/PDSDKCore/PDSDKCore/HttpClient/HttpClientResilience.swift:211-260; PDCore/PDCore/Networking/HttpClientResilience.swift:61-75): 2xx → done; 401 → refresh credentials then retry, only where `retryOn401` (storage calls; API calls rely on PMAPIService); 429 → gate; 5xx → exponential backoff with jitter. API calls: max 6 tries, base 2, scale 0.5 (1, 2, 4, 8, 16 s). Storage calls: max 2 tries, 5 s then 25 s, jitter 0.2. Network-level `URLError` codes listed at :154-187 and `potentiallyBlocked` are retried.
- **ProtonCore retry policy**: PDClient endpoints force `.userInitiated` (Endpoint.swift:71-72), which never retries (protoncore_ios/libraries/Networking/Sources/ProtonRetryPolicy.swift:53-58). `.background` mode retries up to 3 times on Alamofire's default retryable codes plus 429; 503/429 honour `Retry-After` seconds; 408/502 at most once (:49-81).
- **Upgrade requirement headers** (ios-drive/PDClient/PDClient/UpgradeRequirementsParser/UpgradeRequirementsParser.swift), parsed on every legacy PDClient response (Client.swift:96):
  - `x-pm-drive-requirements`: space-separated `product=<int bitmask>` pairs, e.g. `drive=7 photos=4 docs=0` (:22, 56-75). For `drive`, any bit outside the supported mask (`album = 1 << 0`, SupportedDriveFeature.swift:24-27) marks an update as recommended; any other product name present always marks recommended.
  - `x-pm-drive-platform-requirements`: `suggested=<semver> required=<semver>` (:23, 77-99), compared with Info.plist `DRIVE_SDK_VERSION`. Below `suggested` → recommended product `sdk`; below `required` → required. iOS `Version` requires exactly `major.minor.patch`; macOS strips a `-suffix` first (mac-drive/PDClient/PDClient/UpgradeRequirementsParser/Domain/Version.swift:26-29).
  - A self-hosted server should simply omit both headers.

### `APIErrorCodes` (ios-drive/PDClient/PDClient/APIErrorCodes.swift:18-27, identical in mac-drive)

| Case | Raw value |
|---|---|
| `itemOutOfSync` | 2000 |
| `invalidValue` | 2001 |
| `alreadyExists` | 2500 |
| `itemOrItsParentDeletedErrorCode` | 2501 |
| `currentRevisionIsNotUpToDateErrorCode` | 2511 |
| `invalidManifestSignature` | 200502 |
| `protonDocumentCannotBeCreatedFromMacOSAppErrorCode` | 200701 |

---

## Block transfer protocol

### Which code path is live

- Uploads: the legacy Swift block uploader is gone. `UploadBlockFromDataEndpoint` / `UploadBlockFromFileEndpoint` still exist (ios-drive/PDClient/PDClient/POST/UploadBlockFromDataEndpoint.swift, UploadBlockFromFileEndpoint.swift) but have no non-test call site in either repo (grep), and `PDCore/FileUploader` contains only helpers. Uploads run through the SDK (`FileOperationPerformer.uploadFile`, ios-drive/PDSDKCore/PDSDKCore/FileOperationPerformer.swift:73-143; iOS caller ios-drive `FileUploadInteractor.swift:97`; macOS callers mac-drive/PDFileProviderOperations/.../SDKUploadPerformer.swift:83, SDKFileProviderOperations.swift:462).
- Downloads: SDK downloaders are created for the app and File Provider (ios-drive `AuthenticatedDependenciesFactory.swift:64, 72`, `FileProviderExtension.swift:143`; macOS SDKFileProviderOperations.swift:265). The legacy `DownloadFileOperation` is still constructed by `DownloadTreeOperation` (ios-drive/PDCore/PDCore/Downloader/DownloadTreeOperation.swift:169); whether that path still runs in the shipped apps is not determined from source. Both protocols are documented.
- No `URLSessionConfiguration.background` session exists in PDCore, PDClient, PDFileProvider, PDPhotos or the iOS app (grep). All transfer sessions are ephemeral foreground sessions.

### SDK storage protocol (from `sdk/` at cs/v0.34.0)

Upload (sdk/client/cs/src/Proton.Drive.Sdk/Api/Storage/StorageApiClient.cs:14-37):

- `POST <BareURL>` where `BareURL` and `Token` come from the block-upload preparation response (`POST /drive/blocks`, FilesApiClient.cs:46; DTO BlockUploadTarget.cs:7-8).
- Header `pm-storage-token: <Token>` (:30).
- Body `multipart/form-data`, boundary `-----------------------------<guid N>` (:24), single part: `Content-Disposition: form-data; name=Block; filename=blob`, `Content-Type: application/octet-stream` (:21-22), content = encrypted data packet.
- Response decoded as the standard `ApiResponse` envelope (:35-36).
- On Apple platforms the request is executed by the app: `requestUploadToStorage(method:url:content:headers:)` adds `x-pm-appversion`, `x-pm-locale`, `User-Agent`, `x-pm-uid`, `Authorization: Bearer` to the SDK headers and streams the body with `SDKURLSessionStreamingUploader` (MetadataUpdaterAwareHttpCallExecutor.swift:118-150, 306-341, 362-410). So the storage endpoint receives both the storage token and the session bearer.

Download (StorageApiClient.cs:39-68): `GET <BareURL>` with `pm-storage-token: <Token>`; response body is the raw encrypted block; errors are parsed as `ApiResponse`. Same extra headers added by the app (MetadataUpdaterAwareHttpCallExecutor.swift:343-360). Block DTO carries `BareURL` (BlockDto.cs:9-10), thumbnails likewise (ThumbnailBlock.cs:10-11).

Block size: `RevisionWriter.DefaultBlockSize = 1 << 22` (4 MiB) (sdk/.../Nodes/Upload/RevisionWriter.cs:15); Swift constant `maxBlockSize = 4 * 1024 * 1024` (ios-drive/PDCore/PDCore/Constants/Constants.swift:76). AEAD streaming chunk length `1 << 17` (sdk/.../Cryptography/DriveCryptography.cs:16). Thumbnails: default max 60 KiB at 512x512, photo thumbnail max 1 MiB at 1920x1920 (Constants.swift:78-81). Upload URLs are requested 50 blocks per page in the legacy constants (:84).

Per-block verification (sdk):

1. `GET /drive/v2/volumes/{volumeId}/links/{linkId}/revisions/{revisionId}/verification` returns `VerificationCode` and `ContentKeyPacket` (BlockVerificationApiClient.cs:21; BlockVerificationInputResponse.cs:5; BlockVerifierFactory.cs:15-21).
2. The client decrypts that `ContentKeyPacket` with the file's node key to a session key (failure → `NodeKeyAndSessionKeyMismatchException`) (RevisionCryptography.cs:231-233, 310-318).
3. For each block it decrypts the beginning of the just-encrypted data packet with that session key and compares with the plaintext prefix (RevisionCryptography.cs:241-266; one re-encryption retry, RegularRevisionUploadBackend.cs:26, 48-53).
4. Token = `VerificationCode XOR dataPacketPrefix`, where the prefix is the first `len(VerificationCode)` bytes of the encrypted block, zero-padded if shorter (Verification/VerificationToken.cs:14-39). Sent per block as `VerificationOutput.Token` alongside `HashDigest` (RegularRevisionUploadBackend.cs:75-77).
5. Small-file upload (macOS flag `DriveSmallFileUpload`): routes `/drive/v2/volumes/{volumeId}/files/small` and `.../files/{linkId}/revisions/small` (FilesApiClient.cs:126, 143); verification code = last 32 bytes of the content key packet (RevisionCryptography.cs:17, 236-238); the app-side HTTP callback is `requestSmallUpload` (sdk/incubating/client/swift/.../HttpClientProtocol.swift:22-33), body capped at 16 MiB (HttpClientRequestProcessor.swift:190).

Hashes and manifest:

- Block hash = SHA-256 of the **encrypted** block bytes (RevisionCryptography.cs:116-127; legacy check `Decryptor.hashSha256(blockDataPacket) == sha256`, ios-drive/PDCore/PDCore/Decryption/Block+Decryption.swift:46-52). Wire form in legacy models: base64 string `Hash` (CoreData+PDClient.swift:143).
- Manifest = concatenation of raw SHA-256 digests, thumbnails first then content blocks in index order (RevisionCryptography.cs:274-293; IRevisionCryptography.cs:109; legacy: thumbnails sorted by type raw value, then blocks by index, ios-drive/PDCore/PDCore/Decryption/Revision+Decryption.swift:107-126).
- Manifest signature = armored detached OpenPGP signature over the manifest by the uploader's **address key** (`draftSecrets.SigningKey` = `AddressSigningKey.Key`, RevisionCryptography.cs:24-26, 154-160). On legacy download, verified with the address public keys of `SignatureAddress`, or with the **node key** when `SignatureAddress` is empty (anonymous upload) (Revision+Decryption.swift:111-121; Decryptor.swift:160-167). Server-side rejection code: `200502` (`invalidManifestSignature`).
- Per-block `EncSignature`: detached signature of the plaintext, itself encrypted (`signDetachedEncryptedStream`, ios-drive/PDCore/PDCore/Decryption/Streaming/Encryptor+Streaming.swift:143-150); model fields `EncSignature`, `SignatureEmail` (ios-drive/PDClient/PDClient/Model/Revision.swift:91-96).
- Thumbnail hash is checked the same way when present (Thumbnail+Decryption.swift:55-58).
- Whole-file SHA-1 of plaintext is computed before upload and passed as `expectedSHA1` unless flag `DriveUploadVerificationDisabled` is on (FileOperationPerformer.swift:92-104, 126); it is stored in XAttr `Common.Digests.SHA1`.

### Legacy Swift download protocol

- `GET <Block.URL>` (full URL from the revision's `Blocks[].URL`), headers = PDClient base headers + `Authorization: Bearer` + `x-pm-uid` (ios-drive/PDClient/PDClient/GET/DownloadBlockEndpoint.swift:27-34). No `pm-storage-token` header; the token must be embedded in the URL the server returns.
- `URLSessionDownloadTask` on an ephemeral session with 16 connections per host (ios-drive/PDCore/PDCore/Extensions/URLSessionConfiguration+Extensions.swift:39-49); success only for HTTP **200** (Downloader/BinaryDownload/DownloadBlockOperation.swift:59-77).
- The client assumes links expire after 30 minutes and re-fetches the revision at 29 minutes (Downloader/DownloadFileOperation.swift:63-64, 173-193).
- Concurrency: iOS 3 files x 1 block; macOS 6 files x 4 blocks (Constants.swift:58-73).

### Legacy Swift upload wire format (defined, not called)

`POST <upload URL>`, multipart body `\r\n--<uuid>\r\nContent-Disposition: form-data; name="Block"; filename="blob"\r\nContent-Type: application/octet-stream\r\n\r\n<bytes>\r\n--<uuid>--\r\n`, headers `Content-Type: multipart/form-data; boundary=<uuid>`, `Content-Length`, `Accept-Encoding: gzip, deflate, br`, `Accept: */*`, plus bearer and `x-pm-uid` (UploadBlockFromDataEndpoint.swift:27-84). Upload link model: `Token`, `URL` (ios-drive/PDClient/PDClient/POST/NewBlockEndpoint/ContentUploadLink.swift:20-23); CoreData comment says they live about 3 hours (ios-drive/PDCore/PDCore/CoreData/UploadBlock+CoreDataProperties.swift:39).

---

## Cryptography the server must be compatible with

### Library

- GopenPGP through ProtonCore `CryptoGo`. iOS injects `ProtonCoreCryptoPatchedGoImplementation` (ios-drive/ProtonDrive-iOS/ProtonDrive/AppDelegate/AppDelegate.swift:27, 64; File Provider ios-drive/ProtonDrive-iOS/ProtonDriveFileProvider/FileProviderExtension.swift:28, 46; Share extension ShareViewController.swift:23, 247). macOS injects `ProtonCoreCryptoDrivePatchedGoImplementation` (mac-drive/ProtonDrive-macOS/ProtonDriveMac/AppDelegate.swift:26, 48; FileProviderExtension.swift:27, 105; build deps mac-drive/build_defs/macos_release_variants.bzl:27, 38). The `DrivePatched` variant does not exist in ProtonCore 37.3.0 (no match in protoncore_ios/Package.swift), so its contents are not determined from source.
- `Crypto-patched-Go` is built from `gopenpgp/v2 v2.10.0-proton` and `go-srp v0.0.7`, Go 1.23.12 (protoncore_ios/vendor/Crypto-patched-Go/build-config.json).
- The Drive SDK has its own crypto stack (`Proton.Sdk` PGP types); for the macOS `-rust` build this is not determined from source.

### Key hierarchy as generated by the Swift code

| Object | Generation | Stored/wire form | Source |
|---|---|---|---|
| Node key | `HelperGenerateKey("Drive key", "noreply@protonmail.com", passphrase, "x25519", 0)` | armored private key, locked with node passphrase | ios-drive/PDCore/PDCore/Decryption/Encryptor.swift:252-256 |
| Node passphrase | 32 random bytes, base64 string (44 chars); the base64 text itself is the passphrase | armored PGP message encrypted to the **parent** key (`HelperEncryptMessageArmored`) | :244-250, 283-285 |
| Node passphrase signature | detached armored signature over the passphrase string by the **address key** | `NodePassphraseSignature` | :287-300 |
| Node hash key (folders) | 32 random bytes, base64 string | armored message encrypted to the node key and signed by the **node key itself** (`HelperEncryptSignMessageArmored(nodeKey, nodeKey, ...)`) | :317-333 |
| Content session key | `CryptoGenerateSessionKeyAlgo(AES256)` | `ContentKeyPacket` = key packet encrypted to the node key, base64 | :341-349 |
| Content key packet signature | detached armored signature over the raw session-key bytes by the **node key** | `ContentKeyPacketSignature` | :351-358 |
| Name | encrypted to parent key, signed by address key (`encryptAndSign(cleartext, key:, addressPassphrase:, addressPrivateKey:)`) | armored | :374-376 |

SDK equivalents: key identity `"Drive key" <no-reply@proton.me>`, `KeyGenerationAlgorithm.Default` (algorithm not resolved from source), 32-byte passphrase base64-encoded, 32-byte folder hash key (sdk/client/cs/src/Proton.Drive.Sdk/Cryptography/Implementation/KeyGeneration.cs:9-35).

User key, address key, share key and volume bootstrap formats are produced by ProtonCore and the share/volume creation code and are not traced in this section: not determined from source here.

### Name hash

`Hash` = lowercase hex of HMAC-SHA256(key = parent hash key bytes, message = UTF-8 name) (Encryptor.swift:44-64). The key bytes are the decrypted hash-key **string's bytes used directly, never base64-decoded** (comment :44-47). SDK: `HMACSHA256.HashData(parentFolderHashKey, name)` (sdk/.../Implementation/NameEncryption.cs:37). The server only compares these strings (uniqueness per parent; `checkAvailableHashes`).

### Extended attributes (XAttr)

JSON, encrypted to the node key and signed (SDK: `FileKey.EncryptAndSign(..., SigningKey)`, RevisionCryptography.cs:146-152; legacy `encryptAndSignWithCompression`, Encryptor.swift:378-379). Schema (ios-drive/PDCore/PDCore/Uploader/Models/ExtendedAttributes.swift:20-152):

```
{
  "Common":  { "ModificationTime": String?, "Size": Int?, "BlockSizes": [Int]?, "Digests": { "SHA1": String? }? },
  "Location": { "Latitude": Double, "Longitude": Double },
  "Camera":  { "CaptureTime": String?, "Device": String?, "Orientation": Int?,
               "SubjectCoordinates": { "Top": Int, "Left": Int, "Bottom": Int, "Right": Int }? },
  "Media":   { "Width": Int?, "Height": Int?, "Duration": Double? },
  "iOS.photos": { "ICloudID": String?, "ModificationTime": String? }
}
```

All top-level members optional. The server stores the ciphertext opaquely.

### Public share URLs (SRP and password)

Creation (ios-drive/PDCore/PDCore/SharingManager/PublicLinkCreator.swift:69-105):

- Modulus fetched from `GET /auth/modulus` → `Modulus` (signed armored text), `ModulusID` (PDClient/GET/ShareSRPEndpoint.swift:20-38; PublicLinkCreator.swift:45-54).
- Generated password: 12 characters from `[A-Za-z0-9]` (Decryptor.swift:452-453; Constants.swift:100).
- `UrlPasswordSalt` = base64 of 80 random bits; `SRPVerifier` = base64 of `SrpNewAuthForVerifier(password, modulus, salt).generateVerifier(2048)` (Decryptor.swift:461-467; PublicLinkCreator.swift:80-82).
- `SharePasswordSalt` = base64 of 128 random bits; bcrypt via `SrpMailboxPassword(password, salt)`, first 29 characters (prefix+salt) stripped, the remaining hash string used as the **password** to encrypt the share session key → `SharePassphraseKeyPacket` (base64) (Decryptor.swift:474-502; PublicLinkCreator.swift:84-88).
- `Password` = the generated password PGP-encrypted to the creator's address public key (:77-78).
- `Flags` (ios-drive/PDClient/PDClient/Model/ShareURLMeta.swift:44-56): `0 legacyRandomPassword`, `1 legacyCustomPassword`, `2 newRandomPassword`, `3 newCustomPassword`. New links use `2`. On update the client sends `2` when the password is exactly 12 characters, else `3` (ios-drive/PDCore/PDCore/SharingManager/PublicLinkUpdater.swift:123-133). `MaxAccesses` 0; max custom password length 62 (Constants.swift:99-101).
- Bookmarks/public link opening compute the same bcrypt key password from `SharePasswordSalt` (ios-drive/PDCore/PDCore/CoreData/File/CoreDataBookmark.swift:57).

### SRP modulus: a hard blocker

- Login builds `CryptoGo.SrpAuth(version, username, password, salt, authInfo.modulus, serverEphemeral)` then `generateProofs(2048)` (protoncore_ios/libraries/Authentication/Sources/SRPBuilder.swift:48-63). Share URLs use `SrpNewAuthForVerifier(password, modulus, salt)` (Decryptor.swift:463). In both cases the Swift code passes the **signed** modulus text as returned by the server; no Swift code verifies or strips the signature, so verification happens inside the Go library.
- The Go library is binary only. The shipped binary (protoncore_ios/vendor/Crypto-patched-Go/GoLibs.xcframework/ios-arm64/GoLibs.framework/GoLibs) contains exactly one embedded `-----BEGIN PGP PUBLIC KEY BLOCK-----` whose body begins `xjMEXAHLgxYJKwYBBAHaRw8BAQdAFurWXXwjTemqjD7CXjXVyKf0of7n9Ctm` and whose user-id bytes decode to `proton@srp.modulus`, alongside go-srp symbols. That this key is what the modulus signature is checked against is consistent with the binary but is **not provable from source in these repos**.
- Plain statement: a self-hosted server cannot produce a modulus that this client will accept unless (a) the embedded verification key is replaced by rebuilding the GoLibs xcframework from a modified go-srp, or (b) the server replays moduli that Proton has already signed (the signed modulus text and its 2048-bit value are public protocol data, and the server then does its SRP arithmetic with that modulus). Without one of these, password login and public-link creation both fail on the client before any proof is sent. The macOS SDK and any SDK-internal SRP use are not determined from source.

### Other client-side verification of server-provided data

- Block SHA-256 against the revision's `Hash`; manifest signature; thumbnail hash (see block section). A server that alters or re-chunks ciphertext breaks downloads.
- `ContentKeyPacket` returned by the verification endpoint must decrypt with the node key the client holds (RevisionCryptography.cs:310-318).
- Signature verification uses public keys the client already has for an email (`SessionVault.getPublicKeys(for:)`; SDK account callback `getAddressPublicKeysRequest`, ios-drive/PDSDKCore/PDSDKCore/Extensions/SessionVault+SDK.swift:62-63). How those keys are fetched (`/core/v4/keys...`) belongs to the endpoint sections.
- Crypto clock is driven by the server `Date` header (see headers section); wrong time causes signature-time failures.
- Key transparency / signed key lists: no reference to `KeyTransparency` or `SignedKeyList` in ios-drive PDCore, the iOS app, or mac-drive PDCore (grep). Whether ProtonCore sends or checks signed key lists during account key setup is not determined from source.

### Invitations and members

Member acceptance signs the share session key packet with a signature context: `Encryptor.sign(sk, context: "drive.share-member.member", ...)` (ios-drive/PDCore/PDCore/Decryption/Invitation+decrypt.swift:57; `DriveCrypto.sign(_:context:privateKey:passphrase:)`, Encryptor.swift:418-425). The inviter-side context string and the exact key-packet fields are not determined from source in this section.

### AEAD

Flag `DriveCryptoEncryptBlocksWithPgpAead` is forwarded to the SDK through the feature-flag callback (ios-drive/PDSDKCore/PDSDKCore/FeatureFlagProviderCallback.swift:24-25). In the SDK a draft is AEAD when its content key is (`secrets.ContentKey.IsAead()`, RevisionCryptography.cs:26, 324, profile `PgpProfile.ProtonAead` vs `PgpProfile.Proton`). With Unleash unreachable or returning nothing, the flag is false and non-AEAD (SEIPDv1) packets are produced. The legacy Swift code has no AEAD switch.

### Anonymous uploads

Downloads tolerate an empty `SignatureAddress` by verifying the manifest with the node key (Revision+Decryption.swift:115-116). No anonymous upload path was found in the apps: not determined from source.

---

## Drive SDK bridge

### Construction

`ProtonDriveClient(configuration:httpClient:accountClient:logCallback:recordMetricEventCallback:featureFlagProviderCallback:)` (ios-drive/PDSDKCore/PDSDKCore/FileOperationPerformer.swift:55-70) and `ProtonPhotosClient(...)` (PhotosOperationPerformer/PhotosOperationPerformer.swift:54).

- iOS factory: `SDKOperationPerformerFactory.makeFilePerformer/makePhotoPerformer` (ios-drive/PDSDKCore/PDSDKCoreiOS/FileOperationPerformer/Injection/SDKOperationPerformerFactory.swift:26-83).
- macOS: `SDKFileProviderOperations.init` (mac-drive/PDFileProviderOperations/Sources/PDFileProviderOperations/SDK/SDKFileProviderOperations.swift:97-115), which also sets `cachePath` and `cacheEncryptionKey` (:102-103).
- Configuration: `baseURL: tower.clientConfiguration.driveApiHost` (= `https://drive-api.<base host>/`), `clientUID: sessionVault.getUploadClientUID()`, default resiliences.

### HTTP transport: the app supplies it

The SDK does not open its own connections on Apple platforms. `ProtonDriveClient` registers C callbacks for HTTP (sdk/incubating/client/swift/ProtonDriveSDK/Sources/Client/ProtonDriveClient/ProtonDriveClient.swift:100-110) and the app provides `HttpClient` (ios-drive/PDSDKCore/PDSDKCore/HttpClient/HttpCallsInterceptor.swift:25-96) backed by `PMAPIService` (`extension PMAPIService: MetadataUpdaterAwareHttpCallExecutor`, MetadataUpdaterAwareHttpCallExecutor.swift:83).

- Regular API calls (`HttpRequestType.regularApi`): the Swift binding takes the SDK's absolute URL, keeps only what follows the last `/drive/`, and calls `requestDriveApi(relativePath: "/drive/" + rest)`; a URL without `/drive/` is a `fatalError` (sdk/.../Networking/HttpClientRequestProcessor.swift:39-50). The app then calls `PMAPIService.request(method:path:parameters:headers:authenticated: true, authRetry: true, nonDefaultTimeout: 604_800, retryPolicy: .userInitiated)` (MetadataUpdaterAwareHttpCallExecutor.swift:226-237). Consequences:
  - The host in `baseURL` is **ignored** for API calls; they go to the ProtonCore host (`https://example.com/api/drive/...` for a custom environment).
  - They reuse the app's session, bearer token, `x-pm-uid`, `x-pm-appversion`, `User-Agent`, locale, TrustKit pinning, 401 refresh, HV and force-upgrade handling, plus the SDK's own headers (e.g. `x-pm-drive-sdk-version`).
  - Request bodies are parsed as a JSON dictionary before sending (:215-220) and responses re-serialised (:290-303), so every SDK API body and response must be a JSON object.
  - Every request/response pair is also handed to `MetadataUpdater` (`handleRequestAndResponse`, :293-301), which updates the app's CoreData from SDK traffic (ios-drive/PDSDKCore/PDSDKCore/MetadataUpdater.swift, 1614 lines; parsing rules not expanded here). The server's responses on SDK routes therefore also feed the legacy database.
  - All SDK routes must live under `/drive/`.
- Storage calls: full server-provided URL, app-owned ephemeral `URLSession` with `SSLPinningDelegate` (URLSessionProvider.swift:34-56), with the app's auth and identification headers appended (:362-392).
- This describes the binding in the `sdk/` checkout and the app code at the pinned tags; the iOS app's `HttpClient` conforms to the 0.24.0 protocol, which predates `requestSmallUpload`.

### Accounts and keys

`accountClient: tower.sessionVault` (SDKOperationPerformerFactory.swift:33). `SessionVault` implements `AccountClientProtocol`: `getAddress(addressId:)`, `getDefaultAddress()`, `getAddressPrimaryPrivateKey(addressId:)`, `getAddressPrivateKeys(addressId:)`, `getAddressPublicKeysRequest(emailAddress:)` (ios-drive/PDSDKCore/PDSDKCore/Extensions/SessionVault+SDK.swift:24-63; protocol in sdk/.../AccountClient.swift:181-187 of the concatenated listing). Keys are handed to the SDK as raw bytes from the app's vault; the SDK does not call account/key endpoints itself on this path. Whether the private keys are passed unlocked is not determined from source.

### Feature flags

Flags forwarded into the SDK (FeatureFlagProviderCallback.swift:21-34): `DriveCryptoEncryptBlocksWithPgpAead`, `DriveDownloadVerificationDisabled`, `DriveUploadVerificationDisabled`; macOS additionally `DriveSmallFileUpload` (mac-drive/PDSDKCore/PDSDKCore/FeatureFlagProviderCallback.swift:24-25). Any other name → false.

Flags that route an app feature to the SDK instead of legacy Swift endpoints (ios-drive/PDClient/PDClient/FeatureFlags/Domain/ExternalFeatureFlag.swift:68-74; mac-drive copy :70-80):

| Flag (Unleash name) | Meaning | Repo |
|---|---|---|
| `DriveiOSSDKNodeOperations` | node operations via SDK | both |
| `DriveiOSSDKCreateFolder` | create folder | both |
| `DriveiOSSDKTrashNode` | trash node | both |
| `DriveiOSSDKTrashOperations` | delete, restore, empty trash | both |
| `DriveiOSSDKDevicesOperations` | rename, delete device | both |
| `DriveiOSSDKDevices` | enumerate devices | mac-drive only |
| `DriveiOSSDKLeaveSharedNode` | leave shared file/photo | mac-drive only |
| `DriveiOSSDKPhotosUpdate` | add/remove photo tags | mac-drive only |
| `DriveiOSSDKPhotosSaveToTimeline` | copy photos to photo stream | mac-drive only |

Use sites seen: `TrashModel.swift:118`, `DeviceRenamer.swift:46`, `FinderActionHandler.swift:231`, `FinderViewModel.swift:436`, `EditNodeModel.swift:32`, `GalleryScenesFactory.swift:463` (ios-drive), with `isSDKFeatureEnabled` requiring both the flag and an initialised performer (ios-drive/ProtonDrive-iOS/ProtonDrive/DependencyContainer/DC+Populated.swift:88-90). File upload and download go through the SDK with no flag check at the call sites listed in the block section. With all flags false (the default when Unleash gives nothing), those node operations use the legacy PDClient endpoints while transfers still use SDK routes, so a server must implement both families.

### SDK operations invoked (method → app call site in `PDSDKCore/PDSDKCore/`)

iOS 3.1.0 (SDK 0.24.0):

| Client method | Call site |
|---|---|
| `uploadFileOperation` | FileOperationPerformer.swift:117 |
| `startUpload` | FileOperationPerformer.swift:241; PhotosOperationPerformer.swift:300 |
| `uploadNewRevision` | FileOperationPerformer.swift:325 |
| `downloadFile` | FileOperationPerformer.swift:372 |
| `downloadThumbnails` | FileOperationPerformer.swift:440; PhotosOperationPerformer.swift:109 |
| `cancelDownload`, `cancelUpload`, `cancelTrash` | FileOperationPerformer.swift:485, 492, 496 |
| `rename` | FileOperationPerformer.swift:510 |
| `createFolder` | FileOperationPerformer.swift:530 |
| `getAvailableName` | FileOperationPerformer.swift:565 |
| `emptyTrash` | FileOperationPerformer.swift:615; PhotosOperationPerformer.swift:434 |
| `renameDevice` | FileOperationPerformer.swift:628 |
| `trash`, `restore`, `delete` | Streaming/NodeOperationStreamBuilder.swift:62, 64, 66 |
| `enumerateTimeline` (photos) | PhotosOperationPerformer.swift:75 |
| `download` (photos), `cancelPhotoDownload` | PhotosOperationPerformer.swift:165, 208 |
| `uploadOperation` (photos), `cancelUpload` | PhotosOperationPerformer.swift:269, 360 |

macOS 3.2.0 (SDK 0.32.1-rust), same file names under mac-drive/PDSDKCore/PDSDKCore/: `uploadFileOperation` :117, `startUpload` :242 / Photos :301, `uploadNewRevision` :326, `downloadFile` :373, `downloadThumbnails` :441 / Photos :110, `cancelDownload` :486, `cancelUpload` :493 / Photos :361, `cancelTrash` :497, `createFolder` :529, `getAvailableName` :566, `leaveSharedNode` :606 / Photos :444, `cancelLeaveSharedNode` :612 / Photos :450, `emptyTrash` :634 / Photos :435, `renameDevice` :646, `enumerateDevices` :655, `cancelEnumerateDevices` :665, `trash`/`restore`/`delete` NodeOperationStreamBuilder.swift:62/64/66, `enumerateTimeline` Photos :76, `download` Photos :166, `cancelPhotoDownload` Photos :209, `uploadOperation` Photos :270, `findPhotoDuplicates` Photos :458, `cancelFindPhotoDuplicates` Photos :462, `savePhotosToTimeline` Streaming/SaveToTimelineOperationStreamBuilder.swift:42 (+ cancel :52, Photos :495), `updatePhotos` Streaming/PhotoUpdateOperationStreamBuilder.swift:41. No `client.rename(` call exists in the macOS PDSDKCore.

The list was produced by grepping `client.<name>(` in PDSDKCore; calls made through other variable names would be missed.

SDK route families visible in the checkout (for orientation only; exact per-version routes belong to the SDK section): `/drive/v2/volumes/{id}/links`, `.../links/{id}/rename`, `.../delete_multiple`, `.../links/{id}/checkAvailableHashes`, `.../folders`, `.../folders/{id}/children`, `.../files`, `.../files/{id}/revisions[/{rev}]`, `.../files/small`, `.../trash_multiple`, `.../trash/delete_multiple`, `.../trash/restore_multiple`, `.../events/{cursor}`, `.../shares`, `.../links/{id}/revisions/{rev}/verification`, and `/drive/blocks` (sdk/client/cs/src/Proton.Drive.Sdk/Api/**/*.cs as cited in the block section).

---

## Other things that would block a custom server

- **SRP signed modulus**: see crypto section. This blocks login outright.
- **Session bootstrap before login**: on start the app calls `acquireSessionIfNeeded` (InitialServices.swift:159-170) → `POST /auth/v4/sessions` unauthenticated, with device-fingerprint challenge payload `Payload: { "<prefix>-ios-v4-challenge-<n>": ... }` on iOS (`PMChallenge`, InitialServices.swift:175-177; Route.swift:116-145) and none on macOS (`.empty`, :179-180). Extensions obtain a child session from the main app via fork endpoints `/auth/v4/sessions/forks[/{selector}]` (protoncore_ios/libraries/Authentication/Sources/Endpoints/ForkSessionEndpoint.swift:56, ChildSessionEndpoint.swift:44).
- **ProtonCore feature flags**: `FeatureFlagsRepository.fetchFlags()` at start, with `dynamicPlan` forced on (InitialServices.swift:224-232). Endpoint not traced here.
- **App Attest / DeviceCheck**: no use in ios-drive or mac-drive. `DeviceCheck` is imported only by ProtonCore's signup view model (protoncore_ios/libraries/LoginUI/Sources/ViewModels/Signup/SignupViewModel.swift:25), i.e. in-app account creation (`HAS_SIGNUP`). Its exact use is not determined from source.
- **Push**: iOS main app sets up `PushNotificationService(apiService:)` unless UI testing (InitialServices.swift:240-245); device registration route `/core/v4/devices` (protoncore_ios/libraries/PushNotifications/Sources/DeviceRegistrationEndpoint.swift:24). Custom environments report APNs environment `development` (16). Real APNs delivery needs Proton's push certificate; the server can accept and ignore the registration. Entitlement `aps-environment` is `development` in the iOS file and `production` on macOS (ios-drive/.../ProtonDrive.entitlements:5-6; mac-drive/.../ProtonDrive.entitlements:9-10).
- **Payments / StoreKit**: iOS built with `HAS_PAYMENTS` (xcconfig:22); StoreKit product id `iosdrive_drivelite2024_1_usd_auto_renewing` (ios-drive/ProtonDrive-iOS/Constants.swift:51-52); `isStoreKitReady = false` (:35). Header `x-pm-client-features: Drive.DriveiOSPaymentsV2`. macOS hides upgrade for plan names `enterprise2022`, `family2022`, `visionary2022` (mac-drive/ProtonDrive-macOS/ProtonDriveSharedMac/Constants.swift:232-236). Purchases cannot complete against a custom server; plan and subscription endpoints are in other sections.
- **Entitlements and quota**: `GET /drive/entitlements` (ios-drive/PDClient/PDClient/GET/DriveEntitlementsEndpoint.swift:21-27, response key `Entitlements`, :45). Quota comes from the user object: `usedDriveSpace ?? usedSpace`, `maxDriveSpace ?? maxSpace`, `hasAnySubscription` (ios-drive/PDCore/PDCore/User/Vault/SessionVault.swift:687-690, 746). Volume model also has optional `MaxSpace` / `UsedSpace` (ios-drive/PDClient/PDClient/Model/Volume.swift:58-59). iOS photo backup needs 25 MiB free quota and warns under 100 GiB thresholds (ios-drive/ProtonDrive-iOS/Constants.swift:64-67); storage UI goes red at 90% (:40).
- **Minimum version gates**: codes 5003/5005 trigger the force-upgrade screen; response headers `x-pm-drive-requirements` / `x-pm-drive-platform-requirements` trigger upgrade banners (see headers section). Never send them.
- **App Transport Security**: iOS Info.plist sets `NSAllowsArbitraryLoads = false` and `NSAllowsArbitraryLoadsInWebContent = false` with no exception domains (ios-drive/ProtonDrive-iOS/ProtonDrive/Info.plist:87-92). `Environment.customHttp` (plain HTTP) therefore needs an ATS exception on iOS. No ATS key was found in the macOS app Info.plist by grep, so default ATS applies. HTTPS with a trusted certificate is required in practice.
- **Associated domains**: `webcredentials:proton.me`, `webcredentials:account.protonmail.com`, `webcredentials:account.proton.me` (iOS entitlements :7-11; macOS :11-15). Password autofill association only; no `applinks:` entries. Custom URL scheme `protondrive` with `protondrive://signin`, `protondrive://share-extension` (ios-drive/ProtonDrive-iOS/ProtonDrive/Info.plist:61-64; Constants.swift:293-297).
- **Web-hosted flows and their hosts**:
  - Human verification: `https://verify.<domain>/?token=&methods=&theme=&locale=&defaultCountry=&embed=true` (HumanVerifyViewModel.swift:74-98); captcha host `https://api.<domain>` for custom, API host for prod.
  - Account host `https://account.<domain>`: used by ProtonCore login web/SSO flows (protoncore_ios/libraries/Login/Sources/Services/Login/LoginService+Login.swift:73, 120, 153-156) and account deletion (protoncore_ios/libraries/AccountDeletion/Sources/Shared/AccountDeletionViewModel.swift:100).
  - Proton Docs/Sheets: `https://docs.<domain>` in a `WKWebView` (`ProtonFileWebViewController`), signed in with a forked web session (`selector`, `sk` fragment). Without a Docs web app these files cannot open; macOS refuses to create Proton documents (code 200701).
  - macOS release notes web view loads a local HTML string (mac-drive/.../ReleaseNotes/ReleaseNotesView.swift:74).
- **Sentry**: DSN hardcoded to Proton's API host (see hosts section); started with crash handler unless the user opted out (SentryClient.swift:58-64). A rebuilt client pointed elsewhere would still send crash and error events to `drive-api.proton.me` unless the DSN is changed or `SentryClient.start` is not called.
- **Telemetry / observability**: `ObservabilityEnv.current.setupWorld(requestPerformer:)` and, on iOS main app, `TelemetryService.shared.setApiService(...)` with opt-out from local settings (InitialServices.swift:133-157). These post to the configured API host through `PMAPIService`; the endpoints are in other sections. The server must at least answer them without error codes that trigger HV or force upgrade.
- **TLS pinning report**: failures are reported to `https://reports.proton.me/reports/tls` (TrustKitConfiguration.swift:114).
- **Status probe**: `HEAD https://status.proton.me` is used to distinguish "Proton down" from "no internet" (HostPingInteractor.swift:70-76).
- **Unleash**: the proxy-frontend API at `/feature/v2/frontend` with the hardcoded client key in the request; if it fails all Unleash flags read false (`client?.isEnabled ?? false`, UnleashFeatureFlagsResource.swift:115-118).
- **macOS auto-update**: Sparkle feed at proton.me (`HAS_BUILTIN_UPDATER`, Info.plist:97-98) would replace a patched build with the official one unless changed.
- **Code signing identifiers**: team id `2SB5Z68H26` inside app-group and keychain-group constants (PDCore Constants.swift:36-43); a different signing team must edit these and the entitlements.
- **HTTP status discipline**: JSON routes must answer HTTP 200 with `Code` 1000/1001; block downloads must answer exactly 200 on the legacy path.

---

## Open questions

1. go-srp modulus verification: the Swift code and binary strongly indicate the signed modulus is verified against the embedded `proton@srp.modulus` key, but the Go source is not in the repos. Confirm against go-srp v0.0.7 source, and confirm whether the SDK (C# and the macOS `-rust` build) performs any SRP itself.
2. macOS uses ProtonCore 38.0.0 and `ProtonCoreCryptoDrivePatchedGoImplementation`; neither is in the clone. Environment, DoH, TrustKit and header behaviour for macOS are inferred from 37.3.0.
3. SDK versions: iOS 0.24.0 and macOS 0.32.1-rust versus the `cs/v0.34.0` checkout. Storage header name, multipart shape, verification-token algorithm and route list should be re-checked against the pinned versions; the `-rust` core has no source here.
4. Whether the legacy `DownloadFileOperation` path (bearer-authenticated `GET Block.URL`) is still exercised at runtime, or only the SDK `BareURL` + `pm-storage-token` path.
5. TrustKit 1.0.3 (ProtonMail fork) versus the vendored lint copy: catch-all/`AllowIPsOnly` semantics were read from the lint copy only.
6. Whether ProtonCore's HV and account web views apply TrustKit pinning or cookie sharing that would affect `verify.<domain>` / `account.<domain>`.
7. `Bundle.main.majorVersion`, `deviceName()`, `DarwinVersion()` formats in the Drive `User-Agent`; the macOS `CFBundleVersion` value after the Bazel plist substitution (and so the `+build` suffix of `x-pm-appversion`).
8. Final `Content-Type` on the wire for PDClient JSON requests (route header `application/json;charset=utf-8` versus Alamofire's JSON encoding).
9. Exact uppercase key names in `Details` for codes 9001/9002/403 (derived from `CodingKeys.*.uppercased`).
10. `KeyGenerationAlgorithm.Default` in the SDK (expected curve) and whether SDK-generated node keys differ from the Swift `x25519` keys in ways a validating server would notice.
11. Inviter-side signature context and full invitation/member key-packet formats; user, address, share and volume key bootstrap; whether signed key lists are sent at account key setup.
12. Value of `SHARE_LINK_API_HOST` in the macOS store plist and how public share links are composed on iOS for a custom domain.
13. Which `/drive/...` responses `MetadataUpdater` requires to be shaped in a particular way to keep the legacy CoreData store consistent.
14. Whether any SDK regular-API call targets a non-`/drive/` path in the pinned versions (the checked-out Swift binding would crash on one).
