-- Proton Calendar attendees and invitations between accounts of this
-- server (internal/server/calendar_attendees.go).
--
-- An event with attendees has one organizer's copy and, for each attendee
-- hosted here and reachable from the organizer, an invitation copy in the
-- attendee's calendar (calendar_events rows sharing shared_event_id; the
-- copy is encrypted to the attendee's address: address_key_packet,
-- address_id, is_proton_proton_invite 1).
--
-- calendar_shared_events: which row is the organizer's copy of a shared
-- event. Only that row updates the attendees, the copies and their
-- answers; it moves with the organizer's event to another calendar.
CREATE TABLE IF NOT EXISTS calendar_shared_events(
  shared_event_id TEXT PRIMARY KEY,
  organizer_event_id TEXT NOT NULL,
  organizer_calendar_id TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS calendar_shared_events_calendar ON calendar_shared_events(organizer_calendar_id);

-- calendar_event_attendees: the attendees' answers (AttendeesInfo), shared
-- by every copy of the event. token is the attendee's X-PM-TOKEN (SHA-1 of
-- the UID and their canonical email), status ATTENDEE_STATUS_API (0 needs
-- action, 1 tentative, 2 declined, 3 accepted), update_time when the
-- attendee answered, comment the {Message, Type} the attendee left (JSON,
-- encrypted to the event's shared session key or in clear), position the
-- order the organizer gave.
CREATE TABLE IF NOT EXISTS calendar_event_attendees(
  id TEXT PRIMARY KEY,
  shared_event_id TEXT NOT NULL,
  position INTEGER NOT NULL DEFAULT 0,
  token TEXT NOT NULL,
  status INTEGER NOT NULL DEFAULT 0,
  update_time INTEGER,
  comment TEXT,
  UNIQUE(shared_event_id, token)
);
CREATE INDEX IF NOT EXISTS calendar_event_attendees_shared ON calendar_event_attendees(shared_event_id, position);
