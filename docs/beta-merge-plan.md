# Beta merge plan

Written on 2026-12-11 against `main` at 4d9514a, when 57 pull requests were open (51 of them drafts). It says which order to merge them in for a beta that organizations can buy, what each one waits on, and where two PRs will conflict. Security and isolation go first.

Re-check this plan as PRs merge: every merge moves the conflict picture, and new PRs keep arriving.

## Overlapping PRs: which one was kept

| Topic | Kept | Superseded | What moved into the kept PR |
|---|---|---|---|
| Require 2FA on the server | **#179** | #182 (whole PR) | Per-organization `GracePeriodDays` (0 to 90); only turning it on or widening it restarts the grace period; an admin without a second factor can't set a grace that enforces on themselves at once; refusals audited as `auth.2fa_required_refused`, at most once per account per hour. Migration renamed to `20261211080100`. Merged with main. |
| Admin roles | **#177** | #190 (whole PR) | #190's wider route coverage, under #177's rules (roles only narrow an admin; never make a plain member an admin). New `docs/org-roles.md`. Migration renamed to `20261211080400`. Merged with main. |
| Audit log retention | **#180** | #188's retention part only | #180 now builds on #169 (PR base changed to `admin/audit-integrity`) and trims through #169's hash chain, so the chain still verifies after trimming. Shortening retention, or going from forever to a number of days, asks for the password. |
| People who leave an org | **#185** | #177's leaver part only (reverted on #177) | #177's share activity records and the leaver's refresh event. New: public links the leaver made on colleagues' items and shared drives are removed when they leave or are removed. |
| Legal holds | #188 (kept for holds) | | Base changed to #180's branch. Its own retention route, pruning and duplicate column are gone; an active hold keeps the whole audit log through #180's hook. Hold audit events carry ID, scope, member and name; holds list a `Scope`. |

#182 and #190 each carry a comment saying they are superseded. They are left open for you to close.

## Migration IDs

The store refuses to start when two migrations share an ID. These were fixed on their branches today:

- #178 `licenses`: `20261211010000` (main's `calendar_sharing`) to `20261211080200`.
- #163 `sso_org_set`: `20261211010000` to `20261211080300`.
- #179 `two_factor_grace`: `20261211010000` to `20261211080100`.
- #177 `address_unvouched`: `20261211020000` (main's `calendar_attendees`) to `20261211080400`.
- #202 `address_key_flags`: `20261211030000` (#185's `audit_actor`) to `20261211080500`.

No two open PRs now add different migrations with the same ID. Any new PR should pick a fresh timestamp.

## Before anything merges

Drafts that are 3 commits behind main (#173, #176, #183, #187, #189, #192, #199 to #203) branch from the main that had two migrations with the same ID, fixed since in #198. Their server tests fail at start-up, which is why "make test", "make coverage" and the Postgres checks are red on #183, #187, #192 and #199 to #203. Merging current `main` into each fixes it. Older drafts (#163, #165, #172, #174, #175, #178, #184, #186, #195) predate the clash but are 8 to 12 commits behind; merge main into them too before review. #169, #177, #179, #180, #185, #188 and #196 already have it.

`README.md`, `docs/inventory/coverage.md` and `docs/inventory/tested.txt` are generated and conflict between almost every pair of PRs. Resolve them by regenerating with `make coverage` after each merge, not by hand.

## Merge order

### 1. Test harness first

1. **#168** CI: browser tests on every PR, and the load test. Up to date with main and green. Merging it first means every later PR is checked against the real web apps. Conflicts: #170 (`ci.yml`, `web/build.sh`), #196 (`account_sessions.go`).

### 2. Security and isolation

2. **#163** SSO redirect host, SSO-required bypasses, Nextcloud lookup, private-address guard. Needs main merged. Conflicts later with #177 (`org_sso.go`), #179 (`core.go`), #196.
3. **#165** Org suspension via SSO and SCIM, reshare policy, demoted drive holders, office relay limits. Needs main merged. Conflicts later with #185 (`officerelay/hub.go`, `org_volumes.go`), #196.
4. **#185** Organization isolation and the cross-org route sweep, now with the leaver fixes. Up to date with main.
5. **#177** Security review fixes and admin roles. Up to date with main. Conflicts: #163 (`org_sso.go`), #178 (`scim.go`), #179 (`organizations.go`), #196, #208.
6. **#208** A disabled member cannot sign in again. **This overlaps #177** (its commit f34ccf2 does the same). #208 checks it in one place (`signInRefusal`) for every sign-in route and adds missing audit events, so I suggest keeping #208's version and dropping f34ccf2's part of #177 when the second one is rebased. Not changed yet. Conflicts: #169, #177, #179, #180, #188 (`audit.go`, `org_events.go`), #196.
7. **#179** Two-factor requirement on the server. Up to date with main. Conflicts: #163, #173, #176 (`core.go`), #177 (`organizations.go`), #185 (`org_events.go`, `server.go`), #196, #208.
8. **#169** Audit log hash chain. Up to date with main. Known issue from #206: an export narrowed with `EndTime` fails the documented verifier.
9. **#180** Retention of sync logs, sessions and codes, and per-org audit retention. Base is #169's branch; retarget to `main` once #169 merges.
10. **#188** Legal holds. Base is #180's branch; retarget once #180 merges. Still open from review: any admin can place a hold (should be Owner, or a role, after #177), and a held member can still leave the organization.
11. **#173** Allowed networks (IP allow-list). **Fix before merging** (from #206): a database error lets block requests through (fails open), block transfers are refused with 404 instead of the documented 403, and the password sign-in step isn't checked. Conflicts: #176, #179, #185, #188, #189, #208 (`org_events.go`, `server.go`, `core.go`).
12. **#176** Session rules and admin control of sessions. Fix from #206: the lifetime restarts on each forked session; `ServerIdleTimeoutHours` truncates to whole hours. Conflicts: #173, #179, #185, #188, #189, #196, #208.
13. **#196** Database-level isolation (scope guard, Postgres row-level security). Base is #185's branch; retarget once #185 merges. It rewrites queries in about 60 files, so it conflicts with most server PRs. Merging it here, after the security work and before the feature and fix queue, means each later PR has to use `c.db()` for new queries; the guard fails tests on any query that forgets, which is the point. Postgres needs `CREATEROLE` for the server's user once (see #196).
14. **#181** Signed, reproducible releases and supply-chain checks. Conflicts: #186 (`release.yml`), #187 (`go.sum`), #221, #222 (`ci.yml`).

After step 5, every route that a role doesn't name is Owner-only. That includes the routes #170, #173, #176, #188 and #189 add. Map each one to a role (see `docs/org-roles.md` on #177) as those PRs are rebased, or User and Security Admins lose the Overview and reports pages.

### 3. What buyers need for the beta

15. **#178** Seat licensing. Fix before merging (from #206): the readable header of a license file isn't signed; `-license-file` reinstalls an old file over a renewal at restart; only `POST` is gated on the `scim` feature, not `PUT State:1`; org admins can't see the license state; read-only shows a "storage full"-style error. Conflicts: #175, #186 (`main.go`), #177 (`scim.go`), #196.
16. **#189** Member usage and sharing reports. Counts storage and 2FA coverage differently from #170; agree on one definition. No page yet. Conflicts: #173, #176, #185, #188 (`org_events.go`, `server.go`).
17. **#170** Organization console Overview, SSO and outside sharing pages. Conflicts: #168 and many others in `ci.yml`; #185 rewrites `OutsideSharingPage.tsx` to add the 409 confirmation, so keep #185's version and add #170's layout on top.
18. **#175** Scheduled backups with a restore test. Conflicts: #178 (`main.go`), #179 (`self-hosting.md`), #180, #210 (`Makefile`).
19. **#186** On-premises installer, offline bundle, Helm chart. Conflicts: #174, #187 (`config.go`), #178 (`main.go`), #181.
20. **#172** Security and compliance pack (docs). Update it to match what actually merged above before sharing it with buyers.
21. **#174** Landing page for organizations. Conflicts: #186 (`config.go`).
22. **#206** Admin guide. Rewrite its "In review" notes once the PRs above have merged; it describes both sides of each overlap.
23. **#207** CI screenshots of #170 and #174. After those two.

### 4. Fixes

These are small and mostly independent. Merge main into each first (see "Before anything merges").

24. Account and sign-in: **#183**, **#184**, **#192**, **#195**, **#199**, **#200**, **#201**, **#202**, **#203**. #200, #202 and #203 touch `web/scripts/minimal.mjs`; #183, #187, #192, #201 and #202 touch `docs/inventory/web-account-api.txt`.
25. Organization fixes: **#218** (assigned storage counts drives and invitations), **#219** (audit search by address), **#220** (removing an invitee voids their link; touches `deleteMember`, like #177 and #185).
26. Drive and sharing: **#209**, **#210**, **#211**, **#212**, **#213**, **#214**, **#215**, **#216**, **#223**. **#213 overlaps #185**: both make deleting a public link send an update event, and #185 turned `removeShareURL` into a plain function, so whichever goes second drops its duplicate event. **#212** and #185 both add share refresh events for the invitee or leaver; check for duplicates.
27. Docs and calendar: **#217**, **#224**, **#225**.
28. Arabic: **#221**, **#222**.

Each of #209, #212, #216, #218, #224 and #225 conflicts with #196 in one file; after #196 they need `c.db()` for their queries.

### 5. Not drafts, or far behind

- **#187** Crypto profiles (CNSA 2.0 or standard PQ). Contains all of **#151**, so merging #187 also merges #151; close #151 if #187 is the one you want. Conflicts with #196 in five files and with the account-app fixes in `web-account-api.txt`. Its CI fails until main is merged.
- **#154**, **#155** iOS contract tests. Clean against main; merge any time.
- **#162** Chat inside Drive. 16 commits behind; conflicts with nearly every PR in `userdelete.go` and `web/build.sh`. Rebase it after the queue above.
- **#144** Minimal UI with Proton's names. 76 commits behind; `web/scripts/minimal.mjs` has moved on in main. Rebase or redo.

### Don't merge

- **#182**: superseded by #179.
- **#190**: superseded by #177.

## Open questions for you

- **Security Admin on its own.** In #177's model, an admin left with only the Security Admin role is demoted to a plain member (`updateMemberRoles`), and a plain member's roles grant nothing. So Security Admin only works next to User Admin. Should Security-Admin-only administrators exist?
- **SSO changes by a Security Admin.** #177 lets Security Admin change the SSO provider (with the password). If SSO sign-in also applies to Owner admins, that could be a way into an Owner's account. Worth checking before the beta.
- **Every admin gets the organization key.** `getOrganizationKeys` hands it to every administrator whatever their roles. That was true before this work.
- **Shortening audit retention.** #180 now lets an organization go down to 90 days with the password. #188 used to allow only longer than the server's default. If buyers expect the operator's retention to be a floor, change the minimum.
