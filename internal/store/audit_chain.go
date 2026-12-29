package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/naifqarni/vaultdrive/internal/auditchain"
)

// The audit log's hash chains: each tenant's events in audit_events,
// numbered from 1 (seq; 0 for events from before the chain), its newest
// event, signed head and anchor in audit_chain_heads, and the signed
// heads kept over time in audit_checkpoints. A change to a tenant's chain
// is made inside a transaction that holds the lock "audit:<tenant>".

// AuditHead is a tenant's row in audit_chain_heads.
type AuditHead struct {
	Seq    int64
	Hash   string
	Signed auditchain.Checkpoint // as stored: Seq 0 and no signature for none
	Anchor auditchain.Anchor     // as stored: Seq 0 for none
}

// GetAuditHead reads tenant's chain head. A tenant without a chain is
// ErrNotFound.
func GetAuditHead(ctx context.Context, q Querier, tenant string) (AuditHead, error) {
	var h AuditHead
	sg, a := &h.Signed, &h.Anchor
	err := q.QueryRowContext(ctx, `SELECT seq,hash,signed_seq,signed_hash,signed_time,key_id,signature,
		pruned_seq,pruned_hash,anchor_cutoff,anchor_time,anchor_key_id,anchor_signature FROM audit_chain_heads WHERE tenant_id=?`, tenant).
		Scan(&h.Seq, &h.Hash, &sg.Seq, &sg.Hash, &sg.Time, &sg.KeyID, &sg.Signature,
			&a.Seq, &a.Hash, &a.Cutoff, &a.Time, &a.KeyID, &a.Signature)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return h, err
}

// OpenAuditChain makes tenant's chain head unless it is there, and reads
// its newest event's number and hash (0 and "" for none yet). Call it
// holding the chain's lock.
func OpenAuditChain(ctx context.Context, q Querier, tenant string) (int64, string, error) {
	if _, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO audit_chain_heads(tenant_id) VALUES(?) ON CONFLICT DO NOTHING`, tenant); err != nil {
		return 0, "", err
	}
	var seq int64
	var hash string
	err := q.QueryRowContext(ctx, `SELECT seq, hash FROM audit_chain_heads WHERE tenant_id=?`, tenant).Scan(&seq, &hash)
	return seq, hash, err
}

// AddAuditEvent stores e, its tenant's next event, and makes it the
// chain's newest. Call it holding the chain's lock, after OpenAuditChain.
func AddAuditEvent(ctx context.Context, q Querier, e auditchain.Event) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO audit_events(tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id,seq,prev_hash,hash)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`, e.Tenant, e.Time, e.ActorUser, e.ActorSession, e.Action, e.Target, e.IP, e.RequestID,
		e.Seq, e.PrevHash, e.Hash); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `UPDATE audit_chain_heads SET seq=?, hash=? WHERE tenant_id=?`, e.Seq, e.Hash, e.Tenant)
	return err
}

// AuditCheckpoints lists tenant's kept checkpoints up to seq through, in
// order.
func AuditCheckpoints(ctx context.Context, q Querier, tenant string, through int64) ([]auditchain.Checkpoint, error) {
	rows, err := q.QueryContext(ctx, `SELECT seq,hash,time,key_id,signature FROM audit_checkpoints
		WHERE tenant_id=? AND seq<=? ORDER BY seq, id`, tenant, through)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []auditchain.Checkpoint{}
	for rows.Next() {
		c := auditchain.Checkpoint{Tenant: tenant}
		if err := rows.Scan(&c.Seq, &c.Hash, &c.Time, &c.KeyID, &c.Signature); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AuditEventRange picks chained events of one tenant: those after seq
// After, up to Through (or to the end with ToEnd: a Through of 0 picks
// none), and, when set, at or after Since and at or before Until.
type AuditEventRange struct {
	Tenant       string
	After        int64
	Through      int64
	ToEnd        bool
	Since, Until *int64
}

// EachAuditEvent calls fn with each chained event in r, in order, while
// reading them: a long chain is not held in memory. An error from fn
// stops it and is returned.
func EachAuditEvent(ctx context.Context, q Querier, r AuditEventRange, fn func(auditchain.Event) error) error {
	query := `SELECT seq,tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id,prev_hash,hash
		FROM audit_events WHERE tenant_id=? AND seq>?`
	args := []any{r.Tenant, max(r.After, 0)}
	if !r.ToEnd {
		query, args = query+` AND seq<=?`, append(args, r.Through)
	}
	if r.Since != nil {
		query, args = query+` AND time>=?`, append(args, *r.Since)
	}
	if r.Until != nil {
		query, args = query+` AND time<=?`, append(args, *r.Until)
	}
	rows, err := q.QueryContext(ctx, query+` ORDER BY seq`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e auditchain.Event
		if err := rows.Scan(&e.Seq, &e.Tenant, &e.Time, &e.ActorUser, &e.ActorSession, &e.Action, &e.Target, &e.IP,
			&e.RequestID, &e.PrevHash, &e.Hash); err != nil {
			return err
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return rows.Err()
}

// AuditEventHash is the hash of tenant's event seq, "" when it is not
// there.
func AuditEventHash(ctx context.Context, q Querier, tenant string, seq int64) (string, error) {
	var h string
	err := q.QueryRowContext(ctx, `SELECT hash FROM audit_events WHERE tenant_id=? AND seq=?`, tenant, seq).Scan(&h)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return h, err
}

// AuditLegacyCount is how many of tenant's events are from before the
// chain (seq 0).
func AuditLegacyCount(ctx context.Context, q Querier, tenant string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND seq=0`, tenant).Scan(&n)
	return n, err
}

// AuditMaxSeq is the highest number stored among tenant's chained events.
func AuditMaxSeq(ctx context.Context, q Querier, tenant string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0) FROM audit_events WHERE tenant_id=? AND seq>0`, tenant).Scan(&n)
	return n, err
}

// FirstChainedAuditEvent is the row id and time of tenant's oldest kept
// chained event; ok is false when it has none.
func FirstChainedAuditEvent(ctx context.Context, q Querier, tenant string) (id, at int64, ok bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT id, time FROM audit_events WHERE tenant_id=? AND seq>0 ORDER BY seq LIMIT 1`, tenant).Scan(&id, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, false, nil
	}
	return id, at, err == nil, err
}

// AuditLegacyWatermark is the highest row id written by versions from
// before the chain.
func AuditLegacyWatermark(ctx context.Context, q Querier) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(max_row), 0) FROM audit_legacy_watermark`).Scan(&n)
	return n, err
}

// LateLegacyAuditEvents counts tenant's events from before the chain
// stored above watermark and after the chain's first event (row firstID,
// at firstTime), by row id or by time.
func LateLegacyAuditEvents(ctx context.Context, q Querier, tenant string, watermark, firstID, firstTime int64) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND seq=0 AND id>? AND (id>? OR time>?)`,
		tenant, watermark, firstID, firstTime).Scan(&n)
	return n, err
}

// NextAuditTenant is the first tenant after after, in order, that has
// audit events; ok is false past the last.
func NextAuditTenant(ctx context.Context, q Querier, after string) (string, bool, error) {
	var t sql.NullString
	err := q.QueryRowContext(ctx, `SELECT MIN(tenant_id) FROM audit_events WHERE tenant_id > ?`, after).Scan(&t)
	return t.String, err == nil && t.Valid, err
}

// AuditTenants lists every tenant that has audit events or a chain.
func AuditTenants(ctx context.Context, q Querier) ([]string, error) {
	return strings1(ctx, q, `SELECT tenant_id FROM audit_chain_heads UNION SELECT DISTINCT tenant_id FROM audit_events ORDER BY 1`)
}

// DeleteLegacyAuditBefore deletes tenant's events from before the chain
// dated before cutoff, and says how many.
func DeleteLegacyAuditBefore(ctx context.Context, q Querier, tenant string, cutoff int64) (int64, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM audit_events WHERE tenant_id=? AND seq=0 AND time<?`, tenant, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// AuditEventsDue reports whether tenant has chained events dated before
// cutoff past its anchor.
func AuditEventsDue(ctx context.Context, q Querier, tenant string, cutoff int64) (bool, error) {
	var due bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM audit_events e WHERE e.tenant_id=? AND e.seq>0 AND e.time<?
		AND e.seq>COALESCE((SELECT h.pruned_seq FROM audit_chain_heads h WHERE h.tenant_id=e.tenant_id),0))`, tenant, cutoff).Scan(&due)
	return due, err
}

// AuditPrunedSeq is the last event retention removed from tenant's chain.
// A tenant without a chain is ErrNotFound.
func AuditPrunedSeq(ctx context.Context, q Querier, tenant string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT pruned_seq FROM audit_chain_heads WHERE tenant_id=?`, tenant).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return n, err
}

// PruneAuditEvents removes tenant's chained events after after up to a.Seq,
// records a as where the chain now starts, and drops the checkpoints
// below it but the newest of them. It says how many events went. Call it
// holding the chain's lock.
func PruneAuditEvents(ctx context.Context, q Querier, tenant string, after int64, a auditchain.Anchor) (int64, error) {
	ctx = ctxWrite(ctx)
	res, err := q.ExecContext(ctx, `DELETE FROM audit_events WHERE tenant_id=? AND seq>? AND seq<=?`, tenant, after, a.Seq)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if _, err := q.ExecContext(ctx, `UPDATE audit_chain_heads SET pruned_seq=?,pruned_hash=?,anchor_cutoff=?,anchor_time=?,anchor_key_id=?,anchor_signature=?
		WHERE tenant_id=?`, a.Seq, a.Hash, a.Cutoff, a.Time, a.KeyID, a.Signature, tenant); err != nil {
		return 0, err
	}
	// Checkpoints below the anchor can no longer be compared with events;
	// the newest of them is kept, as evidence of when the removed events
	// were signed.
	_, err = q.ExecContext(ctx, `DELETE FROM audit_checkpoints WHERE tenant_id=? AND seq<? AND id<>(SELECT id FROM audit_checkpoints
		WHERE tenant_id=? AND seq<? ORDER BY seq DESC, id DESC LIMIT 1)`, tenant, a.Seq, tenant, a.Seq)
	return n, err
}
