package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Realms in the server's own single sign-on service (Keycloak) that sign
// an organization's people in: made for it, or the customer's own,
// attached.

// OrgRealm is an organization's realm.
type OrgRealm struct {
	Realm              string
	Created, Synced    int64
	SyncError          string
	Attached           bool
	KCClientID         string // in an attached realm: the ID of the client we added
	AdminGroup         string
	UserAdminGroup     string
	SecurityAdminGroup string
	TeamGroup          string
	StorageGroup       string
}

// GetOrgRealm reads an organization's realm. None is ErrNotFound.
func GetOrgRealm(ctx context.Context, q Querier, orgID string) (OrgRealm, error) {
	var r OrgRealm
	err := q.QueryRowContext(ctx, `SELECT realm, created, synced, sync_error, attached, kc_client_id, admin_group, user_admin_group,
		security_admin_group, team_group, storage_group FROM org_realms WHERE org_id=?`, orgID).
		Scan(&r.Realm, &r.Created, &r.Synced, &r.SyncError, &r.Attached, &r.KCClientID, &r.AdminGroup, &r.UserAdminGroup,
			&r.SecurityAdminGroup, &r.TeamGroup, &r.StorageGroup)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return r, err
}

// RealmCounts is what the operator console shows of a realm's members.
type RealmCounts struct {
	Members, Deactivated, GroupAdmins, Teams int64
}

// GetRealmCounts counts an organization's single sign-on members, those its
// realm deactivated, the administrators its groups made, and the teams its
// groups made (labels whose realm_group starts "<org ID>:").
func GetRealmCounts(ctx context.Context, q Querier, orgID string) (RealmCounts, error) {
	var c RealmCounts
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN u.scim_suspended=1 THEN 1 ELSE 0 END),0)
		FROM org_members m JOIN users u ON u.id=m.user_id WHERE m.org_id=? AND u.sso=1`, orgID).Scan(&c.Members, &c.Deactivated); err != nil {
		return c, err
	}
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members WHERE org_id=? AND admin_by_idp=1`, orgID).Scan(&c.GroupAdmins); err != nil {
		return c, err
	}
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM labels WHERE realm_group<>'' AND substr(realm_group,1,?)=?`, len(orgID)+1, orgID+":").Scan(&c.Teams)
	return c, err
}

// OwnerPrimaryAddress is the first address of an organization's owner, ""
// when it has none.
func OwnerPrimaryAddress(ctx context.Context, q Querier, orgID string) (string, error) {
	var email string
	err := q.QueryRowContext(ctx, `SELECT a.email FROM org_members m JOIN addresses a ON a.user_id=m.user_id AND a.ord=1
		WHERE m.org_id=? AND m.owner=1`, orgID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return email, err
}

// OrgHasSingleSignOn reports whether an organization has a realm or an
// identity provider.
func OrgHasSingleSignOn(ctx context.Context, q Querier, orgID string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM org_realms WHERE org_id=?) OR EXISTS (SELECT 1 FROM sso_providers WHERE org_id=?)`,
		orgID, orgID).Scan(&ok)
	return ok, err
}

// RealmOrDomainTaken reports whether a realm of that name, or a provider
// for that domain, is there. With anyCase, the realm's name matches in any
// case (the customer's own realms are named as Keycloak allows).
func RealmOrDomainTaken(ctx context.Context, q Querier, realm, domain string, anyCase bool) (bool, error) {
	byName := `realm=?`
	if anyCase {
		byName = `LOWER(realm)=LOWER(?)`
	}
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM org_realms WHERE `+byName+`) OR EXISTS (SELECT 1 FROM sso_providers WHERE domain=?)`,
		realm, domain).Scan(&ok)
	return ok, err
}

// NewOrgRealm is a realm being given to an organization.
type NewOrgRealm struct {
	OrgID, Realm string
	Attached     bool
	AdminGroup   string
	KCClientID   string
}

// AddOrgRealm records it. A realm another organization has is a unique
// violation.
func AddOrgRealm(ctx context.Context, q Querier, r NewOrgRealm, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_realms(org_id,realm,created,attached,admin_group,kc_client_id) VALUES(?,?,?,?,?,?)`,
		r.OrgID, r.Realm, now, boolInt(r.Attached), r.AdminGroup, r.KCClientID)
	return err
}

// AddSSOProvider adds an organization's enabled identity provider, set by
// the operator. One it has already, or another's for the same domain, is a
// unique violation.
func AddSSOProvider(ctx context.Context, q Querier, p SSOProvider, now int64) error {
	match := p.MatchBy
	if match == "" {
		match = "domain"
	}
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO sso_providers(org_id,domain,issuer,client_id,client_secret,enabled,required,created,match_by,realm_domains)
		VALUES(?,?,?,?,?,1,?,?,?,?)`, p.OrgID, p.Domain, p.Issuer, p.ClientID, p.SealedSecret, boolInt(p.Required), now, match, p.RealmDomains)
	return err
}

// The realm groups that give a role or a team, by column.
var realmGroupColumns = map[string]bool{
	"admin_group": true, "user_admin_group": true, "security_admin_group": true, "team_group": true, "storage_group": true,
}

// SetRealmGroup sets the realm group of a column of org_realms (one of
// realmGroupColumns); "" for none.
func SetRealmGroup(ctx context.Context, q Querier, orgID, column, group string) error {
	if !realmGroupColumns[column] {
		return fmt.Errorf("store: no realm group column %q", column)
	}
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_realms SET `+column+`=? WHERE org_id=?`, group, orgID)
	return err
}

// ReleaseIdPAdminsOfRole hands the members whose role a realm group gave
// over to the web app: they keep it, and the next sync leaves them be.
func ReleaseIdPAdminsOfRole(ctx context.Context, q Querier, orgID, roleID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET admin_by_idp=0 WHERE org_id=? AND admin_by_idp=1
		AND id IN (SELECT member_id FROM org_role_assignments WHERE role_id=?)`, orgID, roleID)
	return err
}

// RealmHasRoleGroups reports whether an organization's realm still gives
// any role by group.
func RealmHasRoleGroups(ctx context.Context, q Querier, orgID string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM org_realms WHERE org_id=? AND (admin_group<>'' OR user_admin_group<>'' OR security_admin_group<>''))`,
		orgID).Scan(&ok)
	return ok, err
}

// ReleaseIdPAdmins hands every administrator a realm group made over to
// the web app.
func ReleaseIdPAdmins(ctx context.Context, q Querier, orgID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET admin_by_idp=0 WHERE org_id=?`, orgID)
	return err
}

// DeleteOrgSingleSignOn removes an organization's realm, its provider, the
// sign-ins in progress and the subjects back-channel logout names.
func DeleteOrgSingleSignOn(ctx context.Context, q Querier, orgID string) error {
	ctx = ctxWrite(ctx)
	for _, query := range []string{`DELETE FROM sso_logins WHERE org_id=?`, `DELETE FROM sso_providers WHERE org_id=?`,
		`DELETE FROM sso_subjects WHERE org_id=?`, `DELETE FROM org_realms WHERE org_id=?`} {
		if _, err := q.ExecContext(ctx, query, orgID); err != nil {
			return err
		}
	}
	return nil
}

// SetRealmSyncError records why a realm's sync failed.
func SetRealmSyncError(ctx context.Context, q Querier, orgID, msg string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_realms SET sync_error=? WHERE org_id=?`, msg, orgID)
	return err
}

// SetRealmSynced records a sync that finished at now, and its problems (""
// for none).
func SetRealmSynced(ctx context.Context, q Querier, orgID string, now int64, msg string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_realms SET synced=?, sync_error=? WHERE org_id=?`, now, msg, orgID)
	return err
}

// RealmMember is a single sign-on member a realm's sync looks at.
type RealmMember struct {
	UserID, Email    string // its first address
	Suspended, ByIdP bool   // ByIdP: suspended because the provider deactivated it
}

// RealmMembers lists an organization's single sign-on members other than
// its owner, who is never suspended by a sync.
func RealmMembers(ctx context.Context, q Querier, orgID string) ([]RealmMember, error) {
	rows, err := q.QueryContext(ctx, `SELECT u.id, a.email, u.suspended<>0, u.scim_suspended FROM org_members m
		JOIN users u ON u.id=m.user_id JOIN addresses a ON a.user_id=u.id AND a.ord=1
		WHERE m.org_id=? AND m.owner=0 AND u.sso=1`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RealmMember{}
	for rows.Next() {
		var m RealmMember
		if err := rows.Scan(&m.UserID, &m.Email, &m.Suspended, &m.ByIdP); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ReactivateUser lifts an account's suspension, and the provider's.
func ReactivateUser(ctx context.Context, q Querier, userID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET suspended=0, scim_suspended=0 WHERE id=?`, userID)
	return err
}

// RealmOfOrg is an organization with a realm.
type RealmOfOrg struct{ OrgID, Realm string }

// OrgRealms lists the organizations with a realm, by ID.
func OrgRealms(ctx context.Context, q Querier) ([]RealmOfOrg, error) {
	rows, err := q.QueryContext(ctx, `SELECT org_id, realm FROM org_realms ORDER BY org_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RealmOfOrg{}
	for rows.Next() {
		var r RealmOfOrg
		if err := rows.Scan(&r.OrgID, &r.Realm); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
