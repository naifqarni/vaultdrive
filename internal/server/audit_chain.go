package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"

	"github.com/naifqarni/vaultdrive/internal/obs"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// The audit log as a hash chain (docs/admin.md, "Audit log integrity").
//
// Each tenant's events are numbered from 1 (seq) and each one carries the
// SHA-256 hash of its own fields and of the previous event's hash. An
// administrator, or an auditor with the JSON export, recomputes the chain:
// an event that was changed, removed, added out of turn or moved breaks it
// at that point. The newest number and hash are also kept in
// audit_chain_heads, so removing the newest events shows too. Someone who
// can write to the database can still rebuild a whole chain; the check
// catches that only against a head recorded outside the server, which is
// what the integrity answer's HeadHash is for.

// auditRecord is one audit event before it is written.
type auditRecord struct {
	tenant         string
	at             int64
	user, session  string
	action, target string
	ip, requestID  string
	seq            int64
	prevHash, hash string
}

const auditHashVersion = "vaultdrive-audit-v1"

// auditHash is the event's hash: SHA-256 over the version, the previous
// hash and every field, each written as its length in bytes, a colon and
// the value, so no two different events read the same.
func auditHash(r auditRecord) string {
	h := sha256.New()
	for _, f := range []string{auditHashVersion, r.prevHash, strconv.FormatInt(r.seq, 10), r.tenant,
		strconv.FormatInt(r.at, 10), r.user, r.session, r.action, r.target, r.ip, r.requestID} {
		h.Write([]byte(strconv.Itoa(len(f)) + ":" + f))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// appendAuditTx adds an event to its tenant's chain inside tx.
func appendAuditTx(tx querier, r auditRecord) error {
	if r.tenant == "" {
		return errors.New("audit event without a tenant")
	}
	if r.at == 0 {
		r.at = store.Now()
	}
	if err := store.Lock(tx, "audit:"+r.tenant); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO audit_chain_heads(tenant_id) VALUES(?)`, r.tenant); err != nil {
		return err
	}
	var seq int64
	if err := tx.QueryRow(`SELECT seq, hash FROM audit_chain_heads WHERE tenant_id=?`, r.tenant).Scan(&seq, &r.prevHash); err != nil {
		return err
	}
	r.seq = seq + 1
	r.hash = auditHash(r)
	if _, err := tx.Exec(`INSERT INTO audit_events(tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id,seq,prev_hash,hash)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`, r.tenant, r.at, r.user, r.session, r.action, r.target, r.ip, r.requestID, r.seq, r.prevHash, r.hash); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE audit_chain_heads SET seq=?, hash=? WHERE tenant_id=?`, r.seq, r.hash, r.tenant)
	return err
}

// appendAudit writes an event in a transaction of its own. It never fails
// the caller: the action already happened, and a lost row is logged.
func (s *Server) appendAudit(ctx context.Context, r auditRecord) {
	ctx = context.WithoutCancel(ctx)
	if r.requestID == "" {
		r.requestID = obs.RequestID(ctx)
	}
	if err := s.st.TxContext(ctx, func(tx *sql.Tx) error { return appendAuditTx(tx, r) }); err != nil {
		s.log.Error("audit: insert", "err", err, "action", r.action, slog.String("request_id", r.requestID))
	}
}

// auditCutoffs says which audit events retention removes: a tenant's
// events older than its cutoff (Unix seconds). def is the cutoff of every
// tenant not in tenants; a cutoff of 0 removes nothing (kept forever).
type auditCutoffs struct {
	def     int64
	tenants map[string]int64
}

func (c auditCutoffs) of(tenant string) int64 {
	if t, ok := c.tenants[tenant]; ok {
		return t
	}
	return c.def
}

// pruneAudit removes each tenant's audit events older than its cutoff.
// Before a tenant's oldest events go, the number and hash of the last one
// removed are kept in its head, in the same transaction, so the check
// knows where the remaining chain starts.
func (s *Server) pruneAudit(ctx context.Context, cut auditCutoffs) (int64, error) {
	var total int64
	// Every tenant with audit events, one index lookup each.
	for after := ""; ; {
		var tenant sql.NullString
		if err := s.st.DB.QueryRowContext(ctx, `SELECT MIN(tenant_id) FROM audit_events WHERE tenant_id > ?`, after).Scan(&tenant); err != nil {
			return total, err
		}
		if !tenant.Valid {
			return total, nil
		}
		after = tenant.String
		cutoff := cut.of(after)
		if cutoff <= 0 {
			continue
		}
		n, err := s.pruneAuditTenant(ctx, after, cutoff)
		total += n
		if err != nil {
			return total, err
		}
	}
}

// pruneAuditTenant removes tenant's audit events older than cutoff, a
// batch per transaction, each under the tenant's chain lock.
func (s *Server) pruneAuditTenant(ctx context.Context, tenant string, cutoff int64) (int64, error) {
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		var n int64
		err := s.st.TxContext(ctx, func(tx *sql.Tx) error {
			n = 0
			if err := store.Lock(tx, "audit:"+tenant); err != nil {
				return err
			}
			rows, err := tx.Query(`SELECT id, seq, hash FROM audit_events WHERE tenant_id=? AND time < ? ORDER BY id LIMIT ?`, tenant, cutoff, pruneBatch)
			if err != nil {
				return err
			}
			var ids []any
			var lastSeq int64
			var lastHash string
			for rows.Next() {
				var id, seq int64
				var hash string
				if err := rows.Scan(&id, &seq, &hash); err != nil {
					rows.Close()
					return err
				}
				ids = append(ids, id)
				if seq > lastSeq {
					lastSeq, lastHash = seq, hash
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil || len(ids) == 0 {
				return err
			}
			if lastSeq > 0 {
				if _, err := tx.Exec(`UPDATE audit_chain_heads SET pruned_seq=?, pruned_hash=? WHERE tenant_id=? AND pruned_seq<?`,
					lastSeq, lastHash, tenant, lastSeq); err != nil {
					return err
				}
			}
			res, err := tx.Exec(`DELETE FROM audit_events WHERE id IN (`+placeholders(len(ids))+`)`, ids...)
			if err != nil {
				return err
			}
			n, _ = res.RowsAffected()
			return nil
		})
		total += n
		if err != nil || n < pruneBatch {
			return total, err
		}
	}
}

// auditIntegrity is the result of checking a tenant's chain.
type auditIntegrity struct {
	Intact       bool
	Events       int64  // sealed events checked
	LegacyEvents int64  // events from before the chain, not sealed
	FirstSeq     int64  // the oldest sealed event kept
	LastSeq      int64  // the newest
	HeadHash     string // the hash a checkpoint records
	CheckedAt    int64
	ProblemSeq   int64  `json:",omitempty"`
	Problem      string `json:",omitempty"`
}

// verifyAuditChain recomputes a tenant's chain from the oldest kept event
// to the head.
func (s *Server) verifyAuditChain(ctx context.Context, tenant string) (auditIntegrity, error) {
	out := auditIntegrity{CheckedAt: store.Now()}
	if err := s.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND seq=0`, tenant).Scan(&out.LegacyEvents); err != nil {
		return out, err
	}
	var headSeq, prunedSeq int64
	var headHash, prunedHash string
	err := s.st.DB.QueryRowContext(ctx, `SELECT seq, hash, pruned_seq, pruned_hash FROM audit_chain_heads WHERE tenant_id=?`, tenant).
		Scan(&headSeq, &headHash, &prunedSeq, &prunedHash)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil // nothing sealed yet
	}
	if err != nil {
		return out, err
	}
	out.HeadHash, out.FirstSeq = headHash, prunedSeq+1
	fail := func(seq int64, why string) (auditIntegrity, error) {
		out.Intact, out.ProblemSeq, out.Problem = false, seq, why
		return out, nil
	}
	rows, err := s.st.DB.QueryContext(ctx, `SELECT tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id,seq,prev_hash,hash
		FROM audit_events WHERE tenant_id=? AND seq>0 ORDER BY seq`, tenant)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	want, prev := prunedSeq+1, prunedHash
	for rows.Next() {
		var r auditRecord
		var stored string
		if err := rows.Scan(&r.tenant, &r.at, &r.user, &r.session, &r.action, &r.target, &r.ip, &r.requestID, &r.seq, &r.prevHash, &stored); err != nil {
			return out, err
		}
		switch {
		case r.seq < want:
			return fail(r.seq, "an event with this number appears twice, or before the oldest kept event")
		case r.seq > want:
			return fail(want, "this event is missing")
		case r.prevHash != prev:
			return fail(r.seq, "this event does not link to the event before it")
		case auditHash(r) != stored:
			return fail(r.seq, "this event was changed after it was recorded")
		}
		out.Events++
		out.LastSeq = r.seq
		want, prev = r.seq+1, stored
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if want-1 != headSeq || prev != headHash {
		return fail(want, "the newest events are missing")
	}
	if out.Events == 0 {
		out.FirstSeq = 0
	}
	out.Intact = true
	return out, nil
}

// orgAuditIntegrity serves GET /account/organization/events/integrity.
func (s *Server) orgAuditIntegrity(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.activity_log.read")
	if err != nil {
		return nil, err
	}
	res, err := s.verifyAuditChain(c.Context(), org.id)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(res)
	out := J{}
	json.Unmarshal(b, &out)
	return J{"Integrity": out}, nil
}

// exportOrgEventsJSON writes the sealed events in the time range as JSON
// lines, every field the hash covers included, then a line with the head,
// so an auditor can recompute the chain without the server.
func (s *Server) exportOrgEventsJSON(c *ctx, orgID string) {
	q := c.r.URL.Query()
	where, args := ` WHERE tenant_id=? AND seq>0`, []any{orgID}
	if t, ok := orgEventTime(q.Get("StartTime")); ok {
		where, args = where+` AND time>=?`, append(args, t)
	}
	if t, ok := orgEventTime(q.Get("EndTime")); ok {
		where, args = where+` AND time<=?`, append(args, t)
	}
	integrity, err := s.verifyAuditChain(c.Context(), orgID)
	if err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	rows, err := s.st.DB.QueryContext(c.Context(), `SELECT tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id,seq,prev_hash,hash
		FROM audit_events`+where+` ORDER BY seq`, args...)
	if err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	defer rows.Close()
	c.w.Header().Set("Content-Type", "application/x-ndjson")
	c.w.Header().Set("Content-Disposition", "attachment; filename=organization-audit-log.jsonl")
	enc := json.NewEncoder(c.w)
	for rows.Next() {
		var r auditRecord
		if err := rows.Scan(&r.tenant, &r.at, &r.user, &r.session, &r.action, &r.target, &r.ip, &r.requestID, &r.seq, &r.prevHash, &r.hash); err != nil {
			s.log.Error("audit export", "err", err)
			return
		}
		enc.Encode(J{"Seq": r.seq, "Tenant": r.tenant, "Time": r.at, "ActorUser": r.user, "ActorSession": r.session,
			"Action": r.action, "EventName": orgEventName(r.action), "Target": r.target, "IP": r.ip, "RequestID": r.requestID,
			"PrevHash": r.prevHash, "Hash": r.hash})
	}
	if err := rows.Err(); err != nil {
		s.log.Error("audit export", "err", err)
		return // no head line: the download reads as cut short
	}
	enc.Encode(J{"Head": J{"Algorithm": auditHashVersion, "Seq": integrity.LastSeq, "Hash": integrity.HeadHash,
		"Intact": integrity.Intact, "CheckedAt": integrity.CheckedAt, "Problem": integrity.Problem}})
}
