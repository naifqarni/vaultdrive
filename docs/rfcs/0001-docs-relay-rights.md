# 0001. Docs relay connections follow the user's rights

| | |
|---|---|
| Pull request | Docs relay: connections follow the user's rights |
| Status | Accepted |
| Threat-model sections | 7, 12, 13.12 |

## Summary

The Docs real-time relay reads the rights behind a connection token again
while the websocket is open, so a removed member, a demoted editor or a
signed-out session stops receiving and sending a document's updates.

## Motivation

Found while writing the threat model: the relay verified the 5-minute token
once, at connect, and kept the connection for as long as it stayed open. A
document's key does not change when someone loses access, so a removed member
who left the editor open kept reading every update, an editor made a viewer
kept editing, and signing out or being suspended changed nothing. The office
relay had the same flaw until #261.

## Design

- `rts.Claims` gains `UID`, the session the token was issued to
  (`realtimeToken` sets it from the request's session).
- `rts.Hub.Check` (set to `Server.docsCheck`) returns the permissions the
  holder has now, or `rts.ErrRevoked`. It checks that the session still exists
  and is the token's (the user's own session, or a public-link session for the
  token's link, not expired), then computes rights exactly as `ctx.document`
  does (`documentRights`, shared by both): public visitors through their link,
  everyone else through their own access to the volume; trashed documents are
  read-only; drafts and non-documents are not found.
- The hub asks when a connection opens (before it joins the room, so nothing
  is sent first), every 30 seconds on its own goroutine, and before taking
  updates or events when the last reading is over 5 seconds old.
- Lost read access: close 3003 (Unauthorized; Proton's editor does not
  reconnect). Lost write access: close 3024 (read only mode required; the
  editor reopens read-only). A check that fails to answer is retried at the
  next tick up to five times, then closes 1011 (internal error, which the
  editor retries); at connect it closes 1011 at once.

## Attackers

| Attacker | Before | After |
|---|---|---|
| Removed member or leaver | Kept reading (and, as editor, writing) a document for as long as the socket stayed open | Cut off within 30 seconds, or at once when they send |
| Session thief | A connection outlived sign-out and suspension | Ends with the session |
| Outsider (public link) | Kept the connection after the link was revoked, expired or its password changed | Cut off within 30 seconds |
| Malicious server, operator, Keycloak administrator, organization administrator, another tenant, network attacker | Not affected | Not affected |

- Input: none new; claims are HMAC-signed by the server.
- Authorization: the same rules as opening the document.
- Tenancy: unchanged; the rights come from `volumeAccess` / `publicAccessIn`.
- Keys: none handed out or trusted.
- Revocation: this is the change. The window left is up to 30 seconds for a
  holder who only listens.
- Abuse: one cheap query set per connection per 30 seconds, and at most one
  per 5 seconds while sending.
- Audit: nothing new to record.

## Merging with #237

The beta merge (#237) landed a simpler re-check first (`Hub.Allowed`,
`docTokenAllowed`): every 30 seconds only, no session check, a database
error kept the connection, and a demoted editor was closed as unauthorized
instead of being sent to read-only. This change replaces it with `Hub.Check`
and `docsCheck`, which reuse #237's `fileAccessNow` (system-scoped queries)
and its `Config.RealtimeRecheck` setting.

## Alternatives

Disconnecting rooms from every handler that changes rights (member removal,
role change, trash, sign-out, suspension, link changes): there are a dozen
such places across Drive, the operator panel, SCIM and realm sync, and missing
one silently reopens the hole. Polling, as the office relay does, cannot miss
one.

## Compatibility

Tokens issued before the upgrade carry no `UID` and are refused when they
open a connection; they live 5 minutes and the editor fetches a new one.
Existing connections drop on restart anyway.

## Tests

`TestDocsRelayFollowsRights` (removed viewer cut off while only listening, and
their token refused; demoted editor's next update refused with 3024 and not
relayed; signing out ends the connection; trashing the document sends the
owner to read-only). It fails without the fix.

## Threat model update

Section 7 (Docs real-time relay row), finding in section 12 and gap 13.12
move to fixed once the threat model (#269) is on `main`.

## Review

| # | Finding | Severity | Resolution |
|---|---|---|---|
| 1 | `sessionAlive` turned database errors into "gone", closing healthy editors with 3003 | Medium | Fixed: `docsSessionAlive` returns errors, and binds the session to the token's user or link |
| 2 | A check that failed to answer closed with 3003 | Low | Fixed: 1011, which the editor retries |
| 3 | Events (presence, comments) skipped the send-time recheck | Low | Fixed: recheck before events too |
| 4 | The periodic check ran on the write goroutine | Low | Fixed: own goroutine |
| 5 | Up to 30 seconds' exposure for a listener | Info | Accepted, as in the office relay |
| 6 | Old tokens without `UID` refused | Info | Accepted (5-minute window) |
| 7 | Rights match `ctx.document` | Info | Shared helper `documentRights` |
| 8 | A promoted viewer is not reconnected with write access | Info | Usability, not security; reopening the document gives write access |
