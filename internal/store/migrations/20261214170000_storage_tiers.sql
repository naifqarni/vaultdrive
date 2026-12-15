-- Storage tiers: the identity provider chooses a member's storage, Drive
-- decides what each choice means (internal/server/storage_tiers.go,
-- docs/scim.md).
--
-- storage_tiers: an organization's named storage sizes, made by its
-- administrators in Drive. name_key is the name in lower case: the
-- provider's value matches it whatever its case.
CREATE TABLE IF NOT EXISTS storage_tiers(
  org_id TEXT NOT NULL,
  name_key TEXT NOT NULL,
  name TEXT NOT NULL,
  max_space INTEGER NOT NULL,
  is_default INTEGER NOT NULL DEFAULT 0,
  created INTEGER NOT NULL,
  modified INTEGER NOT NULL,
  PRIMARY KEY(org_id, name_key)
);

-- org_members.storage_tier: the tier (name_key) whose size the member's
-- account has; empty when an administrator sets their storage by hand.
-- org_members.realm_storage_tier: the tier the organization's realm puts the
-- member in (org_realms.storage_group), set by the realm sync.
ALTER TABLE org_members ADD COLUMN storage_tier TEXT NOT NULL DEFAULT '';
ALTER TABLE org_members ADD COLUMN realm_storage_tier TEXT NOT NULL DEFAULT '';

-- org_realms.storage_group: a top-level realm group whose direct subgroups
-- are named after storage tiers. Empty: the realm sets no storage.
ALTER TABLE org_realms ADD COLUMN storage_group TEXT NOT NULL DEFAULT '';

-- scim_users: what the provider says beyond the name. storage_tier is the
-- tier it chose (the vaultdrive SCIM extension), title the core attribute,
-- enterprise the RFC 7643 enterprise extension as JSON. These are kept so
-- that the provider reads back what it wrote and stops re-sending it.
ALTER TABLE scim_users ADD COLUMN storage_tier TEXT NOT NULL DEFAULT '';
ALTER TABLE scim_users ADD COLUMN title TEXT NOT NULL DEFAULT '';
ALTER TABLE scim_users ADD COLUMN enterprise TEXT NOT NULL DEFAULT '';
