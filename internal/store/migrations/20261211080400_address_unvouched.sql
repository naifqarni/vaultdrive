-- addresses.unvouched marks an address an organization's administrator
-- added to an account on a domain the server does not vouch for: not the
-- server's own domain, and not a domain the operator gave that
-- organization. Nothing proved the mailbox's owner agreed, so the address
-- does not stand in for the mailbox: an email-restricted public link still
-- asks it for a code (internal/server/public_email.go).
ALTER TABLE addresses ADD COLUMN unvouched INTEGER NOT NULL DEFAULT 0;
