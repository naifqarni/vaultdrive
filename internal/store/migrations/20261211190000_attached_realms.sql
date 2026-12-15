-- A customer's own realm, attached instead of made (docs/admin.md, "Our
-- single sign-on").
--
-- org_realms.attached: the realm was already there (the customer runs it
-- for other apps too). The server only adds and removes its own client in
-- it: removing the sign-in, or deleting the organization, leaves the realm
-- and its users alone, and the realm's settings (two-factor) and users are
-- never changed from Drive's Users page.
--
-- org_realms.kc_client_id: the ID of the client we added to an attached
-- realm, so that only that client is ever removed (not one of the
-- customer's made later under the same name).
--
-- org_realms.admin_group: the realm group whose members are the
-- organization's administrators here. Empty: administrators are chosen in
-- the web app only.
--
-- sso_providers.match_by: 'domain' (the default) signs in addresses on the
-- provider's email domain wherever they are typed. 'realm' signs in only on
-- the organization's own web address; the domain column then holds a
-- placeholder that is not an email domain, so it can stay unique.
--
-- sso_providers.realm_domains: for 'realm', the email domains (space
-- separated) whose verified addresses the provider may vouch for. Unlike
-- domain, several organizations may share one (gmail.com, say), except a
-- domain another organization signs in by 'domain'.
--
-- org_members.admin_by_idp: the member was made an administrator because
-- they are in the realm's admin group, so leaving the group demotes them.
-- Administrators chosen in the web app are never demoted by the sync.
ALTER TABLE org_realms ADD COLUMN attached INTEGER NOT NULL DEFAULT 0;
ALTER TABLE org_realms ADD COLUMN admin_group TEXT NOT NULL DEFAULT '';
ALTER TABLE org_realms ADD COLUMN kc_client_id TEXT NOT NULL DEFAULT '';
ALTER TABLE sso_providers ADD COLUMN match_by TEXT NOT NULL DEFAULT 'domain';
ALTER TABLE sso_providers ADD COLUMN realm_domains TEXT NOT NULL DEFAULT '';
ALTER TABLE org_members ADD COLUMN admin_by_idp INTEGER NOT NULL DEFAULT 0;
