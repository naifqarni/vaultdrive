-- Proton Calendar, core (docs/calendar.md).
--
-- Everything the client encrypts is stored as the client sent it: the
-- calendar's private keys (locked with the calendar passphrase), each
-- member's copy of that passphrase (encrypted to the member's address key),
-- and the event cards. The server sees only what Proton's server sees:
-- times, time zones, RRULE, UID and the flags it needs to answer queries.
--
-- calendars: one per calendar. type: 0 personal, 1 subscribed (by URL),
-- 2 holidays. owner_user_id is the account that created it.
CREATE TABLE IF NOT EXISTS calendars(
  id TEXT PRIMARY KEY,
  owner_user_id TEXT NOT NULL REFERENCES users(id),
  type INTEGER NOT NULL DEFAULT 0,
  created INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS calendars_owner ON calendars(owner_user_id);

-- calendar_members: who sees a calendar, through which address, and how.
-- The owner is the first member (permissions 127, MEMBER_PERMISSIONS.OWNS).
-- name, description, color, display and priority are the member's own view
-- of the calendar. flags are CALENDAR_FLAGS (1 active, 8 setup not done).
CREATE TABLE IF NOT EXISTS calendar_members(
  id TEXT PRIMARY KEY,
  calendar_id TEXT NOT NULL REFERENCES calendars(id) ON DELETE CASCADE,
  user_id TEXT NOT NULL REFERENCES users(id),
  address_id TEXT NOT NULL REFERENCES addresses(id),
  email TEXT NOT NULL,
  permissions INTEGER NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '',
  color TEXT NOT NULL DEFAULT '',
  display INTEGER NOT NULL DEFAULT 1,
  priority INTEGER NOT NULL DEFAULT 0,
  flags INTEGER NOT NULL DEFAULT 1,
  created INTEGER NOT NULL,
  UNIQUE(calendar_id, address_id)
);
CREATE INDEX IF NOT EXISTS calendar_members_user ON calendar_members(user_id);

-- calendar_passphrases: the calendar's passphrases. A reset adds a new one;
-- keys name the passphrase that locks them. flags are CALENDAR_FLAGS.
CREATE TABLE IF NOT EXISTS calendar_passphrases(
  id TEXT PRIMARY KEY,
  calendar_id TEXT NOT NULL REFERENCES calendars(id) ON DELETE CASCADE,
  flags INTEGER NOT NULL DEFAULT 1,
  created INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS calendar_passphrases_calendar ON calendar_passphrases(calendar_id);

-- calendar_member_passphrases: each member's copy of a passphrase,
-- encrypted to their address key, with the sharer's signature.
CREATE TABLE IF NOT EXISTS calendar_member_passphrases(
  passphrase_id TEXT NOT NULL REFERENCES calendar_passphrases(id) ON DELETE CASCADE,
  member_id TEXT NOT NULL REFERENCES calendar_members(id) ON DELETE CASCADE,
  passphrase TEXT NOT NULL,
  signature TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(passphrase_id, member_id)
);

-- calendar_keys: the calendar's private keys. flags are CalendarKeyFlags
-- (0 inactive, 1 active, 2 primary; active primary is 3).
CREATE TABLE IF NOT EXISTS calendar_keys(
  id TEXT PRIMARY KEY,
  calendar_id TEXT NOT NULL REFERENCES calendars(id) ON DELETE CASCADE,
  passphrase_id TEXT NOT NULL REFERENCES calendar_passphrases(id),
  private_key TEXT NOT NULL,
  flags INTEGER NOT NULL,
  created INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS calendar_keys_calendar ON calendar_keys(calendar_id);

-- calendar_settings: a member's settings for one calendar (CalendarSettings).
-- The notification lists are JSON arrays of {Type, Trigger}.
CREATE TABLE IF NOT EXISTS calendar_settings(
  id TEXT PRIMARY KEY,
  member_id TEXT NOT NULL UNIQUE REFERENCES calendar_members(id) ON DELETE CASCADE,
  calendar_id TEXT NOT NULL REFERENCES calendars(id) ON DELETE CASCADE,
  default_event_duration INTEGER NOT NULL DEFAULT 60,
  default_part_day_notifications TEXT NOT NULL DEFAULT '[]',
  default_full_day_notifications TEXT NOT NULL DEFAULT '[]',
  makes_user_busy INTEGER NOT NULL DEFAULT 1
);

-- calendar_user_settings: the account's Calendar settings
-- (CalendarUserSettings), as a JSON object over the defaults.
CREATE TABLE IF NOT EXISTS calendar_user_settings(
  user_id TEXT PRIMARY KEY REFERENCES users(id),
  settings TEXT NOT NULL DEFAULT '{}'
);

-- calendar_events: one row per event (or per single edit of a recurring
-- event, which shares the UID and has recurrence_id). The *_cards columns
-- are the JSON arrays of encrypted or signed cards ({Type, Data, Signature,
-- Author}) as the client sent them. shared_event_id joins the copies of one
-- event in several calendars (an invitee's copy of an organizer's event).
-- address_key_packet and address_id carry an invitation's copy encrypted to
-- an attendee's address (attendees and invitations: calendar_collab.go).
-- exdates is a JSON array of Unix times. series_end is the end of the last
-- occurrence of a recurring event, NULL when it repeats forever; the window
-- queries use it.
CREATE TABLE IF NOT EXISTS calendar_events(
  id TEXT PRIMARY KEY,
  calendar_id TEXT NOT NULL REFERENCES calendars(id) ON DELETE CASCADE,
  shared_event_id TEXT NOT NULL,
  uid TEXT NOT NULL,
  author TEXT NOT NULL DEFAULT '',
  permissions INTEGER NOT NULL DEFAULT 1,
  is_organizer INTEGER NOT NULL DEFAULT 1,
  is_proton_proton_invite INTEGER NOT NULL DEFAULT 0,
  is_personal_single_edit INTEGER NOT NULL DEFAULT 0,
  start_time INTEGER NOT NULL,
  start_timezone TEXT NOT NULL DEFAULT 'UTC',
  end_time INTEGER NOT NULL,
  end_timezone TEXT NOT NULL DEFAULT 'UTC',
  full_day INTEGER NOT NULL DEFAULT 0,
  rrule TEXT,
  recurrence_id INTEGER,
  exdates TEXT NOT NULL DEFAULT '[]',
  series_end INTEGER,
  calendar_key_packet TEXT,
  shared_key_packet TEXT,
  address_key_packet TEXT,
  address_id TEXT,
  color TEXT,
  notifications TEXT,
  calendar_cards TEXT NOT NULL DEFAULT '[]',
  shared_cards TEXT NOT NULL DEFAULT '[]',
  attendees_cards TEXT NOT NULL DEFAULT '[]',
  create_time INTEGER NOT NULL,
  modify_time INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS calendar_events_calendar_start ON calendar_events(calendar_id, start_time);
CREATE INDEX IF NOT EXISTS calendar_events_calendar_uid ON calendar_events(calendar_id, uid);
CREATE INDEX IF NOT EXISTS calendar_events_shared ON calendar_events(shared_event_id);

-- calendar_model_events: the per-calendar event loop
-- (calendar/v1/{calendarID}/modelevents). kind names what changed (1 event,
-- 2 key, 3 settings, 4 alarm, 5 public link, 6 subscription), object_id
-- which one, action is EVENT_ACTIONS (0 delete, 1 create, 2 update).
-- member_id, when set, limits the entry to one member (their settings).
CREATE TABLE IF NOT EXISTS calendar_model_events(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  calendar_id TEXT NOT NULL,
  kind INTEGER NOT NULL,
  object_id TEXT NOT NULL,
  action INTEGER NOT NULL,
  member_id TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS calendar_model_events_calendar ON calendar_model_events(calendar_id, id);
