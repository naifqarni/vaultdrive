package store

import (
	"context"
	"database/sql"
	"errors"
)

// UserName is an account's login name. ErrNotFound when there is no such
// account.
func UserName(ctx context.Context, q Querier, userID string) (string, error) {
	var name string
	err := q.QueryRowContext(ctx, `SELECT name FROM users WHERE id=?`, userID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return name, err
}

// MnemonicStatus is the state of an account's recovery phrase. ErrNotFound
// when the account never had one.
func MnemonicStatus(ctx context.Context, q Querier, userID string) (int, error) {
	var status int
	err := q.QueryRowContext(ctx, `SELECT status FROM mnemonics WHERE user_id=?`, userID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return status, err
}

// MnemonicVerifier is the SRP salt and verifier of an account's recovery
// phrase in the given state. ErrNotFound when it has none.
func MnemonicVerifier(ctx context.Context, q Querier, userID string, status int) (salt, verifier []byte, err error) {
	err = q.QueryRowContext(ctx, `SELECT srp_salt, srp_verifier FROM mnemonics WHERE user_id=? AND status=? AND srp_verifier IS NOT NULL`,
		userID, status).Scan(&salt, &verifier)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return salt, verifier, err
}

// MnemonicKey is a user key locked with the recovery phrase.
type MnemonicKey struct {
	ID, PrivateKey, Salt string
}

// MnemonicKeys are an account's user keys locked with its recovery phrase,
// with the phrase's key salt.
func MnemonicKeys(ctx context.Context, q Querier, userID string) ([]MnemonicKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT k.key_id, k.private_key, m.key_salt FROM mnemonic_keys k
		JOIN mnemonics m ON m.user_id=k.user_id WHERE k.user_id=? ORDER BY k.key_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MnemonicKey{}
	for rows.Next() {
		var k MnemonicKey
		if err := rows.Scan(&k.ID, &k.PrivateKey, &k.Salt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// SetMnemonicStatusIf moves an account's recovery phrase from one state to
// another, if it is in the first.
func SetMnemonicStatusIf(ctx context.Context, q Querier, userID string, from, to int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE mnemonics SET status=? WHERE user_id=? AND status=?`, to, userID, from)
	return err
}

// ActiveUserKeyOwner is the account of an active user key. ErrNotFound when
// there is no such key.
func ActiveUserKeyOwner(ctx context.Context, q Querier, keyID string) (string, error) {
	var owner string
	err := q.QueryRowContext(ctx, `SELECT user_id FROM user_keys WHERE id=? AND active=1`, keyID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return owner, err
}

// ReplaceMnemonicKeys replaces an account's user keys locked with the
// recovery phrase. Run it in a transaction.
func ReplaceMnemonicKeys(ctx context.Context, q Querier, userID string, keys []MnemonicKey) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `DELETE FROM mnemonic_keys WHERE user_id=?`, userID); err != nil {
		return err
	}
	for _, k := range keys {
		if _, err := q.ExecContext(ctx, `INSERT INTO mnemonic_keys(key_id,user_id,private_key) VALUES(?,?,?)`, k.ID, userID, k.PrivateKey); err != nil {
			return err
		}
	}
	return nil
}

// SaveMnemonic stores an account's recovery phrase: its state, key salt and
// SRP salt and verifier.
func SaveMnemonic(ctx context.Context, q Querier, userID string, status int, keySalt string, salt, verifier []byte) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO mnemonics(user_id,status,key_salt,srp_salt,srp_verifier) VALUES(?,?,?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET status=excluded.status, key_salt=excluded.key_salt,
		srp_salt=excluded.srp_salt, srp_verifier=excluded.srp_verifier`,
		userID, status, keySalt, salt, verifier)
	return err
}

// ClearMnemonic removes an account's recovery phrase and its keys, leaving
// it in the given state. Run it in a transaction.
func ClearMnemonic(ctx context.Context, q Querier, userID string, status int) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `DELETE FROM mnemonic_keys WHERE user_id=?`, userID); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `INSERT INTO mnemonics(user_id,status) VALUES(?,?)
		ON CONFLICT(user_id) DO UPDATE SET status=excluded.status, key_salt=NULL, srp_salt=NULL, srp_verifier=NULL`,
		userID, status)
	return err
}

// SecondFactorRows counts an account's authenticator rows (set up or
// pending) and security keys.
func SecondFactorRows(ctx context.Context, q Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM totp WHERE user_id=?1) + (SELECT COUNT(*) FROM fido2_keys WHERE user_id=?1)`,
		userID).Scan(&n)
	return n, err
}

// SetUserPassword stores an account's new key salt and SRP salt and
// verifier.
func SetUserPassword(ctx context.Context, q Querier, userID, keySalt string, salt, verifier []byte) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET key_salt=?, srp_salt=?, srp_verifier=? WHERE id=?`, keySalt, salt, verifier, userID)
	return err
}

// PrimaryActiveUserKey is an account's primary active user key: its ID and
// armored private key. ErrNotFound when it has none.
func PrimaryActiveUserKey(ctx context.Context, q Querier, userID string) (id, armored string, err error) {
	err = q.QueryRowContext(ctx, `SELECT id, private_key FROM user_keys WHERE user_id=? AND is_primary=1 AND active=1`, userID).Scan(&id, &armored)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, armored, err
}

// RecoverySecret is a user key's recovery secret and its signature.
type RecoverySecret struct {
	KeyID, Secret, Signature string
}

// SetRecoverySecret stores a user key's recovery secret.
func SetRecoverySecret(ctx context.Context, q Querier, userID string, r RecoverySecret) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO recovery_secrets(key_id,user_id,secret,signature) VALUES(?,?,?,?)
		ON CONFLICT(key_id) DO UPDATE SET secret=excluded.secret, signature=excluded.signature`,
		r.KeyID, userID, r.Secret, r.Signature)
	return err
}

// DeleteRecoverySecrets removes an account's recovery secrets.
func DeleteRecoverySecrets(ctx context.Context, q Querier, userID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM recovery_secrets WHERE user_id=?`, userID)
	return err
}

// RecoverySecrets are an account's recovery secrets.
func RecoverySecrets(ctx context.Context, q Querier, userID string) ([]RecoverySecret, error) {
	rows, err := q.QueryContext(ctx, `SELECT key_id, secret, signature FROM recovery_secrets WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RecoverySecret{}
	for rows.Next() {
		var r RecoverySecret
		if err := rows.Scan(&r.KeyID, &r.Secret, &r.Signature); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SessionRecovery is an account's recovery from a signed-in session.
type SessionRecovery struct {
	State      int
	Reason     sql.NullInt64
	Start, End int64
	UID        string
}

// GetSessionRecovery is an account's session recovery. ErrNotFound when
// there is none.
func GetSessionRecovery(ctx context.Context, q Querier, userID string) (SessionRecovery, error) {
	var r SessionRecovery
	err := q.QueryRowContext(ctx, `SELECT state, reason, start_time, end_time, uid FROM session_recovery WHERE user_id=?`, userID).
		Scan(&r.State, &r.Reason, &r.Start, &r.End, &r.UID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return r, err
}

// StartSessionRecovery starts (or starts again) an account's session
// recovery, from session uid.
func StartSessionRecovery(ctx context.Context, q Querier, userID string, state int, start, end int64, uid string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO session_recovery(user_id,state,reason,start_time,end_time,uid) VALUES(?,?,NULL,?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET state=excluded.state, reason=NULL, start_time=excluded.start_time,
		end_time=excluded.end_time, uid=excluded.uid`,
		userID, state, start, end, uid)
	return err
}

// EndSessionRecoveryIf moves an account's session recovery from state from
// to state to with a reason, if it is in state from.
func EndSessionRecoveryIf(ctx context.Context, q Querier, userID string, from, to, reason int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_recovery SET state=?, reason=? WHERE user_id=? AND state=?`,
		to, reason, userID, from)
	return err
}

// DeleteSessionRecovery removes an account's session recovery.
func DeleteSessionRecovery(ctx context.Context, q Querier, userID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM session_recovery WHERE user_id=?`, userID)
	return err
}

// ActiveOrgOf is the organization an account is an active member of: its
// ID and name. ErrNotFound when there is none.
func ActiveOrgOf(ctx context.Context, q Querier, userID string) (id, name string, err error) {
	err = q.QueryRowContext(ctx, `SELECT o.id, o.name FROM org_members m JOIN organizations o ON o.id=m.org_id
		WHERE m.user_id=? AND m.state=1`, userID).Scan(&id, &name)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, name, err
}

// OtherOrgAdmins are up to limit active administrators of an organization
// besides except.
func OtherOrgAdmins(ctx context.Context, q Querier, orgID, except string, limit int) ([]string, error) {
	return strings1(ctx, q, `SELECT user_id FROM org_members WHERE org_id=? AND role=2 AND state=1 AND user_id<>? LIMIT ?`,
		orgID, except, limit)
}
