-- Activity feed (GET /drive/v2/activity, docs/activity.md):
-- who created, uploaded, edited, renamed, moved, trashed, restored, deleted,
-- shared or unshared which item, and when. It holds IDs and the plaintext
-- email of an invited or removed person, never names: those are encrypted,
-- and the client decrypts them from the links it can still open.
CREATE TABLE IF NOT EXISTS activity(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  volume_id TEXT NOT NULL,
  link_id TEXT NOT NULL,
  link_type INTEGER NOT NULL DEFAULT 0,
  parent_id TEXT NOT NULL DEFAULT '',
  from_parent_id TEXT NOT NULL DEFAULT '',
  actor_user TEXT NOT NULL DEFAULT '',
  target_user TEXT NOT NULL DEFAULT '',  -- the person invited or removed
  action TEXT NOT NULL,
  detail TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS activity_volume ON activity(volume_id, id);
CREATE INDEX IF NOT EXISTS activity_target ON activity(target_user, id);
-- Each user's activity settings (stream and email per type, email batching)
-- and how far the activity emails have got. email_on is 1 when any type is
-- mailed, so the mailer reads only those users.
CREATE TABLE IF NOT EXISTS activity_settings(
  user_id TEXT PRIMARY KEY,
  data TEXT NOT NULL,
  email_on INTEGER NOT NULL DEFAULT 0,
  mailed_id INTEGER NOT NULL DEFAULT 0,
  mailed_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS activity_settings_email ON activity_settings(email_on);
