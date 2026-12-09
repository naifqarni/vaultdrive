# Two-factor authentication and account recovery

How the server handles second factors and password recovery, and where it differs from Proton's service. The routes are in `internal/server/account_2fa*.go` and `internal/server/account_recovery*.go`; the shapes follow the web client's `packages/shared/lib/api` helpers and the Android core modules.

## Second factors

- **Authenticator app (TOTP).** `GET /core/v4/settings/2fa/totp/secret` hands out a secret; `POST /core/v4/settings/2fa/totp` confirms it with a code and the password, and returns ten single-use recovery codes. Codes are RFC 6238 with SHA-1, 6 digits and 30-second steps, accepted one step either side of now. Each step is accepted once, so a code cannot be replayed.
- **Security keys (FIDO2/WebAuthn).** Registration and sign-in options are the WebAuthn options the web client expects, with binary fields as number arrays. The relying party ID is the host of `-public-url` (or of the request), which must be the host the web app is served from. Attestation is "none": the server checks the authenticator data (relying party hash, user presence, signature counter) and stores the public key, but does not check who made the key. ES256, Ed25519 and RS256 keys are accepted. Challenges are signed by the server rather than stored, and each is accepted once.
- **Sign-in.** A user with a second factor gets a session with only the `twofactor` scope from `POST /auth/v4`. It can call `POST /auth/v4/2fa`, sign out, or re-authenticate with the recovery phrase. Five wrong factors end the session.
- **Re-authentication.** Changes that need the `password` scope also need the second factor, given next to the SRP proof as `TwoFactorCode` or `FIDO2`. `POST /auth/v4/info` without a username returns the `2FA` object with a fresh FIDO2 challenge. `PUT /core/v4/users/unlock` (the `locked` scope) needs only the password, as in the web client.
- **Lost factor.** The web client's way out is the recovery phrase (below). An administrator can also run `vaultdrive user disable-2fa -name NAME`.

## Recovery phrase

The client locks a copy of every user key with a secret derived from the phrase and registers an SRP verifier for it (`PUT /core/v4/settings/mnemonic`, or `/reactivate` at sign-up). Signing in with the phrase (`POST /auth/v4/mnemonic/info`, then `POST /auth/v4/mnemonic`) gives a session that can only read the key copies (`GET /core/v4/settings/mnemonic/reset`) and set a new password with them (`POST /core/v4/settings/mnemonic/reset`). After the reset that session becomes a normal one and every other session of the user is signed out. A phrase challenge is never accepted as a password proof, and the reverse.

`GET /core/v4/users/reset` lists `mnemonic` as the only reset method. Email and SMS resets need a mail or SMS service, which a self-hosted server does not have, so those routes are not implemented.

## Recovery file

`POST /core/v4/settings/recovery/secret` stores the secret the web client keeps on the device, with its signature. The server checks the signature against the primary user key and returns both in `User.Keys[].RecoverySecret` and `RecoverySecretSignature`.

## Recovery from a signed-in session

A session that is still signed in can start recovery (`POST /account/v1/recovery/session`). After a grace period, 72 hours by default and set with `-session-recovery-delay`, the same session may set a new password with the keys it holds (`.../consume`), and every other session is signed out. Signing in with the password, `.../abort`, or turning off `SessionAccountRecovery` cancels it. Proton emails the user during the grace period; this server cannot, so the pending recovery is only visible in the apps through `User.AccountRecovery`.
