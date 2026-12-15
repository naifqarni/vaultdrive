-- Key transparency epochs (kt_epochs.go, docs/key-transparency.md).
--
-- kt_epochs: one row per epoch, the hash chain the clients check. The
-- certificate columns stay empty until the server gets epoch certificates.
CREATE TABLE IF NOT EXISTS kt_epochs(
  epoch_id INTEGER PRIMARY KEY,
  tree_hash TEXT NOT NULL,
  chain_hash TEXT NOT NULL,
  prev_chain_hash TEXT NOT NULL,
  claimed_time INTEGER NOT NULL,
  certificate TEXT NOT NULL DEFAULT '',
  certificate_issuer INTEGER NOT NULL DEFAULT 0,
  certificate_time INTEGER NOT NULL DEFAULT 0,
  domain TEXT NOT NULL DEFAULT ''
);

-- kt_leaves: every leaf of the tree (hex), from the epoch that added it on.
-- A leaf never changes or goes away, so the tree of any epoch is the leaves
-- added up to it. kind is the proof type: 1 a signed key list, 2 an
-- obsolescence token.
CREATE TABLE IF NOT EXISTS kt_leaves(
  leaf_key TEXT PRIMARY KEY,
  leaf_value TEXT NOT NULL,
  epoch_id INTEGER NOT NULL,
  kind INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS kt_leaves_epoch ON kt_leaves(epoch_id);

-- kt_identities: the address that holds a canonical address in the tree,
-- named by the first 28 bytes of its VRF output (hex). The first address
-- included holds it for good, so another address with the same canonical
-- form (j.doe and jdoe, or one made after the first was deleted) cannot
-- add revisions under it. The row stays after the address is deleted.
CREATE TABLE IF NOT EXISTS kt_identities(
  vrf_prefix TEXT PRIMARY KEY,
  holder TEXT NOT NULL,
  epoch_id INTEGER NOT NULL
);
