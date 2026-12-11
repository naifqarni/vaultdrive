-- Indexes for the organization scope (docs/architecture.md, section 3a).
--
-- On Postgres every signed-in request looks up the organizations that
-- shared something with the caller, through members(user_id), which has an
-- index, and invitations(invitee_user_id), which had none: its unique key
-- starts with share_id.
CREATE INDEX IF NOT EXISTS invitations_invitee ON invitations(invitee_user_id);
