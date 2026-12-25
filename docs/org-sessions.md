# Session rules and member sessions

An organization's administrator decides how long its members stay signed
in, sees each member's sessions, and can sign a member out of one session
or of all of them.

## Session rules

`GET /core/v4/organizations/session-policy` and
`PUT /core/v4/organizations/session-policy` (administrators only):

```json
{"MaxSessionHours": 8, "IdleTimeoutMinutes": 30}
```

- **MaxSessionHours**: how long a session lives from sign-in, whatever the
  client does. 1 hour to 180 days.
- **IdleTimeoutMinutes**: a session that has made no request for this long
  ends. 5 minutes to 90 days.

`0` (and an organization that never set a rule) means the **organization
default**: **24 hours** from sign-in and **1 hour** without a request. These
are the overall and inactivity reauthentication timeouts NIST SP 800-63B-4
recommends at AAL2 (at most 24 hours, and at most 1 hour of inactivity). The operator can move the default for the whole server
(`VAULTDRIVE_ORG_SESSION_MAX_AGE`, `VAULTDRIVE_ORG_SESSION_IDLE_TIMEOUT`;
a negative value leaves the server's limits). An administrator may set a
longer or shorter rule, but nothing goes past the server's own limits
(`Config.SessionMaxAge`, 180 days by default, and
`Config.SessionIdleTimeout`, 90 days by default). A PUT may send one of the
two; the other keeps its value.

The answer also gives `DefaultMaxSessionHours` and
`DefaultIdleTimeoutMinutes` (what 0 means), `EffectiveMaxSessionHours` and
`EffectiveIdleTimeoutMinutes` (what applies now), and the server's limits
(`ServerMaxSessionHours`, `ServerIdleTimeoutMinutes`).

Web apps that are open send a request every half minute or so, so the idle
timeout counts from when the person last had an app open, not from their last
click.

**Why the default is short.** An organization whose people sign in through
its own identity provider (Entra ID, Okta, Google, ...) and that has neither
SCIM nor back-channel logout has no way to tell the server that someone was
disabled there. Signing in again goes through the provider, so the session
lifetime is how long a disabled person can keep using a session already
open: at most a day by default, where it used to be up to 180 days. With
SCIM, deactivating someone ends their sessions at once ([scim.md](scim.md));
our own Keycloak realms are synced every minute.

**Compared with others.** Google Workspace keeps a web session 14 days by
default, Microsoft Entra ID keeps people signed in on a rolling 90-day window
unless Conditional Access sets a sign-in frequency, and Proton keeps sessions
until the person signs out or ends them. Those defaults suit services that learn about leavers
from their own directory. This server usually does not, so it follows the
NIST guidance instead. Organizations that want longer sessions set
`MaxSessionHours` (for example 336, 14 days) and `IdleTimeoutMinutes`, ideally
with SCIM on.

**The identity provider is not asked again at refresh.** Asking it would
mean keeping each person's refresh token from the provider and using it at
every refresh of ours, which OpenID Connect allows (with the
`offline_access` scope) but which stores one more credential per person, in
the database, for every organization. Until secrets in the database are
encrypted (security review of 25 December 2026, F8) we rely on the short
lifetime, SCIM and back-channel logout instead.

A rule applies to every session of the organization's members, already
open ones included, on their next request or refresh: a session past either
limit is ended (as if signed out) and the request answers 401, or 422 code
10013 for a refresh. Each such end is written to the organization's audit
log as `auth.session_policy_end`, with `reason=lifetime` or `reason=idle`.
Accounts outside an organization keep the server's limits. Changes are audited as
`organization.session_policy` and take effect within ten seconds.

Last use is written at most once a minute per session (`sessions.last_seen`),
so an idle timeout is exact to about a minute.

## A member's sessions

- `GET /core/v4/members/{memberID}/sessions` (also `/members/...`): the
  member's sessions, newest first, each with `UID`, `CreateTime`,
  `LastUsedTime`, `ClientID`, `LocalizedClientName`, `ParentUID`,
  `Revocable` and `Current`. The administrator's own current session is
  listed with `Revocable: 0`.
- `DELETE /core/v4/members/{memberID}/sessions/{UID}` (also `/members/...`):
  signs the member out of that session and the sessions forked from it.
  Audited as `member.revoke_session`.
- `DELETE /members/{memberID}/sessions` (unchanged): signs the member out
  of every session.

Only administrators of the member's own organization can call these; any
other caller gets "Member not found" or "not allowed", and a session UID
that is not the member's is "Session not found".

## Sessions an administrator opened as a member

A session an Owner opens as a managed member (`POST
/core/v4/members/{id}/auth`, "access account") is the administrator's, not
the member's. It ends, with every session forked from it, when the
administrator is demoted, loses the Owner role, is disabled, suspended,
removed or leaves, when all of their sessions end, and when the member is
made private.

## Other changes that end sessions

- **Disabling, suspending, removing a member**, and deactivating or
  removing them through SCIM or the realm sync, end every session of theirs
  at once, with the sessions they opened as other members.
- **Second factors.** A member who switches off their authenticator app
  (`PUT /core/v4/settings/2fa/totp`) or every second factor (`PUT
  /core/v4/settings/2fa`) keeps the session they did it from; every other
  session of theirs ends, as with a new password. When the server operator
  removes someone's factors (`vaultdrive user disable-2fa`), every session
  of that person ends.
