-- The mail outbox (docs/system-map.md, rule 5): every email the server
-- sends is a row here first. One worker sends it and tries again when the
-- mail provider fails, so a message is no longer lost with the request that
-- caused it, and two nodes do not send it twice.
--
-- state: 0 waiting, 1 sent, 2 given up. The body is emptied once the
-- message is sent or given up: it can hold a sign-in link or a code.
CREATE TABLE IF NOT EXISTS mail_outbox(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  kind TEXT NOT NULL,              -- what the message is, for the log and the metrics
  recipient TEXT NOT NULL,
  subject TEXT NOT NULL,
  body TEXT NOT NULL,
  state INTEGER NOT NULL DEFAULT 0,
  attempts INTEGER NOT NULL DEFAULT 0,
  next_try INTEGER NOT NULL,       -- not before this time; moved ahead by the worker that claims the row
  last_error TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL,
  finished INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS mail_outbox_due ON mail_outbox(state, next_try);
