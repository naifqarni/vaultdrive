-- Named operator accounts for the admin panel, with a second factor, and
-- an append-only log of what each operator did (docs/admin.md, "Operators").
--
-- operators: one row per person who runs the server. status is 0 while the
-- account waits for its owner to set a password and an authenticator app
-- (enroll_hash is the SHA-256 of the one-time setup code), 1 when active and
-- 2 when disabled. password_hash is PBKDF2-SHA256 with its parameters;
-- totp_secret is the base32 TOTP key, totp_pending a key being set up.
CREATE TABLE IF NOT EXISTS operators(
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  status INTEGER NOT NULL DEFAULT 0,
  password_hash TEXT NOT NULL DEFAULT '',
  totp_secret TEXT NOT NULL DEFAULT '',
  totp_pending TEXT NOT NULL DEFAULT '',
  totp_last_step INTEGER NOT NULL DEFAULT 0,
  enroll_hash TEXT NOT NULL DEFAULT '',
  enroll_expires INTEGER NOT NULL DEFAULT 0,
  created INTEGER NOT NULL DEFAULT 0,
  created_by TEXT NOT NULL DEFAULT '',
  last_sign_in INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS operators_enroll ON operators(enroll_hash);

-- Browser sessions of the panel. id is the SHA-256 of the cookie's value.
CREATE TABLE IF NOT EXISTS operator_sessions(
  id TEXT PRIMARY KEY,
  operator_id TEXT NOT NULL,
  created INTEGER NOT NULL,
  expires INTEGER NOT NULL,
  client_ip TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS operator_sessions_operator ON operator_sessions(operator_id);

-- Personal API tokens for scripts. hash is the SHA-256 of the token.
CREATE TABLE IF NOT EXISTS operator_tokens(
  id TEXT PRIMARY KEY,
  hash TEXT NOT NULL UNIQUE,
  operator_id TEXT NOT NULL,
  label TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL,
  expires INTEGER NOT NULL,
  last_used INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS operator_tokens_operator ON operator_tokens(operator_id);

-- The operator log: every action taken in the panel, through its API or
-- with the operator commands, numbered from 1. Each entry holds the SHA-256
-- of its fields and of the entry before it, and operator_audit_head the last
-- number and hash, so an edited, removed or reordered entry breaks the chain.
-- Retention never removes entries, and the triggers refuse changes and
-- deletions.
CREATE TABLE IF NOT EXISTS operator_audit(
  seq INTEGER PRIMARY KEY,
  time INTEGER NOT NULL,
  operator_id TEXT NOT NULL,
  operator_name TEXT NOT NULL,
  action TEXT NOT NULL,
  target TEXT NOT NULL DEFAULT '',
  tenant TEXT NOT NULL DEFAULT '',
  client_ip TEXT NOT NULL DEFAULT '',
  request_id TEXT NOT NULL DEFAULT '',
  prev_hash TEXT NOT NULL DEFAULT '',
  hash TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS operator_audit_operator ON operator_audit(operator_id, seq);

CREATE TABLE IF NOT EXISTS operator_audit_head(
  id INTEGER PRIMARY KEY,
  seq INTEGER NOT NULL DEFAULT 0,
  hash TEXT NOT NULL DEFAULT ''
);
INSERT INTO operator_audit_head(id, seq, hash) VALUES(1, 0, '') ON CONFLICT(id) DO NOTHING;

CREATE TRIGGER IF NOT EXISTS operator_audit_no_update BEFORE UPDATE ON operator_audit
BEGIN
  SELECT RAISE(ABORT, 'the operator log is append-only');
END;
CREATE TRIGGER IF NOT EXISTS operator_audit_no_delete BEFORE DELETE ON operator_audit
BEGIN
  SELECT RAISE(ABORT, 'the operator log is append-only');
END;
