-- A new organization's first administrator, invited by email, is not
-- emailed when the operator creates the organization: the operator sends
-- the invitation from the organization's page once its setup looks right
-- (internal/server/operator_org_create.go, sendOrgInvite).
--
-- org_join_tokens.sent_at: when the link was last emailed (Unix seconds);
-- 0 while the invitation has not been sent. A row that was never sent has
-- a token nobody holds: sending makes a new one, and its 7 days start then.
-- Rows from before this column were all emailed when their link was made.
ALTER TABLE org_join_tokens ADD COLUMN sent_at INTEGER NOT NULL DEFAULT 0;
UPDATE org_join_tokens SET sent_at = expires - 604800;
