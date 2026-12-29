package store

import (
	"context"
	"database/sql"
	"errors"
)

// Unprivatization is a request that a private member let the organization
// manage their keys, and the member's answer.
type Unprivatization struct {
	State                         int
	AdminEmail, InvitationEmail   string
	InvitationData, InvitationSig sql.NullString
	PrivateKeys, ActivationToken  sql.NullString
	PrivateIntent                 bool
}

// GetUnprivatization is a member's pending request, if there is one.
func GetUnprivatization(ctx context.Context, q Querier, memberID string) (Unprivatization, bool, error) {
	var u Unprivatization
	err := q.QueryRowContext(ctx, `SELECT state, admin_email, invitation_email, invitation_data, invitation_signature, private_keys, activation_token, private_intent
		FROM org_unprivatizations WHERE member_id=?`, memberID).
		Scan(&u.State, &u.AdminEmail, &u.InvitationEmail, &u.InvitationData, &u.InvitationSig, &u.PrivateKeys, &u.ActivationToken, &u.PrivateIntent)
	if errors.Is(err, sql.ErrNoRows) {
		return u, false, nil
	}
	return u, err == nil, err
}

// FirstAddressEmail is an account's first address, or "" if it has none.
func FirstAddressEmail(ctx context.Context, q Querier, userID string) (string, error) {
	var email string
	err := q.QueryRowContext(ctx, `SELECT email FROM addresses WHERE user_id=? ORDER BY ord LIMIT 1`, userID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return email, err
}

// OrgHasKey reports whether an organization has set up its key.
func OrgHasKey(ctx context.Context, q Querier, orgID string) (bool, error) {
	var has bool
	err := q.QueryRowContext(ctx, `SELECT private_key IS NOT NULL FROM organizations WHERE id=?`, orgID).Scan(&has)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return has, err
}

// UnprivatizationRequest is an admin's signed request to a private member.
type UnprivatizationRequest struct {
	MemberID                    string
	State                       int
	AdminEmail, InvitationEmail string
	InvitationData, Signature   string
}

// PutUnprivatizationRequest records a request, replacing an earlier one
// and any answer to it.
func PutUnprivatizationRequest(ctx context.Context, q Querier, r UnprivatizationRequest, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_unprivatizations(member_id,state,admin_email,invitation_email,invitation_data,invitation_signature,created)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(member_id) DO UPDATE SET state=excluded.state, admin_email=excluded.admin_email,
		invitation_email=excluded.invitation_email, invitation_data=excluded.invitation_data, invitation_signature=excluded.invitation_signature,
		private_keys=NULL, activation_token=NULL, created=excluded.created`,
		r.MemberID, r.State, r.AdminEmail, r.InvitationEmail, r.InvitationData, r.Signature, now)
	return err
}

// DeleteUnprivatization deletes a member's request.
func DeleteUnprivatization(ctx context.Context, q Querier, memberID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM org_unprivatizations WHERE member_id=?`, memberID)
	return err
}

// MakePrivateIfNoOrgCopies makes a managed member private when the
// organization holds no copy of any of their user keys, and reports
// whether it did.
func MakePrivateIfNoOrgCopies(ctx context.Context, q Querier, memberID, userID string) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET private=1 WHERE id=? AND private=0 AND NOT EXISTS
		(SELECT 1 FROM user_keys k JOIN org_member_keys mk ON mk.key_id=k.id WHERE k.user_id=?)`, memberID, userID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// OrgKeyAndFingerprint is an organization's key and the signature over its
// fingerprint, each not valid if missing.
func OrgKeyAndFingerprint(ctx context.Context, q Querier, orgID string) (key, fingerprintSig sql.NullString, err error) {
	err = q.QueryRowContext(ctx, `SELECT private_key, fingerprint_signature FROM organizations WHERE id=?`, orgID).Scan(&key, &fingerprintSig)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return key, fingerprintSig, err
}

// ActiveUserKeyCount counts an account's active user keys.
func ActiveUserKeyCount(ctx context.Context, q Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_keys WHERE user_id=? AND active=1`, userID).Scan(&n)
	return n, err
}

// AnswerUnprivatization stores a member's answer: their keys for the
// organization and the activation token.
func AnswerUnprivatization(ctx context.Context, q Querier, memberID string, state int, keys, activationToken string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_unprivatizations SET state=?, private_keys=?, activation_token=? WHERE member_id=?`,
		state, keys, activationToken, memberID)
	return err
}

// IDKey is a key by its ID and armored private key.
type IDKey struct{ ID, PrivateKey string }

// ActiveUserKeys are an account's active user keys.
func ActiveUserKeys(ctx context.Context, q Querier, userID string) ([]IDKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, private_key FROM user_keys WHERE user_id=? AND active=1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IDKey{}
	for rows.Next() {
		var k IDKey
		if err := rows.Scan(&k.ID, &k.PrivateKey); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// DeclineUnprivatization deletes a private member's request.
func DeclineUnprivatization(ctx context.Context, q Querier, memberID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM org_unprivatizations WHERE member_id=? AND member_id IN
		(SELECT id FROM org_members WHERE id=? AND private=1)`, memberID, memberID)
	return err
}

// PutOrgMemberKey stores the organization's copy of a user key.
func PutOrgMemberKey(ctx context.Context, q Querier, keyID, orgPrivateKey, orgToken string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_member_keys(key_id, org_private_key, org_token) VALUES(?,?,?)
		ON CONFLICT(key_id) DO UPDATE SET org_private_key=excluded.org_private_key, org_token=excluded.org_token`, keyID, orgPrivateKey, orgToken)
	return err
}

// UserAddressKeyToken is the token of one of an account's address keys;
// ErrNotFound if the key is not the account's.
func UserAddressKeyToken(ctx context.Context, q Querier, userID, keyID string) (sql.NullString, error) {
	var token sql.NullString
	err := q.QueryRowContext(ctx, `SELECT k.token FROM address_keys k JOIN addresses a ON a.id=k.address_id WHERE k.id=? AND a.user_id=?`, keyID, userID).Scan(&token)
	if errors.Is(err, sql.ErrNoRows) {
		return token, ErrNotFound
	}
	return token, err
}

// SetAddressKeyToken replaces an address key's token.
func SetAddressKeyToken(ctx context.Context, q Querier, keyID, token string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE address_keys SET token=? WHERE id=?`, token, keyID)
	return err
}

// PasswordlessOrgToken is the token of a passwordless organization key;
// ErrNotFound if the organization has none.
func PasswordlessOrgToken(ctx context.Context, q Querier, orgID string) (string, error) {
	var token string
	err := q.QueryRowContext(ctx, `SELECT token FROM organizations WHERE id=? AND token IS NOT NULL`, orgID).Scan(&token)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return token, err
}

// MissingOrgKeyCopies counts an account's active user keys the
// organization holds no copy of.
func MissingOrgKeyCopies(ctx context.Context, q Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_keys k LEFT JOIN org_member_keys mk ON mk.key_id=k.id
		WHERE k.user_id=? AND k.active=1 AND mk.key_id IS NULL`, userID).Scan(&n)
	return n, err
}

// SetMemberPrivate sets whether the member manages their own keys (1) or
// the organization does (0).
func SetMemberPrivate(ctx context.Context, q Querier, memberID string, private int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET private=? WHERE id=?`, private, memberID)
	return err
}
