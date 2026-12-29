package store

import (
	"context"
	"database/sql"
	"errors"
)

// The key transparency CT log list kept in the database, and the block rows
// the mirrored block store sync walks.

// CTLogList is the stored CT log list. List and Signature are as stored:
// the JSON and the base64 signature.
type CTLogList struct {
	List, Signature, Source string
	ListTime, Stored        int64
	Version                 string
}

// GetCTLogList is the stored list, or ErrNotFound.
func GetCTLogList(ctx context.Context, q Querier) (CTLogList, error) {
	var l CTLogList
	err := q.QueryRowContext(ctx, `SELECT list, signature, stored, source FROM kt_ct_log_list WHERE id=1`).
		Scan(&l.List, &l.Signature, &l.Stored, &l.Source)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return l, err
}

// CTLogListTime is the list time of the stored list, or ErrNotFound. In a
// transaction it locks the row until the transaction ends.
func CTLogListTime(ctx context.Context, q Querier) (int64, error) {
	var ts int64
	err := q.QueryRowContext(ctx, `SELECT list_time FROM kt_ct_log_list WHERE id=1 FOR UPDATE`).Scan(&ts)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return ts, err
}

// AddCTLogList stores the first list.
func AddCTLogList(ctx context.Context, q Querier, l CTLogList) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO kt_ct_log_list(id, list, signature, list_time, version, stored, source) VALUES(1,?,?,?,?,?,?)`,
		l.List, l.Signature, l.ListTime, l.Version, l.Stored, l.Source)
	return err
}

// ReplaceCTLogList replaces the stored list. The caller checks the new one
// is newer, in the same transaction.
func ReplaceCTLogList(ctx context.Context, q Querier, l CTLogList) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE kt_ct_log_list SET list=?, signature=?, list_time=?, version=?, stored=?, source=? WHERE id=1`,
		l.List, l.Signature, l.ListTime, l.Version, l.Stored, l.Source)
	return err
}

// StoredBlock is an uploaded block of a committed revision.
type StoredBlock struct {
	ID, StorageKey, Hash string
}

// LiveBlocksAfter is a page of the uploaded blocks of committed revisions
// with ids after the given one, in id order.
func LiveBlocksAfter(ctx context.Context, q Querier, after string, limit int) ([]StoredBlock, error) {
	rows, err := q.QueryContext(ctx, `SELECT b.id, b.storage_key, b.hash FROM blocks b JOIN revisions r ON r.id=b.revision_id
		WHERE b.uploaded=1 AND r.state<>0 AND b.id>? ORDER BY b.id LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StoredBlock{}
	for rows.Next() {
		var b StoredBlock
		if err := rows.Scan(&b.ID, &b.StorageKey, &b.Hash); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// LiveBlock reports whether block id is uploaded and belongs to a committed
// revision.
func LiveBlock(ctx context.Context, q Querier, id string) (bool, error) {
	var one int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM blocks b JOIN revisions r ON r.id=b.revision_id
		WHERE b.id=? AND b.uploaded=1 AND r.state<>0`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
