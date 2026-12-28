-- An organization's own web address becomes the only place its accounts
-- sign in once it has been shown to work (internal/server/org_home.go):
-- home_used is when one of its accounts first used it, 0 until then.
-- main_until is the end of the operator's leave for its accounts to use the
-- server's main address again, 0 for none.
ALTER TABLE org_domains ADD COLUMN home_used bigint NOT NULL DEFAULT 0;
ALTER TABLE org_domains ADD COLUMN main_until bigint NOT NULL DEFAULT 0;
