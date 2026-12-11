-- Calendars subscribed by URL (calendar_subscriptions.go).
--
-- calendar_subscriptions: one row per subscribed calendar (calendars.type
-- 1). status is CALENDAR_SUBSCRIPTION_STATUS (0 OK, 7 synchronizing, 2
-- invalid ICS, 20-26 HTTP failures...). next_sync is when the worker fetches
-- it again; key_id the calendar key its events were encrypted to.
CREATE TABLE IF NOT EXISTS calendar_subscriptions(
  calendar_id TEXT PRIMARY KEY REFERENCES calendars(id) ON DELETE CASCADE,
  url TEXT NOT NULL,
  status INTEGER NOT NULL DEFAULT 7,
  create_time INTEGER NOT NULL,
  last_update_time INTEGER NOT NULL DEFAULT 0,
  next_sync INTEGER NOT NULL DEFAULT 0,
  key_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS calendar_subscriptions_next ON calendar_subscriptions(next_sync);

-- calendar_subscription_events: which event of a subscribed calendar holds
-- which event of the feed (item: its UID and RECURRENCE-ID), and a hash of
-- what was written, so that a sync rewrites only what changed.
CREATE TABLE IF NOT EXISTS calendar_subscription_events(
  calendar_id TEXT NOT NULL REFERENCES calendars(id) ON DELETE CASCADE,
  item TEXT NOT NULL,
  event_id TEXT NOT NULL,
  hash TEXT NOT NULL,
  PRIMARY KEY(calendar_id, item)
);
