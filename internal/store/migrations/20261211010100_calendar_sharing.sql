-- Proton Calendar sharing between accounts of this server
-- (internal/server/calendar_sharing.go).
--
-- calendar_invitations: an invitation to a calendar for one address hosted
-- here. inviter_member_id and inviter_address_id are the sharing member and
-- the address they shared from; invitee_user_id and invitee_address_id the
-- account and address invited (invitee_email as typed by the inviter).
-- permissions are the member's future CALENDAR_PERMISSIONS. passphrase is
-- the calendar passphrase (passphrase_id) encrypted to the invitee's address
-- key: the key packet the inviter sent joined to the passphrase's data
-- packet, as an armored message; signature is the inviter's signature of its
-- session key. status: 0 pending, 1 accepted, 2 rejected.
CREATE TABLE IF NOT EXISTS calendar_invitations(
  id TEXT PRIMARY KEY,
  calendar_id TEXT NOT NULL REFERENCES calendars(id) ON DELETE CASCADE,
  inviter_member_id TEXT NOT NULL,
  inviter_address_id TEXT NOT NULL,
  inviter_email TEXT NOT NULL,
  invitee_email TEXT NOT NULL,
  invitee_user_id TEXT NOT NULL,
  invitee_address_id TEXT NOT NULL,
  permissions INTEGER NOT NULL,
  passphrase_id TEXT NOT NULL,
  passphrase TEXT NOT NULL,
  signature TEXT NOT NULL DEFAULT '',
  status INTEGER NOT NULL DEFAULT 0,
  create_time INTEGER NOT NULL,
  expiration_time INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS calendar_invitations_calendar ON calendar_invitations(calendar_id);
CREATE INDEX IF NOT EXISTS calendar_invitations_invitee ON calendar_invitations(invitee_user_id);
