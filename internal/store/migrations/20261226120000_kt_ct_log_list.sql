-- kt_ct_log_list: Google's Certificate Transparency log list, which the
-- server serves to the web clients so that their key transparency does not
-- switch itself off 70 days after their build (internal/server/kt_ctlist.go,
-- docs/key-transparency.md "The CT log list"). One row, id 1, replaced only
-- by a newer list.
--
-- list: log_list.json, the exact bytes Google signed.
-- signature: log_list.sig, base64.
-- list_time: the list's log_list_timestamp (Unix seconds).
-- version: the list's version.
-- stored: when it was stored (Unix seconds).
-- source: fetch (from Google or the configured mirror) or import (by hand).
CREATE TABLE IF NOT EXISTS kt_ct_log_list(
  id INTEGER PRIMARY KEY,
  list TEXT NOT NULL,
  signature TEXT NOT NULL,
  list_time INTEGER NOT NULL,
  version TEXT NOT NULL,
  stored INTEGER NOT NULL,
  source TEXT NOT NULL
);
