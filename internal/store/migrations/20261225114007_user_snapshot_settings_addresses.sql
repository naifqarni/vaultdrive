-- The core event loop announces changes to a user's settings and addresses
-- the way it announces User changes: it compares them with what it last saw
-- (core_events.go). settings is a hash of the UserSettings object; addresses
-- is a JSON object of address ID to a hash of that address as GET
-- /core/v4/addresses shows it. '' means not seen yet.
ALTER TABLE user_snapshots ADD COLUMN settings TEXT NOT NULL DEFAULT '';
ALTER TABLE user_snapshots ADD COLUMN addresses TEXT NOT NULL DEFAULT '';
