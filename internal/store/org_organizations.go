package store

import (
	"context"
	"database/sql"
	"errors"
)

// CreateOwnOrg makes a user's own organization, with them its owner and
// only admin. When another request made it first, the one made here is
// dropped and created is false. ON CONFLICT rather than catching the
// error: inside a transaction a failed statement aborts the rest.
func CreateOwnOrg(ctx context.Context, q Querier, orgID, memberID, userID string, role int, maxVPN int64, now int64) (created bool, err error) {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO organizations(id,created) VALUES(?,?)`, orgID, now); err != nil {
		return false, err
	}
	res, err := q.ExecContext(ctx, `INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,created) VALUES(?,?,?,?,1,1,1,?,?)
		ON CONFLICT (user_id) DO NOTHING`, memberID, orgID, userID, role, maxVPN, now)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		_, err := q.ExecContext(ctx, `DELETE FROM organizations WHERE id=?`, orgID)
		return false, err
	}
	return true, nil
}

// KeepGuestTenant keeps a guest's tenant the organization that hosts it.
func KeepGuestTenant(ctx context.Context, q Querier, userID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET tenant_id=guest_of WHERE id=? AND guest_of<>''`, userID)
	return err
}

// OrgMembership is a user's place in their organization.
type OrgMembership struct {
	OrgID, MemberID      string
	Role, Private, State int
	Owner                bool
	Created              int64 // the organization's creation time
}

// FindOrgMembership is a user's membership; ErrNotFound if they have none.
func FindOrgMembership(ctx context.Context, q Querier, userID string) (OrgMembership, error) {
	var m OrgMembership
	err := q.QueryRowContext(ctx, `SELECT o.id, m.id, m.role, m.private, m.owner, o.created, m.state FROM org_members m
		JOIN organizations o ON o.id=m.org_id WHERE m.user_id=?`, userID).
		Scan(&m.OrgID, &m.MemberID, &m.Role, &m.Private, &m.Owner, &m.Created, &m.State)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

// OrgKeyInfo is an organization's key and what goes with it, each not
// valid if missing.
type OrgKeyInfo struct {
	PrivateKey, Token, Signature          sql.NullString
	FingerprintSig, FingerprintSigAddress sql.NullString
	Passwordless                          bool
}

// GetOrgKeyInfo is an organization's key and what goes with it.
func GetOrgKeyInfo(ctx context.Context, q Querier, orgID string) (OrgKeyInfo, error) {
	var k OrgKeyInfo
	var pl int
	err := q.QueryRowContext(ctx, `SELECT private_key, token, signature, passwordless, fingerprint_signature, fingerprint_signature_address
		FROM organizations WHERE id=?`, orgID).Scan(&k.PrivateKey, &k.Token, &k.Signature, &pl, &k.FingerprintSig, &k.FingerprintSigAddress)
	if errors.Is(err, sql.ErrNoRows) {
		return k, ErrNotFound
	}
	k.Passwordless = pl == 1
	return k, err
}

// MemberKeyCopy is an admin's copy of the organization key token and where
// they stand with it.
type MemberKeyCopy struct {
	Token, Signature, SignatureAddress, EncryptionAddressID sql.NullString
	State                                                   int
}

// GetMemberKeyCopy is a member's copy of the organization key token.
func GetMemberKeyCopy(ctx context.Context, q Querier, memberID string) (MemberKeyCopy, error) {
	var k MemberKeyCopy
	err := q.QueryRowContext(ctx, `SELECT org_key_token, org_key_signature, org_key_signature_address_id, org_key_encryption_address_id, org_key_state
		FROM org_members WHERE id=?`, memberID).Scan(&k.Token, &k.Signature, &k.SignatureAddress, &k.EncryptionAddressID, &k.State)
	if errors.Is(err, sql.ErrNoRows) {
		return k, ErrNotFound
	}
	return k, err
}

// OrgNameAndKey is an organization's name and whether it has a key.
func OrgNameAndKey(ctx context.Context, q Querier, orgID string) (name string, hasKey bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT name, private_key IS NOT NULL FROM organizations WHERE id=?`, orgID).Scan(&name, &hasKey)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return name, hasKey, err
}

// OrgAddressCount counts the addresses of an organization's members.
func OrgAddressCount(ctx context.Context, q Querier, orgID string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM addresses a JOIN org_members m ON m.user_id=a.user_id WHERE m.org_id=?`, orgID).Scan(&n)
	return n, err
}

// OrgUsedSpace is the storage the members of an organization use.
func OrgUsedSpace(ctx context.Context, q Querier, orgID string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(b.size),0) FROM blocks b JOIN volumes v ON v.id=b.volume_id
		JOIN org_members m ON m.user_id=v.user_id WHERE m.org_id=? AND b.uploaded=1`, orgID).Scan(&n)
	return n, err
}

// SetOrgName renames an organization.
func SetOrgName(ctx context.Context, q Querier, orgID, name string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET name=? WHERE id=?`, name, orgID)
	return err
}

// OrgSettingsRow is an organization's settings JSON, logo and audit log
// retention.
type OrgSettingsRow struct {
	Settings           string
	LogoID             sql.NullString
	AuditRetentionDays int64
}

// GetOrgSettingsRow reads an organization's settings, logo and retention.
func GetOrgSettingsRow(ctx context.Context, q Querier, orgID string) (OrgSettingsRow, error) {
	var r OrgSettingsRow
	err := q.QueryRowContext(ctx, `SELECT settings, logo_id, audit_retention_days FROM organizations WHERE id=?`, orgID).Scan(&r.Settings, &r.LogoID, &r.AuditRetentionDays)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// OrgWithOthers reports whether an organization is more than an account's
// own: it has a key, or more than one member.
func OrgWithOthers(ctx context.Context, q Querier, orgID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM organizations o WHERE o.id=?
		AND (COALESCE(o.private_key,'')<>'' OR (SELECT COUNT(*) FROM org_members x WHERE x.org_id=o.id)>1)`, orgID).Scan(&n)
	return n > 0, err
}

// VoidOrgResetCodes deletes the password reset codes sent to an
// organization's members.
func VoidOrgResetCodes(ctx context.Context, q Querier, orgID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM password_reset_codes WHERE user_id IN (SELECT user_id FROM org_members WHERE org_id=?)`, orgID)
	return err
}

// OrgAccountUsers are the accounts of an organization's members.
func OrgAccountUsers(ctx context.Context, q Querier, orgID string) ([]string, error) {
	return strings1(ctx, q, `SELECT user_id FROM org_members WHERE org_id=? AND user_id IS NOT NULL`, orgID)
}
