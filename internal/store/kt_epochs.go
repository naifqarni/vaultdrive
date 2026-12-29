package store

import (
	"context"
	"database/sql"
	"errors"
)

// KTEpoch is one key transparency epoch as it is stored.
type KTEpoch struct {
	ID                                 int64
	TreeHash, ChainHash, PrevChainHash string
	ClaimedTime                        int64
	Certificate                        string
	CertificateIssuer, CertificateTime int64
	Domain                             string
}

const ktEpochColumns = `epoch_id, tree_hash, chain_hash, prev_chain_hash, claimed_time, certificate, certificate_issuer, certificate_time, domain`

func scanKTEpoch(row interface{ Scan(...any) error }) (KTEpoch, error) {
	var e KTEpoch
	err := row.Scan(&e.ID, &e.TreeHash, &e.ChainHash, &e.PrevChainHash, &e.ClaimedTime, &e.Certificate, &e.CertificateIssuer, &e.CertificateTime, &e.Domain)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return e, err
}

// KTLastClaimed is the newest epoch's claimed time, not valid for none.
func KTLastClaimed(ctx context.Context, q Querier) (sql.NullInt64, error) {
	var last sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT MAX(claimed_time) FROM kt_epochs`).Scan(&last)
	return last, err
}

// KTLatestEpoch is the newest epoch's ID and chain hash (ErrNotFound for
// none).
func KTLatestEpoch(ctx context.Context, q Querier) (int64, string, error) {
	var id int64
	var chain string
	err := q.QueryRowContext(ctx, `SELECT epoch_id, chain_hash FROM kt_epochs ORDER BY epoch_id DESC LIMIT 1`).Scan(&id, &chain)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, chain, err
}

// KTMaxEpoch is the newest epoch's ID, 0 for none.
func KTMaxEpoch(ctx context.Context, q Querier) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(epoch_id), 0) FROM kt_epochs`).Scan(&id)
	return id, err
}

// KTHolder is the address that holds a canonical address's VRF prefix
// (ErrNotFound when none does).
func KTHolder(ctx context.Context, q Querier, prefix string) (string, error) {
	var holder string
	err := q.QueryRowContext(ctx, `SELECT holder FROM kt_identities WHERE vrf_prefix=?`, prefix).Scan(&holder)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return holder, err
}

// ClaimKTIdentity makes an address the holder of a VRF prefix, unless one
// holds it already.
func ClaimKTIdentity(ctx context.Context, q Querier, prefix, addressID string, epoch int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO kt_identities(vrf_prefix, holder, epoch_id) VALUES(?,?,?)
		ON CONFLICT(vrf_prefix) DO NOTHING`, prefix, addressID, epoch)
	return err
}

// AddressExists reports whether there is an address with this ID.
func AddressExists(ctx context.Context, q Querier, addressID string) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM addresses WHERE id=?`, addressID).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// KTPending is a signed key list waiting for an epoch.
type KTPending struct {
	AddressID, Email, Data string
	Revision               int64
}

// KTPendingLists are the lists not in an epoch yet, of vouched addresses
// whose email doesn't match the LIKE pattern notLike, the oldest
// account's first.
func KTPendingLists(ctx context.Context, q Querier, notLike string) ([]KTPending, error) {
	rows, err := q.QueryContext(ctx, `SELECT l.address_id, a.email, l.revision, l.data FROM signed_key_lists l
		JOIN addresses a ON a.id=l.address_id JOIN users u ON u.id=a.user_id
		WHERE l.min_epoch_id IS NULL AND a.unvouched=0 AND a.email COLLATE "C" NOT ILIKE ?
		ORDER BY u.created, l.address_id, l.revision`, notLike)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KTPending{}
	for rows.Next() {
		var p KTPending
		if err := rows.Scan(&p.AddressID, &p.Email, &p.Revision, &p.Data); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// KTLeaf is a leaf of the tree, hex-encoded.
type KTLeaf struct{ Key, Value string }

// KTLeaves are the leaves added up to an epoch.
func KTLeaves(ctx context.Context, q Querier, epoch int64) ([]KTLeaf, error) {
	rows, err := q.QueryContext(ctx, `SELECT leaf_key, leaf_value FROM kt_leaves WHERE epoch_id<=?`, epoch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KTLeaf{}
	for rows.Next() {
		var l KTLeaf
		if err := rows.Scan(&l.Key, &l.Value); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// KTLeafKind is a leaf's kind (ErrNotFound when there is no such leaf).
func KTLeafKind(ctx context.Context, q Querier, key string) (int, error) {
	var kind int
	err := q.QueryRowContext(ctx, `SELECT kind FROM kt_leaves WHERE leaf_key=?`, key).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return kind, err
}

// AddKTEpochLists writes an epoch's leaves (key lists, kind 1) and marks
// their lists as in it. A list gone with its address keeps its leaf. Then
// each address's latest list in the tree is marked as in the epoch too.
// Run it in a transaction, with AddKTEpoch.
func AddKTEpochLists(ctx context.Context, q Querier, epoch int64, adds []KTEpochList) error {
	ctx = ctxWrite(ctx)
	for _, a := range adds {
		if _, err := q.ExecContext(ctx, `INSERT INTO kt_leaves(leaf_key, leaf_value, epoch_id, kind) VALUES(?,?,?,1)`,
			a.Leaf.Key, a.Leaf.Value, epoch); err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx, `UPDATE signed_key_lists SET min_epoch_id=?, max_epoch_id=? WHERE address_id=? AND revision=? AND min_epoch_id IS NULL`,
			epoch, epoch, a.AddressID, a.Revision); err != nil {
			return err
		}
	}
	_, err := q.ExecContext(ctx, `UPDATE signed_key_lists SET max_epoch_id=? WHERE min_epoch_id IS NOT NULL
		AND revision=(SELECT MAX(revision) FROM signed_key_lists x WHERE x.address_id=signed_key_lists.address_id AND x.min_epoch_id IS NOT NULL)`,
		epoch)
	return err
}

// KTEpochList is a list an epoch takes in, with its leaf.
type KTEpochList struct {
	AddressID string
	Revision  int64
	Leaf      KTLeaf
}

// AddKTEpoch writes an epoch.
func AddKTEpoch(ctx context.Context, q Querier, e KTEpoch) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO kt_epochs(`+ktEpochColumns+`) VALUES(?,?,?,?,?,?,?,?,?)`,
		e.ID, e.TreeHash, e.ChainHash, e.PrevChainHash, e.ClaimedTime, e.Certificate, e.CertificateIssuer, e.CertificateTime, e.Domain)
	return err
}

// KTEpochCount counts the epochs after since.
func KTEpochCount(ctx context.Context, q Querier, since int64) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM kt_epochs WHERE epoch_id>?`, since).Scan(&n)
	return n, err
}

// KTEpochs are a page of the epochs after since, newest first.
func KTEpochs(ctx context.Context, q Querier, since, limit, offset int64) ([]KTEpoch, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+ktEpochColumns+` FROM kt_epochs WHERE epoch_id>? ORDER BY epoch_id DESC LIMIT ? OFFSET ?`,
		since, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KTEpoch{}
	for rows.Next() {
		e, err := scanKTEpoch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// GetKTEpoch is one epoch (ErrNotFound for none).
func GetKTEpoch(ctx context.Context, q Querier, id int64) (KTEpoch, error) {
	return scanKTEpoch(q.QueryRowContext(ctx, `SELECT `+ktEpochColumns+` FROM kt_epochs WHERE epoch_id=?`, id))
}

// AddressUser is the account an address belongs to (ErrNotFound for no
// such address).
func AddressUser(ctx context.Context, q Querier, addressID string) (string, error) {
	var userID string
	err := q.QueryRowContext(ctx, `SELECT user_id FROM addresses WHERE id=?`, addressID).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return userID, err
}

// UserAddress is an address's ID and email.
type UserAddress struct{ ID, Email string }

// UserAddressEmails are an account's addresses.
func UserAddressEmails(ctx context.Context, q Querier, userID string) ([]UserAddress, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, email FROM addresses WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserAddress{}
	for rows.Next() {
		var a UserAddress
		if err := rows.Scan(&a.ID, &a.Email); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
