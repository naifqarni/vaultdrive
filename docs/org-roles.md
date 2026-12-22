# Administrator roles

An organization has three administrator roles, assigned in the Account app
under Users and addresses: Owner, User Admin and Security Admin. The server
enforces them on every organization route, so a role is a real limit and not
only a menu the app hides.

## Roles narrow what an administrator may do

A role never makes anyone an administrator. Only an administrator
(Member.Role 2) can use an organization's admin routes, whatever roles they
hold. A plain member (Member.Role 1) who holds a role, Security Admin for
instance, can do nothing more with it than any other member; the role is
kept so that it is there if an Owner later makes them an administrator.

Within that, a role limits an administrator to part of the admin routes:

- **Owner**: everything an administrator can do.
- **User Admin**: members, their addresses, keys, devices and sessions;
  guests; reading the organization's roles.
- **Security Admin**: the security policy (two-factor requirement, sharing
  policy, watermark, password and 2FA reminders), single sign-on, and
  reading and exporting the activity log.

An administrator who holds both User Admin and Security Admin has what both
allow.

## Who holds Owner

- An administrator with no stored role holds Owner, as before roles
  existed. Existing organizations behave as they did until an Owner assigns
  roles.
- The person who created the organization holds Owner, and nobody can take
  it from them or from themselves.
- Anyone an Owner gives the Owner role to, or makes an administrator
  through the older Role setting (which adds Owner).

An administrator who holds only narrower roles holds those alone, never
Owner. Removing Owner from an administrator through the role screen, and
leaving them no role that needs the organization key (Owner or User Admin),
makes them a plain member again; Security Admin alone does not keep someone
an administrator.

## What each role opens

The server asks each route for a permission from the catalog
(`permissionCatalog` in `internal/server/org_roles.go`). The Owner role
grants every permission; the others grant theirs.

| Area | Routes | Permission | Role |
| --- | --- | --- | --- |
| Members: search and count | `GET /core/v4/members/search/summary`, `GET /core/v4/organizations/members/without-recovery/count` | account.user.read | User Admin |
| Members: add and invite | `POST /core/v4/members`, `POST /core/v4/members/invitations`, `POST /core/v4/members/addresses/available` | account.user.create | User Admin |
| Members: change | name, quota, addresses, keys, sessions, disable and enable, remove, resend the join link | account.user.update | User Admin |
| Member devices: look up | `GET /core/v4/members/devices/{deviceId}` | account.user.read | User Admin |
| Member devices: approve or reject | `POST /core/v4/members/{id}/devices/reset`, `PUT /core/v4/members/{id}/devices/{deviceId}/reject` | account.user.update | User Admin |
| Guests | `GET /core/v4/organizations/guests` | account.user.read | User Admin |
| Guests: remove | `DELETE /core/v4/organizations/guests/{guestID}` | account.user.delete | User Admin |
| Roles: read | `GET /permissions/v1/roles`, `GET /permissions/v1/roles/details`, `GET /permissions/v1/catalog`, `POST /permissions/v1/members/roles` | account.user.read | User Admin |
| Two-factor requirement | `PUT` and `DELETE /core/v4/organizations/require2fa` | account.security_policy.update | Security Admin |
| Password change option | `PUT /core/v4/organizations/settings/admin-optional-for-password-change` | account.security_policy.update | Security Admin |
| Reminders | `POST /core/v4/organizations/2fa/remind`, `POST /core/v4/organizations/members/without-recovery/remind` | account.security_policy.update | Security Admin |
| Sharing policy | `GET` / `PUT /core/v4/organizations/sharing-policy` | account.security_policy.read / .update | Security Admin |
| Watermark | `GET` / `PUT /drive/v2/organization/watermark` | account.security_policy.read / .update | Security Admin |
| Activity monitor switch | `PUT /core/v4/organizations/settings/logauth` | account.security_policy.update | Security Admin |
| Activity log | `GET /account/organization/events/organization`, `.../event-types`, `GET /account/organization/events/auth` | account.activity_log.read | Security Admin |
| Activity log export | `GET /account/organization/events/export/organization` | account.activity_log.export | Security Admin |
| Single sign-on | `GET` / `PUT /core/v4/organizations/sso` | account.sso_config.read / .update | Security Admin |
| Allowed networks | `GET` / `PUT /core/v4/organizations/networks` | account.security_policy.read / .update | Security Admin |
| Session rules | `GET` / `PUT /core/v4/organizations/session-policy` | account.security_policy.read / .update | Security Admin |
| Audit log integrity | `GET /account/organization/events/integrity` | account.activity_log.read | Security Admin |
| Audit log retention | `PUT /core/v4/organizations/settings/audit-retention` | account.data_retention.update | Security Admin |
| Legal holds list | `GET /core/v4/organizations/legal-holds` | account.data_retention.read | Security Admin (placing and releasing a hold stays Owner-only) |
| Organization overview | `GET /core/v4/organizations/overview` | any administrator role | Owner, User Admin, Security Admin |
| Member usage report | `GET /core/v4/organizations/reports/members` and its CSV export | account.user.read | User Admin |
| Sharing report | `GET /core/v4/organizations/reports/sharing` and its CSV export | account.activity_log.read | Security Admin |

Changing the single sign-on provider still asks for the administrator's
password, whatever their role.

Listing the members and opening one (`GET /core/v4/members`,
`GET /core/v4/members/{id}`, its addresses) is open to every administrator,
whatever role they hold; a plain member sees only themselves there.

A member reads their own roles (`GET /permissions/v1/me`,
`GET /permissions/v1/members/me/roles`) whatever they hold, so the app can
show only what their role allows.

## Administrators manage plain members and themselves

An administrator without the Owner role acts on plain members and on their
own account only. On another administrator, an Owner included, the member
routes and the member device routes answer 403: a User Admin cannot look at,
approve, reject or reset another administrator's device, change their
addresses or keys, disable or remove them.

## What stays with the Owner

Every organization route that does not name a permission is the Owner's.
That covers:

- assigning roles (`PUT /permissions/v1/members/{id}/roles`) and making a
  member an administrator or a plain member again
  (`PUT /core/v4/members/{id}/role`);
- signing in as a member (`POST /core/v4/members/{id}/auth`);
- the organization keys, their signature and the backup key;
- the organization's name, logo and settings;
- shared drives;
- links between organizations;
- SCIM provisioning, whose token can add and remove any member, other
  administrators included.

Routes that other changes add later, such as an IP allow-list, session
controls, legal holds, reports or an overview page, are the Owner's until
someone maps them to a permission here.

## Routes that answer instead of refusing

A few routes answer a plain member too, with less: the member list and a
member's details show a member only themselves, and the list of devices
waiting for approval is empty. They show an administrator more only when
the administrator's roles grant reading users (`account.user.read`), the
same permission the refusing routes ask for. Listing and taking over the
shares of a holder who is gone needs `account.user.update`, which also
asks for the organization key like every route with that permission; an
administrator never names themselves whatever their roles. Changing another
member's team needs `account.group.update`. Before, any administrator could
do all of it, whatever their roles. In the code, these
routes ask `orgAdminMay`, which checks roles in the same place as
`requireOrgAdminFor` (`adminGrant` in `org_organizations.go`).

## Refusals

A caller who is not an enabled administrator gets 403 with code 2011 and
"Only organization administrators can do this". An administrator whose
role does not cover the route gets 403 with code 2011 and "Your
administrator role does not allow this", and one who tries to act on
another administrator without the Owner role gets "Only an Owner can
manage another administrator".
