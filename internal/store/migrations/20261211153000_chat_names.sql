-- vaultdrive Chat (internal/server/chat.go, chat_reconcile.go).
--
-- chat_names: which Drive account a chat name (Matrix localpart) belongs to.
-- The first account that signs in to chat under a name keeps it; another
-- account whose login name maps to the same one is refused, so nobody gets
-- someone else's chat account by taking a similar or a freed login name.
-- holder is the Drive user ID. Rows stay when the account is deleted, on
-- purpose: the name is not handed to whoever gets the login name next.
-- state is what the chat server was last told about the account: 0 in use,
-- 1 locked (the Drive account is suspended or disabled), 2 deactivated (the
-- Drive account is gone).
CREATE TABLE IF NOT EXISTS chat_names(
  localpart TEXT PRIMARY KEY,
  holder TEXT NOT NULL,
  state INTEGER NOT NULL DEFAULT 0
);

-- The rooms Drive made for organizations, kept apart from chat_orgs (whose
-- rows go with their organization) so that a deleted organization's space
-- and #general can still be found and removed from the chat server.
CREATE TABLE IF NOT EXISTS chat_org_rooms(
  room_id TEXT PRIMARY KEY,
  org_id TEXT NOT NULL
);
INSERT INTO chat_org_rooms(room_id, org_id) SELECT space_id, org_id FROM chat_orgs WHERE space_id<>'' ON CONFLICT(room_id) DO NOTHING;
INSERT INTO chat_org_rooms(room_id, org_id) SELECT room_id, org_id FROM chat_orgs WHERE room_id<>'' ON CONFLICT(room_id) DO NOTHING;

-- chat_orgs.members is a digest of the members the organization's rooms were
-- last synced for: when it no longer matches, someone joined, left or was
-- disabled, and the rooms are synced again without waiting for a sign-in.
ALTER TABLE chat_orgs ADD COLUMN members TEXT NOT NULL DEFAULT '';
