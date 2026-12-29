package store

import (
	"context"
	"database/sql"
	"errors"
)

// Operator accounts (operators), their browser sessions (operator_sessions)
// and API tokens (operator_tokens). Sessions and tokens are stored by the
// SHA-256 of their secret.

// SignedInOperator is the operator a session or token stands for.
type SignedInOperator struct {
	ID, Name string
	// TokenID is the token's id, "" for a session.
	TokenID string
	// SecondFactor: signed in, or the token made, with an authenticator
	// code.
	SecondFactor bool
}

// OperatorByToken finds the active operator of an unexpired API token
// with hash hash. Unless passwordOnly, the token counts only if it was
// made with a code by an operator who has an authenticator. None is
// ErrNotFound.
func OperatorByToken(ctx context.Context, q Querier, hash string, now int64, active int, passwordOnly bool) (SignedInOperator, error) {
	var o SignedInOperator
	var sf int
	err := q.QueryRowContext(ctx, `SELECT t.id, o.id, o.name, t.second_factor FROM operator_tokens t JOIN operators o ON o.id=t.operator_id
		WHERE t.hash=? AND t.expires>? AND o.status=? AND (?=1 OR (t.second_factor=1 AND o.totp_secret<>''))`,
		hash, now, active, boolInt(passwordOnly)).Scan(&o.TokenID, &o.ID, &o.Name, &sf)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	o.SecondFactor = sf == 1
	return o, err
}

// NoteOperatorTokenUse records that token id was used at now, at most
// once a minute.
func NoteOperatorTokenUse(ctx context.Context, q Querier, id string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE operator_tokens SET last_used=? WHERE id=? AND last_used<?`, now, id, now-60)
	return err
}

// OperatorBySession finds the active operator of an unexpired session
// with id hash, on the same terms as OperatorByToken. None is ErrNotFound.
func OperatorBySession(ctx context.Context, q Querier, hash string, now int64, active int, passwordOnly bool) (SignedInOperator, error) {
	var o SignedInOperator
	var sf int
	err := q.QueryRowContext(ctx, `SELECT o.id, o.name, s.second_factor FROM operator_sessions s JOIN operators o ON o.id=s.operator_id
		WHERE s.id=? AND s.expires>? AND o.status=? AND (?=1 OR (s.second_factor=1 AND o.totp_secret<>''))`,
		hash, now, active, boolInt(passwordOnly)).Scan(&o.ID, &o.Name, &sf)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	o.SecondFactor = sf == 1
	return o, err
}

// OperatorLogin is what signing in checks of an operator.
type OperatorLogin struct {
	ID           string
	Status       int
	PasswordHash string
	TOTPSecret   string // sealed
	TOTPLastStep int64
}

// OperatorLoginByName reads the operator named name. None is ErrNotFound.
func OperatorLoginByName(ctx context.Context, q Querier, name string) (OperatorLogin, error) {
	var o OperatorLogin
	err := q.QueryRowContext(ctx, `SELECT id, status, password_hash, totp_secret, totp_last_step FROM operators WHERE name=?`, name).
		Scan(&o.ID, &o.Status, &o.PasswordHash, &o.TOTPSecret, &o.TOTPLastStep)
	if errors.Is(err, sql.ErrNoRows) {
		return OperatorLogin{}, ErrNotFound
	}
	return o, err
}

// NoteOperatorSignIn records that operator id signed in at now.
func NoteOperatorSignIn(ctx context.Context, q Querier, id string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE operators SET last_sign_in=? WHERE id=?`, now, id)
	return err
}

// UseOperatorCode records that operator id signed in at now with the code
// of time step step. It reports false when that step, or a later one, was
// used already: each code works once.
func UseOperatorCode(ctx context.Context, q Querier, id string, step, now int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE operators SET totp_last_step=?, last_sign_in=? WHERE id=? AND totp_last_step<?`,
		step, now, id, step)
	return oneRow(res, err)
}

// AddOperatorSession records a new session, with id hash, and deletes the
// sessions that expired by now.
func AddOperatorSession(ctx context.Context, tx *sql.Tx, hash, operatorID string, now, expires int64, clientIP string, secondFactor bool) error {
	ctx = ctxWrite(ctx)
	if _, err := tx.ExecContext(ctx, `DELETE FROM operator_sessions WHERE expires<?`, now); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO operator_sessions(id,operator_id,created,expires,client_ip,second_factor) VALUES(?,?,?,?,?,?)`,
		hash, operatorID, now, expires, clientIP, boolInt(secondFactor))
	return err
}

// DeleteOperatorSession ends the session with id hash.
func DeleteOperatorSession(ctx context.Context, q Querier, hash string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM operator_sessions WHERE id=?`, hash)
	return err
}

// PendingOperatorByCode finds the pending operator whose unexpired setup
// code has hash hash. None is ErrNotFound.
func PendingOperatorByCode(ctx context.Context, q Querier, hash string, pending int, now int64) (id, name string, err error) {
	err = q.QueryRowContext(ctx, `SELECT id, name FROM operators WHERE enroll_hash=? AND status=? AND enroll_expires>?`,
		hash, pending, now).Scan(&id, &name)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, name, err
}

// SetOperatorEnrollment gives pending operator id its password hash and
// sealed authenticator key, still to be confirmed. It reports false when
// the operator is no longer pending with the unexpired setup code whose
// hash is codeHash (reset meanwhile, with a new code).
func SetOperatorEnrollment(ctx context.Context, q Querier, id, codeHash, passwordHash, sealedPending string, pending int, now int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE operators SET password_hash=?, totp_pending=?
		WHERE id=? AND status=? AND enroll_hash=? AND enroll_expires>?`, passwordHash, sealedPending, id, pending, codeHash, now)
	return oneRow(res, err)
}

// OperatorEnrollment reads operator id's pending authenticator key and
// password hash. None is ErrNotFound.
func OperatorEnrollment(ctx context.Context, q Querier, id string) (pendingTOTP, passwordHash string, err error) {
	err = q.QueryRowContext(ctx, `SELECT totp_pending, password_hash FROM operators WHERE id=?`, id).Scan(&pendingTOTP, &passwordHash)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return pendingTOTP, passwordHash, err
}

// ActivateOperator makes pending operator id active, with the pending
// authenticator key it was read with (or none, withoutCode), the code
// step it confirmed with, and its setup code gone. It reports false when
// the operator changed meanwhile: another key, or no longer the
// unexpired setup code whose hash is codeHash.
func ActivateOperator(ctx context.Context, q Querier, id, codeHash, pendingTOTP string, step int64, withoutCode bool, pending, active int, now int64) (bool, error) {
	set := `totp_secret=totp_pending`
	if withoutCode {
		set = `totp_secret=''`
	}
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE operators SET status=?, `+set+`, totp_pending='', totp_last_step=?, enroll_hash='', enroll_expires=0
		WHERE id=? AND status=? AND totp_pending=? AND enroll_hash=? AND enroll_expires>?`, active, step, id, pending, pendingTOTP, codeHash, now)
	return oneRow(res, err)
}

// OperatorName is operator id's name. None is ErrNotFound.
func OperatorName(ctx context.Context, q Querier, id string) (string, error) {
	var name string
	err := q.QueryRowContext(ctx, `SELECT name FROM operators WHERE id=?`, id).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return name, err
}

// OperatorToken is an API token as its operator sees it.
type OperatorToken struct {
	ID, Label                  string
	Created, Expires, LastUsed int64
}

// OperatorTokens lists operator id's tokens, newest first.
func OperatorTokens(ctx context.Context, q Querier, operatorID string) ([]OperatorToken, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, label, created, expires, last_used FROM operator_tokens
		WHERE operator_id=? ORDER BY created DESC`, operatorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OperatorToken{}
	for rows.Next() {
		var t OperatorToken
		if err := rows.Scan(&t.ID, &t.Label, &t.Created, &t.Expires, &t.LastUsed); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// AddOperatorToken records a token, by the hash of its secret.
func AddOperatorToken(ctx context.Context, q Querier, id, hash, operatorID, label string, created, expires int64, secondFactor bool) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO operator_tokens(id,hash,operator_id,label,created,expires,second_factor) VALUES(?,?,?,?,?,?,?)`,
		id, hash, operatorID, label, created, expires, boolInt(secondFactor))
	return err
}

// DeleteOperatorToken revokes one of operator operatorID's tokens. One
// that is not theirs is ErrNotFound.
func DeleteOperatorToken(ctx context.Context, q Querier, id, operatorID string) error {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM operator_tokens WHERE id=? AND operator_id=?`, id, operatorID)
	return affected(res, err)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
