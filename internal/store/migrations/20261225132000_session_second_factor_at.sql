-- session_info.second_factor_at: when the session gave its second factor to
-- sign in (POST /auth/v4/2fa), 0 if it never did. Reactivating the recovery
-- phrase with the "locked" scope accepts it for a few minutes in place of a
-- second factor given with the password (account_recovery.go, setMnemonic);
-- nothing else does.
ALTER TABLE session_info ADD COLUMN second_factor_at INTEGER NOT NULL DEFAULT 0;
