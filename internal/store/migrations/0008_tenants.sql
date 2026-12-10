-- Tenants and the audit log (docs/architecture.md, section 3a).
--
-- The tenant is the organization: a member's tenant is their organization's
-- ID, and an account outside any organization is a tenant of one, with its
-- own user ID. Users and volumes carry the tenant; every drive row (shares,
-- links, revisions, blocks, events) belongs to exactly one volume, so the
-- volume's tenant is the row's tenant.
--
-- The triggers keep the column right whichever code path changes the
-- membership (sign-up, admin-created members, invitations accepted, members
-- removed, organizations deleted), so no handler can forget to: joining or
-- leaving an organization moves the user and all of their volumes in the
-- same transaction.
ALTER TABLE users ADD COLUMN tenant_id TEXT NOT NULL DEFAULT '';
ALTER TABLE volumes ADD COLUMN tenant_id TEXT NOT NULL DEFAULT '';

UPDATE users SET tenant_id = COALESCE(
  (SELECT org_id FROM org_members WHERE user_id = users.id), users.id);
UPDATE volumes SET tenant_id = (SELECT tenant_id FROM users WHERE id = volumes.user_id);

CREATE INDEX IF NOT EXISTS users_tenant ON users(tenant_id);
CREATE INDEX IF NOT EXISTS volumes_tenant ON volumes(tenant_id);

CREATE TRIGGER IF NOT EXISTS users_tenant_insert AFTER INSERT ON users WHEN NEW.tenant_id = ''
BEGIN
  UPDATE users SET tenant_id = COALESCE(
    (SELECT org_id FROM org_members WHERE user_id = NEW.id), NEW.id) WHERE id = NEW.id;
END;

CREATE TRIGGER IF NOT EXISTS users_tenant_move AFTER UPDATE OF tenant_id ON users
  WHEN NEW.tenant_id <> OLD.tenant_id
BEGIN
  UPDATE volumes SET tenant_id = NEW.tenant_id WHERE user_id = NEW.id;
END;

CREATE TRIGGER IF NOT EXISTS volumes_tenant_insert AFTER INSERT ON volumes
BEGIN
  UPDATE volumes SET tenant_id = (SELECT tenant_id FROM users WHERE id = NEW.user_id) WHERE id = NEW.id;
END;

CREATE TRIGGER IF NOT EXISTS org_members_tenant_insert AFTER INSERT ON org_members
  WHEN NEW.user_id IS NOT NULL
BEGIN
  UPDATE users SET tenant_id = NEW.org_id WHERE id = NEW.user_id;
END;

CREATE TRIGGER IF NOT EXISTS org_members_tenant_update AFTER UPDATE OF user_id, org_id ON org_members
BEGIN
  UPDATE users SET tenant_id = id WHERE id = OLD.user_id AND OLD.user_id IS NOT NULL
    AND (NEW.user_id IS NULL OR NEW.user_id <> OLD.user_id);
  UPDATE users SET tenant_id = NEW.org_id WHERE id = NEW.user_id;
END;

CREATE TRIGGER IF NOT EXISTS org_members_tenant_delete AFTER DELETE ON org_members
  WHEN OLD.user_id IS NOT NULL
BEGIN
  UPDATE users SET tenant_id = id WHERE id = OLD.user_id;
END;

-- Append-only, tenant-scoped audit log of security-relevant actions. It holds
-- IDs, never names or contents (those are encrypted anyway).
CREATE TABLE IF NOT EXISTS audit_events(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id TEXT NOT NULL,
  time INTEGER NOT NULL,
  actor_user TEXT NOT NULL DEFAULT '',
  actor_session TEXT NOT NULL DEFAULT '',
  action TEXT NOT NULL,
  target TEXT NOT NULL DEFAULT '',
  client_ip TEXT NOT NULL DEFAULT '',
  request_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS audit_events_tenant_time ON audit_events(tenant_id, time);
