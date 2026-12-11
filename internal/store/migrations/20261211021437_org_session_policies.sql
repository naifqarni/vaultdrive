-- Session rules of organizations (docs/org-sessions.md).
--
-- sessions.last_seen: when the session last made a request, written at
-- most once a minute; the idle timeout counts from it.
-- org_session_policies: the organization's session lifetime (hours) and
-- idle timeout (minutes). 0 leaves the server's own limit; a value only
-- ever shortens it.
ALTER TABLE sessions ADD COLUMN last_seen INTEGER NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS org_session_policies(
  org_id TEXT PRIMARY KEY,
  max_age_hours INTEGER NOT NULL DEFAULT 0,
  idle_minutes INTEGER NOT NULL DEFAULT 0,
  updated INTEGER NOT NULL DEFAULT 0,
  updated_by TEXT NOT NULL DEFAULT ''
);
