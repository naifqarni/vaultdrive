-- Closing an organization from the operator panel (docs/admin.md,
-- "Export and delete an organization").
--
-- delete_at: when the organization is deleted for good, 0 while none is
-- scheduled. Until then it is suspended, and the operator can cancel.
-- delete_requested and delete_by say when and by which operator it was
-- scheduled; delete_was_suspended whether it was suspended already, so a
-- cancel leaves it as it was. delete_error holds why the last attempt to
-- delete it failed (a legal hold placed during the grace period, say).
ALTER TABLE organizations ADD COLUMN delete_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE organizations ADD COLUMN delete_requested INTEGER NOT NULL DEFAULT 0;
ALTER TABLE organizations ADD COLUMN delete_by TEXT NOT NULL DEFAULT '';
ALTER TABLE organizations ADD COLUMN delete_was_suspended INTEGER NOT NULL DEFAULT 0;
ALTER TABLE organizations ADD COLUMN delete_error TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS organizations_delete_at ON organizations(delete_at);
