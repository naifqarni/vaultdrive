// Package store owns the SQLite database that holds all server metadata.
//
// Everything the server stores about files is ciphertext produced by the
// client: names, keys, passphrases, extended attributes and blocks. The
// server never holds a key that can decrypt any of it.
package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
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
-- Address keys the user marked inactive (PUT /core/v4/keys/address/active):
-- keys they can no longer decrypt, for example after a password reset.
CREATE TABLE IF NOT EXISTS inactive_address_keys(
  key_id TEXT PRIMARY KEY REFERENCES address_keys(id) ON DELETE CASCADE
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
  created INTEGER NOT NULL,
  passphrase_key_packet TEXT,
  name_key_packet TEXT,
  editors_can_share INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS shares_link ON shares(link_id);
CREATE TABLE IF NOT EXISTS invitations(
  id TEXT PRIMARY KEY,
  share_id TEXT NOT NULL REFERENCES shares(id),
  inviter_email TEXT NOT NULL,
  invitee_email TEXT NOT NULL COLLATE NOCASE,
  invitee_user_id TEXT NOT NULL,
  invitee_address_id TEXT NOT NULL,
  permissions INTEGER NOT NULL,
  key_packet TEXT NOT NULL,
  key_packet_sig TEXT NOT NULL,
  created INTEGER NOT NULL,
  UNIQUE(share_id, invitee_user_id)
);
CREATE TABLE IF NOT EXISTS external_invitations(
  id TEXT PRIMARY KEY,
  share_id TEXT NOT NULL REFERENCES shares(id),
  inviter_email TEXT NOT NULL,
  invitee_email TEXT NOT NULL COLLATE NOCASE,
  permissions INTEGER NOT NULL,
  signature TEXT NOT NULL,
  created INTEGER NOT NULL,
  UNIQUE(share_id, invitee_email)
);
CREATE TABLE IF NOT EXISTS members(
  id TEXT PRIMARY KEY,
  share_id TEXT NOT NULL REFERENCES shares(id),
  user_id TEXT NOT NULL,
  address_id TEXT NOT NULL,
  email TEXT NOT NULL,
  inviter_email TEXT NOT NULL,
  permissions INTEGER NOT NULL,
  key_packet TEXT NOT NULL,
  key_packet_sig TEXT NOT NULL,
  session_key_sig TEXT NOT NULL,
  created INTEGER NOT NULL,
  UNIQUE(share_id, user_id)
);
CREATE INDEX IF NOT EXISTS members_user ON members(user_id);
CREATE TABLE IF NOT EXISTS share_urls(
  id TEXT PRIMARY KEY,
  share_id TEXT NOT NULL REFERENCES shares(id),
  token TEXT NOT NULL UNIQUE,
  creator_email TEXT NOT NULL,
  permissions INTEGER NOT NULL,
  flags INTEGER NOT NULL,
  url_password_salt TEXT NOT NULL,
  share_password_salt TEXT NOT NULL,
  srp_verifier TEXT NOT NULL,
  srp_modulus_id TEXT NOT NULL,
  share_passphrase_key_packet TEXT NOT NULL,
  password TEXT NOT NULL,
  name TEXT,
  max_accesses INTEGER NOT NULL DEFAULT 0,
  num_accesses INTEGER NOT NULL DEFAULT 0,
  expires INTEGER,
  last_access INTEGER,
  created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS bookmarks(
  user_id TEXT NOT NULL,
  share_url_id TEXT NOT NULL,
  encrypted_url_password TEXT,
  address_id TEXT NOT NULL,
  address_key_id TEXT NOT NULL,
  created INTEGER NOT NULL,
  modified INTEGER NOT NULL,
  PRIMARY KEY(user_id, share_url_id)
);
CREATE TABLE IF NOT EXISTS public_created(
  link_id TEXT PRIMARY KEY,
  uid TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS address_settings(
  address_id TEXT PRIMARY KEY,
  display_name TEXT NOT NULL,
  signature TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS labels(
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  parent_id TEXT,
  name TEXT NOT NULL,
  type INTEGER NOT NULL,
  color TEXT NOT NULL,
  ord INTEGER NOT NULL,
  notify INTEGER NOT NULL,
  expanded INTEGER NOT NULL,
  sticky INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS contacts(
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  name TEXT NOT NULL,
  cards TEXT NOT NULL,
  created INTEGER NOT NULL,
  modified INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS contact_emails(
  id TEXT PRIMARY KEY,
  contact_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  name TEXT NOT NULL,
  email TEXT NOT NULL,
  ord INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS kt_verified_epochs(
  address_id TEXT PRIMARY KEY,
  data TEXT NOT NULL,
  signature TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS public_sessions(
  uid TEXT PRIMARY KEY,
  share_url_id TEXT NOT NULL,
  access_hash TEXT NOT NULL,
  expires INTEGER NOT NULL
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
-- Account-level events served on core/v4, v5 and v6 events.
CREATE TABLE IF NOT EXISTS user_events(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id TEXT NOT NULL,
  kind INTEGER NOT NULL,           -- 1 user or used space changed, 2 access to a share changed
  created INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS user_events_user ON user_events(user_id, id);
-- The last User object announced to a user, to notice changes.
CREATE TABLE IF NOT EXISTS user_snapshots(user_id TEXT PRIMARY KEY, hash TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS devices(
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  user_id TEXT NOT NULL REFERENCES users(id),
  volume_id TEXT NOT NULL REFERENCES volumes(id),
  share_id TEXT NOT NULL,          -- the device share (type 3)
  link_id TEXT NOT NULL,           -- root folder of the device
  type INTEGER NOT NULL,           -- 1 Windows, 2 macOS, 3 Linux
  sync_state INTEGER NOT NULL,     -- 0 disabled, 1 enabled
  name TEXT NOT NULL DEFAULT '',   -- deprecated name on the share; new clients name the root folder
  last_sync INTEGER,
  created INTEGER NOT NULL,
  modified INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS devices_user ON devices(user_id, seq);
CREATE TABLE IF NOT EXISTS drive_settings(
  user_id TEXT PRIMARY KEY REFERENCES users(id),
  settings TEXT NOT NULL           -- JSON object of the settings the user changed
);
CREATE TABLE IF NOT EXISTS recently_accessed(
  user_id TEXT NOT NULL REFERENCES users(id),
  volume_id TEXT NOT NULL,
  link_id TEXT NOT NULL,
  access_time INTEGER NOT NULL,
  PRIMARY KEY(user_id, volume_id, link_id)
);
CREATE INDEX IF NOT EXISTS recently_accessed_time ON recently_accessed(user_id, access_time);
CREATE TABLE IF NOT EXISTS search_keys(
  user_id TEXT PRIMARY KEY REFERENCES users(id),
  encrypted_key TEXT NOT NULL,
  version INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS search_extracts(
  volume_id TEXT NOT NULL,
  link_id TEXT NOT NULL,
  extractor TEXT NOT NULL,
  version TEXT NOT NULL,           -- extractor version that made the extract
  revision_id TEXT NOT NULL,       -- revision it was made from, '' for a folder
  link_event INTEGER NOT NULL,     -- the link's latest event when it was made
  blob_id TEXT NOT NULL,           -- changes whenever the data is replaced
  data TEXT NOT NULL,
  user_id TEXT NOT NULL,           -- whose search index it belongs to; key_user is wrapped for them
  key_user TEXT NOT NULL,
  key_v1 TEXT,
  key_v2 TEXT,
  client_uid TEXT NOT NULL,
  created INTEGER NOT NULL,
  PRIMARY KEY(user_id, volume_id, link_id, extractor)
);
CREATE TABLE IF NOT EXISTS search_issues(
  user_id TEXT NOT NULL,
  volume_id TEXT NOT NULL,
  link_id TEXT NOT NULL,
  extractor TEXT NOT NULL,
  version TEXT NOT NULL,
  revision_id TEXT NOT NULL,
  link_event INTEGER NOT NULL,
  reason TEXT NOT NULL,
  client_uid TEXT NOT NULL,
  created INTEGER NOT NULL,
  PRIMARY KEY(user_id, volume_id, link_id, extractor)
);
CREATE INDEX IF NOT EXISTS events_link ON events(volume_id, link_id, id);
CREATE TABLE IF NOT EXISTS search_leases(
  user_id TEXT NOT NULL,
  volume_id TEXT NOT NULL,
  link_id TEXT NOT NULL,
  extractor TEXT NOT NULL,
  client_uid TEXT NOT NULL,
  deadline INTEGER NOT NULL,
  PRIMARY KEY(user_id, volume_id, link_id, extractor)
);

-- Photos. A photos volume is a row in volumes plus a row here. A photo is a
-- file link on that volume with a row in photos; an album is a link of type 3.
CREATE TABLE IF NOT EXISTS photo_volumes(
  volume_id TEXT PRIMARY KEY REFERENCES volumes(id),
  user_id TEXT NOT NULL REFERENCES users(id)
);
CREATE TABLE IF NOT EXISTS photos(
  link_id TEXT PRIMARY KEY REFERENCES links(id) ON DELETE CASCADE,
  volume_id TEXT NOT NULL,
  capture_time INTEGER NOT NULL,
  content_hash TEXT NOT NULL,
  main_link_id TEXT REFERENCES links(id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS photos_timeline ON photos(volume_id, capture_time);
CREATE INDEX IF NOT EXISTS photos_main ON photos(main_link_id);
CREATE TABLE IF NOT EXISTS photo_tags(
  link_id TEXT NOT NULL REFERENCES links(id) ON DELETE CASCADE,
  tag INTEGER NOT NULL,
  PRIMARY KEY(link_id, tag)
);
CREATE TABLE IF NOT EXISTS albums(
  link_id TEXT PRIMARY KEY REFERENCES links(id) ON DELETE CASCADE,
  volume_id TEXT NOT NULL,
  locked INTEGER NOT NULL DEFAULT 0,
  cover_link_id TEXT REFERENCES links(id) ON DELETE SET NULL,
  last_activity INTEGER NOT NULL
);
-- A photo of the timeline that was added to an album. The name, hash and
-- passphrase are the copies the client encrypted for the album's key.
CREATE TABLE IF NOT EXISTS album_photos(
  album_id TEXT NOT NULL REFERENCES links(id) ON DELETE CASCADE,
  link_id TEXT NOT NULL REFERENCES links(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  name_hash TEXT NOT NULL,
  content_hash TEXT NOT NULL,
  node_passphrase TEXT NOT NULL,
  node_passphrase_sig TEXT,
  signature_email TEXT,
  name_signature_email TEXT,
  added INTEGER NOT NULL,
  PRIMARY KEY(album_id, link_id)
);
CREATE INDEX IF NOT EXISTS album_photos_link ON album_photos(link_id);
CREATE TABLE IF NOT EXISTS photo_tag_migrations(
  volume_id TEXT PRIMARY KEY REFERENCES volumes(id),
  finished INTEGER NOT NULL,
  last_link_id TEXT NOT NULL,
  last_capture_time INTEGER NOT NULL,
  last_timestamp INTEGER NOT NULL,
  client_uid TEXT
);

-- Account area: per-session extras, sessions without a user, session forks
-- and user settings.
CREATE TABLE IF NOT EXISTS session_info(
  uid TEXT PRIMARY KEY,
  local_id INTEGER NOT NULL DEFAULT 0,
  persistent INTEGER NOT NULL DEFAULT 0,
  client_key TEXT,
  parent_uid TEXT,                 -- set on a fork that ends with its parent
  scope_until INTEGER NOT NULL DEFAULT 0  -- re-authenticated ("password" scope) until this time
);
CREATE TABLE IF NOT EXISTS guest_sessions(
  uid TEXT PRIMARY KEY,
  access_hash TEXT NOT NULL,
  refresh_hash TEXT NOT NULL,
  access_expires INTEGER NOT NULL,
  created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS session_forks(
  selector TEXT PRIMARY KEY,
  user_code TEXT UNIQUE,           -- set when the receiving device started the fork
  user_id TEXT,                    -- NULL until a signed-in session pushes into it
  parent_uid TEXT,
  payload TEXT,
  independent INTEGER NOT NULL DEFAULT 0,
  expires INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS user_settings(
  user_id TEXT PRIMARY KEY REFERENCES users(id),
  data TEXT NOT NULL               -- JSON object of the values the user changed
);

-- Last block activity (block URLs requested or a block received) of a draft
-- revision. The garbage collector deletes drafts that stay quiet too long.
CREATE TABLE IF NOT EXISTS upload_activity(
  revision_id TEXT PRIMARY KEY,
  at INTEGER NOT NULL
);
-- Proton Docs. Commits and updates are docs-proto messages whose content is
-- encrypted by the clients; comment contents are encrypted too.
CREATE TABLE IF NOT EXISTS doc_commits(
  id TEXT PRIMARY KEY,
  volume_id TEXT NOT NULL,
  link_id TEXT NOT NULL,
  data BLOB NOT NULL,              -- serialized Commit
  created INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS doc_commits_doc ON doc_commits(volume_id, link_id);
CREATE TABLE IF NOT EXISTS doc_updates(
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  volume_id TEXT NOT NULL,
  link_id TEXT NOT NULL,
  data BLOB NOT NULL,              -- serialized DocumentUpdate not yet in a commit
  created INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS doc_updates_doc ON doc_updates(volume_id, link_id, seq);
CREATE TABLE IF NOT EXISTS doc_locks(
  volume_id TEXT NOT NULL,
  link_id TEXT NOT NULL,
  lock_id TEXT NOT NULL,
  commit_id TEXT NOT NULL,
  expires INTEGER NOT NULL,
  PRIMARY KEY(volume_id, link_id)
);
CREATE TABLE IF NOT EXISTS doc_threads(
  id TEXT PRIMARY KEY,
  volume_id TEXT NOT NULL,
  link_id TEXT NOT NULL,
  mark TEXT NOT NULL,
  type INTEGER NOT NULL,           -- 1 comment, 2 suggestion
  state INTEGER NOT NULL,          -- 1 active, 2 resolved, 4 accepted, 5 rejected
  created INTEGER NOT NULL,
  modified INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS doc_threads_doc ON doc_threads(volume_id, link_id);
CREATE TABLE IF NOT EXISTS doc_comments(
  id TEXT PRIMARY KEY,
  thread_id TEXT NOT NULL REFERENCES doc_threads(id) ON DELETE CASCADE,
  parent_id TEXT,
  type INTEGER NOT NULL,
  content TEXT NOT NULL,           -- encrypted by the client
  author_email TEXT,               -- NULL for an anonymous public-link visitor
  author_user_id TEXT,
  author_url_id TEXT,              -- public link the anonymous author used
  created INTEGER NOT NULL,
  modified INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS doc_comments_thread ON doc_comments(thread_id, created);
CREATE TABLE IF NOT EXISTS doc_recents(
  user_id TEXT NOT NULL,
  volume_id TEXT NOT NULL,
  link_id TEXT NOT NULL,
  last_open INTEGER NOT NULL,
  PRIMARY KEY(user_id, volume_id, link_id)
);
CREATE TABLE IF NOT EXISTS session_limits(
  uid TEXT PRIMARY KEY,
  kind TEXT NOT NULL               -- 'twofactor' until the second factor, 'mnemonic' for a recovery-phrase sign-in
);
CREATE TABLE IF NOT EXISTS session_scope_2fa(
  uid TEXT PRIMARY KEY,
  until INTEGER NOT NULL           -- password scope proven with the second factor too
);
CREATE TABLE IF NOT EXISTS totp(
  user_id TEXT PRIMARY KEY REFERENCES users(id),
  secret TEXT,                     -- base32; NULL while only a pending secret exists
  pending TEXT,                    -- secret handed out for setup, not confirmed yet
  last_step INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS totp_recovery_codes(
  user_id TEXT NOT NULL REFERENCES users(id),
  code_hash TEXT NOT NULL,
  PRIMARY KEY(user_id, code_hash)
);
CREATE TABLE IF NOT EXISTS fido2_keys(
  id TEXT PRIMARY KEY,             -- credential ID, base64url without padding
  user_id TEXT NOT NULL REFERENCES users(id),
  public_key BLOB NOT NULL,        -- COSE key
  name TEXT NOT NULL,
  format TEXT NOT NULL,
  sign_count INTEGER NOT NULL DEFAULT 0,
  created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS mnemonics(
  user_id TEXT PRIMARY KEY REFERENCES users(id),
  status INTEGER NOT NULL,         -- MnemonicStatus: 0 disabled, 1 enabled but not set, 3 set
  key_salt TEXT,
  srp_salt BLOB,
  srp_verifier BLOB
);
CREATE TABLE IF NOT EXISTS mnemonic_keys(
  key_id TEXT PRIMARY KEY REFERENCES user_keys(id),
  user_id TEXT NOT NULL REFERENCES users(id),
  private_key TEXT NOT NULL        -- user key locked with the phrase
);
CREATE TABLE IF NOT EXISTS recovery_secrets(
  key_id TEXT PRIMARY KEY REFERENCES user_keys(id),
  user_id TEXT NOT NULL REFERENCES users(id),
  secret TEXT NOT NULL,
  signature TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS session_recovery(
  user_id TEXT PRIMARY KEY REFERENCES users(id),
  state INTEGER NOT NULL,          -- 1 grace period, 2 cancelled, 3 insecure (computed from end_time)
  reason INTEGER,
  start_time INTEGER NOT NULL,
  end_time INTEGER NOT NULL,
  uid TEXT NOT NULL
);
-- Organizations (multi-user). Every account that is not a member of
-- another organization owns one, created on first use. The organization
-- key and member key copies are made and encrypted by admin clients; the
-- server only stores them.
CREATE TABLE IF NOT EXISTS organizations(
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL,
  private_key TEXT,                -- org key, locked with the passwordless token (or legacy passphrase)
  token TEXT,                      -- passwordless: token encrypted to the creating admin's user key
  signature TEXT,
  passwordless INTEGER NOT NULL DEFAULT 1,
  backup_private_key TEXT,
  backup_key_salt TEXT,
  fingerprint_signature TEXT,
  fingerprint_signature_address TEXT,
  settings TEXT NOT NULL DEFAULT '{}',
  logo BLOB,
  logo_id TEXT
);
CREATE TABLE IF NOT EXISTS org_members(
  id TEXT PRIMARY KEY,             -- the member ID clients see
  org_id TEXT NOT NULL REFERENCES organizations(id),
  user_id TEXT UNIQUE REFERENCES users(id), -- NULL while an invitation is pending
  role INTEGER NOT NULL,           -- 1 member, 2 admin
  private INTEGER NOT NULL,        -- 1 unreadable by admins
  state INTEGER NOT NULL DEFAULT 1, -- 0 disabled, 1 enabled, 2 invited
  owner INTEGER NOT NULL DEFAULT 0, -- the account that created the organization
  max_vpn INTEGER NOT NULL DEFAULT 0,
  max_ai INTEGER NOT NULL DEFAULT 0,
  max_lumo INTEGER NOT NULL DEFAULT 0,
  temporary_password INTEGER NOT NULL DEFAULT 0,
  org_key_token TEXT,              -- admins: org key token for this admin (activation or invitation)
  org_key_signature TEXT,
  org_key_signature_address_id TEXT,
  org_key_encryption_address_id TEXT,
  org_key_state INTEGER NOT NULL DEFAULT 0, -- MEMBER_ORG_KEY_STATE
  invite_email TEXT,
  invite_max_space INTEGER,
  created INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS org_members_org ON org_members(org_id);
CREATE TABLE IF NOT EXISTS org_member_keys(
  key_id TEXT PRIMARY KEY,         -- user_keys.id
  org_private_key TEXT NOT NULL,   -- the user key locked with org_token
  org_token TEXT NOT NULL          -- encrypted to the organization key
);
-- Members who joined by invitation with an account of their own: removing
-- them from the organization leaves their account alone.
CREATE TABLE IF NOT EXISTS org_invited_members(
  member_id TEXT PRIMARY KEY
);
-- An admin's request to manage a private member's keys (unprivatization),
-- and the member's answer.
CREATE TABLE IF NOT EXISTS org_unprivatizations(
  member_id TEXT PRIMARY KEY,
  state INTEGER NOT NULL,          -- 1 pending (asked), 2 ready (the member accepted)
  admin_email TEXT NOT NULL,
  invitation_email TEXT NOT NULL,
  invitation_data TEXT,
  invitation_signature TEXT,
  private_keys TEXT,               -- JSON list: the member's user keys locked with the activation token
  activation_token TEXT,           -- that token, encrypted to the organization key
  created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS org_address_keys(
  key_id TEXT PRIMARY KEY,         -- address_keys.id
  org_signature TEXT NOT NULL
);
`

// Store wraps the database handle.
type Store struct {
	DB *sql.DB
	// Dialect is "sqlite" or "postgres". Queries are written for SQLite;
	// a Postgres DB translates them (see postgres.go).
	Dialect string
}

// OpenURL opens the metadata database named by spec: the SQLite file in
// dataDir when spec is empty, or Postgres for a postgres:// or
// postgresql:// URL.
func OpenURL(spec, dataDir string) (*Store, error) {
	switch {
	case spec == "" || spec == "sqlite":
		return Open(dataDir)
	case strings.HasPrefix(spec, "postgres://"), strings.HasPrefix(spec, "postgresql://"):
		return OpenPostgres(spec)
	}
	return nil, fmt.Errorf("unknown database %q (want empty for SQLite, or a postgres:// URL)", spec)
}

// Open opens (and creates if needed) the database in dataDir.
func Open(dataDir string) (*Store, error) {
	dsn := "file:" + filepath.Join(dataDir, "drive.db") +
		"?_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Write transactions take the write lock up front (_txlock=immediate), so
	// concurrent writers queue on the busy timeout instead of failing.
	db.SetMaxOpenConns(8)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}
	return &Store{DB: db, Dialect: "sqlite"}, nil
}

func (s *Store) Close() error { return s.DB.Close() }

// NewID returns a random URL-safe identifier. It never contains '~', which
// clients use to join identifiers into composite UIDs.
func NewID() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Now returns the current unix time in seconds.
func Now() int64 { return time.Now().Unix() }

// Secret returns a persistent random server secret, creating it on first use.
func (s *Store) Secret(name string) ([]byte, error) {
	var v []byte
	err := s.DB.QueryRow(`SELECT v FROM meta WHERE k=?`, name).Scan(&v)
	if err == nil {
		return v, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	v = make([]byte, 32)
	if _, err := rand.Read(v); err != nil {
		return nil, err
	}
	if _, err := s.DB.Exec(`INSERT INTO meta(k,v) VALUES(?,?)`, name, v); err != nil {
		return nil, err
	}
	return v, nil
}

// Tx runs fn in a transaction, committing if it returns nil and rolling
// back otherwise. If fn panics the transaction is rolled back before the
// panic continues: transactions take the write lock up front, so one left
// open would stall every later write.
func (s *Store) Tx(fn func(tx *sql.Tx) error) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	committed = true
	return tx.Commit()
}
