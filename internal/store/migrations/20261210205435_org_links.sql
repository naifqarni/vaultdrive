-- Organizations are isolated from each other unless both administrators
-- agree to link them (docs/system-map.md, "Between organizations").
--
-- org_links: one row per pair of organizations. A link starts pending,
-- holding the hash of a one-time code the requesting administrator hands to
-- the other organization's administrator; it is active once they accept it.
-- org_a is the organization that asked, org_b the one that accepted (empty
-- while pending).
--
-- organizations.external_sharing is the organization's sharing policy for
-- people outside it: 0 guests and linked organizations, 1 linked
-- organizations only, 2 nobody outside the organization.
CREATE TABLE IF NOT EXISTS org_links(
  id TEXT PRIMARY KEY,
  org_a TEXT NOT NULL,
  org_b TEXT NOT NULL DEFAULT '',
  code_hash TEXT,
  state INTEGER NOT NULL,          -- 1 pending, 2 active
  created INTEGER NOT NULL,
  expires INTEGER NOT NULL DEFAULT 0,
  accepted INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS org_links_code ON org_links(code_hash);
CREATE INDEX IF NOT EXISTS org_links_a ON org_links(org_a);
CREATE INDEX IF NOT EXISTS org_links_b ON org_links(org_b);

ALTER TABLE organizations ADD COLUMN external_sharing INTEGER NOT NULL DEFAULT 0;

-- Guest accounts (internal/server/guests.go): guest_of is the organization
-- that hosts the guest, '' for every other account. login_user remembers,
-- on a browser's session before sign-in, the guest account it just signed
-- up, so its first sign-in finds that account.
ALTER TABLE users ADD COLUMN guest_of TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS users_guest_of ON users(guest_of);
ALTER TABLE guest_sessions ADD COLUMN login_user TEXT NOT NULL DEFAULT '';
