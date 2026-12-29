package store

import (
	"context"
	"database/sql"
	"errors"
)

// Second factors of an account (account_2fa.go in package server): the
// authenticator app's seed and its last used step, the recovery codes, and
// what a session proved.

// SessionLimitKind is the limit a session is under, "" for none.
func SessionLimitKind(ctx context.Context, q Querier, uid string) (string, error) {
	var kind string
	err := q.QueryRowContext(ctx, `SELECT kind FROM session_limits WHERE uid=?`, uid).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return kind, err
}

// SetSessionLimitKind puts a session under a limit, or lifts it with "".
func SetSessionLimitKind(ctx context.Context, q Querier, uid, kind string) error {
	if kind == "" {
		_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM session_limits WHERE uid=?`, uid)
		return err
	}
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO session_limits(uid,kind) VALUES(?,?)
		ON CONFLICT(uid) DO UPDATE SET kind=excluded.kind`, uid, kind)
	return err
}

// SecondFactorCounts counts a user's set-up authenticator app (0 or 1) and
// security keys.
func SecondFactorCounts(ctx context.Context, q Querier, userID string) (totp, keys int, err error) {
	err = q.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM totp WHERE user_id=?1 AND secret IS NOT NULL),
		(SELECT COUNT(*) FROM fido2_keys WHERE user_id=?1)`, userID).Scan(&totp, &keys)
	return totp, keys, err
}

// SetSecondFactorAt records when a session gave its second factor to sign
// in.
func SetSecondFactorAt(ctx context.Context, q Querier, uid string, at int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO session_info(uid,second_factor_at) VALUES(?,?)
			ON CONFLICT(uid) DO UPDATE SET second_factor_at=excluded.second_factor_at`, uid, at)
	return err
}

// SecondFactorAt is when a session gave its second factor to sign in;
// ErrNotFound if it has no record.
func SecondFactorAt(ctx context.Context, q Querier, uid string) (int64, error) {
	var at int64
	err := q.QueryRowContext(ctx, `SELECT second_factor_at FROM session_info WHERE uid=?`, uid).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return at, err
}

// TwoFactorScopeUntil is when the second factor a session proved with its
// last password proof stops counting; ErrNotFound if it proved none.
func TwoFactorScopeUntil(ctx context.Context, q Querier, uid string) (int64, error) {
	var until int64
	err := q.QueryRowContext(ctx, `SELECT until FROM session_scope_2fa WHERE uid=?`, uid).Scan(&until)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return until, err
}

// GrantTwoFactorScope records that a session proved the second factor,
// until then.
func GrantTwoFactorScope(ctx context.Context, q Querier, uid string, until int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO session_scope_2fa(uid,until) VALUES(?,?)
		ON CONFLICT(uid) DO UPDATE SET until=excluded.until`, uid, until)
	return err
}

// TOTPSeed is a user's sealed authenticator seed and the last step used;
// ErrNotFound if they have none set up.
func TOTPSeed(ctx context.Context, q Querier, userID string) (sealed string, lastStep int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT secret, last_step FROM totp WHERE user_id=? AND secret IS NOT NULL`, userID).Scan(&sealed, &lastStep)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return sealed, lastStep, err
}

// UseTOTPStep records step as used, only if no later or equal step was:
// it reports false when another request used it first.
func UseTOTPStep(ctx context.Context, q Querier, userID string, step int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE totp SET last_step=? WHERE user_id=? AND last_step<?`, step, userID, step)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// SpendRecoveryCode deletes a user's recovery code with that hash, and
// reports whether there was one.
func SpendRecoveryCode(ctx context.Context, q Querier, userID, codeHash string) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM totp_recovery_codes WHERE user_id=? AND code_hash=?`, userID, codeHash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// SetPendingTOTP stores a sealed seed waiting to be confirmed.
func SetPendingTOTP(ctx context.Context, q Querier, userID, sealed string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO totp(user_id,pending) VALUES(?,?)
		ON CONFLICT(user_id) DO UPDATE SET pending=excluded.pending`, userID, sealed)
	return err
}

// TOTPState is a user's pending and set-up seeds (both sealed), each
// invalid when absent; both invalid when the user has no row.
func TOTPState(ctx context.Context, q Querier, userID string) (pending, secret sql.NullString, err error) {
	err = q.QueryRowContext(ctx, `SELECT pending, secret FROM totp WHERE user_id=?`, userID).Scan(&pending, &secret)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return pending, secret, err
}

// ConfirmTOTP makes the pending seed the user's, with step as the last
// used one.
func ConfirmTOTP(ctx context.Context, q Querier, userID string, step int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE totp SET secret=pending, pending=NULL, last_step=? WHERE user_id=?`, step, userID)
	return err
}

// DeleteRecoveryCodes deletes a user's recovery codes.
func DeleteRecoveryCodes(ctx context.Context, q Querier, userID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM totp_recovery_codes WHERE user_id=?`, userID)
	return err
}

// AddRecoveryCode stores the hash of a new recovery code.
func AddRecoveryCode(ctx context.Context, q Querier, userID, codeHash string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO totp_recovery_codes(user_id,code_hash) VALUES(?,?)`, userID, codeHash)
	return err
}

// DeleteTOTP deletes a user's authenticator seeds and recovery codes.
func DeleteTOTP(ctx context.Context, q Querier, userID string) error {
	if _, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM totp WHERE user_id=?`, userID); err != nil {
		return err
	}
	return DeleteRecoveryCodes(ctx, q, userID)
}

// DeleteSecurityKeys deletes a user's security keys.
func DeleteSecurityKeys(ctx context.Context, q Querier, userID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM fido2_keys WHERE user_id=?`, userID)
	return err
}

// UserIDAndTenant is the account named name and its tenant; ErrNotFound
// if there is none.
func UserIDAndTenant(ctx context.Context, q Querier, name string) (id, tenant string, err error) {
	err = q.QueryRowContext(ctx, `SELECT id, tenant_id FROM users WHERE name=?`, name).Scan(&id, &tenant)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, tenant, err
}
