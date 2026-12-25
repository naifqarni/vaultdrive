-- calendar_settings: new members start with the web client's default
-- reminders (DEFAULT_PART_DAY_NOTIFICATIONS, DEFAULT_FULL_DAY_NOTIFICATIONS
-- in packages/calendar/alarms/notificationDefaults.ts) instead of none. The
-- client applies them only when the field is missing, and the server always
-- sends it.
--
-- SQLite cannot change a column's default, so the table is rebuilt with the
-- same columns in the same order and its rows copied unchanged. Nothing
-- references calendar_settings. A row whose member or calendar is gone
-- (possible only if foreign keys were ever off) is not copied: it would
-- fail the new table's foreign keys, and nothing can read it. Existing rows are not backfilled: a stored
-- '[]' is also what a member who removed every default reminder has, and
-- nothing kept tells the two apart.
CREATE TABLE IF NOT EXISTS calendar_settings_new(
  id TEXT PRIMARY KEY,
  member_id TEXT NOT NULL UNIQUE REFERENCES calendar_members(id) ON DELETE CASCADE,
  calendar_id TEXT NOT NULL REFERENCES calendars(id) ON DELETE CASCADE,
  default_event_duration INTEGER NOT NULL DEFAULT 60,
  default_part_day_notifications TEXT NOT NULL DEFAULT '[{"Type":1,"Trigger":"-PT15M"},{"Type":0,"Trigger":"-PT15M"}]',
  default_full_day_notifications TEXT NOT NULL DEFAULT '[{"Type":1,"Trigger":"-PT15H"},{"Type":0,"Trigger":"-PT15H"}]',
  makes_user_busy INTEGER NOT NULL DEFAULT 1
);
INSERT INTO calendar_settings_new(id, member_id, calendar_id, default_event_duration,
  default_part_day_notifications, default_full_day_notifications, makes_user_busy)
  SELECT id, member_id, calendar_id, default_event_duration,
    default_part_day_notifications, default_full_day_notifications, makes_user_busy FROM calendar_settings
  WHERE member_id IN (SELECT id FROM calendar_members) AND calendar_id IN (SELECT id FROM calendars);
DROP TABLE calendar_settings;
ALTER TABLE calendar_settings_new RENAME TO calendar_settings;
