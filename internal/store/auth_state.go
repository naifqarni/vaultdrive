package store

import (
	"context"
	"database/sql"
	"errors"
)

// Sign-in state: failed-attempt counters, SRP challenges, answered WebAuthn
// challenges, one-time codes and the text message budget. They were kept
// in one server's memory; here a restart forgets none of them. Every write
// finishes even if the request that caused it is cancelled, so a counted
// attempt stays counted. Times are Unix seconds.

// FailCount is how many failed attempts key has in the window that is
// still open at now (0 when none).
func FailCount(ctx context.Context, q Querier, key string, now, window int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT n FROM auth_fail_counters WHERE counter=? AND since >= ?`, key, now-window).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return n, err
}

// FailAdd counts one failed attempt against key. A window that has passed
// starts again at now.
func FailAdd(ctx context.Context, q Querier, key string, now, window int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO auth_fail_counters(counter, n, since) VALUES(?1, 1, ?2)
		ON CONFLICT(counter) DO UPDATE SET
			n = CASE WHEN auth_fail_counters.since < ?3 THEN 1 ELSE auth_fail_counters.n + 1 END,
			since = CASE WHEN auth_fail_counters.since < ?3 THEN ?2 ELSE auth_fail_counters.since END`,
		key, now, now-window)
	return err
}

// FailReserve counts an attempt against key before it is checked, unless
// key has limit attempts already in its window. Checking and counting are
// one statement, so parallel attempts, on any server, cannot all pass
// before any is counted. It reports whether the attempt was counted, and
// the count with it.
func FailReserve(ctx context.Context, q Querier, key string, limit int, now, window int64) (int, bool, error) {
	if limit <= 0 {
		return 0, false, nil
	}
	var n int
	err := q.QueryRowContext(ctxWrite(ctx), `INSERT INTO auth_fail_counters(counter, n, since) VALUES(?1, 1, ?2)
		ON CONFLICT(counter) DO UPDATE SET
			n = CASE WHEN auth_fail_counters.since < ?3 THEN 1 ELSE auth_fail_counters.n + 1 END,
			since = CASE WHEN auth_fail_counters.since < ?3 THEN ?2 ELSE auth_fail_counters.since END
		WHERE auth_fail_counters.since < ?3 OR auth_fail_counters.n < ?4
		RETURNING n`, key, now, now-window, limit).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return n, err == nil, err
}

// FailRelease gives back one counted attempt that was not checked.
func FailRelease(ctx context.Context, q Querier, key string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE auth_fail_counters SET n = n - 1 WHERE counter=? AND n > 0`, key)
	return err
}

// FailClear forgets key's failed attempts.
func FailClear(ctx context.Context, q Querier, key string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM auth_fail_counters WHERE counter=?`, key)
	return err
}

// SRPChallenge is an SRP challenge waiting for its proof. State is sealed by
// the caller.
type SRPChallenge struct {
	ID, Subject, Name string
	Mnemonic          bool
	State             string
	Expires           int64
}

// PutSRPChallenge stores a challenge, or returns ErrLimit when limit
// challenges are waiting already.
func PutSRPChallenge(ctx context.Context, q Querier, c SRPChallenge, limit int, now int64) error {
	res, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO srp_challenges(id, subject, name, mnemonic, state, expires)
		SELECT ?, ?, ?, ?, ?, ? WHERE (SELECT COUNT(*) FROM srp_challenges WHERE expires >= ?) < ?`,
		c.ID, c.Subject, c.Name, c.Mnemonic, c.State, c.Expires, now, limit)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrLimit
	}
	return nil
}

// TakeSRPChallenge removes and returns a challenge, so each is answered
// once (ErrNotFound when there is none). The caller checks it has not
// expired.
func TakeSRPChallenge(ctx context.Context, q Querier, id string) (*SRPChallenge, error) {
	c := SRPChallenge{ID: id}
	err := q.QueryRowContext(ctxWrite(ctx), `DELETE FROM srp_challenges WHERE id=? RETURNING subject, name, mnemonic, state, expires`, id).
		Scan(&c.Subject, &c.Name, &c.Mnemonic, &c.State, &c.Expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// UseChallenge marks a WebAuthn challenge answered. It reports false when
// it was answered before.
func UseChallenge(ctx context.Context, q Querier, challenge []byte, expires int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO auth_used_challenges(challenge, expires) VALUES(?, ?)
		ON CONFLICT(challenge) DO NOTHING`, challenge, expires)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// Kinds of one-time code.
const (
	CodeEmail = "email" // sign-up and address verification, by address
	CodePhone = "phone" // recovery phone verification, by account
)

// PutCode keeps the hash of a new code, replacing the one before.
func PutCode(ctx context.Context, q Querier, kind, ident string, hash []byte, expires int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO auth_codes(kind, ident, hash, expires) VALUES(?, ?, ?, ?)
		ON CONFLICT(kind, ident) DO UPDATE SET hash=excluded.hash, expires=excluded.expires`, kind, ident, hash, expires)
	return err
}

// CodeHash is the hash of a code that has not expired at now (ErrNotFound
// when there is none).
func CodeHash(ctx context.Context, q Querier, kind, ident string, now int64) ([]byte, error) {
	var h []byte
	err := q.QueryRowContext(ctx, `SELECT hash FROM auth_codes WHERE kind=? AND ident=? AND expires >= ?`, kind, ident, now).Scan(&h)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return h, err
}

// SpendCode deletes a code if it is still the one with this hash. It
// reports false when another request spent or replaced it first.
func SpendCode(ctx context.Context, q Querier, kind, ident string, hash []byte) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM auth_codes WHERE kind=? AND ident=? AND hash=?`, kind, ident, hash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// DeleteCode forgets a code.
func DeleteCode(ctx context.Context, q Querier, kind, ident string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM auth_codes WHERE kind=? AND ident=?`, kind, ident)
	return err
}

// TakeSMS takes one message from the budget's current hour, which starts
// again an hour after it began. It reports false when limit were sent.
func TakeSMS(ctx context.Context, q Querier, name string, limit int, now int64) (bool, error) {
	if limit <= 0 {
		return false, nil
	}
	var n int
	err := q.QueryRowContext(ctxWrite(ctx), `INSERT INTO sms_budget(name, start, n) VALUES(?1, ?2, 1)
		ON CONFLICT(name) DO UPDATE SET
			n = CASE WHEN sms_budget.start <= ?3 THEN 1 ELSE sms_budget.n + 1 END,
			start = CASE WHEN sms_budget.start <= ?3 THEN ?2 ELSE sms_budget.start END
		WHERE sms_budget.start <= ?3 OR sms_budget.n < ?4
		RETURNING n`, name, now, now-3600, limit).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// PruneAuthState deletes what expired before now: counters whose window
// started before failSince, challenges and codes.
func PruneAuthState(ctx context.Context, q Querier, now, failSince int64) error {
	ctx = ctxWrite(ctx)
	for _, s := range []struct {
		sql string
		arg int64
	}{
		{`DELETE FROM auth_fail_counters WHERE since < ?`, failSince},
		{`DELETE FROM srp_challenges WHERE expires < ?`, now},
		{`DELETE FROM auth_used_challenges WHERE expires < ?`, now},
		{`DELETE FROM auth_codes WHERE expires < ?`, now},
	} {
		if _, err := q.ExecContext(ctx, s.sql, s.arg); err != nil {
			return err
		}
	}
	return nil
}
