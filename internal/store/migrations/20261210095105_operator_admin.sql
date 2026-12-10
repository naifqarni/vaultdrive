-- The operator's admin panel (docs/admin.md).
--
-- users.suspended is when the operator suspended the account (Unix time), 0
-- while it is active. A suspended account cannot sign in and its public
-- links stop working; its data is kept until it is unsuspended or deleted.
ALTER TABLE users ADD COLUMN suspended INTEGER NOT NULL DEFAULT 0;

-- Server-wide settings the operator changes at run time, such as the
-- sign-up mode. A missing key falls back to the command-line setting.
CREATE TABLE IF NOT EXISTS operator_settings(
  k TEXT PRIMARY KEY,
  v TEXT NOT NULL
);

-- Who may sign up while sign-up is invite-only: an email address, or
-- "@domain" for every address on a domain. An address entry is used up by
-- the account it lets in; a domain entry stays.
CREATE TABLE IF NOT EXISTS signup_invites(
  pattern TEXT PRIMARY KEY,
  created INTEGER NOT NULL
);
