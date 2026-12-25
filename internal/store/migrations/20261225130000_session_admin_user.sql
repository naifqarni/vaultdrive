-- session_info.admin_user_id: the administrator who opened a by_admin
-- session ("access account", authAsMember), carried on to its forks like
-- by_admin. The administrator's own session may end by itself (expiry,
-- idling) before they are demoted or removed; their member sessions are
-- still found, and ended, by this column (endSessionsOpenedAsMembers).
-- Existing ones take it from their parent, where that is still there.
ALTER TABLE session_info ADD COLUMN admin_user_id TEXT NOT NULL DEFAULT '';
ALTER TABLE session_forks ADD COLUMN admin_user_id TEXT NOT NULL DEFAULT '';
UPDATE session_info SET admin_user_id=COALESCE((SELECT p.user_id FROM sessions p WHERE p.uid=session_info.parent_uid), '')
  WHERE by_admin=1 AND parent_uid IS NOT NULL;
CREATE INDEX IF NOT EXISTS session_info_admin_user ON session_info(admin_user_id) WHERE admin_user_id<>'';
