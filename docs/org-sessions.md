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

## Administrators' sessions

Administrators (`Member.Role` 2) can change everyone's access, so their
sessions are shorter by default: **12 hours** from sign-in and **15 minutes**
without a request, the AAL3 reauthentication timeouts of NIST SP 800-63B-4,
which OWASP's session management guidance also gives for high-value
accounts. An organization sets its own with `AdminMaxSessionHours` and
`AdminIdleTimeoutMinutes` in the same `PUT` (same ranges, `0` for the
default); the operator moves the default with
`VAULTDRIVE_ORG_ADMIN_SESSION_MAX_AGE` and
`VAULTDRIVE_ORG_ADMIN_SESSION_IDLE_TIMEOUT` (negative: the members' rule).
An administrator's rule is **never longer than the members'**: with members
at 30 minutes idle, an administrator rule of 2 hours still ends idle
administrator sessions at 30 minutes. The answer gives
`DefaultAdmin...`, and `EffectiveAdminMaxSessionHours` and
`EffectiveAdminIdleTimeoutMinutes` for what applies.

As with members, an open web app counts as use, so the idle timeout counts
from when the administrator last had an app open.

## How many browsers and devices

An organization can limit how many **browsers** and how many **devices**
(apps on a computer or phone, and any other client) one person is signed in
on at once, in the same `PUT`:

```json
{"MaxBrowserSessions": 2, "MaxDeviceSessions": 3, "OnlySignedInMayEndOthers": 0}
```

`0` is no limit, the default, as with Google Workspace and Microsoft Entra
ID; neither NIST SP 800-63B nor the OWASP cheat sheets ask for one. Up to
100. One sign-in counts once, however many apps it opened: the web apps a
browser opens from one sign-in, and a desktop app that signs in through the
browser, are told apart by `session_info.sign_in_uid`. A sign-in past the
session rules above (idle or too old) no longer counts.

This uses the flow Proton's own device limit has, so the stock web and
native clients show it:

- **A browser past the limit** is signed in but **held**. It can read the
  account and its settings, where Security, Sessions lists the person's
  sessions and signs one out, and it can sign out. Everything else, files
  included, answers 403 code 9101. Opening an app from it answers 422 code
  10406 (`SESSION_LIMIT_REACHED`), which the Account app shows as its
  "Session limit reached" page with **Sign out of all other devices**: that
  button calls `DELETE /auth/v4/sessions/external/{token}`, with a token
  from the message that only works from that session, for 30 minutes, and
  signs out the person's other browsers (not their devices). Our build of
  the page (web/scripts/session-limit.mjs) also lists those other browsers,
  each with a **Sign out** button, so the person can sign out just one, and
  it offers no upgrade. With the same token, from the same session:
  `GET /auth/v4/sessions/external/{token}` gives `Kind` (`Browser` or
  `Device`), `Limit` and `SignIns`, the sign-ins of that kind that take a
  place (`ID`, `ClientName`, `DeviceName` from a fixed list, `CreateTime`,
  `LastUsedTime`; no addresses), and
  `DELETE /auth/v4/sessions/external/{token}/{ID}` signs one of them out
  (audited as `session.limit_sign_out_one`). Both follow
  `OnlySignedInMayEndOthers` like the button. Once the
  person is under the limit, whichever way they got there, the same
  session is a full one. A held sign-in nobody completes ends after 30
  minutes.
- **A device past the limit** is refused at sign-in with 422 code 10406 and
  a sentence the apps show: sign out of one on the web first. A desktop app
  that signs in through the browser gets the browser's "Session limit
  reached" page, whose button signs out the other devices.
- **`OnlySignedInMayEndOthers: 1`**: a new sign-in past the limit may not
  make room. It is refused, browsers included, and only a browser or device
  that was already signed in (Security, Sessions), or an administrator, can
  sign one out. Someone who has the password, even with the second factor,
  then cannot sign the owner out (once the person is at the limit: below
  it, a new sign-in is a full session like any other). A sign-in held
  before this was switched on can no longer sign others out either.
  **Administrators' browsers are never refused**: they always get the held
  sign-in, so no setting can lock every administrator out. Their devices
  are refused like anyone's.

A held sign-in is decided only after the second factor, so the session
list is never shown to someone who only has the password. Sign-ins still
waiting for their second factor (and recovery-phrase sessions) do not
count, so someone who only has the password cannot fill the limit and
keep the owner out. A sign-in let in at the password step is counted
again the moment its second factor is in (`POST /auth/v4/2fa`, or its
first request after that): if it no longer fits, because another one
completed first, it is held, or refused with 10406 and ended, like a new
sign-in. So several sign-ins waiting at once cannot all take the last
place.

**Forks.** Only a browser's apps share its sign-in: a fork joins it when
it is not independent, the browser's sign-in is still signed in and not
held, and it was pushed for a web app (`ChildClientID` `web-*`) and is
pulled by one (`x-pm-appversion` `web-*`). Any other fork, including every
fork a device pushes, is a new sign-in of the kind of the app that pulls
it, and must fit the limit when it is pulled, or the pull answers 10406; a
held sign-in cannot push or hand on a fork at all. The invitation link's
first sign-in follows the limits too.

**What the limits can't do.** Whether a sign-in is a browser or a device
is what the app says it is (`x-pm-appversion`), as everywhere in Proton's
protocol, and the limits count sign-ins, not machines. A person who copies
a session's tokens to another machine, or a client that calls itself a
browser, is not stopped by them. They are a way to keep honest people to
an agreed number of browsers and devices and to see and end sign-ins, not
a defence against someone who already holds a session; for that, sign the
session out, and use the organization's networks and second-factor rules.

Deciding a sign-in and storing it is done under a per-account lock on each
node. With several nodes, two sign-ins at the same moment on two nodes can
still both get the last place. A refusal comes
before the second factor, as Proton's does: it only says that the account
is at its limit. Each hold and refusal is written to the audit log
(`auth.session_limit_held`, `auth.session_limit_refused`, with `kind=web`
or `kind=device`), and so is the sign-out of the others
(`session.limit_sign_out_others`).

**Company sign-in** (OpenID Connect) and **guests** of the organization get
the same limits as password sign-ins. Sessions an administrator opened as a
member ("access account") are the administrator's: they never count, and
they get the administrators' lifetime and idle timeout.

### A member's own limits

- `GET /core/v4/organizations/session-policy/members`: members with their
  own limits, each `MemberID`, `Exempt`, `MaxBrowserSessions`,
  `MaxDeviceSessions` (`-1`: the organization's) and `UpdateTime`.
- `PUT /core/v4/organizations/session-policy/members/{memberID}` with any of
  `{"Exempt": 1}` (no limit at all) and `{"MaxBrowserSessions": 5,
  "MaxDeviceSessions": -1}` (their own, `0` for none, `-1` for the
  organization's). Audited as `organization.session_member_rule`.
- `DELETE` of the same path: back to the organization's.

These need the Security Admin (or Owner) role, as the session rules do.

## A member's sessions

- `GET /core/v4/members/{memberID}/sessions` (also `/members/...`): the
  member's sessions, newest first, each with `UID`, `CreateTime`,
  `LastUsedTime`, `ClientID`, `LocalizedClientName`, `ParentUID`,
  `Revocable` and `Current`. The administrator's own current session is
  listed with `Revocable: 0`.
- `GET /core/v4/members/{memberID}/sign-ins` (also `/members/...`): the same,
  each browser or device once: `ID`, `Kind` (`Browser` or `Device`),
  `ClientName`, `DeviceName` (such as "Chrome on Windows", from a fixed list,
  never the raw User-Agent), `CreateTime`, `LastUsedTime`, `Held` (waiting
  at the limit), `Waiting` (still waiting for its second factor: it may be
  someone who only has the password), `ByAdmin`, `Current` and `Sessions`
  (how many apps it opened), with the member's `Limits`. `ClientName` is
  what the app says it is.
- `DELETE /core/v4/members/{memberID}/sessions/{UID}` (also `/members/...`):
  signs the member out of the whole sign-in that session belongs to: the
  browser or device, and every app it opened. Audited as
  `member.revoke_session`.
- `DELETE /members/{memberID}/sessions` (unchanged): signs the member out
  of every session.

Only administrators of the member's own organization can call these; any
other caller gets "Member not found" or "not allowed", and a session UID
that is not the member's is "Session not found". The UID may also be a
sign-in's `ID` from the sign-ins list, even when that first session has
ended and only its apps are left: the whole sign-in ends. Only an Owner
may sign another administrator out, one sign-in or all
(`DELETE /members/{id}/sessions`).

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
