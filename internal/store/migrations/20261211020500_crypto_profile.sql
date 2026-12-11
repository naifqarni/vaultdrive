-- The post-quantum profile an organization's new keys use (docs/crypto-cnsa.md):
-- '' follows the server's VAULTDRIVE_CRYPTO_PROFILE, 'standard' is Proton's
-- ML-KEM-768 + X25519 / ML-DSA-65 + Ed25519, 'cnsa' is ML-KEM-1024 + P-521 /
-- ML-DSA-87 + P-521.
ALTER TABLE organizations ADD COLUMN crypto_profile TEXT NOT NULL DEFAULT '';
