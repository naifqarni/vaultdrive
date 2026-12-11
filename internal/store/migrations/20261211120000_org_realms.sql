-- Our single sign-on for hosted customers (docs/admin.md, "Our single
-- sign-on"): the operator gives an organization its own realm in the
-- server's Keycloak, and the server keeps the organization's members in step
-- with the realm's users.
--
-- org_realms: the realm made for an organization, and how the last sync with
-- it went.
--
-- sso_subjects: who the provider's subject (the ID token's sub) is here, so a
-- back-channel logout from the provider, which names only the subject, ends
-- the right sessions.
CREATE TABLE IF NOT EXISTS org_realms(
  org_id TEXT PRIMARY KEY,
  realm TEXT NOT NULL UNIQUE,
  created INTEGER NOT NULL,
  synced INTEGER NOT NULL DEFAULT 0,
  sync_error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS sso_subjects(
  org_id TEXT NOT NULL,
  subject TEXT NOT NULL,
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  seen INTEGER NOT NULL,
  PRIMARY KEY(org_id, subject)
);
CREATE INDEX IF NOT EXISTS sso_subjects_user ON sso_subjects(user_id);
