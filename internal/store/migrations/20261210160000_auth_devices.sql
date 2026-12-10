-- Device sign-in for single sign-on members (docs/inventory/sso.md).
--
-- A member who signs in through an identity provider has no password to
-- unlock their keys with. Each browser holds a random device secret, and
-- the server holds the key passphrase encrypted with it (encrypted_secret).
-- The server never sees the secret or the passphrase.
--
-- users.sso: the account signs in through its organization's provider.
-- users.sso_temporary: an administrator reset the keys to approve a device,
-- so the member has to choose a new backup password.
--
-- state: 0 inactive, 1 active, 2 pending (another device of the member, the
-- backup password or an administrator can activate it), 3 pending and the
-- member asked an administrator, 4 rejected.
ALTER TABLE users ADD COLUMN sso INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN sso_temporary INTEGER NOT NULL DEFAULT 0;
CREATE TABLE IF NOT EXISTS auth_devices(
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  state INTEGER NOT NULL,
  name TEXT NOT NULL,
  token_hash TEXT NOT NULL,          -- the device token is only given out when the device is made
  activation_token TEXT,             -- the device secret, encrypted to the member's address key
  activation_address_id TEXT,
  encrypted_secret TEXT,             -- the key passphrase, encrypted with the device secret
  code_version INTEGER NOT NULL DEFAULT 1,
  session_uid TEXT NOT NULL DEFAULT '', -- the session that last used the device
  created INTEGER NOT NULL,
  activated INTEGER NOT NULL DEFAULT 0,
  rejected INTEGER NOT NULL DEFAULT 0,
  last_activity INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS auth_devices_user ON auth_devices(user_id);
