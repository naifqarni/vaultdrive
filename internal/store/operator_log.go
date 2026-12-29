package store

import (
	"context"
	"database/sql"
	"errors"
)

// The operator log (internal/server/operator_audit.go): an append-only,
// hash-chained list of what operators did, with its head row.

// OperatorLogEntry is one entry of the operator log.
type OperatorLogEntry struct {
	Seq          int64
	Time         int64
	OperatorID   string
	OperatorName string
	Action       string
	Target       string
	Tenant       string
	ClientIP     string
	RequestID    string
	PrevHash     string
	Hash         string
}

// NextOperatorLogSeq numbers the next entry: it bumps the head and returns
// the new number with the hash of the entry before it. The head row stays
// locked until q's transaction ends, so run it in the one that adds the
// entry.
func NextOperatorLogSeq(ctx context.Context, q Querier) (seq int64, prevHash string, err error) {
	ctx = ctxWrite(ctx) // part of the write: the bump and its read go together
	if _, err := q.ExecContext(ctx, `UPDATE operator_audit_head SET seq=seq+1 WHERE id=1`); err != nil {
		return 0, "", err
	}
	err = q.QueryRowContext(ctx, `SELECT seq, hash FROM operator_audit_head WHERE id=1`).Scan(&seq, &prevHash)
	return seq, prevHash, err
}

// AddOperatorLogEntry appends e and makes its hash the head's.
func AddOperatorLogEntry(ctx context.Context, q Querier, e OperatorLogEntry) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO operator_audit(seq,time,operator_id,operator_name,action,target,tenant,client_ip,request_id,prev_hash,hash)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`, e.Seq, e.Time, e.OperatorID, e.OperatorName, e.Action, e.Target,
		e.Tenant, e.ClientIP, e.RequestID, e.PrevHash, e.Hash); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `UPDATE operator_audit_head SET hash=? WHERE id=1`, e.Hash)
	return err
}

// OperatorLogHead returns the newest entry's number and hash, or
// ErrNotFound when the head row is missing.
func OperatorLogHead(ctx context.Context, q Querier) (seq int64, hash string, err error) {
	err = q.QueryRowContext(ctx, `SELECT seq, hash FROM operator_audit_head WHERE id=1`).Scan(&seq, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return seq, hash, err
}

// OperatorLogFrom lists up to limit entries from number from on, in order.
func OperatorLogFrom(ctx context.Context, q Querier, from int64, limit int) ([]OperatorLogEntry, error) {
	rows, err := q.QueryContext(ctx, `SELECT seq,time,operator_id,operator_name,action,target,tenant,client_ip,request_id,prev_hash,hash
		FROM operator_audit WHERE seq>=? ORDER BY seq LIMIT ?`, from, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OperatorLogEntry{}
	for rows.Next() {
		var e OperatorLogEntry
		if err := rows.Scan(&e.Seq, &e.Time, &e.OperatorID, &e.OperatorName, &e.Action, &e.Target, &e.Tenant,
			&e.ClientIP, &e.RequestID, &e.PrevHash, &e.Hash); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// OperatorLogFilter narrows the operator log's page: with Name set, the
// entries of the operator so named (lower case), whose action matches
// ActionLike or whose target matches TargetLike (LIKE patterns with \ as
// the escape, matched on the lower-case text).
type OperatorLogFilter struct {
	Name, ActionLike, TargetLike string
}

// OperatorLogPage counts the entries f picks and lists a page of them,
// newest first. PrevHash is left empty.
func OperatorLogPage(ctx context.Context, q Querier, f OperatorLogFilter, limit, offset int) (int64, []OperatorLogEntry, error) {
	where, args := "", []any{}
	if f.Name != "" {
		where = `WHERE LOWER(operator_name)=? OR LOWER(action) COLLATE "C" ILIKE ? ESCAPE '\' OR LOWER(target) COLLATE "C" ILIKE ? ESCAPE '\'`
		args = append(args, f.Name, f.ActionLike, f.TargetLike)
	}
	var total int64
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM operator_audit `+where, args...).Scan(&total); err != nil {
		return 0, nil, err
	}
	rows, err := q.QueryContext(ctx, `SELECT seq,time,operator_id,operator_name,action,target,tenant,client_ip,request_id,hash
		FROM operator_audit `+where+` ORDER BY seq DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	out := []OperatorLogEntry{}
	for rows.Next() {
		var e OperatorLogEntry
		if err := rows.Scan(&e.Seq, &e.Time, &e.OperatorID, &e.OperatorName, &e.Action, &e.Target, &e.Tenant, &e.ClientIP, &e.RequestID, &e.Hash); err != nil {
			return 0, nil, err
		}
		out = append(out, e)
	}
	return total, out, rows.Err()
}
