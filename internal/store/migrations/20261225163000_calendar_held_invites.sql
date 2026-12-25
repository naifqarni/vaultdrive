-- Event invitations held for an attendee who has no calendar yet
-- (internal/server/calendar_held_invites.go). An attendee hosted here who
-- never opened Calendar has no calendar to put the invitation copy in; the
-- invitation waits here and is delivered when they set up their first
-- calendar (POST /calendar/v1/{id}/keys), as long as the organizer's event
-- still exists, the attendee was not removed and sharing between the two
-- is still allowed.
--
-- The row holds no event content: the copy is made from the organizer's
-- event at delivery. address_key_packet is the event's shared session key
-- encrypted by the organizer's app to the attendee's address key, as on an
-- invitation copy; the server cannot read it. One row per shared event and
-- attendee; expires bounds how long it waits.
CREATE TABLE IF NOT EXISTS calendar_held_invites(
  id TEXT PRIMARY KEY,
  shared_event_id TEXT NOT NULL,
  invitee_user_id TEXT NOT NULL,
  invitee_address_id TEXT NOT NULL,
  sender_user_id TEXT NOT NULL,
  address_key_packet TEXT NOT NULL,
  created INTEGER NOT NULL,
  expires INTEGER NOT NULL,
  UNIQUE(shared_event_id, invitee_user_id)
);
CREATE INDEX IF NOT EXISTS calendar_held_invites_invitee ON calendar_held_invites(invitee_user_id, created);
CREATE INDEX IF NOT EXISTS calendar_held_invites_sender ON calendar_held_invites(sender_user_id);
CREATE INDEX IF NOT EXISTS calendar_held_invites_expires ON calendar_held_invites(expires);
