-- The schema of vaultdrive's first commit (bf45e58), before versioned migrations.
-- migrate_test.go upgrades a database made with it.

CREATE TABLE IF NOT EXISTS meta(k TEXT PRIMARY KEY, v BLOB NOT NULL);

CREATE TABLE IF NOT EXISTS users(
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  display_name TEXT NOT NULL DEFAULT '',
  srp_salt BLOB NOT NULL,
  srp_verifier BLOB NOT NULL,
  key_salt TEXT NOT NULL,
  max_space INTEGER NOT NULL,
  created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS user_keys(
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id),
  private_key TEXT NOT NULL,
  is_primary INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS addresses(
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id),
  email TEXT NOT NULL UNIQUE COLLATE NOCASE,
  ord INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS address_keys(
  id TEXT PRIMARY KEY,
  address_id TEXT NOT NULL REFERENCES addresses(id),
  private_key TEXT NOT NULL,
  public_key TEXT NOT NULL,
  token TEXT NOT NULL,
  signature TEXT NOT NULL,
  is_primary INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions(
  uid TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id),
  access_hash TEXT NOT NULL,
  refresh_hash TEXT NOT NULL,
  access_expires INTEGER NOT NULL,
  created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS volumes(
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id),
  state INTEGER NOT NULL,
  share_id TEXT NOT NULL,
  created INTEGER NOT NULL,
  modified INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS shares(
  id TEXT PRIMARY KEY,
  volume_id TEXT NOT NULL REFERENCES volumes(id),
  type INTEGER NOT NULL,
  link_id TEXT NOT NULL,
  creator TEXT NOT NULL,
  address_id TEXT NOT NULL,
  address_key_id TEXT NOT NULL,
  key TEXT NOT NULL,
  passphrase TEXT NOT NULL,
  passphrase_sig TEXT NOT NULL,
  created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS links(
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  volume_id TEXT NOT NULL REFERENCES volumes(id),
  parent_id TEXT,
  type INTEGER NOT NULL,           -- 1 folder, 2 file
  state INTEGER NOT NULL,          -- 0 draft, 1 active, 2 trashed
  name TEXT NOT NULL,
  name_hash TEXT,
  node_key TEXT NOT NULL,
  node_passphrase TEXT NOT NULL,
  node_passphrase_sig TEXT NOT NULL,
  signature_email TEXT,
  name_signature_email TEXT,
  node_hash_key TEXT,
  xattr TEXT,
  mime TEXT,
  content_key_packet TEXT,
  content_key_packet_sig TEXT,
  active_revision_id TEXT,
  client_uid TEXT,
  created INTEGER NOT NULL,
  modified INTEGER NOT NULL,
  trashed INTEGER
);
CREATE INDEX IF NOT EXISTS links_parent ON links(volume_id, parent_id, state);
CREATE INDEX IF NOT EXISTS links_hash ON links(volume_id, parent_id, name_hash);
CREATE TABLE IF NOT EXISTS revisions(
  id TEXT PRIMARY KEY,
  link_id TEXT NOT NULL,
  volume_id TEXT NOT NULL,
  state INTEGER NOT NULL,          -- 0 draft, 1 active, 2 obsolete
  manifest_sig TEXT,
  xattr TEXT,
  signature_email TEXT,
  size INTEGER NOT NULL DEFAULT 0,
  checksum_verified INTEGER NOT NULL DEFAULT 0,
  client_uid TEXT,
  created INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS revisions_link ON revisions(link_id);
CREATE TABLE IF NOT EXISTS blocks(
  id TEXT PRIMARY KEY,
  revision_id TEXT NOT NULL,
  volume_id TEXT NOT NULL,
  kind INTEGER NOT NULL,           -- 0 content block, 1 thumbnail
  idx INTEGER NOT NULL,            -- block index, or thumbnail type
  hash TEXT NOT NULL DEFAULT '',
  size INTEGER NOT NULL DEFAULT 0,
  enc_signature TEXT,
  signature_email TEXT,
  verifier TEXT,
  uploaded INTEGER NOT NULL DEFAULT 0,
  UNIQUE(revision_id, kind, idx)
);
CREATE TABLE IF NOT EXISTS events(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  volume_id TEXT NOT NULL,
  type INTEGER NOT NULL,           -- 0 delete, 1 create, 2 update content, 3 update metadata
  link_id TEXT NOT NULL,
  parent_id TEXT,
  trashed INTEGER NOT NULL,
  created INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS events_volume ON events(volume_id, id);

