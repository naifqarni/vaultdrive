-- Data recovery contacts (internal/server/recovery_contacts.go): Proton's
-- delegated access of the "social recovery" type only. The owner (source)
-- names another account (target) as a contact. The owner's client sends a
-- random token encrypted to the contact's address key (user_key_token) and
-- copies of the owner's user keys locked with that token (user_keys, a JSON
-- list of {UserKeyID, PrivateKey}); the server never sees the token. After
-- a password reset, the contact re-encrypts the token to the owner's new
-- address key (recovery_token), and the owner's client unlocks the old keys.
--
-- state: 0 disabled (the contact's keys changed), 1 enabled, 3 recoverable
-- (the owner asked the contact for help). types: the bitmask the clients
-- send, always 2 (social recovery) here: emergency access is not offered.
-- signature_key_id is the owner's address key that signed the token, and
-- skl_revision the owner's signed key list at that time, which the owner's
-- client checks that key against.
CREATE TABLE IF NOT EXISTS delegated_accesses(
  id TEXT PRIMARY KEY,
  source_user_id TEXT NOT NULL REFERENCES users(id),
  source_address_id TEXT NOT NULL,
  signature_key_id TEXT NOT NULL,
  skl_revision INTEGER NOT NULL DEFAULT 0,
  target_user_id TEXT NOT NULL REFERENCES users(id),
  target_address_id TEXT NOT NULL,
  target_email TEXT NOT NULL,
  types INTEGER NOT NULL,
  state INTEGER NOT NULL,
  user_key_token TEXT NOT NULL,
  user_keys TEXT NOT NULL,
  recovery_token TEXT,
  recoverable_time INTEGER,
  created INTEGER NOT NULL,
  updated INTEGER NOT NULL,
  UNIQUE(source_user_id, target_user_id)
);
CREATE INDEX IF NOT EXISTS delegated_accesses_target ON delegated_accesses(target_user_id);
