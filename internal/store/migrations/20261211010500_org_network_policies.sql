-- Network allow-lists of organizations (internal/server/org_networks.go).
-- networks is a JSON list of {"CIDR": "...", "Label": "..."}.
CREATE TABLE IF NOT EXISTS org_network_policies(
  org_id TEXT PRIMARY KEY,
  enabled INTEGER NOT NULL DEFAULT 0,
  include_guests INTEGER NOT NULL DEFAULT 0,
  networks TEXT NOT NULL DEFAULT '[]',
  updated INTEGER NOT NULL DEFAULT 0,
  updated_by TEXT NOT NULL DEFAULT ''
);
