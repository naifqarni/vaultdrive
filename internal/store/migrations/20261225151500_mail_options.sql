-- Header options of a notice in the mail outbox (internal/server/mail_outbox.go),
-- as the JSON of mail.Options: the List-Unsubscribe address of an activity
-- digest. Empty for most rows.
ALTER TABLE mail_outbox ADD COLUMN options TEXT NOT NULL DEFAULT '';
