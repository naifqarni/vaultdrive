-- Where a block's data is stored (internal/server/files.go, uploadBlock).
--
-- Each upload attempt stores its data under a key of its own (the block ID,
-- a dot and random bits) and then points the row at it, only while the
-- revision is a draft. An attempt that arrives after the commit can then
-- no longer change a committed file's data, which it could when every
-- attempt wrote over the block ID. Empty for blocks stored under their ID:
-- those stored before this migration, small uploads and copies, which are
-- written once with their row.
ALTER TABLE blocks ADD COLUMN storage_key TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS blocks_storage_key ON blocks(storage_key) WHERE storage_key<>'';
