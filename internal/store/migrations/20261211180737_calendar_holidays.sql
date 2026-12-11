-- Holidays calendars (calendar_holidays.go).
--
-- calendar_holiday_offers: what the holidays directory offered a user for
-- one country and language (entry, "SA:ar"): the ID the calendar will have,
-- its passphrase, and the session key the passphrase is encrypted with. The
-- user's app builds its join request from them, so they stay the same until
-- the user joins.
CREATE TABLE IF NOT EXISTS calendar_holiday_offers(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  entry TEXT NOT NULL,
  calendar_id TEXT NOT NULL,
  passphrase TEXT NOT NULL,
  session_key TEXT NOT NULL,
  created INTEGER NOT NULL,
  PRIMARY KEY(user_id, entry)
);
