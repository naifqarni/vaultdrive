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
| `calendar_settings` | each member's settings for a calendar (default duration and notifications, busy). A new member starts with the web client's default reminders (`DEFAULT_PART_DAY_NOTIFICATIONS`, `DEFAULT_FULL_DAY_NOTIFICATIONS`): a device and an email reminder 15 minutes before a timed event and 15 hours before a full-day one, which the client applies only when the field is missing. Holidays calendars keep what the client sends when joining, and no part-day reminders. Rows made before migration `20261225113933_calendar_default_notifications.sql` keep what they hold: a stored `[]` cannot be told apart from a member who removed every reminder |
| `calendar_user_settings` | the account's Calendar settings, as changes over the defaults |
| `calendar_events` | encrypted event cards, with the cleartext the server needs to answer queries: start, end, time zones, full day, RRULE, recurrence ID, exdates, UID |
| `calendar_model_events` | each calendar's own event loop (`modelevents`) |
| `calendar_invitations` | invitations to share a calendar with an address hosted here (migration `20261211010000_calendar_sharing.sql`): the invitee's copy of the passphrase, permissions, status (pending, accepted, declined) and expiry |
| `calendar_event_personal` | each member's own reminders and colour for an event (the personal part), set when they create or edit it or through `personal`; on a shared calendar what one person sets changes it for them alone. A member without a row sees the event's own `notifications` and `color` columns, which only events saved before this table hold (migration `20261211083240_calendar_event_personal.sql`) |
| `calendar_event_attendees`, `calendar_shared_events` | an event's attendees and their answers (token, status, answer time, comment), once per `SharedEventID` so that every copy shows them, and which row is the organizer's copy (migration `20261211020000_calendar_attendees.sql`) |
| `calendar_held_invites` | event invitations waiting for an attendee who has no calendar yet (migration `20261225163000_calendar_held_invites.sql`): shared event, attendee address, key packet, sender, expiry; see "Invitations held for a first calendar" |

Changes to calendars, members and the Calendar user settings travel on the
account event loop (`core/v4|v5/events`, fields `Calendars`,
`CalendarMembers`, `CalendarUserSettings`) as user events of kinds 10 to 12.
Changes inside a calendar (events, keys, settings, alarms, links) travel on
the calendar's own loop.

### Alarms on the calendar loop

The web client fetches each calendar's device reminders once for the next
two days (`GET /calendar/v1/{id}/alarms`, computed from the events,
`calendar_busy.go`) and then updates that cache only from the
`CalendarAlarms` entries of the calendar loop
(`useCalendarAlarmsEventListener`). So every write that can change alarms
(`events/sync` creations, edits and deletions, `personal`, invitation copies
made, updated or deleted by the organizer's changes,
`attendee_delete_single_edit`, a subscription sync that changed something,
and new default reminders in `PUT .../settings`) compares the near-term
alarms it touches (now to two days and 15 minutes ahead, at most 100 per
member and write) before and after, and writes a DELETE entry
`{ID, Action: 0}` for each alarm that went away and a CREATE entry
`{ID, Action: 1, Alarm: {ID, CalendarID, Occurrence, Trigger, Action, EventID, MemberID}}`
for each new one, with the IDs `GET .../alarms` gives
(`internal/server/calendar_alarm_events.go`). A rescheduled event thus stops
firing at its old time. Alarms are a member's own (their defaults, personal
part and primary time zone), so each entry is stored with its member and
sent only to that member, and only for the member `GET .../alarms` answers
for (the user's member with the most rights). Not sent: alarms that move
because the user changed their primary time zone (the client's cache is
refilled within two days), and anything for a deleted calendar or a member
who left (the account loop removes the whole calendar).

The entries are bounded: one write makes at most 20 alarm entries per
member and 400 in all (with more members than 20 each allows, each member
with changes gets an equal share, at least one), keeping each member's
soonest-firing changes. The web client has no signal that reloads its alarm
cache (it refetches a calendar's alarms only when the two-day cache runs
out, or on a reload, and the loop's `Refresh` is not read for alarms), so
changes past the bound reach the client at that refetch; the reminders
about to fire are the ones kept current. The loop query leaves out other
members' entries (`member_id` is `''` or one of the caller's members), so
they never take up the caller's page, and on the last page the cursor moves
to the calendar's newest entry. Personal reminders are read per member.

## Who serves what

| File | Routes |
|---|---|
| `internal/server/calendar.go` | shared helpers: permission bits, the member check (`ctx.calendarMember`), member JSON, the two event loops' writers, hooks |
| `internal/server/calendar_core.go` (and `calendar_core_tz.go`) | `GET/POST /calendar/v1`, `GET/DELETE /calendar/v1/{id}`, keys, passphrases, key reset and reactivation, `calendar/v2/{id}/bootstrap`, the caller's settings and own member, user settings, time zones, booking pages |
| `internal/server/calendar_events.go` | events list, get, count, ids, `events/sync`, recurrence, `modelevents`, `calendar/v6/events` |
| `internal/server/calendar_sharing.go` | members of a calendar other than the owner, and invitations (`members`, `invitations`, accept, reject). Who may be invited follows Drive sharing: same organization, linked organizations, or personal accounts, within both sharing policies; guests do not share |
| `internal/server/calendar_attendees.go` | attendees and invitations between accounts (`events/{id}/attendees`, `upgrade`, `attendee_delete_single_edit`, `personal`, `GET /calendar/v1/events`, `core/v4/addresses/canonical`); see below |
| `internal/server/calendar_collab.go` | members (other than the owner's creation), invitations, attendees and invites, subscriptions, busy schedules, alarms, holidays directory, video conferences |
| `internal/server/calendar_links.go` | public links (`urls`) and their ICS feeds |
| `internal/server/calendar_subscriptions.go` | calendars subscribed by URL: validation, status, the sync worker |
| `internal/server/calendar_holidays.go`, `calendar_holidays_data.go` | holidays calendars: the directory, joining, the computed holidays |

`events/sync` calls `calendarSyncHooks` so that attendee and invitation code
can act inside its transaction, and deleting a calendar calls
`calendarDeleteHooks` so that tables added by `calendar_collab.go` are
emptied too.

## Attendees and invitations

`internal/server/calendar_attendees.go` serves invitations between accounts
of this server (Proton-to-Proton invites). When the organizer's
`events/sync` operation names `AddedProtonAttendees` ({Email,
AddressKeyPacket}), each attendee whose address is hosted here and
reachable from the organizer (the calendar sharing rule: same organization,
linked organizations, personal accounts; not guests) gets a copy of the
event in their default calendar (`DefaultCalendarID`, else their first
personal calendar; for a single edit, the calendar holding their copy of
the series): same `SharedEventID` and cards, `AddressKeyPacket` and
`AddressID` set, `IsProtonProtonInvite` 1, `IsOrganizer` 0. Others got the
email (`mail_send.go` drops hosted recipients) and are skipped. An attendee
who has no calendar yet (never opened Calendar) gets the invitation held
(see "Invitations held for a first calendar" below). Later
updates of the organizer's copy are copied to the invitations;
`RemovedAttendeeAddresses`, the organizer's deletion and the deletion of the
organizer's calendar delete them. Moving the event to another calendar
(linked copy, then deletion) keeps them.

The `Attendees` of the organizer's sync ({Token, Status, Comment}) are kept
per shared event and shown as `AttendeesInfo` (100 a page, `MoreAttendees`,
`GET .../events/{id}/attendees?Page=`). An attendee answers with
`PUT .../attendees/{attendeeID}` from their copy: the server checks that
the token is SHA-1 of the UID and one of the caller's addresses (lowercase,
as `GET core/v4/addresses/canonical` gives it), or that the caller may
write to the organizer's calendar. Their answer survives the organizer's
later non-breaking syncs; `IsBreakingChange` resets it. Also served:
`upgrade` (the invitation re-encrypted to the calendar key),
`attendee_delete_single_edit`, `personal` (the caller's own notifications and colour) and
`GET /calendar/v1/events?UID=` across the caller's calendars.

### Invitations held for a first calendar

Proton delivers every invitation as email (iMIP, RFC 6047: an ICS in the
attendee's mailbox), so an attendee who has not set up Calendar finds it
in Mail later. This server has no mailbox, and an attendee hosted here who
never opened Calendar has no calendar to put the copy in. Their invitation
is held instead (`internal/server/calendar_held_invites.go`, table
`calendar_held_invites`, migration `20261225163000_calendar_held_invites.sql`)
and delivered when they set up their first calendar
(`POST /calendar/v1/{id}/keys`, which the app calls the first time Calendar
opens), as the organizer's event is then. Meanwhile the organizer's
attendee list shows them as not answered, as for any invitation.

A held invitation is another user's input, so it holds no event content:
only the shared event, the attendee's address and the session key packet
the organizer's app encrypted to that address (the server cannot read it;
the copy delivered later is the same as one delivered at once). It is made
only when the organizer may reach the attendee (the sharing rule above),
and that is checked again at delivery, with the address and the event,
which must still list the attendee (their token). Limits: 2000 waiting per
sender (the sync operation is refused beyond it, with a message), 500 per
attendee and 50 per sender and attendee (beyond those the event saves and
the invitation is not held: refusing would let one sender block everyone's
invitations to an attendee, and would tell that the attendee has an
account with no calendar), a 4 KiB key packet, 180 days (`RunGC` prunes
older ones). Removing the
attendee, deleting the event or its calendar, the attendee leaving the
organization (for invitations from colleagues) or being deleted drops it.
When mail can reach the attendee's address (another domain, with SMTP
set up), they are told by email (`calendar_invitation_waiting`, English or
Arabic, at most one a day to an address, sent to the address as stored)
that an invitation from the organizer waits in Calendar; the email names
only the organizer, since the event is encrypted.

## Keys, reset and reactivation

A calendar has one active passphrase (flags 1) and one primary key (flags 3)
at a time. After a password reset that lost the address keys, the client
resets the calendars the user owns (`POST /calendar/v1/keys/reset`): each
gets a new passphrase and key, the old ones stay inactive (flags 0), the
owner's member is active again and every other member gets LOST_ACCESS (16),
which the client shows as "Calendar sharing was disabled". The same call
cleans up: the caller's members of other people's calendars with
LOST_ACCESS are removed. An inactive key can be reactivated
(`PUT /calendar/v1/{id}/keys/{keyID}`) with the same key locked with the
active passphrase; when none is left, UPDATE_PASSPHRASE (2) is cleared.
Nothing on this server sets RESET_NEEDED (4) or UPDATE_PASSPHRASE yet:
no account flow here loses address keys.

`GET /calendar/v1?ReturnFlags=0`, which the Calendar app uses to start
faster, lists members without their `Flags`; the app reads them from each
calendar's bootstrap (`calendar/v2/{id}/bootstrap`), whose `Members` are the
caller's own members, the one with the most rights first.

Removing a member goes through `deleteCalendarMemberRows`, which calls
`calendarMemberDeleteHooks` first for tables keyed by member.
`PUT /calendar/v1/{id}/members/{memberID}` serves the caller's own member
(name, description, colour, display, priority, which any member may
change) and hands other members to `calendarUpdateOtherMember`, which
`calendar_collab.go` sets.

## Time zones

`GET /calendar/v1/timezones` answers the client's own list of supported
zones (`FALLBACK_ALLOWED_SUPPORTED_TIMEZONES_LIST`), less any that Go's
time zone database does not know. `GET /calendar/v1/vtimezones` describes
up to ten zones as VTIMEZONE components built from Go's database (embedded
with `time/tzdata`): a zone's current yearly rules as a STANDARD and a
DAYLIGHT component with an RRULE from 1970, its fixed offset when it no
longer changes, or the changes of the next five years as RDATEs when they
follow no yearly rule (Morocco).

## Booking pages

Not offered. The Unleash toggle `CalendarBookingsDisabled` is on, so the
apps hide them; `GET /calendar/v1/booking` lists none, creating one is
refused, and the other booking routes answer "not found"
(`docs/inventory/refused.txt`). `booking/{bookingUID}` has the shape of the
per-calendar routes (`{calendarID}/settings`), which Go's router cannot
tell apart, so `calendar_core.go` registers `GET|PUT|DELETE
/calendar/v1/{a}/{b}` through `dispatch` for it: other files must not
register that pattern, and their `{calendarID}/...` routes, more specific,
still win.

## Public links

"Share with anyone" in a calendar's settings (`internal/server/calendar_links.go`,
migration `20261211160737_calendar_urls.sql`): up to five links per personal
calendar, listed, labelled and deleted by its administrators
(`GET|POST /calendar/v1/{id}/urls`, `PUT|DELETE .../urls/{urlID}`), and
announced on the calendar's loop as `CalendarURL`.

The client makes each link's secrets. The cache key that names a link is
kept as a salted SHA-256 and encrypted to the calendar key; a full link
also stores the calendar passphrase XORed with a passphrase key that only
the URL carries. The feed, `GET /calendar/v1/url/{urlID}/calendar.ics?CacheKey=&PassphraseKey=`,
needs no session: it checks the cache key, and for a full link recovers the
passphrase, unlocks the calendar keys, decrypts the events and serves them
as iCalendar (with participants, as the link dialog says; Proton's own
`X-PM-` properties and parameters are left out), with a VTIMEZONE per zone
used. Nothing it decrypts is kept. A limited link serves each event's
cleartext times only, as "Busy". A wrong key, a deleted link or a
passphrase replaced by a key reset answers 404. Go's router cannot hold
the feed's path next to `{calendarID}/events/{eventID}`, so `serve()`
routes it before the router.

Proton writes the links to `calendar.proton.me`; `web/scripts/minimal.mjs`
points them at the host of the app that shows them.

## Share invitation emails

Sharing a calendar with someone whose address receives mail (one not on
the server's own domain) queues an email (`calendar_share_invitation` in
the outbox) with the link the Calendar app opens the invitation from:
`calendar.<domain>/share?CalendarID=&InvitationID=`.

## Subscriptions

"Add calendar from URL" (`internal/server/calendar_subscriptions.go`,
migration `20261211170737_calendar_subscriptions.sql`). The app checks the
address (`POST /calendar/v1/subscription/validate`: download, and parse in
mode 1), creates the calendar with its `URL` (`POST /calendar/v1`, type 1;
`webcal://` becomes `https://`) and sets up its key as for any calendar.
The server then fetches the feed at once, and every three hours after
(every hour after a failure) from `RunCalendarSubscriptions`, which claims
each due calendar with a compare-and-set so nodes never sync one twice.

Each VEVENT becomes an event written as the app writes its own: the times
(UID, DTSTAMP, DTSTART, DTEND, RECURRENCE-ID, RRULE, EXDATE, SEQUENCE) in a
cleartext card (`CALENDAR_CARD_TYPE.CLEAR_TEXT`, which the app reads without
looking for a signature), the title, description, place and creation time
encrypted to the calendar's primary key (`ENCRYPTED`), STATUS and TRANSP in
a cleartext calendar card. DURATION becomes DTEND; a TZID is written by its
IANA name (found in Mozilla-style paths, `(UTC+01:00) Europe/Paris` names
and the common Windows names), and an unknown one is read as UTC. Alarms,
attendees and anything the server cannot read are left out. A sync rewrites
only what changed, keeping each event's ID (`calendar_subscription_events`
maps UID and RECURRENCE-ID to it), and re-encrypts everything after the
calendar key changes. `GET /calendar/v1/{id}/subscription` and the loop's
`CalendarSubscriptions` give the status (`CALENDAR_SUBSCRIPTION_STATUS`: 0,
or 2 for a feed that is not iCalendar, 6 over 10 MiB or 5,000 events, 20 to
26 for HTTP failures); a failed fetch keeps the events.

Feeds are fetched from public addresses only: loopback, private,
link-local and carrier-grade NAT addresses are refused on the address
actually dialled. `VAULTDRIVE_CALENDAR_FETCH_PRIVATE=1`
(`-calendar-fetch-private`) lifts that for a LAN. A public link of this
server (`.../calendar/v1/url/{id}/calendar.ics`) is read in process instead.
Validation is limited to 20 addresses per user every 10 minutes, at most 8
feeds are downloaded at once server-wide, a feed fetched over https may not
redirect to http, and calendars of suspended accounts are not synced.

## Holidays

"Add public holidays" (`internal/server/calendar_holidays.go`, the generated
`calendar_holidays_data.go`, migration `20261211180737_calendar_holidays.sql`).
Proton publishes one holidays calendar per country and language; here each
account that adds one gets a calendar of its own (type 2,
`CALENDAR_TYPE.HOLIDAYS`, which never makes the user busy) that the server
keeps filled through the subscription sync above, from holidays it computes
for the previous year, this one and the next two: 48 countries from
`github.com/rickar/cal/v2`, and Saudi Arabia (Arabic and English) from
Umm al-Qura dates (`github.com/hablullah/go-hijri`).

`GET /calendar/v1/directory?Type=2` is the caller's own list: a country they
have added carries their calendar's ID, any other an offer kept in
`calendar_holiday_offers` (the ID the calendar will have, a passphrase, and
the session key the passphrase is encrypted with), so the app's join request
matches what the server expects. `POST /calendar/v1/{id}/invitations/{addressID}/join`
brings that session key encrypted to the caller's address key and their
signature of the passphrase; the server makes the calendar, an x25519 key
locked with the passphrase, and the caller's copy of the passphrase. The
caller owns the calendar, so the app removes it with
`DELETE /calendar/v1/{id}`; `DELETE /calendar/v1/{id}/managed` also works,
for holidays calendars only. Other directory types are empty.

## Limits

An account may own 25 calendars, subscribed ones included. Calendar names
(100) and descriptions (255) are counted in characters, at creation and when
a member edits theirs, as the app counts them (it shortens a URL used
as a name to 100 with an ellipsis).

## Invitations to people outside the server

Invitations, replies and cancellations that Proton Calendar sends to
addresses outside this server go out through the mail relay
(`POST /mail/v4/messages/send/direct`, `internal/server/mail_send.go`). When
the user's address is on the relay's own domain (the domain of
`VAULTDRIVE_SMTP_FROM`), the message is from the user's address. Otherwise
it is from the relay's address as "Alice via FSS" (the brand name), with
`Reply-To` set to the user: the relay can only pass SPF, DKIM and DMARC for
its own domain, and a From on the user's domain would be rejected or put in
spam by most receivers. The invitation's ORGANIZER stays the user, so
calendar answers (iMIP replies) still go to them.
