package store

import (
	"context"
	"database/sql"
	"errors"
)

// SKLKey is one of an address's keys as its signed key list names it.
type SKLKey struct {
	ID, PublicKey   string
	Primary, Active bool
	Version, Flags  int
}

// SKLKeys are an address's keys, active or not.
func SKLKeys(ctx context.Context, q Querier, addressID string) ([]SKLKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT k.id, k.public_key, k.is_primary, ik.key_id IS NULL, k.key_version, k.flags FROM address_keys k
		LEFT JOIN inactive_address_keys ik ON ik.key_id=k.id WHERE k.address_id=?`, addressID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []SKLKey{}
	for rows.Next() {
		var k SKLKey
		if err := rows.Scan(&k.ID, &k.PublicKey, &k.Primary, &k.Active, &k.Version, &k.Flags); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// AddressKeysOn counts an address's keys.
func AddressKeysOn(ctx context.Context, q Querier, addressID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM address_keys WHERE address_id=?`, addressID).Scan(&n)
	return n, err
}

// SKL is one revision of an address's signed key list.
type SKL struct {
	Revision                             int64
	Data, Signature                      string
	MinEpoch, MaxEpoch, ExpectedMinEpoch sql.NullInt64
}

const sklColumns = `revision, data, signature, min_epoch_id, max_epoch_id, expected_min_epoch_id`

func scanSKL(row interface{ Scan(...any) error }) (SKL, error) {
	var l SKL
	err := row.Scan(&l.Revision, &l.Data, &l.Signature, &l.MinEpoch, &l.MaxEpoch, &l.ExpectedMinEpoch)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return l, err
}

// LatestSKL is an address's latest list (ErrNotFound for none).
func LatestSKL(ctx context.Context, q Querier, addressID string) (SKL, error) {
	return scanSKL(q.QueryRowContext(ctx, `SELECT `+sklColumns+` FROM signed_key_lists WHERE address_id=?
		ORDER BY revision DESC LIMIT 1`, addressID))
}

// SKLAt is one revision of an address's list (ErrNotFound for none).
func SKLAt(ctx context.Context, q Querier, addressID string, rev int64) (SKL, error) {
	return scanSKL(q.QueryRowContext(ctx, `SELECT `+sklColumns+` FROM signed_key_lists WHERE address_id=? AND revision=?`, addressID, rev))
}

// SKLsAfter are an address's lists after a revision, oldest first, at most
// limit of them.
func SKLsAfter(ctx context.Context, q Querier, addressID string, after int64, limit int) ([]SKL, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+sklColumns+` FROM signed_key_lists WHERE address_id=? AND revision>?
		ORDER BY revision LIMIT ?`, addressID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SKL{}
	for rows.Next() {
		l, err := scanSKL(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// LatestSKLRevision is an address's latest list revision, 0 for none.
func LatestSKLRevision(ctx context.Context, q Querier, addressID string) (int64, error) {
	var rev sql.NullInt64
	if err := q.QueryRowContext(ctx, `SELECT MAX(revision) FROM signed_key_lists WHERE address_id=?`, addressID).Scan(&rev); err != nil {
		return 0, err
	}
	return rev.Int64, nil
}

// SKLSignatureUsed reports whether an address has ever had a list with
// this signature.
func SKLSignatureUsed(ctx context.Context, q Querier, addressID, signature string) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM signed_key_lists WHERE address_id=? AND signature=?`, addressID, signature).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// NextKTEpoch is the epoch that will include a list kept now.
func NextKTEpoch(ctx context.Context, q Querier) (int64, error) {
	var e int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(epoch_id), 0)+1 FROM kt_epochs`).Scan(&e)
	return e, err
}

// AddSKL keeps a list as an address's revision rev.
func AddSKL(ctx context.Context, q Querier, addressID string, rev int64, data, signature string, expectedMinEpoch, created int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO signed_key_lists(address_id, revision, data, signature, expected_min_epoch_id, created) VALUES(?,?,?,?,?,?)`,
		addressID, rev, data, signature, expectedMinEpoch, created)
	return err
}

// SetSKLSignature replaces the signature of one revision of an address's
// list.
func SetSKLSignature(ctx context.Context, q Querier, addressID string, rev int64, signature string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `UPDATE signed_key_lists SET signature=? WHERE address_id=? AND revision=?`, signature, addressID, rev))
}
