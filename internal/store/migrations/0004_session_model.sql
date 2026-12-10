-- Session model (docs/architecture.md, section 3).
--
-- Refreshing is idempotent: the new token pair is derived from the refresh
-- token presented, so concurrent refreshes with the same token (two tabs,
-- Drive and Docs on one host, a retry after a lost response) all get the
-- same new pair instead of all but one being signed out. The replaced pair
-- is kept as prev_*: the previous access token stays valid for a short
-- grace window, and the previous refresh token may be replayed within that
-- window or until the new pair is first used.
ALTER TABLE sessions ADD COLUMN prev_access_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN prev_refresh_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN rotated_at INTEGER NOT NULL DEFAULT 0;   -- last refresh; 0 before the first
ALTER TABLE sessions ADD COLUMN current_used INTEGER NOT NULL DEFAULT 1; -- the current pair has been used since it was issued
ALTER TABLE guest_sessions ADD COLUMN prev_access_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE guest_sessions ADD COLUMN prev_refresh_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE guest_sessions ADD COLUMN rotated_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE guest_sessions ADD COLUMN current_used INTEGER NOT NULL DEFAULT 1;

-- Hot-path indexes the session code needs: the sessions of a user (session
-- list, revoke all, sign-out everywhere) and the forks of a session.
CREATE INDEX IF NOT EXISTS sessions_user ON sessions(user_id);
CREATE INDEX IF NOT EXISTS session_info_parent ON session_info(parent_uid);
