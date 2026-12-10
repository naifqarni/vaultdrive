-- Per-organization limits (docs/system-map.md, rule 2: policy belongs to the
-- organization, defaults belong to the server).
--
-- max_space is the storage, in bytes, the organization's admins share out
-- among its members; max_members is how many members it may have. 0 means
-- the server's default (-org-quota-gb, -plan-max-members). The operator sets
-- both in the admin panel.
ALTER TABLE organizations ADD COLUMN max_space INTEGER NOT NULL DEFAULT 0;
ALTER TABLE organizations ADD COLUMN max_members INTEGER NOT NULL DEFAULT 0;
