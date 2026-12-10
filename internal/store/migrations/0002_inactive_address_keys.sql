-- Address keys the user marked inactive (PUT /core/v4/keys/address/active):
-- keys they can no longer decrypt, for example after a password reset.
CREATE TABLE IF NOT EXISTS inactive_address_keys(
  key_id TEXT PRIMARY KEY REFERENCES address_keys(id) ON DELETE CASCADE
);
