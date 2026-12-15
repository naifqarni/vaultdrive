# Usage and sharing reports

Two reports for an organization's administrators, as JSON for the console
and as CSV files to download. Each download is written to the audit log
(`organization.report_export`, with `report=members` or `report=sharing`).

## Members

```
GET /core/v4/organizations/reports/members
GET /core/v4/organizations/reports/members/export      (CSV)
```

One row per member, invited ones included: `MemberID`, `Name`, `Email`
(first address), `Role` (`admin` or `member`), `State` (0 disabled,
1 enabled, 2 invited), `Private`, `UsedSpace` and `MaxSpace` (bytes, the
member's own drive), `CreateTime`, `LastActiveTime` (last sign-in or
refresh), `Sessions` (open now), `TwoFactor` (1 authenticator app, 2
security key, 3 both) and `SSO`. `Summary` gives the totals: members,
disabled, with a second factor (or SSO), used and assigned space.

## Sharing

```
GET /core/v4/organizations/reports/sharing
GET /core/v4/organizations/reports/sharing/export      (CSV)
```

Everything in the organization's drives (members' own and shared drives)
that reaches outside the organization, by `Kind`:

- `public_link`: a public link, with `ExpirationTime`, `Accesses`,
  `LastAccessTime` and `CustomPassword`;
- `external_invitation`: an invitation to someone without an account;
- `invitation_outside`: a pending invitation to an account outside the
  organization;
- `member_outside`: a share member whose address is not one of the
  organization's.

Each item gives `ShareID`, `LinkID` (the shared item), `VolumeID`, `Owner`
(who shared it), `Recipient`, `Permissions` and `CreateTime`. Names of files
and folders are encrypted, so the report identifies items by ID and owner;
the owner can open them by ID. Shares between members of the organization
are left out. Each report has at most 50,000 rows.
