-- New calendar members' default reminders are device reminders only
-- (internal/server/calendar_core.go calDefaultPartDayNotifications): the
-- server sends no reminder emails and the web apps offer none.
ALTER TABLE calendar_settings
  ALTER COLUMN default_part_day_notifications SET DEFAULT '[{"Type":1,"Trigger":"-PT15M"}]',
  ALTER COLUMN default_full_day_notifications SET DEFAULT '[{"Type":1,"Trigger":"-PT15H"}]';
