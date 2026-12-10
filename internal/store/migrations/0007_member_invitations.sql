-- Users invited by email (POST /core/v4/members with an Invitation): the
-- link in the email signs them in once to set their password and keys
-- (POST /core/v4/auth/jwt, then POST /core/v4/keys/setup).
--
-- private_intent: the user keeps their keys to themselves, so the
-- organization never gets a copy.
ALTER TABLE org_unprivatizations ADD COLUMN private_intent INTEGER NOT NULL DEFAULT 0;
-- The link of a user who has not joined yet; a new link replaces it.
CREATE TABLE IF NOT EXISTS org_join_tokens(
  member_id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  expires INTEGER NOT NULL
);
