-- Address keys a password reset by email turned off (account_reset_email.go),
-- as opposed to keys the owner turned off themselves: only those come back
-- when the reset's user key is reactivated (account_extras.go).
ALTER TABLE inactive_address_keys ADD COLUMN by_reset INTEGER NOT NULL DEFAULT 0;
