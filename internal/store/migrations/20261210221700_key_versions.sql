-- OpenPGP key versions (docs/crypto.md, section 10). Accounts that opt in to
-- post-quantum keys hold a v6 key next to their v4 one: an address then has
-- one primary key per version, and the user's v6 key becomes the primary user
-- key. Every key stored before this migration is v4: the clients only make
-- v6 keys after the opt-in, which this server did not offer until now.
ALTER TABLE user_keys ADD COLUMN key_version INTEGER NOT NULL DEFAULT 4;
ALTER TABLE address_keys ADD COLUMN key_version INTEGER NOT NULL DEFAULT 4;
