-- Custom domains per organization (docs/admin.md, "Custom domains").
--
-- org_domains: the base domain an organization's apps run under, such as
-- acme.com (drive.acme.com, account.acme.com, ...). The operator sets it;
-- it is used only once a DNS check found its hosts pointing at this server
-- (verified). checked is the time of the last check, check_error what it
-- found wrong.
CREATE TABLE IF NOT EXISTS org_domains(
  org_id TEXT PRIMARY KEY,
  domain TEXT NOT NULL UNIQUE,     -- lower case
  verified INTEGER NOT NULL DEFAULT 0,
  checked INTEGER NOT NULL DEFAULT 0,
  check_error TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL
);
