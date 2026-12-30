# Administrator guide for your organization

This guide is for the people who run your company's drive: its **owner** and its
**administrators**. We host the service for you. Some steps only we can do, and the guide
says so where that is the case.

Your drive is **end-to-end encrypted**. File contents and file and folder names are
encrypted on your people's devices, before they reach us. Nobody at our end can read them,
and neither can you as an administrator, unless a file is shared with you. The admin pages
and the audit log show who did what, but never file names.

## Contents

1. [Your first sign-in](#1-your-first-sign-in)
2. [Adding and removing people](#2-adding-and-removing-people)
3. [Sharing policy](#3-sharing-policy)
4. [Watermarks](#4-watermarks)
5. [The audit log](#5-the-audit-log)
6. [Conversations](#6-conversations)
7. [Calendar](#7-calendar)
8. [Moving from your old drive](#8-moving-from-your-old-drive)
9. [Asking us](#9-asking-us)

---

## 1. Your first sign-in

You will receive three things from us:

| What | Where it is used |
| --- | --- |
| Your drive's address, `https://drive.<your name>.<our domain>` | Where everyone in your company works. |
| An invitation email (or a one-time password) | Your own Drive account. |
| A **temporary password** for your sign-in console | `https://sso.<our domain>/admin/<your realm>/console/`, where you manage who may sign in. |

Do these four steps once, in this order.

1. **Open the invitation email** and choose your password. The link works for 7 days. If
   you were given a one-time password instead, sign in with it, then change it under
   **Settings, Account and password**.
2. **Set up a recovery method.** Go to **Settings, Recovery** and set up a recovery phrase.
   Because your files are encrypted with your keys, we cannot recover them if you forget
   your password and have no recovery method.
3. **Set up the organization.** Settings asks you to finish setting up your organization:
   choose **Set up the organization** and enter your password. This creates your
   organization's key in your browser. We cannot do this step for you.
   **Until it is done, nobody from your company can join.**
4. **Sign in to your sign-in console** with the temporary password. You will be asked to
   choose your own password and to set up an authenticator app, such as Microsoft or
   Google Authenticator. This console is where your company's sign-in rules live.

Your company's sign-in is set up for your email domain (for example, `acme.com`). Everyone
with an address on it signs in through your company's sign-in page, with two-factor
authentication. As the organization's owner, you keep your own Drive password too. That
way you can always get in, even if the sign-in service is down.

## 2. Adding and removing people

Manage people in the Drive web app, under **Settings, Organization, Users**. Your
sign-in console follows automatically, so you rarely need to open it.

### If your company already has its own realm

If your people already sign in to your other apps with a realm we run for you in our Keycloak,
we attach that realm to Drive instead of making a new one. Then:

- **People are managed in the realm, not in Drive**, by our Keycloak team (or with the small
  tool they gave you). Once someone is in the realm, they get their own Drive the first time
  they sign in at `https://drive.<your name>.<our domain>`. Disabled or removed there, they are
  signed out of Drive within a minute. Drive's Users page never changes your realm.
- **Two-factor** and password rules are set in the realm too. For a lost password, ask the
  team that runs it.
- **Administrators:** if an admin group is set for you (such as `drive-admins`), everyone in
  that group becomes an administrator of your organization in Drive within a minute, and stops
  being one when they leave it. Being in the group means full Drive admin rights (people,
  policies, links, sign-in settings and the activity log), so keep it small. A new administrator still needs the organization's key: give it
  to them from **Settings, Organization, Users**, on their row. Your files are end-to-end
  encrypted, so we cannot give it for you.
- When we detach the realm, or your organization is closed, your realm and its users stay as
  they are. Only Drive's client is removed from it.

### Adding someone

Click **Add user** and enter their work address.

- **Address on your domain** (such as `sam@acme.com`): they receive an email from the
  sign-in service, with a link to choose their password and set up two-factor
  authentication. The link works for 7 days and ends in Drive. They appear in your list at
  once. Their encryption keys are created in their own browser the first time they sign in.
- **Address elsewhere:** they get an ordinary email invitation, also valid for 7 days.

Each person, and each invitation not yet accepted, takes one seat. If you run out of seats
or storage, ask us ([section 9](#9-asking-us)). You can give each person a storage quota
out of your organization's total.

People you invite are **private** by default: administrators cannot read their files or
sign in as them.

### Disabling someone (temporarily)

Click **Disable** on their row.

- They are signed out everywhere.
- Their account in your sign-in console is disabled too, so they cannot sign in again.

**Enable** reverses both.

### Removing someone (for good)

Click **Delete** on their row. You are asked for your password.

- They are removed from your sign-in console first, so they cannot come back as a new
  person. If the sign-in service cannot be reached at that moment, nothing is deleted and
  you see an error. Try again a little later.
- They are signed out everywhere and can no longer sign in.
- Their files are not deleted straight away. Before you remove someone, have them, or the
  person taking over their work, move or share what the company needs to keep. Files
  belong to the person, and only they can open them.

You cannot remove yourself or the organization's owner.

**Also through the console.** Disabling or deleting someone in the sign-in console works
too. Drive picks it up within a minute and signs them out.

### When your people sign in with your own identity provider

If your people sign in through your company's own provider (Microsoft Entra ID, Okta, Google
Workspace, ...) rather than a realm we run, Drive does not learn by itself that someone left.
Disabling them in your provider stops new sign-ins, but a session they already have open keeps
working until it ends: at most **24 hours** after they signed in, or **1 hour** after they
last had Drive open, unless you changed those limits.

When someone leaves, in this order:

1. **Disable them in Drive** (Users, **Disable** or **Delete**, above). This signs them out
   everywhere at once.
2. **Disable or remove them in your provider**, so they cannot sign in again.
3. If they had public links or shared files with outside people, check the sharing report.

To make step 1 automatic, turn on **SCIM** (Settings, Organization, Single sign-on): with it,
deactivating someone in your provider suspends them here and ends their sessions at once. If
you keep sessions longer than the default (session rules, in the organization admin guide,
section 8), SCIM is strongly recommended.

## 3. Sharing policy

Go to **Settings, Organization, Outside sharing**. This page needs the organization key
from step 3 of [section 1](#1-your-first-sign-in).

![The Outside sharing page](img/admin-outside-sharing.png)

**Who members can share with:**

| Setting | Members can share with |
| --- | --- |
| **Guests and linked organizations** (default) | Linked organizations, and anyone else as a **guest**. A guest gets a view-only account: they cannot upload, share or create links. |
| **Linked organizations only** | Members of organizations you have linked with. |
| **Nobody outside the organization** | Only your own people. |

Shares that your policy refuses are recorded in the audit log.

**Linked organizations.** If a partner company also uses this service, you can link the
two organizations:

1. Click **Create link code**. A code is valid once, for 7 days.
2. Give the code to their administrator. They enter it under **Link**.

Unlinking stops new shares. Existing shares stay.

**Guests.** The same page lists everyone who has a guest account through your
organization. **Remove** deletes the guest account and its access.

**Public links.** Your people can share a file by link. For each link, the person sharing
chooses:

- an expiry date, at most 90 days ahead;
- a password, if they want one;
- **email codes**, which restrict the link to named addresses. Whoever opens the link must
  enter a 6-digit code sent to one of those addresses. A forwarded link is then useless.

There is not yet a switch in the web app to turn public links off for the whole
organization. Ask us if you need that.

## 4. Watermarks

A watermark writes the viewer's name or address, the time and their network address
faintly across every file they open, download or print. It does not stop anyone from
reading a file they are allowed to read. But it makes a leaked screenshot or photo point
back to the person it was shown to, and it reminds that person of this while they look.

Set it under **Settings, Organization, Watermark**:

- **On or off**, and the text. You can use placeholders: `{email}`, `{name}`, `{date}`,
  `{time}`, `{ip}`, `{file}`.
- **Where it applies:** preview, download, print.
- **Also show it to the owner:** whether people see the watermark on their own files.
- **Lock:** stops anyone who shares a folder from turning the watermark off or replacing
  it for that folder.

![The organization's watermark settings](img/admin-watermark.png)

Without a lock, whoever manages a shared folder can give it its own watermark, or none.
They do this from the share dialog's **Watermark** button.

What gets a watermark:

- **Images and PDFs:** the watermark is stamped into the file itself, in previews and
  downloads.
- **Other files:** the watermark is drawn over the preview.
- **Office documents** downloaded from Drive keep their original form, without a
  watermark. Printing from the office editor is turned off while prints must carry a
  watermark.

Every view, download and print is recorded in the audit log ([section 5](#5-the-audit-log)).

## 5. The audit log

Go to **Settings, Organization, Activity monitor**. The log is always on, holds only your
organization, and cannot be erased or turned off.

- **Organization tab:** what was done to people, sharing and settings, including anything
  we changed for you. Filter by event type, person, text and dates.
- **Accounts tab:** sign-ins and security changes of the people you choose.
- **Download:** a CSV with time, user, event, details and network address, up to 10,000
  rows.

Events are kept for a year. Each event says who acted, when, from which network address,
and on which item. Items appear as IDs, never as file names.

![The Activity monitor, with watermark events](img/admin-activity-monitor.png)

> **If you don't see Activity monitor in your sidebar**, ask us. This is a known issue with
> our current web build, and we can send you an export in the meantime.

Each person also has an **Activity** page in Drive. It shows what happened to their own
files and to files shared with them, and can email them about it.

## 6. Conversations

**Conversations** is your company's encrypted team chat. Open it with the chat button in
Drive's top bar. Nobody signs in to it separately: it uses the person's Drive account.

- **Your workspace is created for you.** Your organization gets its own space and a
  `#general` room, with everyone in it. New people are added, and people who leave are
  removed, automatically.
- **Only your people.** The people list shows your colleagues and nobody from other
  organizations.
- **Starting a conversation from Contacts.** In Drive's Contacts, **Message in
  Conversations** opens a direct conversation with that colleague.
- **Rooms, direct messages, threads, reactions and files** are all end-to-end encrypted.
- **No separate recovery key.** Unlocking Drive also unlocks your chat history.
- **Notifications:** Drive asks once, with a "Turn on notifications" bar on the chat page.

**Good to know when someone leaves.** Removing a person takes them out of your workspace
and `#general`. But a browser where they are still signed in to Conversations can keep
showing their direct conversations until we close their chat account. When someone
leaves on bad terms, tell us so we can cut off their chat at once.

## 7. Calendar

Calendar is at `https://calendar.<your name>.<our domain>`, or through the app switcher. It
is the same encrypted calendar as Proton's.

- **Sharing a calendar:** you can share with people in your organization, in linked
  organizations, and personal accounts on this service, within your sharing policy. Guests
  cannot share calendars.
- **Inviting a colleague to an event:** the event appears in their calendar straight away,
  and their reply shows on yours.
- **Inviting someone outside:** they receive an email invitation.
- **Not available:** booking pages.

## 8. Moving from your old drive

If your company used another drive before (Nextcloud), each person can bring their own
files over. Nothing needs to be done for the whole company at once.

- **The first time** someone opens Drive, it offers to **Move my files** from their old
  drive. They can also start it later from **Move from old cloud** in the sidebar.
- **They sign in to the old drive** in the window that opens, as they always do.
- **Their browser copies everything** into **My files**, in the same folders, encrypting
  each file on the way.
- **Shares are made again:**
  - people they had shared with are invited again;
  - public links without a password are made again, valid at most 90 days;
  - password-protected links and group shares are listed, for them to make again by hand.
- **Keep the tab open** until it finishes. If the tab closes, the move carries on at their
  next visit. Running it again copies only what is missing or changed.
- **The old drive is not changed.** At the end, the access the move used is removed.

![Moving files from the old drive](img/admin-move-old-drive.png)

Tips for a smooth move:

- **Tell people the date** and send them this section.
- **Ask everyone to set up a recovery phrase first.** Drive asks too, before the move
  starts.
- **Big libraries take a while** on slow connections. People can pause and continue.
- **If the old drive is only reachable on your office network or a VPN**, tell us. We can
  set the service up to reach it.

## 9. Asking us

Contact us for:

- more seats or storage;
- a second admin for the sign-in console, or a reset if you lost access to it;
- using your own domain (such as `drive.acme.com`) instead of ours;
- turning two-factor authentication on or off for new people;
- turning public links off for the whole company;
- cutting off someone's chat access at once;
- an export of your audit log, while the Activity monitor issue in
  [section 5](#5-the-audit-log) is open;
- leaving the service.

**If you leave the service,** we agree a last day with you. Files are encrypted with your
keys, so your people download them themselves before that day. After the last day and an
agreed grace period, we delete your organization, its people, its files and your sign-in
console. Copies in our backups expire on their usual schedule.
