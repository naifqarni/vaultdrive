-- Shared drives of an organization (/drive/organization/volumes).
--
-- A shared drive is a volume with org_id set. It has a plain-text name for
-- menus and its own storage allowance (max_space), which is taken out of
-- the organization's pool and is not charged to anyone's personal quota.
--
-- volumes.user_id stays the account whose address key opens the drive's
-- main share: the administrator who made it, until it is handed to another
-- administrator. Other people reach the drive as members of its main share.
ALTER TABLE volumes ADD COLUMN org_id TEXT NOT NULL DEFAULT '';
ALTER TABLE volumes ADD COLUMN name TEXT NOT NULL DEFAULT '';
ALTER TABLE volumes ADD COLUMN max_space INTEGER NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS volumes_org ON volumes(org_id);
