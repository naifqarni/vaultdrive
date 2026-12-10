-- Sign-in through an organization's identity provider (docs/inventory/sso.md).
--
-- sso_providers: one OpenID Connect provider per organization, and the email
-- domain whose addresses sign in through it. The operator sets it; the
-- client secret stays in this table and is never sent back.
--
-- sso_logins: one sign-in in progress, from the challenge the client is
-- given, through the trip to the provider, to the response token the client
-- trades for a session. Only hashes of the three tokens are kept. In the
-- database, not in memory, so any node can finish what another started.
CREATE TABLE IF NOT EXISTS sso_providers(
  org_id TEXT PRIMARY KEY,
  domain TEXT NOT NULL UNIQUE,     -- lower case
  issuer TEXT NOT NULL,
  client_id TEXT NOT NULL,
  client_secret TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1,
  created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS sso_logins(
  challenge_hash TEXT PRIMARY KEY,
  org_id TEXT NOT NULL,
  email TEXT NOT NULL,             -- what the user typed; a hint for the provider
  guest_uid TEXT NOT NULL DEFAULT '', -- the browser's session before sign-in, to continue on it
  state_hash TEXT,                 -- set when the browser leaves for the provider
  nonce TEXT,
  verifier TEXT,                   -- PKCE
  origin TEXT,                     -- where the browser came from and returns to
  response_hash TEXT,              -- set when the provider vouched for user_id
  user_id TEXT,
  expires INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS sso_logins_state ON sso_logins(state_hash);
CREATE UNIQUE INDEX IF NOT EXISTS sso_logins_response ON sso_logins(response_hash);
