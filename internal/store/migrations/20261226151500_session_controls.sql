-- Device and session controls of organizations (docs/org-sessions.md,
-- internal/server/org_session_limits.go).
--
-- session_info.sign_in_uid: the session the sign-in started with. Every
-- session forked from it (the other web apps opened from one sign-in) keeps
-- it, so that one browser or one device counts once, however many apps it
-- opened. NULL for sessions from before this column: those are grouped by
-- following parent_uid.
-- session_info.sign_in_kind: "web" for a sign-in in a browser, "device" for
-- an app on a computer or phone (or any other client); '' for forks, which
-- take their sign-in's.
-- session_info.limit_pending: 1 while a browser sign-in waits for its
-- person to sign out of another one, because the organization's limit is
-- reached. Such a session reaches no files.
-- session_info.device_label: what the sign-in ran in, such as "Firefox on
-- Windows", from a fixed list (never the raw User-Agent).
ALTER TABLE session_info ADD COLUMN sign_in_uid TEXT;
ALTER TABLE session_info ADD COLUMN sign_in_kind TEXT NOT NULL DEFAULT '';
ALTER TABLE session_info ADD COLUMN limit_pending INTEGER NOT NULL DEFAULT 0;
ALTER TABLE session_info ADD COLUMN device_label TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS session_info_sign_in ON session_info(sign_in_uid);

-- session_forks.child_kind: the kind of app the fork was pushed for
-- (ChildClientID). Only a browser's fork for another web app may join its
-- sign-in; any other fork is a sign-in of its own.
ALTER TABLE session_forks ADD COLUMN child_kind TEXT NOT NULL DEFAULT '';

-- org_session_policies: how many browsers and devices one person may be
-- signed in on at once (0: no limit), whether only sessions that are
-- already signed in may end others (end_needs_session), and the
-- administrators' own lifetime and idle timeout (0: the default).
ALTER TABLE org_session_policies ADD COLUMN max_web_sessions INTEGER NOT NULL DEFAULT 0;
ALTER TABLE org_session_policies ADD COLUMN max_device_sessions INTEGER NOT NULL DEFAULT 0;
ALTER TABLE org_session_policies ADD COLUMN end_needs_session INTEGER NOT NULL DEFAULT 0;
ALTER TABLE org_session_policies ADD COLUMN admin_max_age_hours INTEGER NOT NULL DEFAULT 0;
ALTER TABLE org_session_policies ADD COLUMN admin_idle_minutes INTEGER NOT NULL DEFAULT 0;

-- org_session_member_rules: a member's own session limits. exempt: no
-- limit at all. max_web_sessions, max_device_sessions: -1 takes the
-- organization's, 0 is no limit, otherwise the limit.
CREATE TABLE IF NOT EXISTS org_session_member_rules(
  org_id TEXT NOT NULL,
  member_id TEXT NOT NULL,
  exempt INTEGER NOT NULL DEFAULT 0,
  max_web_sessions INTEGER NOT NULL DEFAULT -1,
  max_device_sessions INTEGER NOT NULL DEFAULT -1,
  updated INTEGER NOT NULL DEFAULT 0,
  updated_by TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(org_id, member_id)
);
