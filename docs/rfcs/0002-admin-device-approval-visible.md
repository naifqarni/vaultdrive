# 0002. Admin device approval and admin sign-in are visible to the member

| | |
|---|---|
| Pull request | Admin device approval: audited, and the member is emailed |
| Status | Accepted |
| Threat-model sections | 5.2, 6, 12, 13.2 |

## Summary

When an organization administrator lets a member's new device in, or signs
in as a member, the member is emailed at every address they have, and the
device approval is in the audit log. Both are written in the same
transaction as the key hand-over, so they cannot be skipped.

## Motivation

From the threat model (section 5.2): an organization admin who also controls
the Keycloak realm can reset a single sign-on member's password, sign in as
them on a new browser, and approve that browser themselves through
`POST /core/v4/members/{id}/devices/reset`. The admin's browser decrypts the
member's keys with the organization key and hands them to the device. That
is Proton's model, and companies need it for recovery, but it left no trace:
the route was not audited and the member was not told. Signing in as a
managed member (`POST /core/v4/members/{id}/auth`) has the same power. It
was audited, but the member was not told either.

A per-organization switch to turn admin approval off is in another pull
request ("Make Keycloak control everything", `organizations.admin_device_approval`).

## Design

- **Device approval** (`resetMemberAuthDevice`): inside the transaction that
  stores the member's re-locked keys and activates the device, insert
  - an `audit_events` row `member.device_admin_reset`, with target
    `id=<member>,device=<device>`, the admin's user and session, address and
    request ID;
  - a `mail_outbox` row for each recipient (below).

  The mail is delivered right after the commit, or by the worker. Ending the
  member's other sessions comes after; if the request is cut off there, the
  audit row and the email are already committed.
- **Admin sign-in as a member** (`authAsMember`): once the session is made,
  the same email is queued in a transaction for every recipient. The audit
  entry already existed (`member.admin_sign_in`).
- **Recipients** (`memberNoticeRecipients`): every address of the member,
  plus the login of a single sign-on account (the address the identity
  provider vouched for). Each is skipped only if it is on the server's own
  domain, decided from `Domain` / `PublicURL`, never the request's `Host`.
  It is every address, not the first, because an admin can add an address to
  a member and reorder it.
- **The email** names the admin's address, the time, the member's address and
  the device's name.
- The device name is client text. `deviceLabel` cleans it up: no control or
  format characters (bidi overrides included), no quotes, one line, at most
  80 characters. It is shown in quotes.
- **Audit**: adding an address to a member, reordering a member's addresses
  and storing the organization's copy of a member's keys
  (`keys/unprivatize`) are now audited too, since they decide who the email
  reaches and whether the admin can do either of the above.

## Attackers

| Attacker | Before | After |
|---|---|---|
| Organization admin (with or without the realm) | Could take a member's keys by approving a device, or open their files by signing in as them, without the member knowing; the approval was not in the audit log | Can still do it (by design), but the member is emailed at every address, and both are in the organization's audit log, committed together with the act |
| Operator | Unchanged: not an organization admin | Unchanged |
| Malicious server | Can suppress anything | Unchanged |
| Others | Not affected | Not affected |

- **Input**: the device name, cleaned as above. The headers come from server
  values only; `internal/mail` refuses CR/LF in headers.
- **Authorization**: unchanged.
- **Tenancy**: the audit row is in the admin's organization (the member's).
- **Keys**: none new.
- **Revocation**: not applicable.
- **Abuse**: one email per address per action. A member can have only a few
  addresses.
- **Audit**: as above.

## Alternatives

- Mail only the primary address: an admin can reorder it away. Rejected.
- Refuse approval when no address can be mailed (no mailer, or only
  addresses on the server's own domain): this would break organizations
  without mail. The audit row remains, and the per-organization switch can
  turn approval off.
- An in-app notice: the member's sessions are ended by the reset, so it
  would be seen only after the fact. Possible later.

## Compatibility

No route or answer changes. Organizations with SSO members will start
getting these emails.

## Tests

- `TestAuthDeviceApprovedByAdmin`:
  - the audit row with member and device;
  - an email to the real address even when an admin-added address is first;
  - an address on the server's domain is skipped;
  - a hostile device name (bidi override, CR/LF, quote) ends up on one clean
    line.

  It fails without the change.
- `TestAdminSignInAsMemberEmailsMember`: the email and the existing audit
  entry.

## Threat model update

Section 5.2's "Audit log entry" and "Email to the member" rows become yes, and
gap 13.2 keeps only the per-organization switch, once the threat model (#269)
is on `main`.

## Review

| # | Finding | Severity | Resolution |
|---|---|---|---|
| 1 | Audit and email ran after the commit and after ending sessions; a dropped request skipped both while the keys were already handed over | High | Fixed: both are written in the reset's transaction |
| 2 | An admin could add an address to the member and make it primary, or use an unmailable one, so the email went to them or nowhere | High | Fixed: every address plus the SSO login; address add and reorder are audited |
| 3 | Admin sign-in as a member has the same power and was silent to the member | Medium | Fixed: the member is emailed |
| 4 | Without `Domain`/`PublicURL`, the request's Host decided which addresses are unmailable | Medium | Fixed for these emails: configured values only |
| 5 | `deviceLabel` kept format characters (bidi overrides) | Low | Fixed; quotes removed and the label quoted |
| 6 | The audit target lacked the device | Low | Fixed: `id=…,device=…` |
| 7 | Storing the organization's copy of a member's keys was not audited | Low | Fixed: `member.unprivatize_keys` |
| 8 | No mailer means no email | Info | Accepted; the audit row remains. See Alternatives |
