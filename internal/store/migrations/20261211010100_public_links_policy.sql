-- An organization's public link policy (internal/server/org_links.go,
-- PUT /core/v4/organizations/sharing-policy): 1 its members' items may have
-- public links (the default), 0 they may not, and existing links do not
-- open until the policy is turned on again.
ALTER TABLE organizations ADD COLUMN public_links INTEGER NOT NULL DEFAULT 1;
