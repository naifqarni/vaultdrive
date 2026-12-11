# Administrator roles

An organization has three administrator roles, assigned in the Account app
under Users and addresses. The server enforces them on every organization
route, so a role is a real limit and not only a menu the app hides.

| Role | Can | Cannot |
| --- | --- | --- |
| Owner | everything | |
| User Admin | add, invite, edit, disable and remove members; their addresses, keys, devices and sessions; guests; read roles | security policy, sign-in (SSO, SCIM), the audit log, organization keys and settings, shared drives, assigning roles, making someone an administrator |
| Security Admin | security policy (two-factor requirement, sharing policy, watermark, reminders), sign-in (SSO, SCIM), reading and exporting the audit log | members, organization keys and settings, shared drives, roles |

Owner and User Admin hold the organization key, so they are administrators
(member role 2). Security Admin needs no organization key, so a plain member
can hold it: assigning only Security Admin to an administrator makes them a
member who keeps the security rights.

An administrator with no stored role holds Owner, as before roles existed.
Existing organizations therefore behave exactly as they did until an Owner
assigns roles.

## What stays with Owner

Any organization route that does not name a permission is the Owner's. That
covers the organization keys and backup key, the name, logo and settings,
shared drives, links between organizations, signing in as a member,
assigning roles and promoting a member to administrator (an administrator is
an Owner unless a role says otherwise).

Newer controls (network allow-list, session rules, legal holds, reports)
start as Owner only and can be opened to a role later.

## Refusals

A caller without the permission gets 403 with code 2011. A member who holds
no administrator role at all gets the message "Only organization
administrators can do this"; an administrator whose role does not cover the
route gets "Your administrator role does not allow this".

`GET /permissions/v1/me` returns the caller's roles and permissions, so the
app can show only what the role allows.
