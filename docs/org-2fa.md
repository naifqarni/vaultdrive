# Requiring two-factor authentication

An organization's administrator can require two-factor authentication
(an authenticator app or a security key) for everyone, or for
administrators only, in the console's security settings:

```
PUT /core/v4/organizations/require2fa   {"Require": 2, "GracePeriodDays": 14}
DELETE /core/v4/organizations/require2fa
```

`Require` is 1 (administrators) or 2 (everyone). `GracePeriodDays`, 0 to
90, is how long members have to set a second factor up; it defaults to 14
and keeps its value when later changes leave it out. Turning the
requirement on, or widening it from administrators to everyone, starts a
new grace period; narrowing it keeps the one that is running. The
Organization object gives `TwoFactorEnforceTime`, when the server starts
enforcing it (`TwoFactorGracePeriod` stays the time the requirement was
turned on, as before).

An administrator who has no second factor cannot ask for a grace period of
0, since they would lose the console on their next request.

## What enforcing means

Once the grace period is over, a member the requirement covers who has
neither an authenticator app nor a security key:

- can still sign in, and use their account settings (`/core/...`,
  `/auth/...`), so they can set a second factor up;
- is refused, with 403 and code 2011, on every Drive, Calendar, Contacts
  and Mail request, and on any other data route;
- if an administrator, is refused on every change to the organization
  (`/core/v4/organizations/...`, `/core/v4/members/...`, `/members/...`
  other than GET) and on the audit log.

Members who sign in through the organization's identity provider (SSO) are
left to the provider's own second factor. Guests, and accounts outside the
organization, are not covered. Refusals are written to the organization's
audit log as `auth.2fa_required_refused`, once per account per hour.
Setting up a second factor lifts the refusal on the next request; a change
to the requirement takes effect within ten seconds.
