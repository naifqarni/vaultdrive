package store

import (
	"context"
	"database/sql"
	"errors"
)

// What the operator console shows and changes of organizations: their
// limits, their identity provider and the server's sign-up settings.

// OrgExists reports whether an organization is there.
func OrgExists(ctx context.Context, q Querier, id string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM organizations WHERE id=?)`, id).Scan(&ok)
	return ok, err
}

// OrgSeatUse counts an organization's members and pending invitations,
// and the storage shared out among them (an invitation's planned quota).
func OrgSeatUse(ctx context.Context, q Querier, orgID string) (members, assigned int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(COALESCE(u.max_space, m.invite_max_space, 0)),0) FROM org_members m
		LEFT JOIN users u ON u.id=m.user_id WHERE m.org_id=?`, orgID).Scan(&members, &assigned)
	return members, assigned, err
}

// SetOrgLimits sets an organization's storage pool and member limit (0:
// the server's default).
func SetOrgLimits(ctx context.Context, q Querier, id string, maxSpace, maxMembers int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET max_space=?, max_members=? WHERE id=?`, maxSpace, maxMembers, id)
	return err
}

// OperatorOrg is one organization in the console's list.
type OperatorOrg struct {
	ID, Name, Owner                         string
	Created, MaxSpace, MaxMembers           int64
	Members, Invited, SuspendedMembers      int64
	Used, Allocated                         int64
	OwnerPending, InviteSent, InviteExpires int64
	Suspended                               bool
	DeleteAt                                int64
	DeleteBy, DeleteError                   string
}

// OperatorOrgs lists the organizations that are more than a personal
// account's (SharedOrg), newest first, one page of limit from offset, and
// counts every match. With raw set, only those whose name matches the
// ILIKE pattern or whose ID is raw.
func OperatorOrgs(ctx context.Context, q Querier, raw, pattern string, limit, offset int) ([]OperatorOrg, int64, error) {
	where, args := "WHERE "+SharedOrg, []any{}
	if raw != "" {
		where += ` AND (LOWER(o.name) COLLATE "C" ILIKE ? ESCAPE '\' OR o.id=?)`
		args = append(args, pattern, raw)
	}
	var total int64
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM organizations o `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := q.QueryContext(ctx, `SELECT o.id, o.name, o.created, o.max_space, o.max_members,
		(SELECT COUNT(*) FROM org_members m WHERE m.org_id=o.id AND m.user_id IS NOT NULL),
		(SELECT COUNT(*) FROM org_members m WHERE m.org_id=o.id AND m.user_id IS NULL),
		(SELECT COUNT(*) FROM org_members m JOIN users u ON u.id=m.user_id WHERE m.org_id=o.id AND u.suspended<>0),
		COALESCE((SELECT SUM(vu.bytes) FROM volume_usage vu JOIN volumes v ON v.id=vu.volume_id WHERE v.tenant_id=o.id),0),
		COALESCE((SELECT SUM(u.max_space) FROM users u WHERE u.tenant_id=o.id),0),
		COALESCE((SELECT a.email FROM org_members m JOIN addresses a ON a.user_id=m.user_id WHERE m.org_id=o.id AND m.owner=1 ORDER BY a.ord LIMIT 1),''),
		(SELECT COUNT(*) FROM org_members m JOIN org_join_tokens t ON t.member_id=m.id WHERE m.org_id=o.id AND m.owner=1),
		COALESCE((SELECT MAX(t.sent_at) FROM org_members m JOIN org_join_tokens t ON t.member_id=m.id WHERE m.org_id=o.id AND m.owner=1),0),
		COALESCE((SELECT MAX(t.expires) FROM org_members m JOIN org_join_tokens t ON t.member_id=m.id WHERE m.org_id=o.id AND m.owner=1),0),
		o.suspended, o.delete_at, o.delete_by, o.delete_error
		FROM organizations o `+where+` ORDER BY o.created DESC, o.id LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []OperatorOrg{}
	for rows.Next() {
		var o OperatorOrg
		if err := rows.Scan(&o.ID, &o.Name, &o.Created, &o.MaxSpace, &o.MaxMembers, &o.Members, &o.Invited, &o.SuspendedMembers,
			&o.Used, &o.Allocated, &o.Owner, &o.OwnerPending, &o.InviteSent, &o.InviteExpires, &o.Suspended,
			&o.DeleteAt, &o.DeleteBy, &o.DeleteError); err != nil {
			return nil, 0, err
		}
		out = append(out, o)
	}
	return out, total, rows.Err()
}

// SSODomainTaken reports whether an organization other than orgID has an
// identity provider for domain.
func SSODomainTaken(ctx context.Context, q Querier, domain, orgID string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sso_providers WHERE domain=? AND org_id<>?)`, domain, orgID).Scan(&ok)
	return ok, err
}

// SSOProviderSecret reads the sealed client secret and the policy of an
// organization's identity provider; ok is false when it has none.
func SSOProviderSecret(ctx context.Context, q Querier, orgID string) (sealedSecret string, required, ok bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT client_secret, required FROM sso_providers WHERE org_id=?`, orgID).Scan(&sealedSecret, &required)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, false, nil
	}
	return sealedSecret, required, err == nil, err
}

// SSOProvider is an organization's identity provider as the operator sets
// it.
type SSOProvider struct {
	OrgID, Domain, Issuer, ClientID string
	SealedSecret                    string
	Enabled, Required               bool
	MatchBy, RealmDomains           string
	// OrgSet: the organization's administrator set it, not the operator
	// (read only: PutSSOProvider clears it).
	OrgSet bool
}

// PutSSOProvider sets an organization's identity provider, replacing the
// one it has: what its own administrator set (org_set) goes. Another
// organization's provider for the same domain is a unique violation.
func PutSSOProvider(ctx context.Context, q Querier, p SSOProvider, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO sso_providers(org_id,domain,issuer,client_id,client_secret,enabled,required,created,match_by,realm_domains)
		VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(org_id) DO UPDATE SET domain=excluded.domain, issuer=excluded.issuer, client_id=excluded.client_id,
		client_secret=excluded.client_secret, enabled=excluded.enabled, required=excluded.required, org_set=0, match_by=excluded.match_by,
		realm_domains=excluded.realm_domains`,
		p.OrgID, p.Domain, p.Issuer, p.ClientID, p.SealedSecret, boolInt(p.Enabled), boolInt(p.Required), now, p.MatchBy, p.RealmDomains)
	return err
}

// DeleteSSOProvider removes an organization's identity provider and the
// links of its members' accounts to it. One it does not have is
// ErrNotFound.
func DeleteSSOProvider(ctx context.Context, q Querier, orgID string) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `DELETE FROM sso_logins WHERE org_id=?`, orgID); err != nil {
		return err
	}
	res, err := q.ExecContext(ctx, `DELETE FROM sso_providers WHERE org_id=?`, orgID)
	return affected(res, err)
}

// SignupInvite is one address, or @domain, that may sign up when sign-up
// is by invitation.
type SignupInvite struct {
	Pattern string
	Created int64
}

// SignupInvites lists the sign-up invitations, newest first.
func SignupInvites(ctx context.Context, q Querier) ([]SignupInvite, error) {
	rows, err := q.QueryContext(ctx, `SELECT pattern, created FROM signup_invites ORDER BY created DESC, pattern`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SignupInvite{}
	for rows.Next() {
		var i SignupInvite
		if err := rows.Scan(&i.Pattern, &i.Created); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// SignupInvited reports whether an invitation lists the address, or its
// "@domain".
func SignupInvited(ctx context.Context, q Querier, addr, atDomain string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM signup_invites WHERE pattern=? OR pattern=?)`, addr, atDomain).Scan(&ok)
	return ok, err
}

// AddSignupInvite lets pattern sign up, unless it may already.
func AddSignupInvite(ctx context.Context, q Querier, pattern string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO signup_invites(pattern,created) VALUES(?,?) ON CONFLICT(pattern) DO NOTHING`, pattern, now)
	return err
}

// DeleteSignupInvite takes pattern's invitation back. One that is not
// there is ErrNotFound.
func DeleteSignupInvite(ctx context.Context, q Querier, pattern string) error {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM signup_invites WHERE pattern=?`, pattern)
	return affected(res, err)
}

// OperatorSetting reads one of the operator's settings; ok is false when
// it was never set.
func OperatorSetting(ctx context.Context, q Querier, key string) (v string, ok bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT v FROM operator_settings WHERE k=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return v, err == nil, err
}

// SetOperatorSetting sets one of the operator's settings.
func SetOperatorSetting(ctx context.Context, q Querier, key, value string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO operator_settings(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, key, value)
	return err
}
