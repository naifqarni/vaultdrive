-- Indexes for per-user and per-share lookups (docs/architecture.md, section 6).
--
-- GET /core/v4/users and every core event poll read the user's addresses,
-- keys and recovery secrets; without these indexes each read scanned the
-- whole table, which is unnoticeable with a few accounts and a full scan per
-- request with a million. Found by running the load test on Postgres with
-- sequential scans disabled (docs/performance.md).
CREATE INDEX IF NOT EXISTS addresses_user ON addresses(user_id, ord);
CREATE INDEX IF NOT EXISTS address_keys_address ON address_keys(address_id);
CREATE INDEX IF NOT EXISTS user_keys_user ON user_keys(user_id);
CREATE INDEX IF NOT EXISTS recovery_secrets_user ON recovery_secrets(user_id);
CREATE INDEX IF NOT EXISTS fido2_keys_user ON fido2_keys(user_id);
CREATE INDEX IF NOT EXISTS share_urls_share ON share_urls(share_id);
