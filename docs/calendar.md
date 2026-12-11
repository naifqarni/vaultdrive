# Calendar

vaultdrive serves Proton Calendar's web client (applications/calendar in
ProtonMail/WebClients, at the commit in `e2e/webclients.lock`) the same way it
serves Drive: every route the client calls is listed in
`docs/inventory/web-calendar-api.txt` and counted in the coverage table under
"Calendar web" and the "Calendar" area.

## What the server stores

The client encrypts everything that is private, and the server keeps it as
sent (migration `20261210234500_calendar_core.sql`):

| Table | Holds |
|---|---|
| `calendars` | one row per calendar: owner and type (personal, subscribed, holidays) |
| `calendar_members` | who has the calendar, through which address, with which permissions; each member's own name, colour, display and priority. The owner is the first member, with permissions 127 |
| `calendar_passphrases`, `calendar_member_passphrases` | the calendar passphrase, one encrypted copy per member (the client sends key and data packets, the server joins them into an armored message) |
| `calendar_keys` | the calendar's private keys, locked with the passphrase |
| `calendar_settings` | each member's settings for a calendar (default duration and notifications, busy) |
| `calendar_user_settings` | the account's Calendar settings, as changes over the defaults |
| `calendar_events` | encrypted event cards, with the cleartext the server needs to answer queries: start, end, time zones, full day, RRULE, recurrence ID, exdates, UID |
| `calendar_model_events` | each calendar's own event loop (`modelevents`) |

Changes to calendars, members and the Calendar user settings travel on the
account event loop (`core/v4|v5/events`, fields `Calendars`,
`CalendarMembers`, `CalendarUserSettings`) as user events of kinds 10 to 12.
Changes inside a calendar (events, keys, settings, alarms, links) travel on
the calendar's own loop.

## Who serves what

| File | Routes |
|---|---|
| `internal/server/calendar.go` | shared helpers: permission bits, the member check (`ctx.calendarMember`), member JSON, the two event loops' writers, hooks |
| `internal/server/calendar_core.go` | `GET/POST /calendar/v1`, `GET/DELETE /calendar/v1/{id}`, keys, passphrases, `calendar/v2/{id}/bootstrap`, settings, user settings, time zones, booking pages |
| `internal/server/calendar_events.go` | events list, get, count, ids, `events/sync`, recurrence, `modelevents`, `calendar/v6/events` |
| `internal/server/calendar_collab.go` | members (other than the owner's creation), invitations, attendees and invites, public links, subscriptions, busy schedules, alarms, holidays directory, video conferences |

`events/sync` calls `calendarSyncHooks` so that attendee and invitation code
can act inside its transaction, and deleting a calendar calls
`calendarDeleteHooks` so that tables added by `calendar_collab.go` are
emptied too.

## Limits

An account may own 25 calendars. Subscribing to a calendar by URL is not
offered yet: `POST /calendar/v1` with a `URL` is refused.
