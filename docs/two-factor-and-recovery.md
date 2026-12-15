# Two-factor authentication and account recovery

How the server handles second factors and password recovery, and where it differs from Proton's service. The routes are in `internal/server/account_2fa*.go` and `internal/server/account_recovery*.go`; the shapes follow the web client's `packages/shared/lib/api` helpers and the Android core modules.

## Second factors

- **Authenticator app (TOTP).** `GET /core/v4/settings/2fa/totp/secret` hands out a secret; `POST /core/v4/settings/2fa/totp` confirms it with a code and the password, and returns ten single-use recovery codes. Codes are RFC 6238 with SHA-1, 6 digits and 30-second steps, accepted one step either side of now. Each step is accepted once, so a code cannot be replayed.
- **Security keys (FIDO2/WebAuthn).** Registration and sign-in options are the WebAuthn options the web client expects, with binary fields as number arrays. The relying party ID is the host of `-public-url` (or of the request), which must be the host the web app is served from. Attestation is "none": the server checks the authenticator data (relying party hash, user presence, signature counter) and stores the public key, but does not check who made the key. ES256, Ed25519 and RS256 keys are accepted. Challenges are signed by the server rather than stored, and each is accepted once.
- **Sign-in.** A user with a second factor gets a session with only the `twofactor` scope from `POST /auth/v4`. It can call `POST /auth/v4/2fa`, sign out, or re-authenticate with the recovery phrase. Five wrong factors end the session.
- **Re-authentication.** Changes that need the `password` scope also need the second factor, given next to the SRP proof as `TwoFactorCode` or `FIDO2`. `POST /auth/v4/info` without a username returns the `2FA` object with a fresh FIDO2 challenge. `PUT /core/v4/users/unlock` (the `locked` scope) needs only the password, as in the web client.
- **Lost factor.** The web client's way out is the recovery phrase (below). An administrator can also run `vaultdrive user disable-2fa -name NAME`.

## Organization requirement

An organization administrator can require two-factor authentication for the organization's administrators or for everyone in it (`PUT /core/v4/organizations/require2fa`, the Account app's Security page). The server enforces it (`internal/server/org_2fa_enforce.go`):

- **Grace period.** Members the requirement covers have the server's grace period, 14 days unless set with `-two-factor-grace`, counted from when it was switched on or from when they joined, whichever is later. Until then nothing changes. The Organization object's `TwoFactorGracePeriod` is the seconds left, and a member's `TwoFactorRequiredTime` is when it applies to them.
- **The organization's own grace period.** The request may give `GracePeriodDays`, 0 to 90, which the organization then uses in place of the server's (422 with code 2001 outside that range). A later request without it keeps the one already set; switching the requirement off forgets it. Changing it does not restart the grace period: a shorter one can end it at once, a longer one gives members more time from the same start.
- **What restarts it.** Switching the requirement on, or widening it from the administrators to everyone, starts a new grace period. Narrowing it to the administrators, or sending the same requirement again, keeps the one that is running.
- **Not locking yourself out.** An administrator with no second factor (and who does not sign in through the identity provider) cannot set a requirement that would apply to them at once, such as `GracePeriodDays` 0 or a shorter grace period that has already run out: the request is refused with 422, code 2011, and they would otherwise lose the administration pages on their next request. They set up a factor on their own account first, or give a grace period.
- **After it, enroll-only.** A session of a covered member with no second factor can read the account and its settings, set up an authenticator app or a security key, open the other apps, and sign out. Everything else, files included, is refused with code 9101 and a message saying that the organization requires two-factor authentication. A password sign-in answers with the `twofactor_setup` scope. Once a factor is set up, the same session is a full one.
- **Locking out instead (optional).** With the organization setting `TwoFactorLockout` on (`PUT /core/v4/organizations/settings`, off by default), members whose grace period is over and who have no factor cannot sign in with their password, and sessions they already had can only sign out. An administrator lets one back in with a new grace period, the organization's own and at least a day, with `PUT /core/v4/members/{id}/2fa-grace`; the operator can do the same with `vaultdrive user 2fa-grace -name NAME`. An administrator can switch the setting on only once their own account has a second factor.
- **Audit log.** A request refused for this, enroll-only or locked out, is written to the organization's audit log as `auth.2fa_required_refused` ("Refused: two-factor authentication required"), at most once an hour for each account and server process. A password sign-in refused under `TwoFactorLockout` is written as `auth.login_two_factor_locked`, and an administrator's new grace period for a member as `member.two_factor_grace`.
- **Every way in.** It is worked out on each request from the session's user, so it covers password sign-ins, sessions forked to other apps, invitation links, a recovery-phrase reset, and sessions that were already signed in when the requirement was switched on. Removing the last factor makes the member enroll-only again.
- **Not covered.** Members who sign in through the organization's identity provider: the provider is the whole sign-in, so multi-factor sign-in has to be required there. An administrator's session as a managed member follows the administrator's own session.
- **Other organizations** on the server are not affected.

After the grace period, with the default setup-only behaviour, someone with only a member's password can still set up a factor of their own and get in, as with any enroll-at-sign-in policy. The grace period is the time for members to set up their factor before that. Organizations that want to close that gap switch `TwoFactorLockout` on.

## Recovery phrase

The client locks a copy of every user key with a secret derived from the phrase and registers an SRP verifier for it (`PUT /core/v4/settings/mnemonic`, or `/reactivate` at sign-up). Signing in with the phrase (`POST /auth/v4/mnemonic/info`, then `POST /auth/v4/mnemonic`) gives a session that can only read the key copies (`GET /core/v4/settings/mnemonic/reset`) and set a new password with them (`POST /core/v4/settings/mnemonic/reset`). After the reset that session becomes a normal one and every other session of the user is signed out. A phrase challenge is never accepted as a password proof, and the reverse.

`GET /core/v4/users/reset` lists `mnemonic` as the only reset method. Email and SMS resets need a mail or SMS service, which a self-hosted server does not have, so those routes are not implemented.

## Recovery file

`POST /core/v4/settings/recovery/secret` stores the secret the web client keeps on the device, with its signature. The server checks the signature against the primary user key and returns both in `User.Keys[].RecoverySecret` and `RecoverySecretSignature`.

## Recovery from a signed-in session

A session that is still signed in can start recovery (`POST /account/v1/recovery/session`). After a grace period, 72 hours by default and set with `-session-recovery-delay`, the same session may set a new password with the keys it holds (`.../consume`), and every other session is signed out. Signing in with the password, `.../abort`, or turning off `SessionAccountRecovery` cancels it. Proton emails the user during the grace period; this server cannot, so the pending recovery is only visible in the apps through `User.AccountRecovery`.
