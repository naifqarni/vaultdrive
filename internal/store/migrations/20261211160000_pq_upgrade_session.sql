-- The post-quantum upgrade window (internal/server/keys_pqc.go) belongs to
-- the session that signed in, and to sessions forked from it, instead of to
-- the whole account (users.pq_upgrade_until, no longer read): another
-- session of the same user gains nothing from a sign-in elsewhere.
ALTER TABLE session_info ADD COLUMN pq_upgrade_until INTEGER NOT NULL DEFAULT 0;
