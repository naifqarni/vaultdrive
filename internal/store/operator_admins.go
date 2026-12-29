package store

import (
	"context"
	"database/sql"
	"errors"
)

// Operator accounts: setting them up, resetting, disabling and listing them
// (internal/server/operator_accounts.go). The statuses are the server's.

// ActiveOperatorCount counts the operators with status active.
func ActiveOperatorCount(ctx context.Context, q Querier, active int) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM operators WHERE status=?`, active).Scan(&n)
	return n, err
}

// OperatorStatusByName returns an operator's ID and status, or ErrNotFound.
func OperatorStatusByName(ctx context.Context, q Querier, name string) (id string, status int, err error) {
	err = q.QueryRowContext(ctx, `SELECT id, status FROM operators WHERE name=?`, name).Scan(&id, &status)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, status, err
}

// NewOperator is an operator account waiting to be set up with a code.
type NewOperator struct {
	ID, Name             string
	Status               int
	CodeHash             string
	CodeExpires, Created int64
	CreatedBy            string
}

// AddOperatorAccount stores a new operator account.
func AddOperatorAccount(ctx context.Context, q Querier, o NewOperator) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO operators(id,name,status,enroll_hash,enroll_expires,created,created_by) VALUES(?,?,?,?,?,?,?)`,
		o.ID, o.Name, o.Status, o.CodeHash, o.CodeExpires, o.Created, o.CreatedBy)
	return err
}

// RestartOperatorSetup puts an operator back to status (pending) with a new
// setup code, clearing their password and authenticator.
func RestartOperatorSetup(ctx context.Context, q Querier, id string, status int, codeHash string, expires int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE operators SET status=?, password_hash='', totp_secret='', totp_pending='', totp_last_step=0,
		enroll_hash=?, enroll_expires=? WHERE id=?`, status, codeHash, expires, id)
	return err
}

// EndOperatorAccess deletes an operator's sessions and API tokens.
func EndOperatorAccess(ctx context.Context, q Querier, id string) error {
	if _, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM operator_sessions WHERE operator_id=?`, id); err != nil {
		return err
	}
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM operator_tokens WHERE operator_id=?`, id)
	return err
}

// OperatorPasswordState returns an operator's ID, status and password hash
// ("" when none is set), or ErrNotFound.
func OperatorPasswordState(ctx context.Context, q Querier, name string) (id string, status int, passwordHash string, err error) {
	err = q.QueryRowContext(ctx, `SELECT id, status, password_hash FROM operators WHERE name=?`, name).Scan(&id, &status, &passwordHash)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, status, passwordHash, err
}

// SetOperatorStatus changes an operator's status.
func SetOperatorStatus(ctx context.Context, q Querier, id string, status int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE operators SET status=? WHERE id=?`, status, id)
	return err
}

// DisableOperatorSetup gives an operator who is not set up yet status
// (disabled), voiding their setup code and any password chosen with it.
func DisableOperatorSetup(ctx context.Context, q Querier, id string, status int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE operators SET status=?, enroll_hash='', enroll_expires=0, password_hash='', totp_pending='' WHERE id=?`, status, id)
	return err
}

// OperatorAccount is an operator account as the panel and the command list
// it.
type OperatorAccount struct {
	ID, Name      string
	Status        int
	Created       int64
	CreatedBy     string
	LastSignIn    int64
	SetupExpires  int64
	Authenticator bool
}

// OperatorAccounts lists every operator account by name.
func OperatorAccounts(ctx context.Context, q Querier) ([]OperatorAccount, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name, status, created, created_by, last_sign_in, enroll_expires, totp_secret<>''
		FROM operators ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OperatorAccount{}
	for rows.Next() {
		var o OperatorAccount
		if err := rows.Scan(&o.ID, &o.Name, &o.Status, &o.Created, &o.CreatedBy, &o.LastSignIn, &o.SetupExpires, &o.Authenticator); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
