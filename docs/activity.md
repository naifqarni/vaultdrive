# Activity

Drive has an Activity page: who uploaded, changed, renamed, moved, copied, trashed, restored, deleted, shared or unshared which file or folder, and when. It covers your own files and everything shared with you, and it can email you about it. It is modelled on Nextcloud's Activity app and adapted to end-to-end encryption.

Proton's apps have no such view and no such route, so this is a vaultdrive addition: three routes on the server and one page in the Drive web app. The other clients are unaffected.

## What you see

- **The stream**, newest first, grouped by day, a page of 50 at a time. Each entry names the person, the action and the item, and the item opens in Drive when you click it.
- **Filters**, as in Nextcloud's sidebar: all activities, by you, by others, file changes, sharing and public links.
- **Settings** (the gear): for each kind of activity, whether it shows in the stream and whether it is emailed; how often emails go out (as soon as possible, hourly, daily or weekly); whether your own actions are listed in the stream, and whether they are emailed.

Who sees what:

- The owner of a drive sees everything that happens in it, whoever did it.
- A person something was shared with sees what happens inside the shared file or folder while they still have access. For an item that was deleted or moved out since, they see it if they can still reach the folder it was in.
- The person invited to a share, or removed from one, sees that entry even without access.

## Kinds of activity

| Kind | Actions | Stream | Email |
|---|---|---|---|
| File changes (`file_changed`) | folder created, file uploaded, file changed (a new revision), earlier version restored, renamed, moved, copied, trashed, restored from the trash, deleted permanently | on | off |
| Sharing (`shared`) | shared with someone, someone joined, someone removed or left, sharing stopped | on | off |
| Public links (`public_links`) | public link created or deleted | on | off |

The defaults follow Nextcloud's: everything in the stream, nothing emailed until you choose, hourly emails once you do, your own actions listed in the stream but not emailed.

## What differs from Nextcloud, and why

- **No names on the server or in emails.** File and folder names are encrypted by the apps, so the server records IDs only. The page decrypts names in the browser, like every other Drive view. Emails can't name the item: they say "alice uploaded a file" and link to the Activity page. A deleted item can't be decrypted any more, so it shows as "a deleted file".
- **No push notifications column.** Nextcloud's settings have Mail and Push columns. Drive has no notification bell, so the second column is the stream, as in older Nextcloud versions.
- **No favorites, comments, calendar or security kinds.** Drive has no favorites; account security events are in the audit log (`docs/admin.md`).
- **Invitations are not emailed twice.** The person invited already gets the invitation email, so the activity email leaves that entry out.
- **Where emails go.** The recovery and notification email of your account settings, or else your first address that receives mail. Addresses on the server's own domain receive no mail. Without SMTP (`VAULTDRIVE_SMTP_HOST`), the email settings are greyed out.
- **The first email starts from when you turn emails on**, not with everything that happened before.

## API

All three need a signed-in session.

`GET /drive/v2/activity`

| Parameter | Meaning |
|---|---|
| `PageSize` | Entries per page, 50 by default, at most 150. |
| `AnchorID` | Continue after the previous page: its `AnchorID`. |
| `Filter` | `all` (default), `self`, `others`, `file_changed`, `shared` or `public_links`. |
| `VolumeID` | Only this volume. |
| `LinkID` | Only this item: its history. The stream settings do not apply to it. |

```json
{
  "Code": 1000,
  "Activities": [{
    "ID": "42", "Time": 1765370000, "Action": "move", "Type": "file_changed",
    "VolumeID": "...", "LinkID": "...", "LinkType": 2, "ParentLinkID": "...", "FromParentLinkID": "...",
    "Actor": {"DisplayName": "Alice", "Email": "alice@example.com"},
    "IsSelf": false, "IsTarget": false, "Detail": ""
  }],
  "More": true,
  "AnchorID": "17"
}
```

`Actor` is null for a visitor of a public link. `Detail` is the email of the person invited or removed. `IsTarget` is true when that person is you.

`GET /drive/v2/activity/settings` and `PUT /drive/v2/activity/settings`

```json
{
  "Settings": {
    "Types": [{"Type": "file_changed", "Stream": true, "Email": false}, ...],
    "EmailBatch": 0,
    "Self": true,
    "SelfEmail": false,
    "EmailAvailable": true,
    "EmailAddress": "alice@example.com"
  }
}
```

`EmailBatch` is 0 hourly, 1 daily, 2 weekly, 3 as soon as possible (Nextcloud's numbers). A `PUT` changes only the fields it sends; `EmailAvailable` and `EmailAddress` are read-only.

## How it works

- Each change writes one row to `activity` in the same transaction as the change, so a change that is rolled back leaves no entry (`internal/server/activity.go`).
- The mailer runs every minute (`internal/server/activity_mail.go`). For each user with an emailed kind, it reads their feed after the last entry it mailed; when the oldest new entry is older than the user's interval, it sends one email of up to 200 entries. It moves the user's position with a compare-and-set before sending, so several server instances never send the same email.
- Entries are kept as long as the drive. Deleting an account deletes its drive's entries and its settings.
