-- Contact groups and teams (internal/server/contact_groups.go).
--
-- A contact group is a label of type 2. Its members are email addresses
-- (lower case), so membership outlives edits of the contact that holds the
-- address. A group with team=1 is shared with its members who belong to the
-- owner's organization: they see it too, and can share with all of it.
ALTER TABLE labels ADD COLUMN team INTEGER NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS contact_group_members(
  label_id TEXT NOT NULL,
  email TEXT NOT NULL,
  PRIMARY KEY(label_id, email)
);
CREATE INDEX IF NOT EXISTS contact_group_members_email ON contact_group_members(email);

CREATE TRIGGER IF NOT EXISTS labels_delete_group_members AFTER DELETE ON labels
BEGIN
  DELETE FROM contact_group_members WHERE label_id = OLD.id;
END;

-- What an account-level event is about, for events that name an object (a
-- contact group's label ID for contact events).
ALTER TABLE user_events ADD COLUMN target TEXT NOT NULL DEFAULT '';
