-- Public links of a calendar ("Share with anyone", calendar_links.go).
--
-- calendar_urls: one row per link. access_level is ACCESS_LEVEL (0 busy
-- times only, 1 full). The link's secret cache key never reaches the server
-- in the clear except in the feed's URL: it is kept encrypted to the
-- calendar key (encrypted_cache_key), with a salted SHA-256 the feed checks
-- it against (cache_key_salt, cache_key_hash). A full link also holds the
-- calendar passphrase XORed with the link's passphrase key
-- (encrypted_passphrase), for passphrase_id; the key is only in the URL.
-- encrypted_purpose is the owner's note, encrypted to the calendar key.
CREATE TABLE IF NOT EXISTS calendar_urls(
  id TEXT PRIMARY KEY,
  calendar_id TEXT NOT NULL REFERENCES calendars(id) ON DELETE CASCADE,
  access_level INTEGER NOT NULL,
  cache_key_salt TEXT NOT NULL,
  cache_key_hash TEXT NOT NULL,
  encrypted_cache_key TEXT NOT NULL,
  encrypted_passphrase TEXT,
  passphrase_id TEXT,
  encrypted_purpose TEXT,
  create_time INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS calendar_urls_calendar ON calendar_urls(calendar_id);
