-- Owner succession for shares (internal/server/share_succession.go).
--
-- users.closed_org is the organization that closed the account, set when an
-- organization administrator removes a member whose account the
-- organization made (DELETE /core/v4/members/{id}). Removing the member
-- takes the account out of the organization, so without this column
-- nothing would say whose administrators may hand that person's shares to
-- someone else. Empty for every account that is still open.
ALTER TABLE users ADD COLUMN closed_org TEXT NOT NULL DEFAULT '';
