package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Devices of accounts that sign in through single sign-on (auth_devices.go
// in package server): each browser holds the key passphrase encrypted with
// its own secret, once the member or an administrator lets it in.

// AuthDevice is a browser of a single sign-on account.
type AuthDevice struct {
	ID, UserID, Name           string
	State, CodeVersion         int
	ActivationToken, AddressID sql.NullString
	Secret                     sql.NullString
	TokenHash                  string
	Created, Activated         int64
	Rejected, LastActivity     int64
}

const authDeviceColumns = `id, user_id, name, state, code_version, activation_token, activation_address_id,
	encrypted_secret, token_hash, created, activated, rejected, last_activity`

// authDeviceColumnsAs is authDeviceColumns qualified with the alias d.
var authDeviceColumnsAs = func() string {
	parts := strings.Split(authDeviceColumns, ",")
	for i, p := range parts {
		parts[i] = "d." + strings.TrimSpace(p)
	}
	return strings.Join(parts, ", ")
}()

func scanAuthDevice(row interface{ Scan(...any) error }, lead ...any) (AuthDevice, error) {
	var d AuthDevice
	err := row.Scan(append(lead, &d.ID, &d.UserID, &d.Name, &d.State, &d.CodeVersion, &d.ActivationToken, &d.AddressID,
		&d.Secret, &d.TokenHash, &d.Created, &d.Activated, &d.Rejected, &d.LastActivity)...)
	return d, err
}

// UserAuthDevice is one of userID's devices; ErrNotFound if they have no
// such device.
func UserAuthDevice(ctx context.Context, q Querier, userID, id string) (AuthDevice, error) {
	d, err := scanAuthDevice(q.QueryRowContext(ctx, `SELECT `+authDeviceColumns+` FROM auth_devices WHERE id=? AND user_id=?`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// UserAuthDevices are userID's devices, oldest first.
func UserAuthDevices(ctx context.Context, q Querier, userID string) ([]AuthDevice, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+authDeviceColumns+` FROM auth_devices WHERE user_id=? ORDER BY created, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuthDevice{}
	for rows.Next() {
		d, err := scanAuthDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// AuthDeviceCount counts userID's devices.
func AuthDeviceCount(ctx context.Context, q Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM auth_devices WHERE user_id=?`, userID).Scan(&n)
	return n, err
}

// FirstAddressID is the id of userID's first address, ErrNotFound when
// they have none.
func FirstAddressID(ctx context.Context, q Querier, userID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM addresses WHERE user_id=? ORDER BY ord, id LIMIT 1`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// AddAuthDevice stores a new device, seen by session sessionUID.
func AddAuthDevice(ctx context.Context, q Querier, d AuthDevice, sessionUID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO auth_devices(id,user_id,state,name,token_hash,activation_token,activation_address_id,code_version,session_uid,created,last_activity)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`, d.ID, d.UserID, d.State, d.Name, d.TokenHash, d.ActivationToken, d.AddressID, d.CodeVersion, sessionUID, d.Created, d.LastActivity)
	return err
}

// ActivateAuthDevice makes a device active (state active) with the given
// ciphertext and drops its activation token, and clears the account's
// "moved to single sign-on" welcome.
func ActivateAuthDevice(ctx context.Context, q Querier, id, secret string, active int, now int64) error {
	if _, err := q.ExecContext(ctxWrite(ctx), `UPDATE auth_devices SET state=?, encrypted_secret=?, activation_token=NULL, activated=?, rejected=0 WHERE id=?`,
		active, secret, now, id); err != nil {
		return err
	}
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET sso_converted=0 WHERE sso_converted<>0 AND id=(SELECT user_id FROM auth_devices WHERE id=?)`, id)
	return err
}

// TouchAuthDevice records that session sessionUID just used a device.
func TouchAuthDevice(ctx context.Context, q Querier, id, sessionUID string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE auth_devices SET last_activity=?, session_uid=? WHERE id=?`, now, sessionUID, id)
	return err
}

// SetAuthDeviceState changes a device's state.
func SetAuthDeviceState(ctx context.Context, q Querier, id string, state int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE auth_devices SET state=? WHERE id=?`, state, id)
	return err
}

// RejectAuthDevice refuses a device (state rejected) and drops its
// ciphertext and activation token.
func RejectAuthDevice(ctx context.Context, q Querier, id string, rejected int, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE auth_devices SET state=?, rejected=?, encrypted_secret=NULL, activation_token=NULL WHERE id=?`,
		rejected, now, id)
	return err
}

// DeleteUserAuthDevice deletes one of userID's devices; ErrNotFound if
// they have no such device.
func DeleteUserAuthDevice(ctx context.Context, q Querier, userID, id string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `DELETE FROM auth_devices WHERE id=? AND user_id=?`, id, userID))
}

// DeleteAuthDevicesOutside deletes userID's devices that session
// sessionUID did not last use.
func DeleteAuthDevicesOutside(ctx context.Context, q Querier, userID, sessionUID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM auth_devices WHERE user_id=? AND session_uid<>?`, userID, sessionUID)
	return err
}

// DeleteOtherAuthDevices deletes userID's devices other than keep.
func DeleteOtherAuthDevices(ctx context.Context, q Querier, userID, keep string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM auth_devices WHERE user_id=? AND id<>?`, userID, keep)
	return err
}

// SessionAuthDevice is the newest device of userID that session
// sessionUID uses and that is not in state rejected; ErrNotFound if there
// is none.
func SessionAuthDevice(ctx context.Context, q Querier, userID, sessionUID string, rejected int) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM auth_devices WHERE user_id=? AND session_uid=? AND state<>? ORDER BY created DESC, id LIMIT 1`,
		userID, sessionUID, rejected).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// AuthDeviceSession is the session that last used a device. A missing
// device is an internal error (sql.ErrNoRows): callers hold it.
func AuthDeviceSession(ctx context.Context, q Querier, id string) (string, error) {
	var uid string
	err := q.QueryRowContext(ctx, `SELECT session_uid FROM auth_devices WHERE id=?`, id).Scan(&uid)
	return uid, err
}

// SetSSOTemporary marks whether an account's backup password is one an
// administrator's reset made, which the member must replace.
func SetSSOTemporary(ctx context.Context, q Querier, userID string, on bool) error {
	v := 0
	if on {
		v = 1
	}
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET sso_temporary=? WHERE id=?`, v, userID)
	return err
}

// MemberAuthDevice is a device with the organization membership of its
// account.
type MemberAuthDevice struct {
	MemberID string
	AuthDevice
}

// OrgAuthDevicesIn are the devices of orgID's members in state, oldest
// first.
func OrgAuthDevicesIn(ctx context.Context, q Querier, orgID string, state int) ([]MemberAuthDevice, error) {
	rows, err := q.QueryContext(ctx, `SELECT m.id, `+authDeviceColumnsAs+` FROM auth_devices d
		JOIN org_members m ON m.user_id=d.user_id WHERE m.org_id=? AND d.state=? ORDER BY d.created, d.id`, orgID, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemberAuthDevice{}
	for rows.Next() {
		var m MemberAuthDevice
		if m.AuthDevice, err = scanAuthDevice(rows, &m.MemberID); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// OrgMemberAuthDevice is device id of a member of orgID, and of member
// memberID when it is not ""; ErrNotFound otherwise.
func OrgMemberAuthDevice(ctx context.Context, q Querier, orgID, id, memberID string) (MemberAuthDevice, error) {
	query := `SELECT m.id, ` + authDeviceColumnsAs + ` FROM auth_devices d
		JOIN org_members m ON m.user_id=d.user_id WHERE d.id=? AND m.org_id=?`
	args := []any{id, orgID}
	if memberID != "" {
		query += ` AND m.id=?`
		args = append(args, memberID)
	}
	var m MemberAuthDevice
	var err error
	m.AuthDevice, err = scanAuthDevice(q.QueryRowContext(ctx, query, args...), &m.MemberID)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

// NoticeRecipients are a user's addresses and, for a single sign-on
// account, its login when it is an address.
func NoticeRecipients(ctx context.Context, q Querier, userID string) ([]string, error) {
	return strings1(ctx, q, `SELECT email FROM addresses WHERE user_id=?
		UNION SELECT name FROM users WHERE id=? AND sso=1 AND name COLLATE "C" ILIKE '%@%'`, userID, userID)
}

// ActiveUserKey is the armored private key of userID's active key id;
// ErrNotFound if there is no such key.
func ActiveUserKey(ctx context.Context, q Querier, userID, id string) (string, error) {
	var k string
	err := q.QueryRowContext(ctx, `SELECT private_key FROM user_keys WHERE id=? AND user_id=? AND active=1`, id, userID).Scan(&k)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return k, err
}

// RelockUserKey stores userID's key id locked under a new passphrase;
// ErrNotFound if there is no such key.
func RelockUserKey(ctx context.Context, q Querier, userID, id, privateKey string, keyVersion int) error {
	return affected(q.ExecContext(ctxWrite(ctx), `UPDATE user_keys SET private_key=?, key_version=? WHERE id=? AND user_id=?`, privateKey, keyVersion, id, userID))
}

// SessionsOfExcept are userID's sessions other than keep.
func SessionsOfExcept(ctx context.Context, q Querier, userID, keep string) ([]string, error) {
	return strings1(ctx, q, `SELECT uid FROM sessions WHERE user_id=? AND uid<>?`, userID, keep)
}
