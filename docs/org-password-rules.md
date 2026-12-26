# Password rules and password check-ins

Two sections of the organization's **Security** page in the Account app, both Proton's own UI.
Owners and Security Admins (`account.security_policy.update`) change them. Help page:
`web/help/pages/*/admin/passwords.html`.

## Password rules

`PUT /core/v4/organizations/settings` with `PasswordPolicies`, the list Proton's page sends
(`PasswordPolicySetting`: `PolicyName`, `State` 1 required / 2 optional, `Parameters`). The
server checks it (`internal/server/account_password_policies.go`: known names, each once, a
minimum length of 8 to 69) and keeps it in the organization's settings; a bad list is refused
with 2001, not dropped. `GET /core/v4/organizations/settings` gives it back.

Members get the rules as the apps check them: `GET /auth/v4/password-policies` (with a session;
a visitor and an account outside any organization get none) and `PasswordPolicies` in the
answer of a password reset. Each rule is a JavaScript regular expression the apps build with
no flags (`usePasswordPolicyValidation`), so letters are written as `[aA]`, and a requirement
and an error text in English or Arabic, after `x-pm-locale`. The common-password list and the
sequences (four of a kind, four in a row up or down, four keys in a row) are in the same file;
`TestOrgPasswordRules` runs the expressions in Node when it is installed.

**What the server cannot do.** With SRP the password never reaches the server, only a verifier
derived from it, so the server cannot check a password against the rules. The apps do, when a
signed-in member sets one: a change, a reset with a recovery phrase (that session may read the
rules), or an administrator setting one. A person who accepts an email invitation chooses their
first password before they have a session, so the rules are not shown there yet. A modified app
can set a password that breaks them; the page and the help say so. Passwords in use are not
checked.

Making the rules weaker (a required rule made optional, or a lower minimum length) asks for
the administrator's password again, as turning other protections off does; making them
stricter does not.

**Best practice.** NIST SP 800-63B (rev. 4) asks for length (15, or 8 with a second factor) and a
blocklist of common passwords, and advises against composition rules. Proton's page offers
composition rules, and some national policies (for example NCA's ECC) still ask for them, so
they stay available, off by default; the page's text and the help recommend length and the
blocklist.

## Password check-ins

Proton's "password reminders": now and then the apps ask a member to type their password
again, so that they don't forget it, which with end-to-end encryption can mean losing their
files. A check, not a change: NIST advises against scheduled password changes, not against
this. `internal/server/account_password_reminder.go`:

- `UserSettings.NextPasswordReminderTime`: two weeks after the account was made, then 1, 2, 3
  and every 6 months after each correct answer. Kept under the server's own setting keys
  (`_PasswordReminderNext`, `_PasswordReminderStep`), which the apps never see.
- `POST /auth/v4/reminder`: an SRP proof of the password (and the second factor, when one is
  sent), counted against the account's sign-in limits like any re-authentication. Returns
  `ServerProof`, which the app checks, and moves the next check-in further away. Grants no
  scope.
- `DELETE /auth/v4/reminder`: "Not now", asks again in a week.
- `Flags.PasswordReminderOptOut`: 0 (on, the default) or 1. When the organization's
  `PasswordReminderEnforced` is on, it is reported as 0 and setting it to 1 is refused (2011).

Check-ins are a nudge, not a control: "Not now" can be pressed every week, and a modified app
can skip them. No longer enforcing them asks for the administrator's password again. A member's
own opt-out is kept while the organization enforces check-ins, and applies again after.

Accounts that sign in through single sign-on, and sessions an administrator opened for a
member, never get check-ins (the apps' `getIsPasswordReminderAvailable`).
