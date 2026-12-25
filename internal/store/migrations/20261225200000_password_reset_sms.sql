-- Password reset by text message (internal/server/account_reset_sms.go).
--
-- An account still has one reset code at a time; channel says where it was
-- sent, 'email' (the recovery email) or 'sms' (the recovery phone). A code
-- redeems only through the channel and for the destination it was sent to
-- (its HMAC is bound to that destination).
ALTER TABLE password_reset_codes ADD COLUMN channel TEXT NOT NULL DEFAULT 'email';
