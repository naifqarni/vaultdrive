-- organizations.suspended: the operator suspended the organization. Its
-- accounts are suspended one by one as before; the flag is what keeps it
-- that way while it lasts, so that single sign-on cannot make a new account
-- in it and its SCIM provider cannot reactivate anyone.
ALTER TABLE organizations ADD COLUMN suspended INTEGER NOT NULL DEFAULT 0;
-- An organization suspended before the flag existed: every account in it
-- is suspended, as the operator panel counts it.
UPDATE organizations SET suspended=1 WHERE
  EXISTS (SELECT 1 FROM org_members m WHERE m.org_id=organizations.id AND m.user_id IS NOT NULL) AND
  NOT EXISTS (SELECT 1 FROM org_members m JOIN users u ON u.id=m.user_id WHERE m.org_id=organizations.id AND u.suspended=0);
