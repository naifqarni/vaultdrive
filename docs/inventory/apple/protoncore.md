# F. ProtonCore calls (session, account, signup, HV, payments, flags, telemetry)

Scope: every HTTP `Request` defined in `protoncore_ios` 37.3.0 modules linked by Proton Drive iOS (`ios-drive` 3.1.0) and macOS (`mac-drive` 3.2.0), and whether the Drive apps can trigger it. All source paths below are relative to `protoncore_ios/` unless prefixed `ios-drive/` or `mac-drive/`.

Columns "iOS"/"macOS" = the module defining the request is linked AND a non-test code path in that app can reach it. "Used" = `yes` if at least one app reaches it, else `unused`.

## Summary table

| Method | Path | Swift type | Feature | iOS | macOS | Used |
|---|---|---|---|---|---|---|
| POST | `/auth/v4/sessions` | `SessionsRequest` | Unauth session bootstrap | yes | yes | yes — `PMAPIService.acquireSessionIfNeeded` (InitialServices), any 401 without credential |
| POST | `/core/v4/auth/info` | `AuthService.InfoEndpoint` | SRP/SSO auth info | yes | yes | yes — `LoginService.login`, password change, `PasswordVerifier` |
| POST | `/auth/v4` | `AuthService.AuthEndpoint` | SRP login | yes | yes | yes — `Authenticator.authenticate` |
| POST | `/auth/v4` (SSO) | `AuthService.SSOEndpoint` | SSO login | yes | no | yes — LoginUI SSO flow (iOS) |
| POST | `/auth/v4/2fa` | `AuthService.TwoFAEndpoint` | 2FA TOTP / FIDO2 | yes | yes | yes — `LoginService.provide2FACode` / `provideFido2Signature` |
| POST | `/auth/v4/refresh` | `RefreshEndpoint` | Token refresh | yes | yes | yes — 401 handler; child-session creation |
| DELETE | `/auth/v4` | `AuthService.EndSessionEndpoint` | Logout | yes | yes | yes — `Tower.logout`, `DriveSignOutManager` |
| POST | `/auth/v4/sessions/forks` | `AuthService.ForkSessionEndpoint` | Fork child session | yes | yes | yes — `Authenticator.performForkingAndObtainChildSession`, web-session fork, account deletion |
| GET | `/auth/v4/sessions/forks/{selector}` | `AuthService.ChildSessionEndpoint` | Fetch child session | yes | yes | yes — `performForkingAndObtainChildSession` |
| POST | `/auth/v4/sessions/forks` (QR push) | `ForkSessionRequest.pushFork` | "Sign in to another device" | yes | no | yes — LoginUI `ScanQRCodeViewModel` (iOS Settings) |
| GET | `/auth/v4/sessions/forks` | `ForkSessionRequest.initiateFork` | QR sign-in (this device) | yes* | no | yes* — LoginUI `SignInWithQRCodeViewModel`; whether Drive exposes it not determined |
| GET | `/auth/v4/sessions/forks/{selector}` (QR pull) | `ForkSessionRequest.pullFork` | QR sign-in (this device) | yes* | no | yes* — same |
| POST | `/auth/v4/credentialless` | `CredentiallessEndpoint` | Guest account | no | no | unused (VPN only) |
| GET | `/users` | `AuthService.UserEndpoint` | User info | yes | yes | yes — `LoginService`, `Authenticator.getUserInfo` |
| GET | `/addresses` | `AuthService.AddressesEndpoint` | Addresses | yes | yes | yes — `LoginService` post-login |
| GET | `/keys/salts` | `AuthService.KeySaltsEndpoint` | Key salts | yes | yes | yes — `LoginService` post-login |
| GET | `/core/v4/keys/all` | `AuthService.KeysEndpoint` | Public keys by email | no | no | unused via ProtonCore |
| GET | `/core/v4/settings` | `SettingsEndpoint` | User settings | yes | no | yes — LoginUI `SecurityKeysViewModel` (iOS Settings → Security keys) |
| GET | `/auth/modulus` | `AuthService.ModulusEndpoint` / `AuthAPI.Router.modulus` | SRP modulus for new verifier | yes | yes | yes — signup, key setup, password change |
| POST | `/keys/setup` | `AuthService.SetupKeysEndpoint` | First key setup | yes | yes | yes — `LoginService` migration (account without keys) |
| POST | `/keys/address` | `AuthService.CreateAddressKeyEndpoint` | Address key creation | yes | yes | yes — `LoginService` migration (address without key) |
| PUT | `/settings/username` | `AuthService.SetUsernameEndpoint` | Set username (external→internal) | no | no | unused (only when `minimumAccountType == .internal`; Drive uses `.external`) |
| POST | `/addresses/setup` | `AuthService.CreateAddressEndpoint` | Create internal address | no | no | unused (same reason) |
| GET | `/core/v4/domains/available` | `AvailableDomainsRequest` | Login/signup domains | yes | no | yes — LoginUI `updateAllAvailableDomains` |
| GET | `/auth/v4/password-policies` | `PasswordPolicyRequest` | Password policy | yes | no | yes — LoginUI signup / password change |
| GET | `/users/available?Name=` | `AuthService.UserAvailableWithoutSpecifyingDomainEndpoint` | Username availability | yes | no | yes — LoginUI signup |
| GET | `/users/available?ParseDomain=1&Name=` | `AuthService.UserAvailableWithinDomainEndpoint` | Username@domain availability | yes | no | yes — LoginUI signup |
| GET | `/users/availableExternal?Name=` | `AuthService.UserAvailableExternalEndpoint` | External email availability | yes | no | yes — LoginUI signup |
| POST | `/v4/users` | `AuthService.CreateUserEndpoint` | Create internal account | yes | no | yes — LoginUI signup |
| POST | `/users/external` | `AuthService.CreateExternalUserEndpoint` | Create external account | yes | no | yes — LoginUI signup |
| POST | `/users/code` | `UserAPI.Router.code` | Send signup verification code | yes | no | yes — `SignupService.requestValidationToken` |
| PUT | `/users/check` | `UserAPI.Router.check` | Check signup verification code | yes | no | yes — `SignupService.checkValidationToken` |
| POST | `/core/v4/validate/email` | `UserAPI.Router.validateEmail` | Validate email | yes | no | yes — `SignupService.validateEmailServerSide` |
| POST | `/core/v4/validate/phone` | `UserAPI.Router.validatePhone` | Validate phone | yes | no | yes — `SignupService.validatePhoneNumberServerSide` |
| GET | `/core/v4/members/me/unprivatize` | `UnprivatizationInfoRequest` | SSO unprivatization | yes | no | yes — LoginUI SSO flow only |
| GET | `/auth/v4/devices` | `AuthDevicesRequest` | SSO auth devices | yes | no | yes — SSO flow only |
| POST | `/auth/v4/devices` | `CreateAuthDeviceRequest` | SSO auth devices | yes | no | yes — SSO flow only |
| POST | `/auth/v4/devices/{deviceID}` | `ActivateAuthDeviceRequest` | SSO auth devices | yes | no | yes — SSO flow only |
| POST | `/auth/v4/devices/{deviceID}/associate` | `AssociateAuthDeviceRequest` | SSO auth devices | yes | no | yes — SSO flow only |
| DELETE | `/auth/v4/devices/{deviceID}` | `DeleteAuthDeviceRequest` | SSO auth devices | yes | no | yes — SSO flow only |
| PUT | `/auth/v4/devices/{deviceID}/admin` | `PingAdminHelpRequest` | SSO auth devices | yes | no | yes — SSO flow only |
| PUT | `/auth/v4/devices/{deviceID}/reject` | `RejectAuthDeviceRequest` | SSO auth devices | yes | no | yes — SSO flow only |
| GET | `/core/v4/members/devices/pending` | `PendingMemberAuthDevices` | SSO auth devices | yes | no | yes — SSO flow only |
| GET | `/core/v4/organizations` | `GetOrganizationRequest` / `OrganizationsRequest` | Organization | yes | no | yes — SSO flow; Payments v1 plan data |
| GET | `/core/v4/organizations/settings` | `GetOrganizationSettingsRequest` | Organization | yes | no | yes — SSO flow only |
| GET | `/core/v4/organizations/keys/signature` | `GetOrganizationSignatureRequest` | Organization | yes | no | yes — SSO flow only |
| GET | `/core/v4/organizations/logo/{logoId}` | `GetOrganizationLogoRequest` | Organization | yes | no | yes — SSO flow only |
| PUT | `/settings/password` | `PasswordChangeRequest` | Change login password | yes | no | yes — `PasswordChangeModule` (iOS Settings) |
| PUT | `/keys/private` | `UpdatePrivateKeyRequest` | Change mailbox/single password | yes | no | yes — `PasswordChangeModule` (iOS Settings) |
| GET | `/core/v4/users/delete` | `CanDeleteRequest` | Account deletion precheck | yes | no | yes — `AccountDeletionService.initiateAccountDeletionProcess` |
| POST | `/account/v1/recovery/session/abort` | `AbortRecoveryEndpoint` | Cancel account recovery | yes | no | yes — `AccountRecoveryViewModel` (iOS Settings) |
| PUT | `/users/unlock` | `UnlockEndpoint` | Unlock `locked` scope | no | no | unused (MissingScopes not wired) |
| PUT | `/users/lock` | `LockEndpoint` | Drop `locked` scope | no | no | unused |
| PUT | `/users/password` | `UnlockPasswordEndpoint` | Obtain `password` scope | no | no | unused (MissingScopes not wired) |
| GET | `/feature/v2/frontend` | `FeatureFlagRequest` | Feature flags (Unleash) | yes | yes | yes — `FeatureFlagsRepository.fetchFlags` |
| POST | `/data/v1/metrics` | `ObservabilityEndpoint` | Observability metrics | yes | yes | yes — `ObservabilityEnv` timer |
| POST | `/data/v1/stats` | `TelemetryRequest` | Telemetry (signup metrics) | yes | no | yes — `TelemetryService` (LoginUI signup screens) |
| POST | `/core/v4/devices` | `DeviceRegistrationEndpoint` | Push device registration | yes | no | yes — `PushNotificationService` |
| GET | `/payments/v5/status/apple` | `V5PaymentStatusRequest` | IAP availability | yes | no | yes — Payments v1 |
| GET | `/payments/v6/status/apple` | `V6PaymentStatusRequest` / `PaymentsRequest(.status)` | IAP availability | yes | no | yes — Payments v1 (FF `PaymentsV6StatusRequest`), PaymentsV2 |
| GET | `/payments/v5/plans` | `AvailablePlansRequest` / `PaymentsRequest(.plans)` | Plan list | yes | no | yes — PaymentsUI / PaymentsV2 |
| GET | `/payments/v5/subscription` | `CurrentPlanRequest` / `PaymentsRequest(.subscription)` | Current subscription | yes | yes | yes — iOS PaymentsUI; mac `SubscriptionService` |
| GET | `/payments/v5/methods` | `V5MethodRequest` | Payment methods | yes | no | yes — Payments v1 |
| GET | `/payments/v5/resources/icons/{iconName}` | `PlanIconsRequest` | Plan icons | yes | no | yes — PaymentsUI |
| POST | `/payments/v5/tokens` | `V5PaymentTokenRequest` / `PaymentsRequest(.tokens)` | IAP receipt → token | yes | no | yes — IAP purchase |
| GET | `/payments/v5/tokens/{token}` | `V5PaymentTokenStatusRequest` / `PaymentsRequest(.tokens)` | Token status poll | yes | no | yes — IAP purchase |
| POST | `/payments/v5/subscription` | `V5SubscriptionRequest` / `PaymentsRequest(.subscription)` | Create subscription | yes | no | yes — IAP purchase |
| POST | `/payments/v5/subscription/check` | `V5ValidateSubscriptionRequest` | Validate subscription price | yes | no | yes — IAP purchase (v1) |
| PUT | `/payments/v5/subscription/renew` | `RenewSubscriptionRequest` | Enable auto-renew | yes | no | yes — Payments v1 |
| GET | `/auth/v4/sessions/uuid` | `PaymentsRequest(.userUuid)` | User UUID for StoreKit `appAccountToken` | yes | no | yes — PaymentsV2 `TransactionHandler` |
| — | `/payments/v4/*` (status/apple, plans, plans/default, methods, subscription, subscription/check, tokens, tokens/{token}, credit), `/payments/v5/plans/default` | `V4*Request` | Legacy payments | no | no | unused (Drive forces `DynamicPlan` on) |
| GET | `/vpn/countries/count` | `CountriesCountRequest` | VPN countries | no | no | unused |
| POST | `/keys` | `CreateAddressKeyEndpointV1` | Legacy key creation | no | no | unused |
| PUT | `keys/{addressID}/activate` | `KeyActivationEndpoint` / `V1` | Key activation | no | no | unused (no leading slash in path) |
| POST | `/core/v4/reports/bug` | `ReportsBugs` (`ReportsAPI`) | Bug report | no | no | unused (Drive uses its own endpoint, see other section) |
| — | `/auth/info`, `/auth/v4` | `AuthAPI.Router.info` / `.auth` | Legacy | no | no | unused |
| — | `/internal/tests/humanverification`, `/tests/humanverification` | `TestApiClient` | HV test | no | no | unused (only used to build headers) |

`yes*` = the request is reachable from LoginUI code compiled into iOS; whether the Drive login screen exposes the entry point was not determined from source.

---

## 0. Networking conventions shared by every call in this section

Source: `libraries/Networking/Sources/Route.swift`, `libraries/Services/Sources/ProtonMailAPIService+Request.swift`, `ProtonMailAPIService+Credentials.swift`, `ProtonMailResponseCodeHandler.swift`, `APIService+Error.swift`, `libraries/Networking/Sources/Session+Alamofire.swift`, `ProtonRetryPolicy.swift`, `Endpoint.swift`.

### 0.1 Base URL

- Wire URL = `doh.getCurrentlyUsedHostUrl() + request.path`.
- Production Drive (`ProductionDrive`): default host `https://drive-api.proton.me`, default path `""`. So `/users` → `https://drive-api.proton.me/users`. Other hosts in this environment: captcha host = `drive-api`, account host `https://account.proton.me`, HV host `https://verify.proton.me`, signup domain `proton.me`.
- Custom environment `.custom(domain)`: API `https://<domain>/api`, captcha `https://api.<domain>`, HV `https://verify.<domain>`, account `https://account.<domain>`. `.customHttp(domain)` is the same with `http`.
- Apps select `.driveProd` by default. Only builds with `HAS_QA_FEATURES` read a host setting (`proton.black` → `.black`, `payments.proton.black` → `.blackPayment`, `*.black` → `.custom`; macOS additionally accepts IP/localhost → `.custom`/`.customHttp`). See `ios-drive/ProtonDrive-iOS/Constants.swift`, `mac-drive/ProtonDrive-macOS/ProtonDriveSharedMac/Constants.swift`.
- Consequence: the unversioned legacy paths (`/users`, `/addresses`, `/keys/salts`, `/auth/modulus`, `/v4/users`, `/keys/setup`, `/keys/address`, `/keys/private`, `/settings/password`, `/users/code`, `/users/check`, `/users/available`, `/users/availableExternal`, `/users/external`) are sent exactly as written.

### 0.2 `Request` protocol defaults

`isAuth = true`, `authRetry = true`, `method = .get`, `header = [:]`, `parameters = nil`, `retryPolicy = .userInitiated`, `successStatusCodes = [200]`, `successResponseCodes = [1000, 1001]`. Sections below list only deviations.

- GET: `parameters` are URL-encoded into the query. Other methods: `parameters` are a JSON body.
- Challenge payload: when a request sets `challengeProperties`, `calculatedParameters` merges into the body `"Payload": {"<prefix>-ios-v4-challenge-<index>": {...fingerprint...}}`. Prefix = `ClientApp.drive.name` = `drive`, so key `drive-ios-v4-challenge-0`. iOS: provider `.forAPIService(clientApp: .drive, challenge: PMChallenge())`. macOS: provider `.empty` → no `Payload` key. Fingerprint field list: see `libraries/Challenge/Sources/PMChallenge+model.swift`; not fully enumerated here.

### 0.3 Headers on every request (`PMAPIService.createRequest`)

| Header | Value |
|---|---|
| `x-pm-appversion` | iOS app `ios-drive@X.Y.Z[-ident][+build]`; iOS file provider `ios-drive-fileprovider@...`; macOS `macos-drive@...`; macOS file provider `macos-drive-fileprovider@...` |
| `User-Agent` | iOS `ProtonDrive/<major> (<systemName> <systemVersion>; <device>)`; macOS `ProtonDrive/<major> (<osVersion>; <darwin>)` |
| `x-pm-locale` | `Locale.autoupdatingCurrent.identifier` |
| `Accept` | `application/vnd.protonmail.v1+json` |
| `Authorization` | `Bearer <accessToken>` — sent whenever a credential exists, including the unauthenticated-session token on `isAuth = false` requests |
| `x-pm-uid` | session UID — same rule as `Authorization` |
| `x-atlas-secret` | only if a proxy token is configured (QA) |
| per-request headers | see each call |
| HV retry | `x-pm-human-verification-token-type`, `x-pm-human-verification-token` |
| DV retry | `X-PM-DV: "<solved>, <durationMs>"` |

`serviceDelegate.additionalHeaders` is `nil` in Drive. DoH adds its own headers when alternative routing is active. Timeout 60 s (DoH off) or 30 s (DoH on). Alamofire ephemeral session; redirects not followed; status validated as 200..<300 but a non-2xx body is still parsed as JSON for `Code`/`Error`. The server `Date` response header is parsed and fed to the crypto library's clock.

### 0.4 Response decoding rules a server must satisfy

- Decodable path uses `JSONDecoder.decapitalisingFirstLetter`: the first letter is lowercased only when the key starts with exactly one uppercase letter (`UserID`→`userID`; `UID`, `SRPSession`, `FIDO2` untouched); a leading digit gets `_` prefix (`2FA`→`_2FA`). Wire names in this document are the server-side names. `Data` fields decode from a JSON array of byte integers (`.deferredToData`). Dates = seconds since 1970.
- Before decoding the success type, the body is tried as `ErrorResponse` (`Code: Int` + `Error: String`). If both are present the call fails even with HTTP 200. A success body must not contain an `Error` string.
- JSON-dictionary path: empty dict passes; otherwise missing `Code` → "Unable to parse successful response"; `Code` not in `successResponseCodes` (1000/1001) → error.

### 0.5 HTTP status / `Code` values special-cased for every request

| Trigger | Client behaviour |
|---|---|
| HTTP 401, no credential stored | `POST /auth/v4/sessions`, then retry once |
| HTTP 401, credential stored, `authRetry` | `POST /auth/v4/refresh` (serialized; skipped if the stored access token already changed), then retry once with `authRetry = false` |
| refresh answers HTTP 400 or 422 | unauth session: drop it and acquire a new one. Auth session: `onAuthenticatedSessionInvalidated` → Drive main app logs out; extension asks main app for a new child session (ignored while auto-locker is locked) |
| HTTP 403 | `Details.MissingScopes` parsed |
| HTTP 429 / 503 | honour `Retry-After` (seconds); exponential backoff; max 3 retries |
| HTTP 408 / 502 | one retry |
| `Code` 9001 `humanVerificationRequired` | reads `Details.HumanVerificationToken`, `Details.Title`, `Details.HumanVerificationMethods`; calls `humanDelegate`; retries with HV headers. iOS: `HumanCheckHelper` web view. Invalid-HV codes: 12087, 12214, 85131, 2001 |
| `Code` 9002 `deviceVerificationRequired` | reads `Details.ChallengeType` (1 WASM, 2 Argon2, 3 ECDLP), `Details.ChallengePayload`; retries with `X-PM-DV`. Drive `PMAPIClient.onDeviceVerify` returns nil (→ error); `HumanCheckHelper` default implementation solves |
| `Code` 9101 `lockedScopeRequired` | calls `missingScopesDelegate`. Drive never sets one → completion never fires, request hangs. A server for Drive should not send 9101 |
| `Code` 5003 `badAppVersion`, 5005 `badApiVersion` | `forceUpgradeDelegate.onForceUpgrade(message)`; Drive `PMAPIClient` shows force-upgrade state |
| `Code` 5098 / 5099 | external accounts unsupported (login) |
| `Code` 8100 `switchToSSO`, 8101 `switchToSRP` | login flow switches method |
| `Code` 8002 | wrong password (`PasswordVerifier`) |
| `Code` 2011 | in create-address: "already has address" → `GET /addresses` |
| `Code` 2500 / 12087 | signup code check: email already used / invalid code |
| `Code` 10200, 10300–10303 | auth-device (SSO) codes |
| `Code` 2501, 10401 | unprivatization (SSO) |
| `Code` 2000 / 2002, 3500 | generic invalid / TLS-internal |

Codes 10013, 5001, 5002, 5004 are not special-cased anywhere in ProtonCore (not found in source).

### 0.6 TLS

TrustKit is configured with hard-fail pinning for Proton domains and a catch-all policy using `ExternalDomainPublicKeyHashes`. QA builds may disable it (`PMAPIService.noTrustKit`, `ignoreMacUserDefinedTrustAnchors`). See Open questions.

---

## 1. SRP and key-derivation details

Source: `libraries/Authentication/Sources/SRPBuilder.swift`, `Authenticator.swift`, `libraries/Crypto/Sources/PasswordSaltSize.swift`, `libraries/Authentication-KeyGeneration/Sources/`.

- Login proof: `CryptoGo.SrpAuth(version, username, passwordBytes, b64Salt, signedModulus, serverEphemeral)` then `generateProofs(2048)` → `clientEphemeral`, `clientProof`, `expectedServerProof`. Inputs come from `POST /core/v4/auth/info` (`Version`, `Salt`, `Modulus`, `ServerEphemeral`, `SRPSession`).
- `Modulus` is a PGP clear-signed armored message. Signature verification and the per-`Version` (0–4) password-hash algorithm run inside the Go binary (go-srp, shipped as xcframework). The verification public key and hash details are **not determined from source** (not in Swift).
- Server proof: client compares `expectedServerProof == base64decode(ServerProof)`; mismatch → `wrongServerProof`. `ServerProof` is optional in the Swift type but required in practice.
- `2FA.Enabled` in the auth response must be ≤ 3.
- New verifier (signup, key setup, password change): `GET /auth/modulus` → `SrpNewAuthForVerifier(password, signedModulus, rawSalt).generateVerifier(2048)`. Client always sends `Auth.Version = 4`. Salt = 10 random bytes (`PasswordSaltSize.login`, 80 bits), base64 in `Auth.Salt`. `Auth.Verifier` base64.
- Key salt: 16 random bytes (`PasswordSaltSize.accountKey`, 128 bits), base64 in `KeySalt`.
- Mailbox password / key passphrase: `CryptoGo.SrpMailboxPassword(passwordUTF8, base64decode(KeySalt))` → 60-char bcrypt string; passphrase = last 31 characters. Unlocks the user key whose `ID` equals the `KeySalts[].ID`; validated against the primary user key.
- Address key passphrase: 32 random bytes as 64 hex chars; stored on the address key as `Token` (PGP-encrypted to user key) + `Signature` (detached signature by user key).
- `SignedKeyList.Data` = JSON `[{"Fingerprint","SHA256Fingerprints","Primary":1,"Flags"}]`; `SignedKeyList.Signature` = detached signature by the address key (with signature context).

---

## 2. Flow 1 — session bootstrap

### Call order: app start (both platforms)

1. `POST /auth/v4/sessions` — only if no credential stored (`acquireSessionIfNeeded`; `ios-drive/PDCore/PDCore/SpecificForFileProvider/InitialServices.swift:159`, `mac-drive` copy `:181`).
2. `GET /feature/v2/frontend`.
3. `POST /data/v1/metrics` every 15 s while events are queued.

### Call order: SRP login

1. `POST /core/v4/auth/info`
2. `POST /auth/v4`
3. (if `2FA.Enabled != 0`) `POST /auth/v4/2fa`
4. `GET /users`
5. `GET /feature/v2/frontend` (flags for the user)
6. (if `PasswordMode == 2` and user has keys) UI asks for second password — no request
7. `GET /addresses`
8. (migration only) `GET /auth/modulus` + `POST /keys/setup` + `GET /users`; or `GET /keys/salts` + `GET /auth/modulus` + `POST /keys/address` + `GET /users`
9. `GET /keys/salts`
10. Drive forks the file-provider child session: `POST /auth/v4/sessions/forks` → `GET /auth/v4/sessions/forks/{selector}` → `POST /auth/v4/refresh` (with child UID + refresh token)

Entry points: iOS `LoginAndSignup(appName: "ProtonDrive", clientApp: .drive, minimumAccountType: .external, ...)` presented by `DriveLoginAndSignupAuthenticator` (`ios-drive/.../DC+Authenticate.swift:48`). macOS `PDLogin-macOS` (`Container.swift`, `LoginCoordinator.swift:56`, `LoginViewModel.swift:84`, `TwoFAWithOneTimeCodeViewModel.swift:75`, `TwoFAWithSecurityKeyViewModel.swift:97`, `MailboxPasswordViewModel.swift:52`).

### `POST /auth/v4/sessions`

- **Source**: `libraries/Services/Sources/SessionsRequest.swift:35`
- **Feature**: unauthenticated session. Callers: `InitialServices` (both), `PMAPIClient.onUnauthenticatedSessionInvalidated` (`ios-drive/PDCore/PDCore/Networking/PMAPIClient.swift:178`), `mac-drive/PDLogin-macOS/.../UnauthSessionProvider.swift:43`, any 401 with no credential.
- **Auth**: none (`isAuth = false`).
- **Headers**: defaults only.
- **Query**: none.
- **Request body**: iOS: `Payload` challenge object only. macOS: no body.
- **Response**: `SessionsRequestResponse`, all required: `AccessToken`, `RefreshToken`, `TokenType`, `Scopes: [String]`, `UID`.
- **Error codes handled**: generic only.
- **Notes**: the returned token/UID are then attached to all later `isAuth = false` calls.

### `POST /core/v4/auth/info`

- **Source**: `libraries/Authentication/Sources/Endpoints/InfoEndpoint.swift:42`
- **Feature**: SRP parameters or SSO challenge.
- **Auth**: `isAuth = false` (unauth session token attached).
- **Headers**: `X-Accept-ExtAcc: true`.
- **Query**: none.
- **Request body**: `Username` (optional), `Intent` (optional; `AuthIntent` raw values `Proton`, `Auto`, `SSO`). iOS LoginUI sends an intent; signup uses `Proton`; macOS sends no `Intent`; password change sends no `Username` + `Intent: "Proton"`; `PasswordVerifier` sends `Username` only.
- **Response**: `AuthInfoResponse` required: `Modulus`, `ServerEphemeral`, `Version: Int`, `Salt`, `SRPSession`. Optional `2FA` { `Enabled`, `FIDO2` { `AuthenticationOptions`, `RegisteredKeys` } }. SSO variant: `SSOChallengeToken`. With `Auto`, the client tries `SSOChallengeToken` first, then SRP fields.
- **Error codes handled**: 8100, 8101; parse failure → error 2002.
- **Notes**: path is `/core/v4/auth/info`, not `/auth/v4/info`.

### `POST /auth/v4`

- **Source**: `libraries/Authentication/Sources/Endpoints/AuthEndpoint.swift:58`
- **Feature**: SRP login.
- **Auth**: `isAuth = false` (unauth session token attached).
- **Headers**: `X-Accept-ExtAcc: true`.
- **Query**: none.
- **Request body**: `Username`, `ClientEphemeral` (base64), `ClientProof` (base64), `SRPSession`; iOS adds `Payload` challenge.
- **Response**: `AuthRouteResponse` required: `AccessToken`, `TokenType`, `RefreshToken`, `Scopes: [String]`, `UID`, `UserID`, `EventID`, `PasswordMode` (1 = one password, 2 = two), `2FA` { `Enabled` (required; bitmask 1 TOTP, 2 FIDO2), `FIDO2`? { `AuthenticationOptions` { `PublicKey` { `Timeout`, `Challenge: [UInt8]`, `UserVerification`, `RpId`, `AllowCredentials: [{Id: [UInt8], Type}]` } }, `RegisteredKeys` } }. `ServerProof` (base64) required in practice.
- **Error codes handled**: 5098/5099, 8100/8101, 9001, 9002.
- **Notes**: if the stored credential already belongs to a different authenticated username the client invalidates sessions and fails.

### `POST /auth/v4` (SSO)

- **Source**: `libraries/Authentication/Sources/Endpoints/SSOEndpoint.swift:39`
- **Feature**: SSO login (iOS LoginUI; flag `ExternalSSO`).
- **Auth**: `isAuth = false`.
- **Headers**: defaults.
- **Query**: none.
- **Request body**: `SSOResponseToken`.
- **Response**: same `AuthRouteResponse`.
- **Error codes handled**: 10200, 10300–10303, 2501, 10401 in the following device flow.
- **Notes**: before this, a web view opens `<host>/auth/sso/{ssoChallengeToken}?FinalRedirectBaseUrl=<accountHost>` with `x-pm-uid` and `Authorization` (`LoginService+Login.swift:54-148`). After: `GET /users`, `GET /addresses`, `GET /keys/salts`, then the auth-device / organization calls in section 3.4.

### `POST /auth/v4/2fa`

- **Source**: `libraries/Authentication/Sources/Endpoints/TwoFAEndpoint.swift:45`
- **Feature**: second factor.
- **Auth**: Bearer of the just-issued session; `authRetry = false`.
- **Headers**: defaults.
- **Query**: none.
- **Request body**: either `TwoFactorCode` (string), or `FIDO2` { `AuthenticationOptions` (echo of server options, re-encoded with lowercase keys: `publicKey` { `timeout`, `challenge` [bytes], `userVerification`, `rpId`, `allowCredentials` [{`id` [bytes], `type`}] }), `ClientData` (base64), `AuthenticatorData` (base64), `Signature` (base64), `CredentialID` ([UInt8]) }.
- **Response**: required `Scopes: [String]` (replaces credential scopes).
- **Error codes handled**: generic.
- **Notes**: both platforms support TOTP and FIDO2.

### `POST /auth/v4/refresh`

- **Source**: `libraries/Services/Sources/Endpoints/RefreshEndpoint.swift:49`
- **Feature**: token refresh.
- **Auth**: old credential (Bearer + `x-pm-uid`).
- **Headers**: defaults.
- **Query**: none.
- **Request body**: `ResponseType: "token"`, `GrantType: "refresh_token"`, `RefreshToken`, `RedirectURI: "http://protonmail.ch"`.
- **Response**: `RefreshResponse` required: `AccessToken`, `TokenType`, `Scopes: [String]`, `RefreshToken`. `UID` is kept from the old credential.
- **Error codes handled**: HTTP 400 / 422 → session invalidated (see 0.5).
- **Notes**: also called explicitly right after fetching a child session.

### `DELETE /auth/v4`

- **Source**: `libraries/Authentication/Sources/Endpoints/EndSessionEndpoint.swift:33`
- **Feature**: logout. Callers `ios-drive/PDCore/PDCore/Tower.swift:512` (mac `:550`), `ios-drive/ProtonDrive-iOS/ProtonDrive/DependencyContainer/DriveSignOutManager.swift:122`, `mac-drive/PDLogin-macOS/.../LoginCoordinator.swift:614`.
- **Auth**: Bearer.
- **Headers / Query / Request body**: none.
- **Response**: `Code`.
- **Error codes handled**: none (failure ignored).

### `POST /auth/v4/sessions/forks`

- **Source**: `libraries/Authentication/Sources/Endpoints/ForkSessionEndpoint.swift:56`; account-deletion variant `libraries/AccountDeletion/Sources/PMAccountDeletion/PMAccountDeletion.swift:97`
- **Feature**: fork a child session.
- **Auth**: Bearer (parent).
- **Headers / Query**: none.
- **Request body**: `ChildClientID`, `Independent` (0/1), optional `Payload` (base64).
- **Response**: required `Selector`.
- **Error codes handled**: generic.
- **Notes**: Drive values —
  - file provider: `ChildClientID` `iOSDrive` / `macOSDrive`, `Independent: 0`, no payload (`ios-drive/PDCore/PDCore/SpecificForFileProvider/SessionRelatedCommunication.swift:187`; `AuthenticateViewModel.swift:53`; `mac-drive/.../AppCoordinator.swift:623`).
  - web sessions (iOS): `web-docs`, `WebAccountLite`, `WebDrive`, `Independent: 0`, `Payload` = encrypted JSON `{"type":"default","keyPassword":<passphrase>}` (`ChildSessionSelectorRepository.swift:56`, `AuthenticatedWebSessionInteractorProtocol.swift:31-33`).
  - account deletion (iOS): `WebAccountLite`, `Independent: 1`.

### `GET /auth/v4/sessions/forks/{selector}`

- **Source**: `libraries/Authentication/Sources/Endpoints/ChildSessionEndpoint.swift:44`
- **Feature**: obtain child session.
- **Auth**: Bearer of the PARENT session.
- **Headers / Query / Request body**: none.
- **Response**: required `UID`, `RefreshToken`, `AccessToken`, `UserID`, `Scopes`.
- **Error codes handled**: generic.
- **Notes**: followed immediately by `POST /auth/v4/refresh` using the child `UID` + `RefreshToken`.

### `POST /auth/v4/sessions/forks` (QR push), `GET /auth/v4/sessions/forks`, `GET /auth/v4/sessions/forks/{selector}` (QR pull)

- **Source**: `libraries/Services/Sources/Endpoints/ForkSessionEndpoint.swift:125,127` (`ForkSessionRequest`)
- **Feature**: QR device-to-device sign-in. Push: iOS Settings "Sign in to another device" (`SettingsAssembler.swift:265-269`, `SignInToAnotherDevice+DrillDown.swift`). Initiate/pull: LoginUI `SignInWithQRCodeViewModel` (polls every 5 s).
- **Auth**: push = Bearer; initiate/pull = unauth session.
- **Headers / Query**: none. `retryPolicy = .background`.
- **Request body**: push: `ChildClientID`, `Independent` (1), `UserCode`, optional `Payload`. Initiate/pull: none.
- **Response**: initiate: `Selector`, `UserCode`. Push: `Code`, `Selector`. Pull: `Code`, `Payload`?, `UID`, `RefreshToken`, `AccessToken`, `ExpiresIn`, `TokenType`, `Scope`, `Scopes`, `UserID`.
- **Error codes handled**: generic.

### `POST /auth/v4/credentialless`

- **Source**: `libraries/Services/Sources/Endpoints/CredentiallessEndpoint.swift:37`
- **Notes**: unused by Drive (VPN guest flow only).

---

## 3. Flow 2 — account data after login

### `GET /users`

- **Source**: `libraries/Authentication/Sources/Endpoints/UserEndpoint.swift:34`
- **Feature**: user object. Also `PDSDKCore MetadataUpdaterAwareHttpCallExecutor.swift:195-196`, account recovery state, Payments.
- **Auth**: Bearer.
- **Headers / Query / Request body**: none.
- **Response**: `User` required: `ID`, `UsedSpace`, `Currency`, `Credit`, `MaxSpace`, `MaxUpload`, `Role`, `Private`, `Subscribed` (bitmask 1 mail, 2 drive, 4 vpn), `Services`, `Delinquent`, `Keys: [Key]`. Optional: `Name`, `UsedBaseSpace`, `UsedDriveSpace`, `MaxBaseSpace`, `MaxDriveSpace`, `CreateTime`, `OrgPrivateKey`, `Email`, `DisplayName`, `AccountRecovery` { `State` 0–4 (none, grace, cancelled, insecure, expired), `Reason`? 0–2, `StartTime`, `EndTime`, `UID` }, `LockedFlags` (bitmask 1, 2, 4, 8), `Flags` { `has-a-byoe-address`, `has-temporary-password`, `sso` }. `Key`: required `ID`; optional `PrivateKey`, `Flags`, `Token`, `Signature`, `Activation`, `Primary`, `Active`, `Version`.
- **Error codes handled**: generic.

### `GET /addresses`

- **Source**: `libraries/Authentication/Sources/Endpoints/AddressesEndpoint.swift:37`
- **Auth**: Bearer.
- **Response**: `Addresses: [Address]`; required `ID`, `Email`, `Send` (0/1), `Receive` (0/1), `Status` (0/1), `Type` (1 protonDomain, 2 protonAlias, 3 customDomain, 4 premiumDomain, 5 externalAddress), `Order`. Optional `DomainID`, `DisplayName`, `Signature`, `HasKeys`, `Keys: [Key]`.
- **Error codes handled**: generic.

### `GET /keys/salts`

- **Source**: `libraries/Authentication/Sources/Endpoints/KeySaltsEndpoint.swift:35`
- **Auth**: Bearer.
- **Response**: `KeySalts: [{ID (required), KeySalt?}]` (`KeySalt` base64).
- **Notes**: see section 1 for derivation.

### `GET /auth/modulus`

- **Source**: `libraries/Authentication/Sources/Endpoints/ModulusEndpoint.swift:33`; `libraries/APIClient/Sources/AuthAPI.swift:73`
- **Auth**: `isAuth = false`.
- **Response**: required `Modulus` (PGP clear-signed), `ModulusID`.
- **Notes**: path is `/auth/modulus`, not `/auth/v4/modulus`. Precedes every call that sends `Auth`.

### `POST /keys/setup`

- **Source**: `libraries/Authentication-KeyGeneration/Sources/Endpoints/SetupKeysEndpoint.swift:45`
- **Feature**: first-time key setup for an account with no keys.
- **Auth**: Bearer.
- **Request body**: `PrimaryKey` (armored), `KeySalt` (base64), `AddressKeys: [{AddressID, PrivateKey, Token, Signature, SignedKeyList{Data, Signature}}]`, `Auth` { `Version`: 4, `ModulusID`, `Salt`, `Verifier` }; optional `OrgPrimaryUserKey`, `OrgActivationToken`, `EncryptedSecret`.
- **Response**: `Code`.
- **Notes**: order `GET /auth/modulus` → this → `GET /users`.

### `POST /keys/address`

- **Source**: `libraries/Authentication-KeyGeneration/Sources/Endpoints/CreateAddressKeyEndpoint.swift:44`
- **Auth**: Bearer.
- **Request body**: `AddressID`, `PrivateKey`, `Token`, `Signature`, `Primary` (0/1), `SignedKeyList` { `Data`, `Signature` }.
- **Response**: `Key`.
- **Notes**: order `GET /keys/salts` → `GET /auth/modulus` → this → `GET /users`.

### `GET /core/v4/settings`

- **Source**: `libraries/Services/Sources/Endpoints/SettingsEndpoint.swift:130`
- **Feature**: iOS Settings → Security keys (`LoginUIModule.makeSecurityKeysViewController`, `ios-drive/.../Settings/SecurityKeys+DrillDown.swift:36`; `SecurityKeysViewModel.swift:69`).
- **Auth**: Bearer.
- **Response**: `Code`, `UserSettings` { `Password` { `Mode` 1|2 } (required), `2FA` { `Enabled` (bitmask 1 totp, 2 webAuthn), `RegisteredKeys: [{AttestationFormat, CredentialID: [UInt8], Name}]` } (required), optional `Email` { `Value`, `Notify` }, `WeekStart`, `Telemetry`, `CrashReports`, `Referral` { `Link`, `Eligible` }, `Flags` { `EdmOptOut` } }.

### `PUT /settings/username`, `POST /addresses/setup`

- **Source**: `SetUsernameEndpoint.swift:30`, `CreateAddressEndpoint.swift:37`
- **Request body**: `Username`; `Domain`, `DisplayName`, `Signature`.
- **Notes**: only reached when `minimumAccountType == .internal`. Drive uses `.external` on both platforms (iOS `DC+Authenticate.swift:48`, mac `LoginManagerBuilder.swift:61`) → unused.

### `GET /core/v4/keys/all`

- **Source**: `libraries/Authentication/Sources/Endpoints/KeysEndpoint.swift:39`
- **Query**: `Email`, `InternalOnly` (0/1).
- **Notes**: `Authenticator.getKeys`; no Drive caller found through ProtonCore.

### 3.4 SSO-only calls (iOS LoginUI, flag `ExternalSSO`)

Source directory `libraries/Login/Sources/Services/Requests/`. All Bearer. Reached only for SSO accounts.

| Call | Source | Body | Response |
|---|---|---|---|
| `GET /core/v4/members/me/unprivatize` | `UnprivatizationInfoRequest.swift:27` | — | unprivatization info |
| `GET /auth/v4/devices` | `Auth Devices/AuthDevicesRequest.swift:31` | — | device list |
| `POST /auth/v4/devices` | `Auth Devices/CreateAuthDeviceRequest.swift:31` | `Name`, `ActivationToken`? | `AuthDevice` { `ID`, ... } |
| `POST /auth/v4/devices/{deviceID}` | `Auth Devices/ActivateAuthDeviceRequest.swift:27` | `EncryptedSecret` | `Code` |
| `POST /auth/v4/devices/{deviceID}/associate` | `Auth Devices/AssociateAuthDeviceRequest.swift:36` | `DeviceToken` | `AuthDevice` { `ID`, `EncryptedSecret` } |
| `DELETE /auth/v4/devices/{deviceID}` | `Auth Devices/DeleteAuthDeviceRequest.swift:27` | — | `Code` |
| `PUT /auth/v4/devices/{deviceID}/admin` | `Auth Devices/PingAdminHelpRequest.swift:27` | — | `Code` |
| `PUT /auth/v4/devices/{deviceID}/reject` | `Auth Devices/RejectAuthDeviceRequest.swift:27` | — | `Code` |
| `GET /core/v4/members/devices/pending` | `Auth Devices/PendingMemberAuthDevices.swift:27` | — | pending devices |
| `GET /core/v4/organizations` | `Organization/GetOrganizationRequest.swift:31` | — | `Organization` |
| `GET /core/v4/organizations/settings` | `Organization/GetOrganizationSettingsRequest.swift:33` | — | `ShowName`, `ShowScribeWritingAssistant`, `VideoConferencingEnabled`, `LogoID`? |
| `GET /core/v4/organizations/keys/signature` | `Organization/GetOrganizationSignatureRequest.swift:32` | — | `PublicKey`, `FingerprintSignature`, `FingerprintSignatureAddress` |
| `GET /core/v4/organizations/logo/{logoId}` | `Organization/GetOrganizationLogoRequest.swift:27` | — | image data |

Error codes: 10200, 10300–10303 (auth device), 2501, 10401 (unprivatization). Full response field lists for these were not enumerated.

---

## 4. Flow 3 — signup, human verification, challenge (iOS only)

macOS has no signup UI. iOS enables signup by default (`BuildFeatures(hasPayments: true, hasSignUp: true, ...)`).

### Call order: internal account signup

1. `GET /core/v4/domains/available?Type=signup`
2. `GET /auth/v4/password-policies` (unless flag `PasswordPolicyDisabled`)
3. `GET /users/available?ParseDomain=1&Name=<user@domain>` (or `?Name=`)
4. `GET /auth/modulus`
5. `POST /v4/users` — typically answered first with `Code` 9001 → HV web view → retried with HV headers
6. Login sequence from section 2 with `Intent: "Proton"` (includes `POST /keys/setup`)

### Call order: external account signup

1. `GET /users/availableExternal?Name=<email>`
2. `POST /users/code` (send email code) → `PUT /users/check`
3. `GET /auth/modulus`
4. `POST /users/external` (HV headers `email:<token>`)
5. Login sequence.

### `GET /core/v4/domains/available`

- **Source**: `libraries/Login/Sources/Services/Requests/AvailableDomainsRequest.swift:41`
- **Auth**: `isAuth = false`.
- **Query**: `Type` = `login` | `signup`.
- **Response**: `Domains: [String]`.

### `GET /auth/v4/password-policies`

- **Source**: `libraries/Login/Sources/Services/Requests/PasswordPolicyRequest.swift:30`
- **Response**: `PasswordPolicies` (list; each has a regex string wrapped in `/.../`; defaults in `Models/PasswordPolicy.swift`). Full field list not enumerated.

### `GET /users/available?Name={username}`, `GET /users/available?ParseDomain=1&Name={user@domain}`, `GET /users/availableExternal?Name={email}`

- **Source**: `UserAvailableWithoutSpecifyingDomainEndpoint.swift:49,74`, `UserAvailableExternalEndpoint.swift:38`
- **Auth**: `isAuth = false`.
- **Query**: embedded in the path string (percent-encoded), not in `parameters`.
- **Response**: `Code` only; any error `Code` = unavailable (message shown).

### `POST /v4/users`

- **Source**: `libraries/Authentication/Sources/Endpoints/CreateUserEndpoint.swift:82`
- **Auth**: `isAuth = false`.
- **Request body**: `Username`, `Auth` { `Version`: 4, `ModulusID`, `Salt`, `Verifier` }, optional `Email`, `Phone`, `Domain`; plus `Payload` challenge.
- **Response**: `Code`.
- **Error codes handled**: 9001, 9002, 12087.
- **Notes**: path is `/v4/users` (no `/core`).

### `POST /users/external`

- **Source**: `libraries/Authentication/Sources/Endpoints/CreateExternalUserEndpoint.swift:90`
- **Auth**: `isAuth = false`.
- **Headers**: `x-pm-human-verification-token-type`, `x-pm-human-verification-token` (`<email>:<token>` for type `email`).
- **Request body**: `Email`, `Auth` {…}, `Payload` challenge.
- **Response**: `Code`.

### `POST /users/code`, `PUT /users/check`, `POST /core/v4/validate/email`, `POST /core/v4/validate/phone`

- **Source**: `libraries/APIClient/Sources/UserAPI.swift:86,88,94,96`; caller `libraries/Login/Sources/Services/SignupService.swift`
- **Auth**: `isAuth = false`.
- **Request body**: code: `Type` (`email` | `sms`), `Destination` { `Address` | `Phone` }. check: `Token` (`<email>:<token>`), `TokenType`, `Type`: 2. validate: `Email` / `Phone`.
- **Response**: `Code`.
- **Error codes handled**: check: 2500 (email already used), 12087 (invalid code).

### Human verification (not an API call)

- Web view URL: `<humanVerificationV3Host>/?token=<HumanVerificationToken>&methods=<csv>&theme=<0|1|2>&locale=<id>&defaultCountry=<region>&embed=true`. Production host `https://verify.proton.me`.
- Page → app JS messages (handler name `iOS`): `HUMAN_VERIFICATION_SUCCESS` (payload `{token, type}`), `NOTIFICATION`, `RESIZE`, `CLOSE`, `LOADED`, `ERROR`.
- On success the failed request is retried with `x-pm-human-verification-token-type: <type>` and `x-pm-human-verification-token: <token>`.
- iOS installs `HumanCheckHelper` (`DriveDependencyContainer.swift:77-90`, `ProtectViewControllerFactory.swift:67-74`). macOS login uses `HumanCheckHelper(apiService:, clientApp: .drive)`. The fallback `PMAPIClient` delegate retries with empty headers.

---

## 5. Flow 4 — payments

Drive overrides flag `DynamicPlan` to true, so only v5/v6 routes are used. macOS has no payments UI; it only reads the current subscription.

### Call order: Payments v1 plan screen (iOS `SubscriptionViewController`, signup payments)

1. `GET /payments/v5/status/apple` (or v6 with flag `PaymentsV6StatusRequest`)
2. `GET /payments/v5/plans?Vendor=apple`
3. `GET /payments/v5/subscription`
4. `GET /payments/v5/methods`
5. `GET /payments/v5/resources/icons/{iconName}` per icon

### Call order: Payments v1 purchase

1. StoreKit purchase
2. `POST /payments/v5/subscription/check`
3. `POST /payments/v5/tokens`
4. `GET /payments/v5/tokens/{token}` (poll until status 1)
5. `POST /payments/v5/subscription`
6. `GET /users`, `GET /payments/v5/subscription` refresh

### Call order: PaymentsV2 purchase (iOS, Drive flag for PaymentsV2; `TransactionHandler`)

1. `GET /auth/v4/sessions/uuid`
2. `POST /payments/v5/tokens`
3. (omnichannel) `GET /payments/v5/tokens/{token}` poll
4. `POST /payments/v5/subscription`

Callers: `PaymentsBootstrapper.swift:47-50`, `SubscriptionV2ViewController`, `PlansComposerUpsellPlansResource.swift:37`, `ProtonUpsellPurchaseResource.swift:42`.

### `GET /payments/v5/status/apple`, `GET /payments/v6/status/apple`

- **Source**: `libraries/Payments/Sources/DataServices/APIService/Requests/PaymentStatusRequest.swift:48,60`; `libraries/PaymentsV2/Sources/RemoteManager/PaymentsRequest.swift:53`
- **Auth**: `isAuth = false`.
- **Response**: v5: `VendorStates.InApp` == 1 (or top-level `InApp`). v6: `PaymentMethods.InApp.State` == 1, `.Reason`.

### `GET /payments/v5/plans`

- **Source**: `AvailablePlansRequest.swift:34`; `PaymentsRequest.swift:49`
- **Auth**: Bearer if available.
- **Query**: `Vendor=apple` (v1).
- **Response**: `Plans: [{ID?, Type?, Name?, Title, Description?, Instances: [{Cycle, Description, PeriodEnd, Price: [{ID, Current, Currency}], Vendors?: {Apple: {ProductID}}}], Entitlements: [{Type: "description", IconName, Text, Hint?}], Decorations: [{Type: "border" | "starred" | "badge", ...}]}]`, `DefaultCycle?`, `DisplayLists?` { `ExcludeList`, `AllowList` }. PaymentsV2 additionally decodes `State`, `Features`, `Services`, `Vendors.Apple.CustomerID`, `Vendors.Safari`.

### `GET /payments/v5/subscription`

- **Source**: `CurrentPlanRequest.swift:34`; `PaymentsRequest.swift:51`
- **Feature**: iOS plan screens; macOS `SubscriptionService.swift:56-79` (`planDataSource.fetchCurrentPlan()`, called from `AppCoordinator.swift:496`).
- **Response**: `Subscriptions: [{Title, Name?, Description, CycleDescription?, Cycle?, Currency?, Amount?, PeriodEnd?, Renew?, External? (0 web, 1 apple, 2 google), Entitlements: [{Type: "progress" | "description", ...}]}]`; PaymentsV2 also `UpcomingSubscriptions?`.

### `GET /payments/v5/methods`

- **Source**: `MethodsRequest.swift:55`
- **Response**: `PaymentMethods: [{Type, ...}]`.

### `GET /payments/v5/resources/icons/{iconName}`

- **Source**: `PlanIconsRequest.swift:36`; `PaymentsRequest.swift:52`
- **Notes**: URL is built and loaded as an image.

### `POST /payments/v5/tokens`

- **Source**: `PaymentTokenRequest.swift:101`; `PaymentsRequest.swift:50`
- **Request body**: v1: `Amount`, `Currency`, `Payment` { `Type`: `apple-recurring`, `Details` { `Receipt`, `TransactionID`, `BundleID`, `ProductID` } }. V2: `Amount`: 0, `Currency`: `CHF`, `Payment` { `Details` { `BundleID`, `ProductID`, `Receipt`, `TransactionID` }, `Type` }, `PaymentMethodID`; omnichannel: `Amount`, `Currency`, `Payment` { `Details` { `Jws` }, `Type`: `apple-iap` }.
- **Response**: `Token`, `Status` (0 pending, 1 chargeable, 2 failed, 3 consumed, 4 notSupported).

### `GET /payments/v5/tokens/{token}`

- **Source**: `PaymentTokenStatusRequest.swift:52`
- **Response**: `Status`.

### `POST /payments/v5/subscription`

- **Source**: `SubscriptionRequest.swift:103`
- **Request body**: `Amount`, `Currency`, `Plans` { `<planName>`: 1 }, `Cycle`, `External`: 1, `PaymentToken`.
- **Response**: `Code` 1000 + `Subscription` { `PeriodStart`, `PeriodEnd`, `Plans`, `CouponCode?`, `Cycle?`, `Amount?`, `Currency?` } (V2 reads `Code` only).

### `POST /payments/v5/subscription/check`

- **Source**: `ValidateSubscriptionRequest.swift:72`
- **Request body**: `Currency`: `USD`, `Plans`, `Cycle`.
- **Response**: `Amount`, `AmountDue`.

### `PUT /payments/v5/subscription/renew`

- **Source**: `RenewSubscriptionRequest.swift:28`
- **Request body**: `RenewalState`: 1.

### `GET /auth/v4/sessions/uuid`

- **Source**: `libraries/PaymentsV2/Sources/RemoteManager/PaymentsRequest.swift:54`
- **Response**: `Code`, `UUID`.

### `GET /core/v4/organizations` (Payments)

- **Source**: `OrganizationsRequest.swift:34`
- **Response**: `Organization` { `MaxDomains`, `MaxAddresses`, `MaxSpace`, `MaxMembers`, `MaxVPN`, `MaxCalendars?` }.

---

## 6. Flow 5 — flags, metrics, push, account management

### `GET /feature/v2/frontend`

- **Source**: `libraries/FeatureFlags/Sources/DataSources/DefaultRemoteFeatureFlagsDataSource.swift:30`
- **Feature**: Unleash-style flags. Triggered at `InitialServices.makeServices`, after login, and on session obtained (`PMAPIClient.refreshFeatureFlags`). Both platforms.
- **Auth**: `isAuth = true` (uses whatever credential exists, including the unauth session).
- **Response**: required `Code`, `Toggles: [{Name, Enabled: Bool, Variant?: {Name, Enabled, Payload?: {Type, Value: String}}}]`.
- **Notes**: ProtonCore flag names read: `SignedInAccountRecovery`, `IOSChangePassword`, `CredentiallessAccount`, `DynamicPlan`, `EasyDeviceMigrationDisabled`, `ExternalSSO`, `PushNotifications`, `ReportInvalidUnauthRequests`, `SplitStorage`, `IOSTelemetrySignUpMetrics`, `PasswordPolicyDisabled`, `PaymentsV6StatusRequest`, `OmnichannelClient`. Drive's own flag names are covered in another section. Legacy `/core/v4/features` does not exist in ProtonCore.

### `POST /data/v1/metrics`

- **Source**: `libraries/Observability/Sources/Network/ObservabilityEndpoint.swift:27`
- **Auth**: `isAuth = false`.
- **Headers**: `x-msg-priority: 6`. `retryPolicy = .background`.
- **Request body**: `{"Metrics": [{"Name", "Version" (1|2), "Timestamp" (unix s), "Data": {"Value": Int, "Labels": {...}}}]}`.
- **Response**: `Code`.
- **Notes**: flushed every 15 s when events exist. Drive wraps it in `ObservabilityConstrainedRequestPerformer` (skipped when the user opted out of telemetry).

### `POST /data/v1/stats`

- **Source**: `libraries/Telemetry/Sources/TelemetryRequest.swift:34`
- **Request body**: `MeasurementGroup`, `Event` (`source.screen.action`), `Values` {String: Float}, `Dimensions` {String: String}.
- **Notes**: only with flag `IOSTelemetrySignUpMetrics` and telemetry enabled; iOS main app only.

### `POST /core/v4/devices`

- **Source**: `libraries/PushNotifications/Sources/DeviceRegistrationEndpoint.swift:24`
- **Feature**: APNs registration; iOS main app, flag `PushNotifications` (`OnboardingObserver.swift:61`, `AppDelegate.swift:154`).
- **Auth**: Bearer.
- **Request body**: `DeviceToken`, `Environment` (6 production, 16 development), `PublicKey` (armored, generated per device).
- **Response**: `Code`.

### `GET /core/v4/users/delete`

- **Source**: `libraries/AccountDeletion/Sources/Shared/AccountDeletion.swift:113`
- **Feature**: iOS Settings → Delete account (`DeleteAccountViewModel.swift`).
- **Response**: `Code`.
- **Notes**: order: this → `POST /auth/v4/sessions/forks` (`WebAccountLite`, `Independent: 1`) → web view `<accountHost>/lite?action=delete-account&language=<lang>#selector=<selector>`; JS messages `LOADED`, `SUCCESS`, `ERROR`, `CLOSE`, `NOTIFICATION`; success → logout.

### `PUT /settings/password`

- **Source**: `libraries/Login/Sources/Services/Requests/Password Change/PasswordChangeRequest.swift:75`
- **Feature**: iOS Settings → change login password (`PasswordChangeModule.makePasswordChangeViewController`, flag `IOSChangePassword`).
- **Request body**: `ClientEphemeral`, `ClientProof`, `SRPSession`, `Auth` { `Version`: 4, `ModulusID`, `Salt`, `Verifier` }, optional `TwoFactorCode`.
- **Response**: `Code` must be exactly 1000.
- **Notes**: order `POST /core/v4/auth/info` (`Intent: "Proton"`, no `Username`) → `GET /auth/modulus` → this. Used for the login password in two-password mode.

### `PUT /keys/private`

- **Source**: `libraries/Login/Sources/Services/Requests/Password Change/UpdatePrivateKeyRequest.swift:144`
- **Feature**: change single password or mailbox password; re-encrypts keys with the new passphrase.
- **Request body**: `KeySalt` (new, base64), optional `SRPSession`, `ClientProof`, `ClientEphemeral`, `Keys: [{ID, PrivateKey}]`, `UserKeys: [{ID, PrivateKey}]`, `TwoFactorCode` or `FIDO2`, `Auth` {…}, `EncryptedSecret`.
- **Response**: `Code` must be exactly 1000.
- **Notes**: same preceding calls as above. Afterwards Drive re-forks the file-provider child session.

### `POST /account/v1/recovery/session/abort`

- **Source**: `libraries/AccountRecovery/Sources/AccountRecovery/AbortRecovery.swift:30`
- **Feature**: iOS Settings → Account recovery → cancel (`SettingsAssembler.swift:242-247`; flag `SignedInAccountRecovery`). State comes from `GET /users` `AccountRecovery`.
- **Request body**: via `PasswordVerifier`: `ClientEphemeral`, `ClientProof`, `SRPSession` (after `POST /core/v4/auth/info` with `Username`).
- **Error codes handled**: 8002 wrong password.

### `PUT /users/unlock`, `PUT /users/lock`, `PUT /users/password`

- **Source**: `libraries/PasswordRequest/Sources/UnlockEndpoint.swift:26`, `LockEndpoint.swift:26`, `UnlockPasswordEndpoint.swift:56`
- **Request body**: `ClientEphemeral`, `ClientProof`, `SRPSession` (+ `Username`, `TwoFactorCode` / `FIDO2` for `/users/password`).
- **Notes**: reachable only through `MissingScopesCoordinator`, which Drive does not wire → unused.

### Not present in ProtonCore

`/auth/v4/scopes` — no request type found in source.

---

## Open questions

1. SRP: the modulus signature public key and the exact password-hash algorithm per auth `Version` live in the Go binary; not determined from source. A compatible server must produce a `Modulus` the embedded key accepts.
2. TrustKit pinning: a server on a non-Proton domain will hit the catch-all pin policy in non-QA builds. Whether release builds can be pointed at another host at all (host setting is QA-only) needs confirming.
3. Whether the iOS Drive login screen exposes "Sign in with QR code" (`ForkSessionRequest.initiateFork` / `.pullFork`) was not determined.
4. Exact fingerprint fields in the challenge `Payload` (`PMChallenge+model.swift`) were not fully enumerated. The server can presumably ignore them.
5. Full response field lists for SSO auth-device, organization, unprivatization and password-policy calls were not enumerated.
6. `GET /payments/v5/subscription` sets `isAuth = false` in the v1 type yet returns user data; it works because the Bearer token is attached regardless.
7. Code 9101 has no handler in Drive and would hang the request.

## Counts

- Distinct METHOD + path reachable from at least one Drive app: 59.
  - Both platforms: 17 — `POST /auth/v4/sessions`, `POST /core/v4/auth/info`, `POST /auth/v4`, `POST /auth/v4/2fa`, `POST /auth/v4/refresh`, `DELETE /auth/v4`, `POST /auth/v4/sessions/forks`, `GET /auth/v4/sessions/forks/{selector}`, `GET /users`, `GET /addresses`, `GET /keys/salts`, `GET /auth/modulus`, `POST /keys/setup`, `POST /keys/address`, `GET /feature/v2/frontend`, `POST /data/v1/metrics`, `GET /payments/v5/subscription`.
  - iOS only: 42. Of these, 12 are reached only in the SSO flow, and `GET /auth/v4/sessions/forks` has an undetermined UI entry point.
  - macOS only: 0.
- Defined in linked ProtonCore modules but unused by Drive: about 26 (7 account routes, about 10 legacy `/payments/v4/*` routes plus `/payments/v5/plans/default`, `/vpn/countries/count`, `POST /keys`, `keys/{addressID}/activate`, `/core/v4/reports/bug`, 2 legacy `AuthAPI` routes, 2 test routes). The legacy v4 payment routes were not individually verified for method.
- Counting rule: the same METHOD + path served by two Swift types is counted once (`POST /auth/v4` SRP/SSO; `POST /auth/v4/sessions/forks` fork/QR push; `GET /auth/v4/sessions/forks/{selector}` child/QR pull; `GET /core/v4/organizations` Login/Payments; `GET /users/available` with either query form).
