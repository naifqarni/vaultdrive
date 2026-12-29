package store

import (
	"context"
	"database/sql"
	"errors"
)

// ResetStanding is what decides whether an account may be reset with a
// code: whether it is suspended (by an administrator or by SCIM), its
// login name and the organization that closed it, if any.
type ResetStanding struct {
	Suspended, SCIMSuspended int
	Name, ClosedOrg          string
}

// GetResetStanding reads an account's ResetStanding. ErrNotFound when there
// is no such account.
func GetResetStanding(ctx context.Context, q Querier, userID string) (ResetStanding, error) {
	var r ResetStanding
	err := q.QueryRowContext(ctx, `SELECT suspended, scim_suspended, name, closed_org FROM users WHERE id=?`, userID).
		Scan(&r.Suspended, &r.SCIMSuspended, &r.Name, &r.ClosedOrg)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return r, err
}

// DisabledMemberships counts an account's disabled organization
// memberships.
func DisabledMemberships(ctx context.Context, q Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members WHERE user_id=? AND state=0`, userID).Scan(&n)
	return n, err
}

// ManagedMemberships counts an account's memberships in which the
// organization manages its keys.
func ManagedMemberships(ctx context.Context, q Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members WHERE user_id=? AND private=0`, userID).Scan(&n)
	return n, err
}

// KeyHoldingAdminships counts the organizations an account administers (as
// role adminRole or as owner) that have a key or other members.
func KeyHoldingAdminships(ctx context.Context, q Querier, userID string, adminRole int) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members m JOIN organizations o ON o.id=m.org_id
		WHERE m.user_id=? AND (m.role=? OR m.owner=1)
		AND (COALESCE(o.private_key,'')<>'' OR (SELECT COUNT(*) FROM org_members x WHERE x.org_id=o.id)>1)`, userID, adminRole).Scan(&n)
	return n, err
}

// MemberOrgSettings is the ID and raw settings of an account's
// organization. ErrNotFound when it is in none.
func MemberOrgSettings(ctx context.Context, q Querier, userID string) (orgID, settings string, err error) {
	err = q.QueryRowContext(ctx, `SELECT o.id, o.settings FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=?`, userID).
		Scan(&orgID, &settings)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return orgID, settings, err
}

// UserSettingsData is an account's raw saved settings. ErrNotFound when it
// saved none.
func UserSettingsData(ctx context.Context, q Querier, userID string) (string, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT data FROM user_settings WHERE user_id=?`, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return raw, err
}

// UserSRP is an account's SRP salt and verifier.
func UserSRP(ctx context.Context, q Querier, userID string) (salt, verifier []byte, err error) {
	err = q.QueryRowContext(ctx, `SELECT srp_salt, srp_verifier FROM users WHERE id=?`, userID).Scan(&salt, &verifier)
	return salt, verifier, err
}

// SetResetCode stores an account's password reset code (its hash), with no
// tries used, replacing any earlier one.
func SetResetCode(ctx context.Context, q Querier, userID, codeHash string, expires, created int64, channel string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO password_reset_codes(user_id,code_hash,expires,attempts,created,channel) VALUES(?,?,?,0,?,?)
		ON CONFLICT(user_id) DO UPDATE SET code_hash=excluded.code_hash, expires=excluded.expires, attempts=0, created=excluded.created, channel=excluded.channel`,
		userID, codeHash, expires, created, channel)
	return err
}

// TakeResetCodeTry uses one try of an account's reset code, if it has a
// valid one with tries left (fewer than maxTries used), and returns its hash
// and channel. ErrNotFound otherwise. The try is taken before the code is
// compared, so parallel guesses can't get more tries.
func TakeResetCodeTry(ctx context.Context, q Querier, userID string, maxTries int, now int64) (hash, channel string, err error) {
	err = q.QueryRowContext(ctxWrite(ctx), `UPDATE password_reset_codes SET attempts=attempts+1
		WHERE user_id=? AND attempts<? AND expires>=? RETURNING code_hash, channel`, userID, maxTries, now).Scan(&hash, &channel)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return hash, channel, err
}

// GiveResetCodeTryBack returns a try of an account's reset code.
func GiveResetCodeTryBack(ctx context.Context, q Querier, userID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE password_reset_codes SET attempts=attempts-1 WHERE user_id=? AND attempts>0`, userID)
	return err
}

// ResetCodeChannel is the channel of an account's reset code. ErrNotFound
// when it has none.
func ResetCodeChannel(ctx context.Context, q Querier, userID string) (string, error) {
	var channel string
	err := q.QueryRowContext(ctx, `SELECT channel FROM password_reset_codes WHERE user_id=?`, userID).Scan(&channel)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return channel, err
}

// SpendResetCode uses up an account's reset code if it is this one, still
// valid and with no more than maxTries used. It reports whether it was.
func SpendResetCode(ctx context.Context, q Querier, userID, channel, codeHash string, now int64, maxTries int) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM password_reset_codes WHERE user_id=? AND channel=? AND code_hash=? AND expires>=? AND attempts<=?`,
		userID, channel, codeHash, now, maxTries)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// DeleteResetCodeOn removes an account's reset code sent through channel.
func DeleteResetCodeOn(ctx context.Context, q Querier, userID, channel string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM password_reset_codes WHERE user_id=? AND channel=?`, userID, channel)
	return err
}

// ResetUserKey is a user key as the reset page lists it.
type ResetUserKey struct {
	ID, PrivateKey  string
	Primary, Active int
}

// ResetUserKeys are all of an account's user keys, active and primary
// first.
func ResetUserKeys(ctx context.Context, q Querier, userID string) ([]ResetUserKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, private_key, is_primary, active FROM user_keys WHERE user_id=? ORDER BY active DESC, is_primary DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ResetUserKey{}
	for rows.Next() {
		var k ResetUserKey
		if err := rows.Scan(&k.ID, &k.PrivateKey, &k.Primary, &k.Active); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// SessionStart is when a session started and the app that started it.
type SessionStart struct {
	Created    int64
	AppVersion string
}

// OwnSessionStarts are an account's sessions, oldest first, besides those
// an administrator opened as the account.
func OwnSessionStarts(ctx context.Context, q Querier, userID string) ([]SessionStart, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.created, COALESCE(i.app_version,'') FROM sessions s
		LEFT JOIN session_info i ON i.uid=s.uid WHERE s.user_id=? AND COALESCE(i.by_admin,0)=0 ORDER BY s.created`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionStart{}
	for rows.Next() {
		var st SessionStart
		if err := rows.Scan(&st.Created, &st.AppVersion); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// ReplaceKeysForReset makes an account's active user keys inactive, kept
// under the old key salt, and adds primaryKey as its new primary user key.
// Its address keys are marked inactive by the reset and stop being primary.
// Run it in the reset's transaction.
func ReplaceKeysForReset(ctx context.Context, q Querier, userID, newKeyID, primaryKey string, version int) error {
	ctx = ctxWrite(ctx)
	for _, s := range []struct {
		query string
		args  []any
	}{
		{`UPDATE user_keys SET old_key_salt=(SELECT key_salt FROM users WHERE id=?), active=0, is_primary=0
			WHERE user_id=? AND active=1`, []any{userID, userID}},
		{`INSERT INTO user_keys(id,user_id,private_key,is_primary,key_version,active) VALUES(?,?,?,1,?,1)`,
			[]any{newKeyID, userID, primaryKey, version}},
		{`INSERT INTO inactive_address_keys(key_id, by_reset) SELECT k.id, 1 FROM address_keys k JOIN addresses a ON a.id=k.address_id
			WHERE a.user_id=? AND k.id NOT IN (SELECT key_id FROM inactive_address_keys)`, []any{userID}},
		{`UPDATE address_keys SET is_primary=0 WHERE address_id IN (SELECT id FROM addresses WHERE user_id=?)`, []any{userID}},
	} {
		if _, err := q.ExecContext(ctx, s.query, s.args...); err != nil {
			return err
		}
	}
	return nil
}

// ResetUnprivatizations sends an account's ready requests to let its
// organization manage it (state ready) back to waiting for the member
// (state pending), without the keys they held.
func ResetUnprivatizations(ctx context.Context, q Querier, userID string, ready, pending int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_unprivatizations SET state=?, private_keys=NULL, activation_token=NULL
		WHERE state=? AND member_id IN (SELECT id FROM org_members WHERE user_id=?)`, pending, ready, userID)
	return err
}

// LockPersonalVolumes locks an account's active personal volumes.
func LockPersonalVolumes(ctx context.Context, q Querier, userID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE volumes SET locked=1 WHERE user_id=? AND org_id='' AND state=1`, userID)
	return err
}
