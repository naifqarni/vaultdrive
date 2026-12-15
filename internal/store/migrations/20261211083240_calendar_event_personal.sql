-- Each member's personal part of a calendar event: the reminders
-- (Notifications, JSON; NULL for the calendar's defaults) and the colour
-- (NULL for the calendar's), as Proton keeps them per member. On a shared
-- calendar what one person sets for an event changes it for them alone
-- (internal/server/calendar_personal.go).
--
-- A row exists once the member has set either. Without one, the member sees
-- the event's own notifications and color columns, which only events
-- written before this table hold; they are no longer written.
CREATE TABLE IF NOT EXISTS calendar_event_personal(
  event_id TEXT NOT NULL,
  member_id TEXT NOT NULL,
  calendar_id TEXT NOT NULL,
  notifications TEXT,
  color TEXT,
  PRIMARY KEY(event_id, member_id)
);
CREATE INDEX IF NOT EXISTS calendar_event_personal_member ON calendar_event_personal(member_id);
CREATE INDEX IF NOT EXISTS calendar_event_personal_calendar ON calendar_event_personal(calendar_id);
