-- Password reset by email (internal/server/account_reset_email.go).
--
-- user_keys.active: a reset by email makes a new user key; the old ones stay,
-- still locked with the old password, so the recovery phrase, a recovery
-- file, a device backup or the old password can open them again later. They
-- are no longer active: "every user key" checks (a password change, a new
-- recovery phrase) cover the active ones only.
ALTER TABLE user_keys ADD COLUMN active INTEGER NOT NULL DEFAULT 1;
-- The key salt an inactive key is locked under (the account's salt before
-- the reset), for GET core/v4/keys/salts: the old password still opens it.
ALTER TABLE user_keys ADD COLUMN old_key_salt TEXT NOT NULL DEFAULT '';

-- volumes.locked: the owner's personal volumes at the reset, whose keys open
-- only with the old ones. They stay for the people they are shared with and
-- for the owner to unlock later; Drive makes a new volume meanwhile.
ALTER TABLE volumes ADD COLUMN locked INTEGER NOT NULL DEFAULT 0;

-- One reset code per account, kept as an HMAC under the server's secret
-- (never the code itself), valid for a few minutes and a few tries.
CREATE TABLE IF NOT EXISTS password_reset_codes(
  user_id TEXT PRIMARY KEY REFERENCES users(id),
  code_hash TEXT NOT NULL,
  expires INTEGER NOT NULL,
  attempts INTEGER NOT NULL DEFAULT 0,
  created INTEGER NOT NULL
);
