-- SCIM 2.0 user provisioning for an organization (internal/server/scim.go).
--
-- scim_tokens holds the bearer token an identity provider's provisioning
-- agent sends, hashed; the organization's administrator makes it in the web
-- app and sees it once. enabled=0 keeps the directory below and refuses the
-- token.
CREATE TABLE IF NOT EXISTS scim_tokens(
  org_id TEXT PRIMARY KEY,
  token_hash TEXT NOT NULL UNIQUE,
  enabled INTEGER NOT NULL DEFAULT 1,
  created INTEGER NOT NULL
);

-- scim_users is the organization's directory as the identity provider sees
-- it: one row per address it provisioned, or that was a member already. The
-- account behind a row is the member of the organization with that address,
-- if there is one yet: a provisioned person's account and keys are made in
-- their browser on their first single sign-on.
CREATE TABLE IF NOT EXISTS scim_users(
  id TEXT PRIMARY KEY,
  org_id TEXT NOT NULL,
  user_name TEXT NOT NULL UNIQUE,  -- the email address, lower case
  external_id TEXT NOT NULL DEFAULT '',
  given_name TEXT NOT NULL DEFAULT '',
  family_name TEXT NOT NULL DEFAULT '',
  display_name TEXT NOT NULL DEFAULT '',
  active INTEGER NOT NULL DEFAULT 1,
  created INTEGER NOT NULL,
  modified INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS scim_users_org ON scim_users(org_id, created, id);

-- users.scim_suspended marks an account that was suspended because the
-- identity provider deactivated it, so that reactivating it there lifts
-- that suspension and no other.
ALTER TABLE users ADD COLUMN scim_suspended INTEGER NOT NULL DEFAULT 0;
