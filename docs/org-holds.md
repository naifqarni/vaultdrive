# Legal holds and audit retention

## Legal holds

A legal hold keeps an organization's data from being destroyed while a
matter is open. It covers the whole organization, or one member.

```
GET    /core/v4/organizations/legal-holds
POST   /core/v4/organizations/legal-holds          {"Name": "Matter 7", "MemberID": "..."}
DELETE /core/v4/organizations/legal-holds/{holdID}  (asks for the password again)
```

Leave `MemberID` out to hold the whole organization. An organization can
have up to 100 active holds; released ones stay listed with their
`ReleaseTime`. Placing and releasing a hold are audited
(`organization.legal_hold_place`, `organization.legal_hold_release`).

While a hold covers a volume (a member's own drive, devices and photos, or,
for a hold on the whole organization, its shared drives):

- moving items to the trash and restoring them still work;
- deleting from the trash, emptying the trash, deleting an old revision,
  and removing a device, a photo library or a shared drive are refused with
  422 and code 2011;
- unfinished uploads can still be deleted, and are still collected.

While a hold covers an account, the account cannot be deleted (by its
owner, by the organization or by the server operator) and cannot be removed
from the organization. While any hold is on the organization, its audit log
is not pruned.

The server stores encrypted data. A hold keeps the ciphertext and the keys,
so whoever can decrypt the data today still can; it does not give anyone
new access.

## Audit retention

```
PUT /core/v4/organizations/audit-retention   {"Days": 2555}
```

An organization can keep its audit log longer than the server's retention
(`Config.AuditRetention`, 365 days by default), from 30 to 3650 days; `0`
goes back to the server's. A value shorter than the server's has no effect:
an administrator cannot shorten what the operator keeps. The current values
are in `GET .../legal-holds` (`AuditRetentionDays`,
`ServerAuditRetentionDays`; -1 means the server keeps everything).
Changes are audited as `organization.audit_retention`.
