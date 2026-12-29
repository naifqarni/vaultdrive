package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// An organization's single sign-on as its admins see it: the provider
// settings they change, signing out the members a required provider now
// refuses, the provider's subjects and its back-channel sign-out, and the
// storage tiers the realm hands out.

// likeLiteral makes s match only itself inside a LIKE pattern with
// ESCAPE '\'.
func likeLiteral(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// SSOMemberCount counts the accounts of a tenant that sign in through its
// provider.
func SSOMemberCount(ctx context.Context, q Querier, tenantID string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE tenant_id=? AND sso=1`, tenantID).Scan(&n)
	return n, err
}

// SSOSettings is what an organization's admins set of its provider. Secret
// is sealed.
type SSOSettings struct {
	Issuer, ClientID, Secret  string
	Enabled, Required, OrgSet bool
}

// SetSSOSettings changes an organization's provider. ErrNotFound if it has
// none.
func SetSSOSettings(ctx context.Context, q Querier, orgID string, s SSOSettings) error {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE sso_providers SET issuer=?, client_id=?, client_secret=?, enabled=?, required=?, org_set=? WHERE org_id=?`,
		s.Issuer, s.ClientID, s.Secret, boolInt(s.Enabled), boolInt(s.Required), boolInt(s.OrgSet), orgID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err == nil {
			err = ErrNotFound
		}
		return err
	}
	return nil
}

// EndPasswordSessions ends the sessions of an organization's active members
// other than the owner who still sign in with a password and have an
// address on domain (case ignored).
func EndPasswordSessions(ctx context.Context, q Querier, orgID, domain string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM sessions WHERE user_id IN (
		SELECT m.user_id FROM org_members m JOIN users u ON u.id=m.user_id
		WHERE m.org_id=? AND m.state=1 AND m.owner=0 AND u.sso=0
		AND EXISTS (SELECT 1 FROM addresses a WHERE a.user_id=m.user_id AND LOWER(a.email) COLLATE "C" ILIKE ? ESCAPE '\'))`,
		orgID, "%@"+likeLiteral(strings.ToLower(domain)))
	return err
}

// RecordSSOSubject remembers that the provider's subject is userID.
func RecordSSOSubject(ctx context.Context, q Querier, orgID, subject, userID string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO sso_subjects(org_id,subject,user_id,seen) VALUES(?,?,?,?)
		ON CONFLICT(org_id,subject) DO UPDATE SET user_id=excluded.user_id, seen=excluded.seen`, orgID, subject, userID, now)
	return err
}

// SSOSubjectUser is the account the provider's subject signed in as, or
// ErrNotFound.
func SSOSubjectUser(ctx context.Context, q Querier, orgID, subject string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT user_id FROM sso_subjects WHERE org_id=? AND subject=?`, orgID, subject).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}

// EndUserSessions ends every session of an account, with the rows kept
// beside each one and the forks it approved that no app has pulled, like
// DeleteUserSessions, and reports how many sessions were ended.
func EndUserSessions(ctx context.Context, q Querier, userID string) (int64, error) {
	w := ctxWrite(ctx)
	for _, s := range []string{
		`DELETE FROM session_limits WHERE uid IN (SELECT uid FROM sessions WHERE user_id=?)`,
		`DELETE FROM session_scope_2fa WHERE uid IN (SELECT uid FROM sessions WHERE user_id=?)`,
		`DELETE FROM session_info WHERE uid IN (SELECT uid FROM sessions WHERE user_id=?)`,
	} {
		if _, err := q.ExecContext(w, s, userID); err != nil {
			return 0, err
		}
	}
	res, err := q.ExecContext(w, `DELETE FROM sessions WHERE user_id=?`, userID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	_, err = q.ExecContext(w, `DELETE FROM session_forks WHERE user_id=?`, userID)
	return n, err
}

// RealmTierMember is a single sign-on member of an organization with the
// primary address the realm knows them by and the tier it gave them.
type RealmTierMember struct {
	MemberID, Email, Tier string
}

// RealmTierMembers lists an organization's single sign-on members, by
// membership id.
func RealmTierMembers(ctx context.Context, q Querier, orgID string) ([]RealmTierMember, error) {
	rows, err := q.QueryContext(ctx, `SELECT m.id, a.email, m.realm_storage_tier FROM org_members m JOIN users u ON u.id=m.user_id AND u.sso=1
		JOIN addresses a ON a.user_id=u.id AND a.ord=1 WHERE m.org_id=? ORDER BY m.id`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RealmTierMember{}
	for rows.Next() {
		var m RealmTierMember
		if err := rows.Scan(&m.MemberID, &m.Email, &m.Tier); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SetRealmStorageTier records the tier the realm gives a membership.
func SetRealmStorageTier(ctx context.Context, q Querier, memberID, tier string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET realm_storage_tier=? WHERE id=?`, tier, memberID)
	return err
}

// RealmTieredMembers counts an organization's members on a tier the realm
// gave them.
func RealmTieredMembers(ctx context.Context, q Querier, orgID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members WHERE org_id=? AND realm_storage_tier<>''`, orgID).Scan(&n)
	return n, err
}

// OrgKeyReady reports whether an organization has its key and the signature
// over its fingerprint. ErrNotFound if there is no such organization.
func OrgKeyReady(ctx context.Context, q Querier, orgID string) (bool, error) {
	var ready bool
	err := q.QueryRowContext(ctx, `SELECT private_key IS NOT NULL AND fingerprint_signature IS NOT NULL FROM organizations WHERE id=?`, orgID).Scan(&ready)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return ready, err
}
