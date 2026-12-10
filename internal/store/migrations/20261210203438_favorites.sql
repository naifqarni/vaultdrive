-- Favorites of the Files page (/drive/v2/favorites, a vaultdrive extension):
-- the files and folders a person starred, newest first. A favorite the person
-- can no longer read (deleted, unshared) is not listed and is dropped from
-- the table the next time the list is read.
CREATE TABLE IF NOT EXISTS favorites(
  user_id TEXT NOT NULL REFERENCES users(id),
  volume_id TEXT NOT NULL,
  link_id TEXT NOT NULL,
  created INTEGER NOT NULL,
  PRIMARY KEY(user_id, volume_id, link_id)
);
CREATE INDEX IF NOT EXISTS favorites_time ON favorites(user_id, created);
