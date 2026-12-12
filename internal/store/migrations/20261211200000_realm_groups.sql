-- Keycloak groups as Drive teams and roles (docs/admin.md, "Our single
-- sign-on", "Groups and roles from the realm").
--
-- org_realms.team_group: a top-level realm group; each of its direct
-- subgroups is a team in Drive, with the organization's members who are in
-- it. Empty: no teams come from the realm.
--
-- org_realms.user_admin_group, security_admin_group: realm groups whose
-- members hold the User Admin and Security Admin roles here (admin_group,
-- from 20261211190000, gives the Owner role). Like admin_group, they only
-- manage members they made administrators (org_members.admin_by_idp).
--
-- labels.realm_group: for a team made from a realm group, the organization's
-- ID and the group's ID ("orgID:groupID"). Such a team is read-only in Drive:
-- it is changed in the realm. Empty for every other label.
--
-- organizations.admin_device_approval: 1 (the default) lets an administrator
-- let a single sign-on member's new browser in (resetting the member's
-- keys); 0 leaves that to the member's own browsers and backup password, so
-- that whoever controls the sign-in service cannot approve their own
-- browser into a member's files.
ALTER TABLE org_realms ADD COLUMN team_group TEXT NOT NULL DEFAULT '';
ALTER TABLE org_realms ADD COLUMN user_admin_group TEXT NOT NULL DEFAULT '';
ALTER TABLE org_realms ADD COLUMN security_admin_group TEXT NOT NULL DEFAULT '';
ALTER TABLE labels ADD COLUMN realm_group TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS labels_realm_group ON labels(realm_group) WHERE realm_group<>'';
ALTER TABLE organizations ADD COLUMN admin_device_approval INTEGER NOT NULL DEFAULT 1;

-- org_realms.empty_seen: the realm groups (space separated, "role:<name>"
-- or "teams") that answered with nobody at the last sync while Drive still
-- had people or teams from them. Such an answer is acted on only when the
-- next sync gives it again, so one broken answer never demotes everyone.
ALTER TABLE org_realms ADD COLUMN empty_seen TEXT NOT NULL DEFAULT '';
