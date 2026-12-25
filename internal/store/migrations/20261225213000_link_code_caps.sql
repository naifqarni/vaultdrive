-- Daily caps on email codes for restricted public links
-- (internal/server/public_email.go): codes mailed and wrong codes, per link
-- and per link and address, over a 24-hour window that starts with the
-- first of them. They are kept here, not in a node's memory, so that they
-- hold across nodes and restarts.
--
-- share_urls.code_window: when the link's window started (Unix seconds).
-- share_urls.code_sends, code_fails: codes asked for and wrong codes typed
-- in that window.
-- share_url_emails.code_window, code_sends, code_fails: the same for one
-- listed address. Saving the list again starts them over.
ALTER TABLE share_urls ADD COLUMN code_window INTEGER NOT NULL DEFAULT 0;
ALTER TABLE share_urls ADD COLUMN code_sends INTEGER NOT NULL DEFAULT 0;
ALTER TABLE share_urls ADD COLUMN code_fails INTEGER NOT NULL DEFAULT 0;
ALTER TABLE share_url_emails ADD COLUMN code_window INTEGER NOT NULL DEFAULT 0;
ALTER TABLE share_url_emails ADD COLUMN code_sends INTEGER NOT NULL DEFAULT 0;
ALTER TABLE share_url_emails ADD COLUMN code_fails INTEGER NOT NULL DEFAULT 0;
