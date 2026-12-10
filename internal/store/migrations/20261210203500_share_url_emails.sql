-- Email codes on public links (internal/server/public_email.go).
--
-- A public link can be restricted to a list of email addresses. A visitor
-- then has to prove one of them with a code sent by email before the server
-- hands out anything about the link. This is access control on top of the
-- end-to-end encryption: the key still travels only in the link or its
-- password, never through the server.
--
-- share_url_emails: the addresses a link is restricted to (lower case).
-- share_url_codes: the one waiting code per link and address, as an HMAC.
-- share_url_grants: proof of a verified address, given to the visitor as a
-- token (kept here only as a hash) and spent on the link's sign-in.
-- public_sessions.email: the address a link session was opened with, so that
-- taking an address off the list closes its sessions.
CREATE TABLE IF NOT EXISTS share_url_emails(
  share_url_id TEXT NOT NULL,
  email TEXT NOT NULL,
  created INTEGER NOT NULL,
  PRIMARY KEY(share_url_id, email)
);
CREATE TABLE IF NOT EXISTS share_url_codes(
  share_url_id TEXT NOT NULL,
  email TEXT NOT NULL,
  code_hash TEXT NOT NULL,
  expires INTEGER NOT NULL,
  tries INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(share_url_id, email)
);
CREATE TABLE IF NOT EXISTS share_url_grants(
  token_hash TEXT PRIMARY KEY,
  share_url_id TEXT NOT NULL,
  email TEXT NOT NULL,
  expires INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS share_url_grants_url ON share_url_grants(share_url_id);
ALTER TABLE public_sessions ADD COLUMN email TEXT NOT NULL DEFAULT '';
