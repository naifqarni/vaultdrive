-- Organization roles held by members (permissions/v1). Only predefined roles
-- exist, so role_id is one of their fixed IDs (see internal/server/org_roles.go).
CREATE TABLE IF NOT EXISTS org_role_assignments(
  member_id TEXT NOT NULL,
  role_id TEXT NOT NULL,
  created INTEGER NOT NULL,
  PRIMARY KEY(member_id, role_id)
);
