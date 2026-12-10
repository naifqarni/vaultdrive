-- Used space per volume, kept by triggers (docs/architecture.md, section 6).
--
-- GET /core/v4/users, every core event poll and every quota check used to
-- sum the size of every uploaded block of the user: a scan that grows with
-- the user's data, on the most frequent calls. The triggers keep the sum per
-- volume as blocks are uploaded, replaced and deleted, whichever code path
-- does it (uploads, commits, copies, the garbage collector), so reading it is
-- one row per volume.
CREATE TABLE IF NOT EXISTS volume_usage(
  volume_id TEXT PRIMARY KEY,
  bytes INTEGER NOT NULL DEFAULT 0
);
INSERT INTO volume_usage(volume_id, bytes)
  SELECT volume_id, SUM(size) FROM blocks WHERE uploaded=1 GROUP BY volume_id
  ON CONFLICT(volume_id) DO UPDATE SET bytes=excluded.bytes;

CREATE TRIGGER IF NOT EXISTS blocks_usage_insert AFTER INSERT ON blocks WHEN NEW.uploaded=1
BEGIN
  INSERT INTO volume_usage(volume_id, bytes) VALUES(NEW.volume_id, NEW.size)
    ON CONFLICT(volume_id) DO UPDATE SET bytes=volume_usage.bytes+excluded.bytes;
END;

CREATE TRIGGER IF NOT EXISTS blocks_usage_update AFTER UPDATE OF uploaded, size, volume_id ON blocks
BEGIN
  UPDATE volume_usage SET bytes=bytes-OLD.size WHERE OLD.uploaded=1 AND volume_id=OLD.volume_id;
  INSERT INTO volume_usage(volume_id, bytes) SELECT NEW.volume_id, NEW.size WHERE NEW.uploaded=1
    ON CONFLICT(volume_id) DO UPDATE SET bytes=volume_usage.bytes+excluded.bytes;
END;

CREATE TRIGGER IF NOT EXISTS blocks_usage_delete AFTER DELETE ON blocks WHEN OLD.uploaded=1
BEGIN
  UPDATE volume_usage SET bytes=bytes-OLD.size WHERE volume_id=OLD.volume_id;
END;

-- The volumes of a user: read by every used-space lookup and Drive bootstrap.
CREATE INDEX IF NOT EXISTS volumes_user ON volumes(user_id);
-- Blocks by volume: the garbage collector and volume deletion.
CREATE INDEX IF NOT EXISTS blocks_volume ON blocks(volume_id);
