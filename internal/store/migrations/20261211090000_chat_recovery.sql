-- vaultdrive Chat (deploy/chat, docs/chat.md): each user's Matrix recovery key,
-- encrypted in the browser to the user's own primary key, so that unlocking
-- Drive also unlocks chat. The server stores the armored message as is and
-- can't read it.
CREATE TABLE IF NOT EXISTS chat_recovery(
  user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  storage_key TEXT NOT NULL,
  message TEXT NOT NULL,
  update_time INTEGER NOT NULL
);
