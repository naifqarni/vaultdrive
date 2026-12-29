package store

import (
	"context"
	"database/sql"
	"errors"
)

// Key transparency epoch certificates over ACME (internal/server/kt_certs.go):
// the certificates got, the HTTP-01 challenge answers, and the lease that
// lets one server at a time get a certificate.

// KTIssued is a certificate got for an epoch.
type KTIssued struct {
	PEM                 string
	Issuer              int
	CertTime            int64
	NotBefore, NotAfter int64
	Domain              string
}

// KTReusableCert returns the newest certificate got for this epoch, tree
// and domain after since, or ErrNotFound.
func KTReusableCert(ctx context.Context, q Querier, epoch int64, chainHash, domain string, since int64) (KTIssued, error) {
	var c KTIssued
	err := q.QueryRowContext(ctx, `SELECT certificate, certificate_issuer, certificate_time, not_before, not_after, domain FROM kt_issued
		WHERE epoch_id=? AND chain_hash=? AND domain=? AND certificate<>'' AND issued_at>? ORDER BY issued_at DESC LIMIT 1`,
		epoch, chainHash, domain, since).Scan(&c.PEM, &c.Issuer, &c.CertTime, &c.NotBefore, &c.NotAfter, &c.Domain)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return c, err
}

// PruneKTIssued forgets the certificates got before cutoff.
func PruneKTIssued(ctx context.Context, q Querier, cutoff int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM kt_issued WHERE issued_at<?`, cutoff)
	return err
}

// KTIssuedSince counts the certificates asked for after since, got or not.
func KTIssuedSince(ctx context.Context, q Querier, since int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM kt_issued WHERE issued_at>?`, since).Scan(&n)
	return n, err
}

// AddKTIssued counts a certificate before it is asked for, so that one got
// but not recorded still counts. The certificate itself follows with
// SetKTIssuedCert.
func AddKTIssued(ctx context.Context, q Querier, id string, epoch int64, chainHash string, issuer int, certTime int64, domain string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO kt_issued(id, epoch_id, chain_hash, certificate, certificate_issuer, certificate_time,
		not_before, not_after, domain, issued_at) VALUES(?,?,?,'',?,?,0,0,?,?)`,
		id, epoch, chainHash, issuer, certTime, domain, certTime)
	return err
}

// SetKTIssuedCert records the certificate got for a counted request.
func SetKTIssuedCert(ctx context.Context, q Querier, id, pem string, notBefore, notAfter int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE kt_issued SET certificate=?, not_before=?, not_after=? WHERE id=?`, pem, notBefore, notAfter, id)
	return err
}

// KTLeaseHolderForUpdate returns the lease's holder ("" for none) and locks
// its row until the transaction q ends.
func KTLeaseHolderForUpdate(ctx context.Context, q Querier) (string, error) {
	var holder string
	err := q.QueryRowContext(ctx, `SELECT holder FROM kt_lease WHERE id=1 FOR UPDATE`).Scan(&holder)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return holder, err
}

// TakeKTLease takes the lease for holder until expires, when it is free,
// ran out before now, or is already holder's. It reports whether holder
// has it.
func TakeKTLease(ctx context.Context, q Querier, holder string, now, expires int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO kt_lease(id, holder, expires) VALUES(1,?,?)
		ON CONFLICT(id) DO UPDATE SET holder=excluded.holder, expires=excluded.expires
		WHERE kt_lease.expires<? OR kt_lease.holder=excluded.holder`,
		holder, expires, now)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ReleaseKTLease gives up holder's lease.
func ReleaseKTLease(ctx context.Context, q Querier, holder string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM kt_lease WHERE holder=?`, holder)
	return err
}

// PruneACMEChallenges forgets the challenge answers that ran out before now.
func PruneACMEChallenges(ctx context.Context, q Querier, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM kt_acme_challenges WHERE expires<?`, now)
	return err
}

// SetACMEChallenge stores the answer to a challenge until expires.
func SetACMEChallenge(ctx context.Context, q Querier, token, answer string, expires int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO kt_acme_challenges(token, key_authorization, expires) VALUES(?,?,?)
		ON CONFLICT(token) DO UPDATE SET key_authorization=excluded.key_authorization, expires=excluded.expires`,
		token, answer, expires)
	return err
}

// DeleteACMEChallenge forgets a challenge's answer.
func DeleteACMEChallenge(ctx context.Context, q Querier, token string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM kt_acme_challenges WHERE token=?`, token)
	return err
}

// ACMEChallenge returns a challenge's answer and when it runs out, or
// ErrNotFound.
func ACMEChallenge(ctx context.Context, q Querier, token string) (answer string, expires int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT key_authorization, expires FROM kt_acme_challenges WHERE token=?`, token).Scan(&answer, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return answer, expires, err
}
