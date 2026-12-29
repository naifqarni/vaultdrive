package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/naifqarni/vaultdrive/internal/auditchain"
)

// The key that signs the audit chains, as the database records it
// (audit_signing_key, one row), and the signing of chain heads.

// RecordedAuditKey is the id of the key the database's chains are signed
// with, "" before any server recorded one.
func RecordedAuditKey(ctx context.Context, q Querier) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT key_id FROM audit_signing_key WHERE id=1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// RecordAuditKey records keyID, with its public key, as the signing key
// unless one is recorded already, and returns the key recorded: another
// server's, when it was first.
func RecordAuditKey(ctx context.Context, q Querier, keyID, public string) (string, error) {
	if _, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO audit_signing_key(id,key_id,public_key) VALUES(1,?,?) ON CONFLICT DO NOTHING`,
		keyID, public); err != nil {
		return "", err
	}
	var id string
	err := q.QueryRowContext(ctx, `SELECT key_id FROM audit_signing_key WHERE id=1`).Scan(&id)
	return id, err
}

// ReplaceAuditKey records keyID, with its public key, as the signing key
// in place of the one recorded.
func ReplaceAuditKey(ctx context.Context, q Querier, keyID, public string) error {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE audit_signing_key SET key_id=?, public_key=? WHERE id=1`, keyID, public)
	return affected(res, err)
}

// AuditHeadKeyIDs lists the keys the chains' signed heads name.
func AuditHeadKeyIDs(ctx context.Context, q Querier) ([]string, error) {
	return strings1(ctx, q, `SELECT DISTINCT key_id FROM audit_chain_heads WHERE key_id<>''`)
}

// AnyAuditChainSigned reports whether any chain has a signed head.
func AnyAuditChainSigned(ctx context.Context, q Querier) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM audit_chain_heads WHERE signature<>'')`).Scan(&ok)
	return ok, err
}

// AuditHeadToSign is a chain the signer looks at.
type AuditHeadToSign struct {
	Tenant    string
	SignedSeq int64
	// Grown: events since the signed head, or an anchor not signed yet.
	// Otherwise the chain has a signed head, which another server may
	// have signed.
	Grown bool
}

// AuditHeadsToSign lists the chains that grew, that have an anchor not
// signed yet, or that have a signed head.
func AuditHeadsToSign(ctx context.Context, q Querier) ([]AuditHeadToSign, error) {
	rows, err := q.QueryContext(ctx, `SELECT tenant_id, signed_seq, seq<>signed_seq OR (pruned_seq>0 AND anchor_signature='')
		FROM audit_chain_heads WHERE seq<>signed_seq OR (pruned_seq>0 AND anchor_signature='') OR signature<>''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditHeadToSign{}
	for rows.Next() {
		var h AuditHeadToSign
		if err := rows.Scan(&h.Tenant, &h.SignedSeq, &h.Grown); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// SetAuditAnchorSignature signs tenant's anchor as a (its seq and hash
// stay as stored). Call it holding the chain's lock.
func SetAuditAnchorSignature(ctx context.Context, q Querier, tenant string, a auditchain.Anchor) error {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE audit_chain_heads SET anchor_cutoff=?,anchor_time=?,anchor_key_id=?,anchor_signature=? WHERE tenant_id=?`,
		a.Cutoff, a.Time, a.KeyID, a.Signature, tenant)
	return affected(res, err)
}

// SetAuditSignedHead records cp as its tenant's signed head. Call it
// holding the chain's lock.
func SetAuditSignedHead(ctx context.Context, q Querier, cp auditchain.Checkpoint) error {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE audit_chain_heads SET signed_seq=?,signed_hash=?,signed_time=?,key_id=?,signature=? WHERE tenant_id=?`,
		cp.Seq, cp.Hash, cp.Time, cp.KeyID, cp.Signature, cp.Tenant)
	return affected(res, err)
}

// AuditCheckpointsDue lists the signed heads newer than their chain's
// last checkpoint, where that checkpoint was kept at or before cutoff.
func AuditCheckpointsDue(ctx context.Context, q Querier, cutoff int64) ([]auditchain.Checkpoint, error) {
	rows, err := q.QueryContext(ctx, `SELECT h.tenant_id,h.signed_seq,h.signed_hash,h.signed_time,h.key_id,h.signature FROM audit_chain_heads h
		WHERE h.signed_seq > COALESCE((SELECT MAX(c.seq) FROM audit_checkpoints c WHERE c.tenant_id=h.tenant_id),0)
		AND COALESCE((SELECT MAX(c.time) FROM audit_checkpoints c WHERE c.tenant_id=h.tenant_id),0) <= ?`, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []auditchain.Checkpoint{}
	for rows.Next() {
		var c auditchain.Checkpoint
		if err := rows.Scan(&c.Tenant, &c.Seq, &c.Hash, &c.Time, &c.KeyID, &c.Signature); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AddAuditCheckpoint keeps c.
func AddAuditCheckpoint(ctx context.Context, q Querier, c auditchain.Checkpoint) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO audit_checkpoints(tenant_id,seq,hash,time,key_id,signature) VALUES(?,?,?,?,?,?)`,
		c.Tenant, c.Seq, c.Hash, c.Time, c.KeyID, c.Signature)
	return err
}
