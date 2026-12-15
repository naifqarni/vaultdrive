-- Tamper-evident audit log (docs/admin.md, "Audit log integrity").
--
-- Every new audit event gets the next number of its tenant's log (seq, from
-- 1) and a SHA-256 hash over its fields and the hash of the event before it,
-- so editing, removing or reordering an event breaks the chain from there
-- on. Events from before this migration keep seq 0: they were never sealed,
-- and the integrity check counts them apart.
--
-- audit_chain_heads holds, per tenant, the last number given and its hash
-- (a removed newest event shows as a head that no event matches), and the
-- number and hash of the last event removed by retention, so the oldest
-- remaining event still has something to link to.
ALTER TABLE audit_events ADD COLUMN seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE audit_events ADD COLUMN prev_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_events ADD COLUMN hash TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS audit_events_tenant_seq ON audit_events(tenant_id, seq);

CREATE TABLE IF NOT EXISTS audit_chain_heads(
  tenant_id TEXT PRIMARY KEY,
  seq INTEGER NOT NULL DEFAULT 0,
  hash TEXT NOT NULL DEFAULT '',
  pruned_seq INTEGER NOT NULL DEFAULT 0,
  pruned_hash TEXT NOT NULL DEFAULT ''
);
