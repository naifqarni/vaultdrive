-- A session an organization admin opened as one of its members ("sign in as
-- user", authAsMember), and every session forked from one. Such sessions
-- can't reach what stays the member's alone, such as their chat recovery key
-- (internal/server/chat.go). The flag never clears.
ALTER TABLE session_info ADD COLUMN by_admin INTEGER NOT NULL DEFAULT 0;
ALTER TABLE session_forks ADD COLUMN by_admin INTEGER NOT NULL DEFAULT 0;
