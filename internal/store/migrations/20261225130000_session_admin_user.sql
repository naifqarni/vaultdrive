-- session_info.admin_user_id: the administrator who opened a by_admin
-- session ("access account", authAsMember), carried on to its forks like
-- by_admin. The administrator's own session may end by itself (expiry,
-- idling) before they are demoted or removed; their member sessions are
-- still found, and ended, by this column (endSessionsOpenedAsMembers).
ALTER TABLE session_info ADD COLUMN admin_user_id TEXT NOT NULL DEFAULT '';
ALTER TABLE session_forks ADD COLUMN admin_user_id TEXT NOT NULL DEFAULT '';
-- Existing ones: a session opened as a member has the administrator's
-- session as its parent, which belongs to someone else. A fork of it has
-- the member's session as its parent, the same user: it takes its parent's
-- administrator, a level at a time. Where the parent is gone the column
-- stays '' (endSessionsOpenedAsMembers still finds a session through a
-- parent that is there, and ends the forks of what it finds).
UPDATE session_info SET admin_user_id=COALESCE((SELECT p.user_id FROM sessions p, sessions s
    WHERE p.uid=session_info.parent_uid AND s.uid=session_info.uid AND p.user_id<>s.user_id), '')
  WHERE by_admin=1 AND parent_uid IS NOT NULL;
UPDATE session_info SET admin_user_id=(SELECT p.admin_user_id FROM session_info p WHERE p.uid=session_info.parent_uid)
  WHERE by_admin=1 AND admin_user_id='' AND (SELECT p.admin_user_id FROM session_info p WHERE p.uid=session_info.parent_uid)<>'';
UPDATE session_info SET admin_user_id=(SELECT p.admin_user_id FROM session_info p WHERE p.uid=session_info.parent_uid)
  WHERE by_admin=1 AND admin_user_id='' AND (SELECT p.admin_user_id FROM session_info p WHERE p.uid=session_info.parent_uid)<>'';
UPDATE session_info SET admin_user_id=(SELECT p.admin_user_id FROM session_info p WHERE p.uid=session_info.parent_uid)
  WHERE by_admin=1 AND admin_user_id='' AND (SELECT p.admin_user_id FROM session_info p WHERE p.uid=session_info.parent_uid)<>'';
UPDATE session_info SET admin_user_id=(SELECT p.admin_user_id FROM session_info p WHERE p.uid=session_info.parent_uid)
  WHERE by_admin=1 AND admin_user_id='' AND (SELECT p.admin_user_id FROM session_info p WHERE p.uid=session_info.parent_uid)<>'';
-- A plain index: endSessionsOpenedAsMembers looks up admin_user_id=?, which
-- a partial index on admin_user_id<>'' would not serve (the planner cannot
-- tell the parameter is not '').
CREATE INDEX IF NOT EXISTS session_info_admin_user ON session_info(admin_user_id);
