-- An organization administrator can give a member a new grace period to
-- set up two-factor authentication (internal/server/org_2fa_enforce.go),
-- for one locked out after the organization's grace period. 0 means never.
ALTER TABLE org_members ADD COLUMN two_factor_grace_from INTEGER NOT NULL DEFAULT 0;
