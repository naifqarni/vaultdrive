-- The post-quantum upgrade window (internal/server/keys_pqc.go) belongs to
-- the session that signed in, and to sessions forked from it, instead of to
-- the whole account (users.pq_upgrade_until, no longer read): another
-- session of the same user gains nothing from a sign-in elsewhere.
ALTER TABLE session_info ADD COLUMN pq_upgrade_until INTEGER NOT NULL DEFAULT 0;

-- The token and signature an address key had before the upgrade re-encrypted
-- its token without the password. The server cannot check that a new key
-- packet opens, so the old one is kept: an operator can put it back.
ALTER TABLE address_keys ADD COLUMN token_before_upgrade TEXT NOT NULL DEFAULT '';
ALTER TABLE address_keys ADD COLUMN signature_before_upgrade TEXT NOT NULL DEFAULT '';
