package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Rate limits shared by every server, for the few limits whose point is a
// total (email sent on a user's behalf): the generic cell rate algorithm
// (GCRA, as in Redis' redis-cell and Stripe's limiters), one row and one
// statement per request. perMinute requests a minute on average, burst at
// once from a full bucket.

// TakeToken takes one request from bucket at now. When none is left it
// reports how long until one is.
func TakeToken(ctx context.Context, q Querier, bucket string, perMinute, burst int, now time.Time) (bool, time.Duration, error) {
	if perMinute <= 0 || burst <= 0 {
		return false, time.Minute, nil
	}
	ms := now.UnixMilli()
	step := int64(60000 / perMinute)   // the time one request uses up
	tolerance := step * int64(burst-1) // how far ahead of now tat may run
	var tat int64
	err := q.QueryRowContext(ctxWrite(ctx), `INSERT INTO rate_limits(bucket, tat) VALUES(?1, ?2::bigint + ?3::bigint)
		ON CONFLICT(bucket) DO UPDATE SET tat = GREATEST(rate_limits.tat, ?2::bigint) + ?3::bigint
		WHERE GREATEST(rate_limits.tat, ?2::bigint) - ?2::bigint <= ?4::bigint
		RETURNING tat`, bucket, ms, step, tolerance).Scan(&tat)
	if err == nil {
		return true, 0, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, 0, err
	}
	// Refused: wait until tat is within tolerance again.
	if err := q.QueryRowContext(ctx, `SELECT tat FROM rate_limits WHERE bucket=?`, bucket).Scan(&tat); err != nil {
		return false, 0, err
	}
	return false, time.Duration(max(tat-ms-tolerance, 1)) * time.Millisecond, nil
}

// PruneRateLimits deletes full buckets: a row whose tat has passed.
func PruneRateLimits(ctx context.Context, q Querier, now time.Time) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM rate_limits WHERE tat < ?`, now.UnixMilli())
	return err
}
