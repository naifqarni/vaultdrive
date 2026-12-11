-- Retention of the logs that grow with every action (internal/server/retention.go).
--
-- The highest event ID deleted from each sync stream: 'v:' and the volume ID
-- for events, 'u:' and the user ID for user_events, 'c:' and the calendar ID
-- for calendar_model_events. A client whose cursor is
-- below it missed events, so it is told to reload everything.
CREATE TABLE IF NOT EXISTS event_floors(
  stream TEXT PRIMARY KEY,
  floor_id INTEGER NOT NULL
);
-- Retention deletes by age; these keep it from scanning whole tables.
CREATE INDEX IF NOT EXISTS events_created ON events(created);
CREATE INDEX IF NOT EXISTS user_events_created ON user_events(created);
CREATE INDEX IF NOT EXISTS calendar_model_events_created ON calendar_model_events(created);
CREATE INDEX IF NOT EXISTS activity_created ON activity(created);
CREATE INDEX IF NOT EXISTS audit_events_time ON audit_events(time);
-- How long an organization keeps its audit log: 0 is the server's retention,
-- -1 keeps it forever, any other value is a number of days.
ALTER TABLE organizations ADD COLUMN audit_retention_days INTEGER NOT NULL DEFAULT 0;
