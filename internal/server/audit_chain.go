package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"strconv"

	"github.com/naifqarni/vaultdrive/internal/auditchain"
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
	// context.TODO(): the statements keep the transaction's scope.
	seq, prev, err := store.OpenAuditChain(context.TODO(), tx, r.tenant)
	if err != nil {
		return err
	}
	r.seq, r.prevHash = seq+1, prev
	r.hash = auditHash(r)
	return store.AddAuditEvent(context.TODO(), tx, auditchain.Event{Seq: r.seq, Tenant: r.tenant, Time: r.at, ActorUser: r.user,
		ActorSession: r.session, Action: r.action, Target: r.target, IP: r.ip, RequestID: r.requestID, PrevHash: r.prevHash, Hash: r.hash})
}

// appendAudit writes an event in a transaction of its own. It never fails
// the caller: the action already happened, and a lost row is logged.
func (s *Server) appendAudit(ctx context.Context, r auditRecord) {
	ctx = context.WithoutCancel(ctx)
	if r.requestID == "" {
		r.requestID = obs.RequestID(ctx)
	}
	if r.at == 0 {
		r.at = s.now().Unix()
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
