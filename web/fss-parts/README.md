# FSS parts: what takes the place of Proton's upsells and wording

`web/scripts/minimal.mjs` hides Proton's upsells, promotions and support links and leaves their
slots empty. `web/scripts/fss-parts.mjs` puts the FSS replacements there, in the Ledger look
(`web/ledger`), in Drive, Account (settings, sign-in, sign-up) and Calendar. It runs in
`web/build.sh` right after `ledger.mjs` and before `add-arabic.mjs`.

- Components: `components/*.tsx`, copied to `packages/components/components/fss/` and exported
  from `@proton/components/components/fss/<Name>`.
- Stylesheet: `fss-parts.scss`, copied to `packages/styles/scss/_fss-parts.scss` and used by each
  app's `app.scss` after Ledger's. Ledger tokens only, no colour of its own.
- Copy: context `vd:Parts`, Arabic in `web/locales/ar_SA.json` (`add-arabic.mjs` gives it to
  account, drive and calendar).

Presentation and copy only, with the exceptions listed under "Security-relevant changes".

## Surfaces

| # | Where | Proton | FSS | Patched file (upstream) |
|---|---|---|---|---|
| 1 | Account menu, every app | plan name, "Upgrade"; footer: Help and feedback, Refer a friend, Shop (hidden by minimal) | "Al Noor Holding · Administrator" (org name and your role, from `organization.Name` and `user.isAdmin`); a links row: **Guided start** (only when `window.__fssOpenGuidedStart` is a function, set by the first-run guide) and **Help** (`drive.<domain>/help/`, `/help/ar/` when the page is Arabic, new tab) | `packages/components/containers/heading/UserDropdownContent.tsx` |
| 1 | Contact IT | | Not shown: the server has no IT contact field for an organization (no column in `organizations`, nothing in `org_*.go`). Add one there and the menu can show it. | |
| 2 | Storage banner (top) | "...free up space or upgrade for more storage" (Proton checkout); "To continue using Proton products" | admins: "...free up space or raise the quota in Organization › Users" (link to `/users-addresses`); members: "...or contact your administrator"; "To keep uploading and saving files" | `topBanners/StorageTopBanner/StorageUpgradeCta.tsx`, `helperStorageBanner.tsx` |
| 2 | Drive transfer manager | "Out of storage space / Upgrade to get more storage space / Add storage" (plan selection) | "Out of storage space" + admins "Free up space, or raise the quota in Organization › Users." and **Raise quota**; members "Free up space, or contact your administrator for more." | `sections/transferManager/connectedComponents/TransferManagerBanner.tsx` |
| 2 | Organization › Users intro | "You are currently using N of your M available user licenses" + **Get more licenses** | seats card "N of M seats in use · For more seats, contact your FSS provider." with an ink meter | `members/UsersAndAddressesSection/UserAndAddressesSectionIntro.tsx` |
| 2 | "Couldn't create accounts" (seat limit) | "Upgrade your plan to add more users, ..." | "Contact your FSS provider to add more users, ..." | `CreateUserAccountsModal/OrganizationCapacityErrorModal.tsx` |
| 3 | Sign-in | "To continue to Proton Drive" / "Enter your Proton Account details." | title "Sign in", subtitle "Use your organization account." | `sign-in/steps/credentials/SignInFormHeader.tsx` |
| 3 | Sign-in | "New to Proton? Create account" | "Have an invitation? Create account" | `fields/SignUpPrompt.tsx` |
| 3 | Sign-in | "Keep me signed in / Recommended on trusted devices." ticked | "Stay signed in / Only on a device that is yours. Leave it off on a shared computer." **unticked** | `fields/StaySignedInCheckbox.tsx`, `screens/AutoScreen.tsx` |
| 3 | Public pages' footer | "Proton. Privacy by default." | "FSS · Files are encrypted on your device before they are uploaded." | `layout/LayoutFooter.tsx`, `components/PublicFooter.tsx`, `single-signup-v2/Layout.tsx` |
| 3 | Sign-up | Proton Drive logo, "Secure cloud storage that gives you control of your data", plan card "Free CHF 0", Swiss-law strip, "Create a free Proton Drive account to securely access the file" | FSS lockup and host, "Join your organization on FSS", no plan selector (so no price and no strip), "Create your FSS account to open the shared file" | `single-signup-v2/drive/configuration.tsx`, `Step1.tsx` |
| 3 | Org legal / warning notice | | Not shown: the server provides none. | |
| 4 | Drive "Report abuse" dialog | "Submit report", "notify us ...", "Category", email and comment fields | "Report to server administrator", "Tell the administrators who run this server about a file that should not be here. The report names this file and the reason you choose."; field "Reason"; no email or comment field (the server does not keep them); menu items "Report to server administrator", public page "Report this file" | `modals/ReportAbuseModal/ReportAbuseModalView.tsx`, `commonButtons/ReportAbuseButton.tsx`, `RevisionReportAbuseButton.tsx`, `publicPage/ReportAbuseButton.tsx` |
| 4 | Settings › Privacy › Data collection | two switches that changed nothing | a statement (key-value list): usage statistics go only to this server, which discards them; crash reports are not sent anywhere; no outside company gets usage data; the audit log names files by ID | `containers/privacy/PrivacySection.tsx` |
| 5 | Drive › Computers (empty) | "Get the desktop app" with Windows/macOS download buttons, versions fetched from proton.me | "No synced computers. There is no desktop sync app for this server. Add files from your browser with New, then Upload." + "FSS works in an up-to-date browser ... at <domain>." Nothing fetched. | `sections/Devices/EmptyDevices.tsx` |
| 5 | "Get mobile and desktop apps" dialog | QR code to proton.me/driveapp, App Store/Play badges, desktop downloads | "Apps: There are no desktop or mobile apps for this server. Use FSS in your browser." | `modals/DownloadAppModal/useDownloadAppModal.tsx` |
| 6 | Organization pages | "Multi-user support", "Activate multi-user support", "Proton Account password rules" | "Organization profile", "Password rules" | `settings/src/containers/organization/routes.ts` |
| 6 | Recovery (Settings › Recovery, its subpages) | "...your emails, files, and passwords", "...messages, contacts, calendars" | "Your files are end-to-end encrypted, so a forgotten password can lock you out of them. Set up a way to recover them now."; "...your files"; "restore access to your files, contacts, calendars and any other encrypted data" | `settings/.../routes.ts`, recovery score states, `DeviceBasedRecoverySubpage.tsx`, `RecoveryFileSubpage.tsx` |
| 6 | Browser tab / installed app name | "Proton Drive", "Proton Account", "Proton Calendar" | "FSS Drive", "FSS", "FSS Calendar" | each app's `favicon.config.js` |

## Global sweep: "Proton" in Drive, Account and Calendar

Proton's copy names the product through constants (`${BRAND_NAME}`, `${DRIVE_APP_NAME}`, ...),
which read "Proton" unless `e2e/scripts/brand.mjs` ran (only with `BRAND_DOMAIN`). fss-parts sets
them in `packages/shared/lib/constants.ts` when `BRAND_NAME` is still `'Proton'`:

| Constant | Was | Now |
|---|---|---|
| `BRAND_NAME` | Proton | FSS |
| `*_APP_NAME` (`PROTON_APPS.X.name`) | Proton Drive, Proton Calendar, Proton Docs, ... | FSS Drive, FSS Calendar, FSS Docs, ... (`${BRAND_NAME} ${shortName}`) |
| `CONTACTS_APP_NAME`, `ACCOUNT_APP_NAME` | Proton Contacts, Proton Account | FSS Contacts, FSS Account (follow `BRAND_NAME`) |
| `VERIFY_APP_NAME` | Proton Verify | FSS Verify |

The message IDs keep the constant's name, so Proton's Arabic still applies, with "FSS" in it.
A scan of every `c(...).t` string under `applications/{drive,account,calendar}` and `packages`
(`/tmp`-style scan of 1,126 messages) found no message that spells "Proton" literally: all of
them go through the constants. So, with no other patch, these now read:

- Settings section header "Proton Drive" → "FSS Drive"; page titles "... - Proton Drive" → "... - FSS Drive".
- "Welcome to Proton Drive" (Drive's empty root and welcome dialog) → "Welcome to FSS Drive".
- "Share with Proton users", "Add the Proton accounts ...", "Not a Proton account" (Calendar sharing) → "FSS users", "FSS accounts", "Not a FSS account".
- "Create your Proton account" (sign-up) → "Create your FSS account".
- "Proton Account password" (password prompts) → "FSS Account password".
- "... by a user without a Proton account ..." (Drive signature details) → "... without a FSS account ...".
- "Enter your Proton Account email address or username." (forgot password) → "FSS Account".
- "To enable truly private search Proton Drive needs to index ..." → "FSS Drive".

Theme names were done by `ledger.mjs` ("Light", "Dark", "High contrast", "High contrast dark").

Left as they are, and why:
- Pages hidden by minimal.mjs (Mail, Pass, VPN, Lumo, payments, referral): not reachable.
- A branded build (`BRAND_DOMAIN`, `BRAND_NAME`): the brand wins; fss-parts' own copy still says FSS.

## Security-relevant changes

1. **"Stay signed in" starts unticked** (`screens/AutoScreen.tsx`, one line:
   `useStaySignedIn(showRememberCheckbox ? false : initialPersistentValue)`). Proton ticks it, so
   a sign-in on a shared computer stayed signed in after the browser closed. Only where the box is
   shown; where an app asks for it hidden (or a short-lived sign-in) the value stays Proton's.
   Side effect: going back from the password step to the username step unticks it again.
2. **Report dialog asks for less** (`ReportAbuseModalView.tsx`): the email and comment fields are
   not shown and the email check is off, because the server does not keep them
   (`internal/server/extras.go`, `reportAbuse`, logs category, share, link and volume only). The
   request itself is unchanged (the SDK still sends the same fields, empty). If the server starts
   keeping the comment, show the field again.
3. The data-collection switches are gone. They changed `Telemetry` / `CrashReports` in the user's
   settings, which the server stores and nothing reads; the reports themselves are dropped either
   way (claims below).

## Claims on screen, and where each is true

| Claim | Where | Code |
|---|---|---|
| Usage statistics go only to this server, which discards them | Data collection | `internal/server/account_settings.go` ("Bug reports and metrics are accepted and dropped"), `compat.go` (stats, crash and TLS reports dropped), `web_bootstrap.go` (client metrics dropped); the apps call only `/api` on their own host (`web/build.sh`, `--api /api`) |
| Crash reports are not sent anywhere; built without an error-reporting service | Data collection | `web/build.sh` `no_sentry` empties the Sentry DSN of every app and fails the build if one is left |
| No usage data goes to an outside company | Data collection | the two above; Drive's only outside request (desktop versions from proton.me) is gone from Computers and "Get the apps" here, and from the welcome dialog by `no-desktop-check.mjs` |
| Sign-ins and sharing changes are in the audit log, files by ID, names never | Data collection | `internal/server/audit.go` (`auth.login`, `drive.share_*`, `drive.public_link_*`; "IDs, never names: those are encrypted") |
| Files are encrypted on your device before they are uploaded | Sign-in footer | Proton's Drive client encrypts contents and names before upload (docs/architecture.md); the server stores ciphertext |
| The report goes to the administrators who run this server, with the file and the reason | Report dialog | `internal/server/extras.go` `reportAbuse` writes it to the server log (operator) |
| Seats come from the FSS provider | Users, seat-limit dialog | `internal/server/org_plan.go` (`MaxMembers` from the operator's plan settings) |
| Admins raise quota under Organization › Users | Storage states | `PUT /core/v4/members/{id}/quota` (audit `member.quota_change`), the Users page's edit dialog |
| No desktop or mobile app for this server | Computers, Apps dialog | docs/self-hosting.md ("their API host is compiled in"), docs/roadmap.md (Computers not built) |

## Not tested on screen

- The transfer manager's "Out of storage space" banner (FssStorageFullBanner) shows only when the
  server answers an upload with the quota error (SDK `ValidationError` 200002). The client checks
  the quota first and marks the row "Storage quota exceeded", so the banner could not be reached
  on the local rig. It builds and uses the same copy as the top banner, which was tested.

No claim about what administrators can or cannot see is made here (they can open managed
members' accounts; see the security review).
