package store

import (
	"context"
	"database/sql"
	"errors"
)

// Resetting a lost second factor, and the operator's confirmation before an
// action such as that one (internal/server/twofactor_reset.go).

// DeleteSecondFactors removes an account's authenticator app, its recovery
// codes and its security keys.
func DeleteSecondFactors(ctx context.Context, q Querier, userID string) error {
	ctx = ctxWrite(ctx)
	for _, s := range []string{
		`DELETE FROM totp WHERE user_id=?`,
		`DELETE FROM totp_recovery_codes WHERE user_id=?`,
		`DELETE FROM fido2_keys WHERE user_id=?`,
	} {
		if _, err := q.ExecContext(ctx, s, userID); err != nil {
			return err
		}
	}
	return nil
}

// MarkTwoFactorReset records on the account's membership when its second
// factors were reset.
func MarkTwoFactorReset(ctx context.Context, q Querier, userID string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET two_factor_reset=? WHERE user_id=?`, now, userID)
	return err
}

// ClearTwoFactorReset forgets a reset once the account has a new factor.
func ClearTwoFactorReset(ctx context.Context, q Querier, userID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET two_factor_reset=0 WHERE user_id=? AND two_factor_reset<>0`, userID)
	return err
}

// OperatorCredentials are an operator's password hash, sealed authenticator
// secret and the time step of the last code used, if the operator has the
// given status (ErrNotFound otherwise).
func OperatorCredentials(ctx context.Context, q Querier, id string, status int) (passwordHash, sealedTOTP string, lastStep int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT password_hash, totp_secret, totp_last_step FROM operators WHERE id=? AND status=?`, id, status).
		Scan(&passwordHash, &sealedTOTP, &lastStep)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return passwordHash, sealedTOTP, lastStep, err
}

// UseOperatorConfirmCode records that an operator confirmed an action with
// the code of time step step. It reports false when that step, or a later
// one, was used already: each code works once.
func UseOperatorConfirmCode(ctx context.Context, q Querier, id string, step int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE operators SET totp_last_step=? WHERE id=? AND totp_last_step<?`, step, id, step)
	return oneRow(res, err)
}
