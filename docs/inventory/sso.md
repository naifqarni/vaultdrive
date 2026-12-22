# Single sign-on: what the web client expects

Read from Proton's WebClients at the commit in `e2e/webclients.lock`. This is the contract
the server has to meet for an organization to sign its members in through an identity
provider (Keycloak first, over OpenID Connect) with **no change to the client**. Sections 1 (sign-in, over
OpenID Connect: `internal/server/idp_oidc_signin.go`, `idp_oidc_client.go`) and 2 (devices:
`internal/server/auth_devices.go`) are served. Section 3 is not: the provider is set in the
operator's admin panel ([docs/admin.md](../admin.md)).

Source files, all under that commit:

| File | What it holds |
| --- | --- |
| `packages/shared/lib/api/auth.ts` | `auth/v4/info` with `Intent`, `core/v4/auth` with `SSOResponseToken` |
| `packages/shared/lib/authentication/ssoExternalLogin.ts` | the provider tab, and how its result comes back |
| `applications/account/src/app/public-app/fork/ExternalSSOConsumer.tsx` | the page the provider returns to |
| `applications/account/src/app/public-app/sign-in/auth/sso.ts` | what happens after the session exists: keys and devices |
| `packages/shared/lib/keys/device.ts`, `packages/shared/lib/api/authDevice.ts` | device secrets and the device routes |
| `packages/account/members/unprivatization.ts` | how a member with no keys gets them on first sign-in |
| `packages/shared/lib/api/samlSSO.ts` | the admin's settings page: SAML configs and SCIM |

## 1. Signing in

The identity protocol is invisible to the client. It only sees two tokens and a redirect,
so OpenID Connect fits without touching it.

1. `POST /auth/v4/info` with `{Username, Intent}`. `Intent` is `Auto` from the username
   step, `SSO` from the "Sign in with SSO" form, `Proton` for a password sign-in.
   For an address whose domain an organization signs in through a provider, the answer is
   `{SSOChallengeToken}` in place of the SRP fields. With `Intent: SSO` and no provider for
   that domain, the answer is an error.
2. The client opens a new tab at `/api/auth/sso/{SSOChallengeToken}`, optionally with
   `?FinalRedirectBaseUrl=`. The server answers with a redirect to the provider. This is a
   plain browser navigation: no session headers, no JSON.
3. The provider sends the browser back to the server's callback (ours to choose). The
   server then redirects to `{account app}/sso/login#token={SSOResponseToken}&uid={UID}`.
   The page hands `{token, uid}` to the tab that opened it (`postMessage`, or a
   `BroadcastChannel` when the provider cut the opener off) and that tab closes it.
4. `POST /core/v4/auth` with `{SSOResponseToken, PersistentCookies}` and the `x-pm-uid`
   header from step 3. The answer is the usual sign-in answer. Two extra fields are read:
   `SSOBackupPasswordDisabled` and `FirstLoginAfterConversion`.
5. The user comes back with `Flags.sso: true`. That flag is what sends the client into
   the device steps below instead of asking for a password.

A sign-in the provider starts itself lands on the same page with `token` and no `uid`;
the page then signs in from that tab. `/sso/reauth` is the same page for a password
re-prompt (`SCOPE_REAUTH_SSO = 9107`).

## 2. Keys without a password

An SSO member has no password to derive the key passphrase from, so every browser holds a
random **device secret** (32 bytes, in local storage under `ds-{UserID}`) and the server
holds the key passphrase encrypted with it (`EncryptedSecret`, AES-GCM, context
`account.device-secret`). The server never sees the secret or the passphrase.

**First sign-in, no keys yet** (`user.Keys` is empty):

- `GET /core/v4/members/me/unprivatize` (served today). With `InvitationData: null` and an
  `OrgPublicKey`, the client takes the "global SSO" path: it checks
  `OrgKeyFingerprintSignature` against the admin's address keys (`AdminEmail`), and needs
  no invitation. Error `10401` there means "this organization has no keys for it" and the
  client signs in without keys, which is no use for Drive.
- `POST /auth/v4/devices` with `{Name, ConfirmationCodeVersion}` gives `{AuthDevice}`.
- The member picks a backup password (or none, when the organization turned it off: the
  client then makes a random one). Keys are generated and sent with the existing key setup
  route, plus `EncryptedSecret`, `OrgActivationToken` and `OrgPrimaryUserKey`, so the
  organization's admins can later approve that member's new devices.

**Later sign-in, same browser**: `POST /auth/v4/devices/{id}/associate` with
`{DeviceToken}` gives `{AuthDevice: {ID, EncryptedSecret}}`. The browser decrypts the
passphrase and is in. Errors the client tells apart: `10300` not found, `10302` bad
token, `10303` rejected (all three: forget this device and make a new one), `10301` not
active yet (wait for approval).

**Later sign-in, new browser**: `POST /auth/v4/devices` with an `ActivationToken` (the new
secret encrypted to the member's own primary address key). The device starts as pending.
Three ways to activate it:

| Way | Routes |
| --- | --- |
| Backup password, in the same browser | `POST /auth/v4/devices/{id}` with `{EncryptedSecret}` |
| Another signed-in browser of the same member, after comparing a four-character code | `GET /auth/v4/devices`, `POST /auth/v4/devices/{id}`, or `PUT /auth/v4/devices/{id}/reject` |
| An organization admin | `PUT /auth/v4/devices/{id}/admin` asks; the admin sees `GET /core/v4/members/devices/pending`, `GET /core/v4/members/devices/{id}`, then `POST /core/v4/members/{memberID}/devices/reset` with `{AuthDeviceID, EncryptedSecret, UserKeys}` or `PUT /core/v4/members/{memberID}/devices/{id}/reject` |

While it waits, the new browser polls `associate` every ten seconds.

Device shape (`AuthDeviceOutput`): `ID, State, Name, LocalizedClientName, Platform,
CreateTime, ActivateTime, RejectTime, LastActivityTime, ActivationToken,
ActivationAddressID, DeviceToken, ConfirmationCodeVersion, IsRecovery`. States: `0`
inactive, `1` active, `2` pending, `3` pending an admin, `4` rejected, `5` no session.

Other device routes: `GET /auth/v4/devices/{id}`, `DELETE /auth/v4/devices/{id}`,
`DELETE /auth/v4/devices` (all others), and a recovery pair
(`POST /auth/v4/recovery/devices`, `.../{id}/associate`,
`POST /core/v4/members/{id}/recovery/devices/reset`), which is not served.

Two key routes carry the ciphertext too: `POST /core/v4/keys/setup` (first sign-in) and
`PUT /core/v4/keys/private` (a new backup password) take `EncryptedSecret` for the device
of the calling session. The passphrase changes with both, so every other device of the
account is removed. An administrator's reset does the same and also ends the member's
other sessions and sets `Flags.has-temporary-password` until the member picks a new
backup password. The verifier the client derives from a backup password is never stored:
it must not work as a sign-in password.

## 3. The admin's settings page

The Account app only knows SAML: `GET /core/v4/saml/configs` (served, empty),
`GET /core/v4/saml/sp/info` (served, empty), `POST /core/v4/saml/setup/url|xml|fields`,
`PUT /core/v4/saml/configs/{id}/fields`, `PUT /core/v4/saml/configs/{id}/delete`. A config
is `{ID, SSOURL, SSOEntityID, Certificate, DomainID, SCIMOauthClientID, Enabled, Type}`.
There is no screen for an OpenID Connect issuer, client ID and secret.

SCIM: `GET /core/v4/organizations/scim` answers `{SCIMBaseURL, State}`; `POST` with
`{Password}` turns it on and `PUT` with `{State, Password}` replaces the token or turns it
off. The `Password` is the bearer token: the client makes it (20 random bytes in base64)
and shows it once. All three are served; the endpoint behind them is `/scim/v2`
(docs/admin.md). The organization's `IsScimEnabled` stays false, because that flag turns on
the Account app's approval screens for users the server made keys for, which this server
never does: a provisioned user's keys are made at their first sign-in.

## 4. What this means for the build

| Piece | Decision |
| --- | --- |
| Protocol | OpenID Connect first (authorization code with PKCE), tested against Keycloak. Sections 1 and 2 do not depend on the protocol, so SAML can be added later behind the same tokens. |
| Where a provider is configured | The operator's admin panel first: issuer, client ID, client secret and the organization's domain. The Account app has no screen for it, and adding one is a client change. |
| Which accounts go to the provider | Addresses on a domain the organization has verified, once the provider is switched on for it. Everyone else keeps signing in with a password. |
| Required single sign-on | An organization policy (`sso_providers.required`), set by the operator or the organization's administrators. A password member with an address on the domain is given an SSO challenge by `POST /auth/v4/info`; the callback marks the account `sso` and `sso_converted`, replaces its verifier, and `POST /auth/v4` answers `FirstLoginAfterConversion: 1`, which is what makes the Account app ask for the old password and keep it as the backup password. Activating the first device clears the flag. The owner is exempt. |
| New members | Created on first sign-in from the provider's verified email claim, into that organization, inside its member limit. SCIM comes after. |
| Keys | The client's own device model, unchanged. The server stores device rows and opaque ciphertext. This is most of the work: the six device routes refused today, and the three member device routes. |
| Organization key | Needed before the first SSO member can get keys, so switching SSO on requires the organization to have its key set up. |
| Backup password | Honoured as the client implements it; an organization setting can turn it off. |
