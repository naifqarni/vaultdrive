package store

import (
	"context"
	"database/sql"
	"errors"
)

// OrgMember is a member of an organization with its account's details; an
// invitation not yet accepted has no account (UserID is not valid).
type OrgMember struct {
	ID, OrgID         string
	UserID            sql.NullString
	Role, Private     int
	State             int
	Owner             bool
	MaxVPN, MaxAI     int64
	MaxLumo           int64
	OrgKeyState       int
	InviteEmail       sql.NullString
	InviteMaxSpace    sql.NullInt64
	Name, DisplayName sql.NullString
	MaxSpace          sql.NullInt64
	Created           int64
	TwoFactorGrace    int64
}

const orgMemberColumns = `m.id, m.org_id, m.user_id, m.role, m.private, m.state, m.owner, m.max_vpn, m.max_ai, m.max_lumo, m.org_key_state,
	m.invite_email, m.invite_max_space, u.name, u.display_name, u.max_space, m.created, m.two_factor_grace_from`

func scanOrgMember(sc interface{ Scan(...any) error }) (OrgMember, error) {
	var r OrgMember
	err := sc.Scan(&r.ID, &r.OrgID, &r.UserID, &r.Role, &r.Private, &r.State, &r.Owner, &r.MaxVPN, &r.MaxAI, &r.MaxLumo, &r.OrgKeyState,
		&r.InviteEmail, &r.InviteMaxSpace, &r.Name, &r.DisplayName, &r.MaxSpace, &r.Created, &r.TwoFactorGrace)
	return r, err
}

// GetOrgMember is one member of an organization.
func GetOrgMember(ctx context.Context, q Querier, orgID, memberID string) (OrgMember, error) {
	r, err := scanOrgMember(q.QueryRowContext(ctx, `SELECT `+orgMemberColumns+` FROM org_members m LEFT JOIN users u ON u.id=m.user_id
		WHERE m.id=? AND m.org_id=?`, memberID, orgID))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// OrgMembers is one page of an organization's members, owner first, and
// how many there are in all. With onlyMember set, the page holds that
// member alone (the caller's own entry).
func OrgMembers(ctx context.Context, q Querier, orgID, onlyMember string, limit, offset int) ([]OrgMember, int, error) {
	where, arg := `m.org_id=?`, orgID
	if onlyMember != "" {
		where, arg = `m.id=?`, onlyMember
	}
	var total int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members m WHERE `+where, arg).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := q.QueryContext(ctx, `SELECT `+orgMemberColumns+` FROM org_members m LEFT JOIN users u ON u.id=m.user_id
		WHERE `+where+` ORDER BY m.owner DESC, m.created, m.id LIMIT ? OFFSET ?`, arg, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	list := []OrgMember{}
	for rows.Next() {
		r, err := scanOrgMember(rows)
		if err != nil {
			return nil, 0, err
		}
		list = append(list, r)
	}
	return list, total, rows.Err()
}

// OrgMemberRole is a member's role in the organization.
func OrgMemberRole(ctx context.Context, q Querier, orgID, memberID string) (int, error) {
	var role int
	err := q.QueryRowContext(ctx, `SELECT role FROM org_members WHERE id=? AND org_id=?`, memberID, orgID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return role, err
}

// MemberUserKey is one of a member's user keys, with the organization's
// copy of it when there is one.
type MemberUserKey struct {
	ID, PrivateKey          string
	Primary, Active         int
	OrgPrivateKey, OrgToken sql.NullString
}

// MemberUserKeys are an account's user keys, active and primary first.
func MemberUserKeys(ctx context.Context, q Querier, userID string) ([]MemberUserKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT k.id, k.private_key, k.is_primary, k.active, mk.org_private_key, mk.org_token FROM user_keys k
		LEFT JOIN org_member_keys mk ON mk.key_id=k.id WHERE k.user_id=? ORDER BY k.active DESC, k.is_primary DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemberUserKey{}
	for rows.Next() {
		var k MemberUserKey
		if err := rows.Scan(&k.ID, &k.PrivateKey, &k.Primary, &k.Active, &k.OrgPrivateKey, &k.OrgToken); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// IDEmail is an address by its ID and email.
type IDEmail struct{ ID, Email string }

// UserAddressesInOrder are an account's addresses in their order.
func UserAddressesInOrder(ctx context.Context, q Querier, userID string) ([]IDEmail, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, email FROM addresses WHERE user_id=? ORDER BY ord`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IDEmail{}
	for rows.Next() {
		var a IDEmail
		if err := rows.Scan(&a.ID, &a.Email); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UserAddressIDsInOrder are the IDs of an account's addresses in order.
func UserAddressIDsInOrder(ctx context.Context, q Querier, userID string) ([]string, error) {
	return strings1(ctx, q, `SELECT id FROM addresses WHERE user_id=? ORDER BY ord`, userID)
}

// OrgNameAndSize is an organization's name and how many members it has.
func OrgNameAndSize(ctx context.Context, q Querier, orgID string) (name string, members int, err error) {
	err = q.QueryRowContext(ctx, `SELECT name, (SELECT COUNT(*) FROM org_members WHERE org_id=?1) FROM organizations WHERE id=?1`, orgID).Scan(&name, &members)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return name, members, err
}

// OrgAssignedSpace counts an organization's members but exceptMember, and
// the storage given out of its pool: to its members, to the invitations
// not accepted yet, and to its shared drives.
func OrgAssignedSpace(ctx context.Context, q Querier, orgID, exceptMember string) (members, assigned int64, err error) {
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(COALESCE(u.max_space, m.invite_max_space, 0)),0) FROM org_members m
		LEFT JOIN users u ON u.id=m.user_id WHERE m.org_id=? AND m.id<>?`, orgID, exceptMember).Scan(&members, &assigned); err != nil {
		return 0, 0, err
	}
	var drives int64
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(max_space),0) FROM volumes WHERE org_id=? AND state=1`, orgID).Scan(&drives); err != nil {
		return 0, 0, err
	}
	return members, assigned + drives, nil
}

// OrgAddressSignature is the organization's signature over an address key.
func OrgAddressSignature(ctx context.Context, q Querier, keyID string) (string, error) {
	var sig string
	err := q.QueryRowContext(ctx, `SELECT org_signature FROM org_address_keys WHERE key_id=?`, keyID).Scan(&sig)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return sig, err
}

// NewMemberAccount is a sub-user an admin creates with a password: the
// account (named "member-<member ID>" until it has an address) and its
// membership.
type NewMemberAccount struct {
	MemberID, UserID, OrgID, DisplayName string
	SRPSalt, SRPVerifier                 []byte
	MaxSpace                             int64
	Role, Private                        int
	MaxVPN, MaxAI, MaxLumo               int64
	TemporaryPassword                    bool
}

// CreateMemberAccount adds the account and its enabled membership.
func CreateMemberAccount(ctx context.Context, q Querier, m NewMemberAccount, now int64) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO users(id,name,display_name,srp_salt,srp_verifier,key_salt,max_space,created) VALUES(?,?,?,?,?,'',?,?)`,
		m.UserID, "member-"+m.MemberID, m.DisplayName, m.SRPSalt, m.SRPVerifier, m.MaxSpace, now); err != nil {
		return err
	}
	temp := 0
	if m.TemporaryPassword {
		temp = 1
	}
	_, err := q.ExecContext(ctx, `INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,max_ai,max_lumo,temporary_password,created)
		VALUES(?,?,?,?,?,1,0,?,?,?,?,?)`, m.MemberID, m.OrgID, m.UserID, m.Role, m.Private, m.MaxVPN, m.MaxAI, m.MaxLumo, temp, now)
	return err
}

// LoginNameTaken reports whether an account signs in with this name.
func LoginNameTaken(ctx context.Context, q Querier, name string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE name=?1`, name).Scan(&n)
	return n > 0, err
}

// NextAddressOrd is the place a new address of the account takes, from 1.
func NextAddressOrd(ctx context.Context, q Querier, userID string) (int, error) {
	var ord int
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(ord),0)+1 FROM addresses WHERE user_id=?`, userID).Scan(&ord)
	return ord, err
}

// AddMemberAddress adds an address to an account. A taken email is
// refused by the unique index (IsUniqueViolation).
func AddMemberAddress(ctx context.Context, q Querier, id, userID, email string, ord int, unvouched bool) error {
	u := 0
	if unvouched {
		u = 1
	}
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO addresses(id,user_id,email,ord,unvouched) VALUES(?,?,?,?,?)`, id, userID, email, ord, u)
	return err
}

// RenameLogin changes an account's sign-in name, only while it is still
// placeholder.
func RenameLogin(ctx context.Context, q Querier, userID, name, placeholder string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET name=? WHERE id=? AND name=?`, name, userID, placeholder)
	return err
}

// SetAddressOrd moves one of an account's addresses; ErrNotFound if the
// address is not the account's.
func SetAddressOrd(ctx context.Context, q Querier, userID, addressID string, ord int) error {
	return affected(q.ExecContext(ctxWrite(ctx), `UPDATE addresses SET ord=? WHERE id=? AND user_id=?`, ord, addressID, userID))
}

// UserKeyCount is how many user keys an account has.
func UserKeyCount(ctx context.Context, q Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_keys WHERE user_id=?`, userID).Scan(&n)
	return n, err
}

// MemberPrivate is 1 for a private member, who sets up their own keys.
func MemberPrivate(ctx context.Context, q Querier, memberID string) (int, error) {
	var private int
	err := q.QueryRowContext(ctx, `SELECT private FROM org_members WHERE id=?`, memberID).Scan(&private)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return private, err
}

// AddMemberUserKey adds an account's primary user key with the
// organization's copy of it.
func AddMemberUserKey(ctx context.Context, q Querier, keyID, userID, privateKey, orgPrivateKey, orgToken string) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO user_keys(id,user_id,private_key,is_primary) VALUES(?,?,?,1)`, keyID, userID, privateKey); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `INSERT INTO org_member_keys(key_id,org_private_key,org_token) VALUES(?,?,?)`, keyID, orgPrivateKey, orgToken)
	return err
}

// SetKeySalt sets the salt an account's key passphrase comes from.
func SetKeySalt(ctx context.Context, q Querier, userID, salt string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET key_salt=? WHERE id=?`, salt, userID)
	return err
}

// SetSRPVerifier sets an account's password verifier.
func SetSRPVerifier(ctx context.Context, q Querier, userID string, salt, verifier []byte) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET srp_salt=?, srp_verifier=? WHERE id=?`, salt, verifier, userID)
	return err
}

// AddOrgAddressSignature records the organization's signature over a new
// address key.
func AddOrgAddressSignature(ctx context.Context, q Querier, keyID, signature string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_address_keys(key_id,org_signature) VALUES(?,?)`, keyID, signature)
	return err
}
