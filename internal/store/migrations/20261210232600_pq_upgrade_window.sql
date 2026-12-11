-- Accounts get post-quantum keys by default: the web apps add them in the
-- background after a sign-in. Until this time (Unix seconds), set at each
-- sign-in, the server takes the account's first v6 keys without asking for
-- the password again (internal/server/keys_pqc.go).
ALTER TABLE users ADD COLUMN pq_upgrade_until INTEGER NOT NULL DEFAULT 0;
