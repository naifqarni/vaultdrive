-- Signed key lists (signed_key_lists.go): every list an address's owner
-- signed over the address's public keys, one row per revision. The latest
-- revision is what the clients read with the address and with its public
-- keys. The epoch columns stay NULL until the server runs key transparency
-- epochs (docs/key-transparency.md).
CREATE TABLE IF NOT EXISTS signed_key_lists(
  address_id TEXT NOT NULL REFERENCES addresses(id),
  revision INTEGER NOT NULL,
  data TEXT NOT NULL,
  signature TEXT NOT NULL,
  min_epoch_id INTEGER,
  max_epoch_id INTEGER,
  expected_min_epoch_id INTEGER,
  created INTEGER NOT NULL,
  PRIMARY KEY(address_id, revision)
);
