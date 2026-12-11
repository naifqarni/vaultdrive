-- Calendar invitations (internal/server/mail_send.go) go through the mail
-- outbox like every other email, but they are complete messages built for
-- one user's address: headers, a text part, a text/calendar part and the
-- .ics file. Such a row carries the whole message here and is sent as it is;
-- rows without it are the server's own plain-text notices (subject and body).
-- Like the body, it is emptied once the message is sent or given up.
ALTER TABLE mail_outbox ADD COLUMN mime BLOB;
