-- Legal holds and the organization's audit retention (docs/org-holds.md).
--
-- legal_holds: one per matter. member_user_id is the account it covers, or
-- '' for the whole organization. A released hold stays listed.
-- organizations.audit_retention_days: how long the organization keeps its
-- audit log when longer than the server's retention; 0 for the server's.
CREATE TABLE IF NOT EXISTS legal_holds(
  id TEXT PRIMARY KEY,
  org_id TEXT NOT NULL,
  name TEXT NOT NULL,
  member_user_id TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL,
  created_by TEXT NOT NULL DEFAULT '',
  released INTEGER NOT NULL DEFAULT 0,
  released_at INTEGER NOT NULL DEFAULT 0,
  released_by TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS legal_holds_org ON legal_holds(org_id, released);
CREATE INDEX IF NOT EXISTS legal_holds_member ON legal_holds(member_user_id, released);

ALTER TABLE organizations ADD COLUMN audit_retention_days INTEGER NOT NULL DEFAULT 0;
