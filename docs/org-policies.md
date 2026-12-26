# Organization policy pages

The organization settings in the Account app show every organization policy
the server enforces. Most are Proton's own pages. The ones Proton has no page
for are ours, in `web/org-policies/`, put in place at build time by
`web/scripts/org-policies.mjs` (after `outside-sharing.mjs` in
`web/build-steps.sh`). The server does the checks; these pages only show the
settings and send them, so a page never decides who may change what.

| Page | Section | Routes | Who may change it |
|---|---|---|---|
| Security | Two-factor grace period, lock-out | `PUT /core/v4/organizations/require2fa` (`GracePeriodDays`, -1 for the server's), `PUT /core/v4/organizations/settings` (`TwoFactorLockout`) | Owner, Security Admin; lock-out Owner only |
| Security | Password reset by code | `PUT /core/v4/organizations/settings` (`PasswordResetByCodeDisabled`) | Owner (password asked again to allow it) |
| Security | Allowed networks | `GET`/`PUT /core/v4/organizations/networks` | Owner, Security Admin |
| Security | Password rules, check-ins | see [org-password-rules.md](org-password-rules.md) | Owner, Security Admin |
| Users | Storage tiers | `/core/v4/organizations/storage-tiers` | Owner (User Admins can list) |
| Users | Invite an existing account | `POST /core/v4/members/invitations` | Owner, User Admin |
| Records and reports (new page, `/records`) | Audit log retention | `PUT /core/v4/organizations/settings/audit-retention` | Owner, Security Admin |
| Records and reports | Legal holds | `/core/v4/organizations/legal-holds` | Owner (Security Admins can list) |
| Records and reports | Audit log integrity and JSON export | `GET /account/organization/events/integrity`, `.../events/export/organization?Format=jsonl` | Owner, Security Admin |
| Records and reports | Members and sharing reports (CSV) | `/core/v4/organizations/reports/{members,sharing}/export` | as in the help page |
| Outside sharing | Public links | `PUT /core/v4/organizations/sharing-policy` (`PublicLinks`) | Owner, Security Admin |
| Single sign-on | New devices (administrator approval) | `PUT /core/v4/organizations/device-approval` | Owner chosen in FSS |

Settings the Security page reads from `GET /core/v4/organizations/settings`:
`TwoFactorGraceDays` (the organization's own, or -1), `ServerTwoFactorGraceDays`,
`VDResetByCodeAvailable` (whether this server sends reset codes at all).

## Lock-out risks

Changes that can lock people out ask first:

- Allowed networks: before an enabled list is saved, the page shows the
  address the server sees and whether the list covers it. The server refuses
  a list that leaves out the admin's own address; after that only the server
  operator can turn the list off.
- Lock-out after the two-factor grace period, turning public links off, and
  turning administrator device approval off each have a confirm step that
  says what happens to people already affected.

Session timeouts, session limits and device management are separate
(sessions help page).
