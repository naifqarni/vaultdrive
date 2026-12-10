-- Moving from Nextcloud (docs/nextcloud-migration.md): where each user is
-- with the move of their files from the Nextcloud server the operator named
-- (VAULTDRIVE_NEXTCLOUD_URL). The browser does the move and encrypts every
-- file and name itself, so this row holds no paths, names or credentials:
-- only the state, the counts the browser reports, and when.
--
-- state: '' not asked yet, 'later' asked and put off, 'declined' never,
-- 'in_progress' started and not finished, 'done' finished.
CREATE TABLE IF NOT EXISTS nextcloud_migrations(
  user_id TEXT PRIMARY KEY,
  state TEXT NOT NULL DEFAULT '',
  folders INTEGER NOT NULL DEFAULT 0,      -- found in Nextcloud
  files INTEGER NOT NULL DEFAULT 0,
  bytes INTEGER NOT NULL DEFAULT 0,
  done_files INTEGER NOT NULL DEFAULT 0,   -- moved, or already there
  done_bytes INTEGER NOT NULL DEFAULT 0,
  failed_files INTEGER NOT NULL DEFAULT 0,
  shares_done INTEGER NOT NULL DEFAULT 0,  -- shares made again in vaultdrive
  shares_skipped INTEGER NOT NULL DEFAULT 0,
  started INTEGER NOT NULL DEFAULT 0,
  updated INTEGER NOT NULL DEFAULT 0,
  finished INTEGER NOT NULL DEFAULT 0
);
