# Legal holds

A legal hold keeps an organization's data from being destroyed while a
matter is open. It covers the whole organization, or one member.

```
GET    /core/v4/organizations/legal-holds
POST   /core/v4/organizations/legal-holds          {"Name": "Matter 7", "MemberID": "..."}
DELETE /core/v4/organizations/legal-holds/{holdID}  (asks for the password again)
```

Leave `MemberID` out to hold the whole organization. Each hold is listed
with `Scope`: `"organization"` or `"member"`; a member's hold keeps
`Scope: "member"` with `MemberID` null once that member has left. An
organization can have up to 100 active holds; released ones stay listed with
their `ReleaseTime`. Placing and releasing a hold are audited
(`organization.legal_hold_place`, `organization.legal_hold_release`) with the
hold's ID, scope, member (its member ID, or its user ID once the member has
left) and quoted name, for example
`holdID=...,scope=member,memberID=...,name="Matter 7"`.

While a hold covers a volume (a member's own drive, devices and photos, or,
for a hold on the whole organization, its shared drives):

- moving items to the trash and restoring them still work;
- deleting from the trash, emptying the trash, deleting an old revision,
  and removing a device, a photo library or a shared drive are refused with
  422 and code 2011;
- unfinished uploads can still be deleted, and are still collected.

While a hold covers an account, the account cannot be deleted (by its
owner, by the organization or by the server operator), cannot be removed
from the organization (nor from its single sign-on realm), and cannot be
made private, which would drop the organization's copies of its keys. While any hold is on the organization, on the whole
of it or on one member, its audit log is kept whole: retention reports the
organization as kept forever (`auditRetentionOverrides`, retention.go),
whatever retention it chose, and trims it as usual again once the last hold
is released.

The server stores encrypted data. A hold keeps the ciphertext and the keys,
so whoever can decrypt the data today still can; it does not give anyone
new access.

## Audit retention

How long an organization keeps its audit log is its audit retention setting
(`PUT /core/v4/organizations/settings/audit-retention`, shown in
`GET /core/v4/organizations/settings`), described in docs/retention.md. A
hold overrides it while active; it does not change the setting.
