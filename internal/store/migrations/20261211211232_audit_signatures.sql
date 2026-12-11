-- Signed audit chains (docs/audit-integrity.md, internal/server/audit_sign.go).
--
-- The hash chain (20261211004607_audit_chain.sql) shows changes to events,
-- but whoever can write to the database can rebuild a whole chain. The
-- server therefore signs each chain's head with an Ed25519 key kept outside
-- the database: signed_seq and signed_hash are the newest event it vouched
-- for, with the time it signed, the key's ID and the base64 signature. The
-- last event removed by retention (pruned_seq, pruned_hash) is signed the
-- same way, with the cutoff the removal applied (the anchor).
ALTER TABLE audit_chain_heads ADD COLUMN signed_seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE audit_chain_heads ADD COLUMN signed_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_chain_heads ADD COLUMN signed_time INTEGER NOT NULL DEFAULT 0;
ALTER TABLE audit_chain_heads ADD COLUMN key_id TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_chain_heads ADD COLUMN signature TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_chain_heads ADD COLUMN anchor_cutoff INTEGER NOT NULL DEFAULT 0;
ALTER TABLE audit_chain_heads ADD COLUMN anchor_time INTEGER NOT NULL DEFAULT 0;
ALTER TABLE audit_chain_heads ADD COLUMN anchor_key_id TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_chain_heads ADD COLUMN anchor_signature TEXT NOT NULL DEFAULT '';

-- Signed heads kept over time. A later chain must pass through each of them.
CREATE TABLE IF NOT EXISTS audit_checkpoints(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id TEXT NOT NULL,
  seq INTEGER NOT NULL,
  hash TEXT NOT NULL,
  time INTEGER NOT NULL,
  key_id TEXT NOT NULL,
  signature TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS audit_checkpoints_tenant ON audit_checkpoints(tenant_id, seq);

-- The public key that signs the chains: the first server to start records
-- its own, and a server with another key refuses to start (unless that key
-- is a trusted older one, or it is told to accept a new key), so servers
-- sharing a database cannot each sign with a key of their own.
CREATE TABLE IF NOT EXISTS audit_signing_key(
  id INTEGER PRIMARY KEY,
  key_id TEXT NOT NULL,
  public_key TEXT NOT NULL
);

-- The newest event from outside the chain when signing began. Every event
-- has been chained since; one outside it stored after this and after the
-- chain began was added by someone else (legacyProblem in audit_verify.go).
CREATE TABLE IF NOT EXISTS audit_legacy_watermark(
  id INTEGER PRIMARY KEY,
  max_row INTEGER NOT NULL
);
INSERT INTO audit_legacy_watermark(id, max_row) SELECT 1, COALESCE(MAX(id), 0) FROM audit_events WHERE seq=0;
