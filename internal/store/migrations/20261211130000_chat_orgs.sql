-- vaultdrive Chat (internal/server/chat_org.go): each organization's space and
-- #general room on the chat server, made by the Drive server.
CREATE TABLE IF NOT EXISTS chat_orgs(
  org_id TEXT PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
  space_id TEXT NOT NULL,
  room_id TEXT NOT NULL,
  synced INTEGER NOT NULL DEFAULT 0
);
