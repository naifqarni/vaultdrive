package store

import (
	"context"
	"database/sql"
	"errors"
)

// The accounts that sign in through an organization's identity provider:
// found by address, made at the first sign-in, or moved to the provider.

// SSOAccountByAddress finds the account with an address, and whether it
// signs in through a provider. None is ErrNotFound.
func SSOAccountByAddress(ctx context.Context, q Querier, email string) (userID string, sso bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT u.id, u.sso FROM users u WHERE u.id IN (SELECT user_id FROM addresses WHERE email=?)`, email).Scan(&userID, &sso)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return userID, sso, err
}

// OrgMemberState reads the state of the account's membership of the
// organization. None is ErrNotFound.
func OrgMemberState(ctx context.Context, q Querier, orgID, userID string) (int, error) {
	var state int
	err := q.QueryRowContext(ctx, `SELECT state FROM org_members WHERE org_id=? AND user_id=?`, orgID, userID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return state, err
}

// OrgIdentity is what a new member's browser needs of the organization:
// its key and its signed identity. Each is invalid until an administrator
// sets it up.
type OrgIdentity struct {
	PrivateKey, FingerprintSignature, FingerprintSignatureAddress sql.NullString
}

// GetOrgIdentity reads it. A missing organization is a plain sql.ErrNoRows:
// the caller found it a moment ago.
func GetOrgIdentity(ctx context.Context, q Querier, orgID string) (OrgIdentity, error) {
	var o OrgIdentity
	err := q.QueryRowContext(ctx, `SELECT private_key, fingerprint_signature, fingerprint_signature_address FROM organizations WHERE id=?`, orgID).
		Scan(&o.PrivateKey, &o.FingerprintSignature, &o.FingerprintSignatureAddress)
	return o, err
}

// NewSSOAccount is an account the provider vouched for, made at its first
// sign-in: named by its address, with a verifier nobody can sign in with.
type NewSSOAccount struct {
	UserID, MemberID, OrgID string
	Email, DisplayName      string
	SRPSalt, SRPVerifier    []byte
	MaxSpace                int64
	Role                    int
}

// CreateSSOAccount adds the account and its enabled membership, not
// private and not the owner.
func CreateSSOAccount(ctx context.Context, q Querier, a NewSSOAccount, now int64) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO users(id,name,display_name,srp_salt,srp_verifier,key_salt,max_space,created,sso) VALUES(?,?,?,?,?,'',?,?,1)`,
		a.UserID, a.Email, a.DisplayName, a.SRPSalt, a.SRPVerifier, a.MaxSpace, now); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,max_ai,max_lumo,temporary_password,created)
		VALUES(?,?,?,?,0,1,0,0,0,0,0,?)`, a.MemberID, a.OrgID, a.UserID, a.Role, now)
	return err
}

// AddSSOUnprivatization records that a member the provider vouched for
// still has to check the organization's identity (adminEmail) in their
// browser: there is no invitation to check.
func AddSSOUnprivatization(ctx context.Context, q Querier, memberID string, state int, adminEmail, email string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_unprivatizations(member_id,state,admin_email,invitation_email,private_intent,created) VALUES(?,?,?,?,0,?)`,
		memberID, state, adminEmail, email, now)
	return err
}

// ConvertToSSO moves an account that had a password to the provider: the
// verifier is replaced by one nobody can use.
func ConvertToSSO(ctx context.Context, q Querier, userID string, salt, verifier []byte) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET sso=1, sso_converted=1, srp_salt=?, srp_verifier=? WHERE id=?`, salt, verifier, userID)
	return err
}
