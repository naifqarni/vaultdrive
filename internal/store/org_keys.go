package store

import (
	"context"
	"database/sql"
	"errors"
)

// emptyNull stores an empty string as NULL.
func emptyNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// OrgKeyHeld reports whether an organization has a key, and whether that
// key is a passwordless one.
func OrgKeyHeld(ctx context.Context, q Querier, orgID string) (has, passwordless bool, err error) {
	var pk sql.NullString
	var pl int
	err = q.QueryRowContext(ctx, `SELECT private_key, passwordless FROM organizations WHERE id=?`, orgID).Scan(&pk, &pl)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, ErrNotFound
	}
	return pk.Valid, pl == 1, err
}

// OrgKey is a new organization key, as an admin's client sends it. The
// token, signature and backup fields are stored as NULL when empty.
type OrgKey struct {
	PrivateKey, Token, Signature    string
	Passwordless                    bool
	BackupPrivateKey, BackupKeySalt string
}

// SetOrgKey replaces an organization's key and clears its fingerprint
// signature, which was made over the old key.
func SetOrgKey(ctx context.Context, q Querier, orgID string, k OrgKey) error {
	pl := 0
	if k.Passwordless {
		pl = 1
	}
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET private_key=?, token=?, signature=?, passwordless=?, backup_private_key=?, backup_key_salt=?,
		fingerprint_signature=NULL, fingerprint_signature_address=NULL WHERE id=?`,
		k.PrivateKey, emptyNull(k.Token), emptyNull(k.Signature), pl, emptyNull(k.BackupPrivateKey), emptyNull(k.BackupKeySalt), orgID)
	return err
}

// DropAdminKeyCopies takes every member's copy of the organization key
// away: admins are marked missingState, everyone else 0.
func DropAdminKeyCopies(ctx context.Context, q Querier, orgID string, missingState int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET org_key_token=NULL, org_key_signature=NULL, org_key_signature_address_id=NULL,
		org_key_encryption_address_id=NULL, org_key_state=CASE WHEN role=2 THEN ? ELSE 0 END WHERE org_id=?`, missingState, orgID)
	return err
}

// SetMemberKeyState sets where a member stands with the organization key.
func SetMemberKeyState(ctx context.Context, q Querier, memberID string, state int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET org_key_state=? WHERE id=?`, state, memberID)
	return err
}

// MemberKeyState is where a member stands with the organization key.
func MemberKeyState(ctx context.Context, q Querier, memberID string) (int, error) {
	var state int
	err := q.QueryRowContext(ctx, `SELECT org_key_state FROM org_members WHERE id=?`, memberID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return state, err
}

// SetMemberUserKeyToken stores the organization's token for one of a
// user's keys; a key of another user is left alone.
func SetMemberUserKeyToken(ctx context.Context, q Querier, userID, keyID, token string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_member_keys SET org_token=? WHERE key_id IN (SELECT id FROM user_keys WHERE id=? AND user_id=?)`, token, keyID, userID)
	return err
}

// SetMemberAddressKeyToken stores a new token and signature for one of a
// user's address keys. It reports whether the key was the user's.
func SetMemberAddressKeyToken(ctx context.Context, q Querier, userID, keyID, token, signature string) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE address_keys SET token=?, signature=? WHERE id=? AND address_id IN (SELECT id FROM addresses WHERE user_id=?)`,
		token, signature, keyID, userID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// PutOrgAddressSignature records the organization's signature over an
// address key, replacing an earlier one.
func PutOrgAddressSignature(ctx context.Context, q Querier, keyID, signature string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_address_keys(key_id, org_signature) VALUES(?,?) ON CONFLICT(key_id) DO UPDATE SET org_signature=excluded.org_signature`,
		keyID, signature)
	return err
}

// SetOrgMemberKeyToken stores the organization's token for a key of any
// of its members; a key outside the organization is left alone.
func SetOrgMemberKeyToken(ctx context.Context, q Querier, orgID, keyID, token string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_member_keys SET org_token=? WHERE key_id=? AND key_id IN (SELECT k.id FROM user_keys k JOIN org_members m ON m.user_id=k.user_id WHERE m.org_id=?)`,
		token, keyID, orgID)
	return err
}

// OrgMemberAddressEmail is the email of an address that belongs to a
// member of the organization.
func OrgMemberAddressEmail(ctx context.Context, q Querier, orgID, addressID string) (string, error) {
	var email string
	err := q.QueryRowContext(ctx, `SELECT a.email FROM addresses a JOIN org_members m ON m.user_id=a.user_id WHERE a.id=? AND m.org_id=?`, addressID, orgID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return email, err
}

// AdminKeyCopy is one admin's copy of the organization key token.
type AdminKeyCopy struct {
	MemberID, Token, Signature string
	SignatureEmail             sql.NullString
	EncryptionAddressID        string
	State                      int
}

// StoreAdminKeyCopy gives an admin of the organization their copy of the
// key token. A member of another organization is left alone.
func StoreAdminKeyCopy(ctx context.Context, q Querier, orgID string, c AdminKeyCopy) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET org_key_token=?, org_key_signature=?, org_key_signature_address_id=?, org_key_encryption_address_id=?, org_key_state=?
		WHERE id=? AND org_id=?`, c.Token, c.Signature, c.SignatureEmail, emptyNull(c.EncryptionAddressID), c.State, c.MemberID, orgID)
	return err
}

// OrgMemberUserID is the account of a member of the organization; it is
// not valid for an invitation that has no account yet.
func OrgMemberUserID(ctx context.Context, q Querier, orgID, memberID string) (sql.NullString, error) {
	var uid sql.NullString
	err := q.QueryRowContext(ctx, `SELECT user_id FROM org_members WHERE id=? AND org_id=?`, memberID, orgID).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return uid, ErrNotFound
	}
	return uid, err
}

// OrgToken is the organization's key token, not valid if it has no key.
func OrgToken(ctx context.Context, q Querier, orgID string) (sql.NullString, error) {
	var token sql.NullString
	err := q.QueryRowContext(ctx, `SELECT token FROM organizations WHERE id=?`, orgID).Scan(&token)
	if errors.Is(err, sql.ErrNoRows) {
		return token, ErrNotFound
	}
	return token, err
}

// SetOrgFingerprintSignature records an admin's signature over the
// organization key's fingerprint, if the organization has a key.
func SetOrgFingerprintSignature(ctx context.Context, q Querier, orgID, signature, email string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET fingerprint_signature=?, fingerprint_signature_address=? WHERE id=? AND private_key IS NOT NULL`,
		signature, email, orgID)
	return err
}

// OrgBackupKey is the organization key's backup copy and its salt.
func OrgBackupKey(ctx context.Context, q Querier, orgID string) (key, salt sql.NullString, err error) {
	err = q.QueryRowContext(ctx, `SELECT backup_private_key, backup_key_salt FROM organizations WHERE id=?`, orgID).Scan(&key, &salt)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return key, salt, err
}

// SetOrgBackupKey stores the organization key's backup copy.
func SetOrgBackupKey(ctx context.Context, q Querier, orgID, key, salt string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET backup_private_key=?, backup_key_salt=? WHERE id=?`, key, salt, orgID)
	return err
}
