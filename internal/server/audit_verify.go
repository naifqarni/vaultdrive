package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/naifqarni/vaultdrive/internal/auditchain"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Checking a tenant's audit chain (docs/audit-integrity.md), and retention
// of the oldest events, which removes only what a check verified.

// auditIntegrity is the result of checking a tenant's chain, as the
// integrity routes answer it.
type auditIntegrity struct {
	Intact       bool
	Events       int64  // chained events checked
	LegacyEvents int64  // events from before the chain, not chained
	FirstSeq     int64  // the oldest chained event kept
	LastSeq      int64  // the newest
	HeadHash     string // the newest event's hash
	CheckedAt    int64
	ProblemSeq   int64  `json:",omitempty"`
	Problem      string `json:",omitempty"`
	// Every problem found, and facts worth knowing that are not problems.
	Problems []string
	Notes    []string
	// SignedHead is the newest head the server signed: an administrator
	// keeps these and later has the chain checked against them (POST).
	SignedHead *auditchain.Checkpoint
	// Unsigned is how many events came after the signed head; the server
	// signs them within seconds.
	Unsigned int64
	// AttestedThrough is the newest event a valid signature covers and up
	// to which the chain checked out.
	AttestedThrough int64
	// Anchor is the signed record of the events retention removed.
	Anchor *auditchain.Anchor

	// For retention, asked for with a cutoff: the last event of the
	// expired prefix, and the hashes, as verified, at the ends of the
	// batches it is removed in.
	expiredThrough int64
	expiredHashes  map[int64]string
	state          auditState
}

// auditCheckpoints lists tenant's kept checkpoints up to seq through.
func auditCheckpoints(ctx context.Context, db *sql.DB, tenant string, through int64) ([]auditchain.Checkpoint, error) {
	rows, err := db.QueryContext(ctx, `SELECT seq,hash,time,key_id,signature FROM audit_checkpoints
		WHERE tenant_id=? AND seq<=? ORDER BY seq, id`, tenant, through)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []auditchain.Checkpoint
	for rows.Next() {
		c := auditchain.Checkpoint{Tenant: tenant}
		if err := rows.Scan(&c.Seq, &c.Hash, &c.Time, &c.KeyID, &c.Signature); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// verifyAuditChain checks tenant's chain from the oldest kept event to the
// head, against the signed head, the anchor, the kept checkpoints, extra
// checkpoints an administrator kept, and this server's witness. With a
// cutoff it also finds the prefix retention may remove.
//
// It reads without a transaction, so that a long chain does not hold the
// database: the witness first (it is written only after a commit), then
// the state, the events up to the head, the newest event and the state
// again. Retention moving the anchor meanwhile means start again.
func (s *Server) verifyAuditChain(ctx context.Context, tenant string, extra []auditchain.Checkpoint, cutoff int64) (auditIntegrity, error) {
	for range 4 {
		rep, moved, err := s.verifyAuditChainOnce(ctx, tenant, extra, cutoff)
		if err != nil || !moved {
			return rep, err
		}
	}
	return auditIntegrity{}, fmt.Errorf("audit chain: %s kept changing while it was checked", tenant)
}

func (s *Server) verifyAuditChainOnce(ctx context.Context, tenant string, extra []auditchain.Checkpoint, cutoff int64) (rep auditIntegrity, moved bool, err error) {
	db := s.st.DB
	rep.CheckedAt = s.now().Unix()
	w, witnessed := s.auditWitness.headAt(tenant)
	wseq, whash := w.seq, w.hash
	st, err := auditChainState(ctx, db, tenant)
	if err != nil {
		return rep, false, err
	}
	rep.state = st
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND seq=0`, tenant).Scan(&rep.LegacyEvents); err != nil {
		return rep, false, err
	}
	// Every kept checkpoint: one beyond the head the state named is either
	// newer than this read (checked against the state read again below) or
	// shows the end of the chain was cut off.
	all, err := auditCheckpoints(ctx, db, tenant, 1<<62)
	if err != nil {
		return rep, false, err
	}
	var cps, beyond []auditchain.Checkpoint
	for _, c := range all {
		if c.Seq <= st.headSeq {
			cps = append(cps, c)
		} else {
			beyond = append(beyond, c)
		}
	}
	cps = append(cps, extra...)
	if st.signed != nil {
		cps = append(cps, *st.signed)
	}
	v := s.startAuditVerifier(tenant, st, cps, w, witnessed)
	var rolledBack string
	if witnessed {
		if wseq > seqOf(st.signed) {
			rolledBack = fmt.Sprintf("the signed head #%d is older than #%d, which this server signed: the log was rolled back", seqOf(st.signed), wseq)
		}
		v.Expect(wseq, whash, "this server's own record of the heads it signed")
	}
	start := anchorSeq(st.anchor)
	rep.FirstSeq = start + 1
	expiring := cutoff > 0 && st.unsignedAnchorSeq == 0
	// Never remove up to a checkpoint signed well after the cutoff: the
	// check counts that as history cut off (auditchain.AnchorSlack).
	// Events signed late, such as a chain from before signing that was
	// first signed at the upgrade, wait until the cutoff passes that.
	expireLimit := int64(1) << 62
	if expiring {
		// Only what a signature covers.
		expireLimit = seqOf(st.signed)
		for _, c := range cps {
			if c.Time > cutoff+auditchain.AnchorSlack && c.Seq <= expireLimit {
				expireLimit = c.Seq - 1
			}
		}
		// The head this server saw signed counts as a checkpoint too.
		if wt := w.time; witnessed && wt > cutoff+auditchain.AnchorSlack && wseq <= expireLimit {
			expireLimit = wseq - 1
		}
		rep.expiredThrough, rep.expiredHashes = start, map[int64]string{}
	}
	var expiredHash string
	rows, err := db.QueryContext(ctx, `SELECT seq,tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id,prev_hash,hash
		FROM audit_events WHERE tenant_id=? AND seq>0 AND seq<=? ORDER BY seq`, tenant, st.headSeq)
	if err != nil {
		return rep, false, err
	}
	for rows.Next() {
		e, err := scanAuditEvent(rows)
		if err != nil {
			rows.Close()
			return rep, false, err
		}
		v.Add(e)
		rep.LastSeq = e.Seq
		if expiring {
			// Times count only as verified: up to the first event to be
			// kept, while the chain checks out.
			if e.Time >= cutoff || e.Seq > expireLimit || !v.OK() {
				expiring = false
			} else {
				rep.expiredThrough, expiredHash = e.Seq, e.Hash
				if (e.Seq-start)%pruneBatch == 0 {
					rep.expiredHashes[e.Seq] = e.Hash
				}
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return rep, false, err
	}
	if rep.expiredThrough > start {
		rep.expiredHashes[rep.expiredThrough] = expiredHash
	}
	// The newest event, then the state again: an event and the head move
	// in one transaction, so read in this order an honest head is never
	// behind.
	var maxSeq int64
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0) FROM audit_events WHERE tenant_id=? AND seq>0`, tenant).Scan(&maxSeq); err != nil {
		return rep, false, err
	}
	st2, err := auditChainState(ctx, db, tenant)
	if err != nil {
		return rep, false, err
	}
	if anchorSeq(st2.anchor) != anchorSeq(st.anchor) {
		return rep, true, nil
	}
	v.Finish(st.headSeq, st.headHash)
	if rolledBack != "" {
		v.Problems = append(v.Problems, rolledBack)
	}
	for _, c := range beyond {
		if c.Seq > st2.headSeq {
			v.Problems = append(v.Problems, fmt.Sprintf("a checkpoint covers event #%d, but the log ends at #%d: events were removed", c.Seq, st2.headSeq))
			break
		}
	}
	if p, err := s.legacyProblem(ctx, tenant, st); err != nil {
		return rep, false, err
	} else if p != "" {
		v.Problems = append(v.Problems, p)
	}
	if maxSeq > st2.headSeq {
		v.Problems = append(v.Problems, fmt.Sprintf("events up to #%d are stored beyond #%d, which the server recorded as its newest event", maxSeq, st2.headSeq))
	}
	if st.signed == nil && st.exists {
		v.Notes = append(v.Notes, "the log is not signed yet")
	}
	fillAuditReport(&rep, v, st)
	return rep, false, nil
}

// startAuditVerifier starts the check of tenant's chain where it starts
// (the anchor) and notes what about the start alone shows a cut.
func (s *Server) startAuditVerifier(tenant string, st auditState, cps []auditchain.Checkpoint, w auditHead, witnessed bool) *auditchain.Verifier {
	wseq, whash := w.seq, w.hash
	v := &auditchain.Verifier{Tenant: tenant, Keys: s.auditKeys}
	if st.unsignedAnchorSeq > 0 {
		// Retention removed events before signing existed; the server
		// signs where the chain starts when it first signs the chain.
		v.Resume(st.anchor.Seq, st.anchor.Hash)
		v.Notes = append(v.Notes, fmt.Sprintf("events #1 to #%d were removed by retention before the log was signed", st.anchor.Seq))
		// A log from before signing has no signatures at all: one that
		// does, kept or seen, makes this unsigned start a cut.
		for _, c := range cps {
			if c.Tenant == tenant && s.auditKeys.VerifyCheckpoint(c) == nil {
				v.Problems = append(v.Problems, fmt.Sprintf("a signed head at #%d is kept, but where the log starts (after #%d) is not signed: history was cut off", c.Seq, st.anchor.Seq))
				break
			}
		}
		if witnessed {
			v.Problems = append(v.Problems, fmt.Sprintf("this server saw #%d signed, but where the log starts (after #%d) is not signed: history was cut off", wseq, st.anchor.Seq))
		}
		if s.auditAdoptedAt.Load() != 0 {
			v.Problems = append(v.Problems, fmt.Sprintf("where the log starts (after #%d) is not signed, though the logs from before signing were adopted: history was cut off", st.anchor.Seq))
		}
		v.AddCheckpoints(cps)
	} else {
		v.Start(st.anchor, cps)
		if a := st.anchor; a != nil && a.Cutoff == 0 && witnessed && wseq < a.Seq {
			v.Problems = append(v.Problems, fmt.Sprintf("the log was adopted as starting after #%d, but this server saw #%d signed: history was cut off", a.Seq, wseq))
		}
		if witnessed {
			if p := witnessCut(st.anchor, wseq, whash, w.time); p != "" {
				v.Problems = append(v.Problems, p)
			}
		}
		if lateAdoption(st.anchor, s.auditAdoptedAt.Load()) {
			v.Problems = append(v.Problems, fmt.Sprintf("the log was adopted as starting after #%d long after the logs from before signing were adopted: history was cut off", st.anchor.Seq))
		}
	}
	return v
}

// fillAuditReport copies the verifier's result into rep.
func fillAuditReport(rep *auditIntegrity, v *auditchain.Verifier, st auditState) {
	rep.Intact, rep.Events, rep.HeadHash = v.OK(), v.Events, st.headHash
	rep.Problems, rep.Notes = v.Problems, v.Notes
	if rep.Problems == nil {
		rep.Problems = []string{}
	}
	if rep.Notes == nil {
		rep.Notes = []string{}
	}
	if !rep.Intact {
		rep.ProblemSeq, rep.Problem = v.FirstBad, v.Problems[0]
	}
	if rep.Events == 0 {
		rep.FirstSeq = 0
	}
	rep.SignedHead, rep.Anchor = st.signed, st.anchor
	rep.Unsigned = max(st.headSeq-seqOf(st.signed), 0)
	rep.AttestedThrough = v.Attested()
}

// legacyProblem looks for events from before the chain (seq 0) that cannot
// be: every event is chained since signing began, so one stored after the
// watermark and after the oldest chained event kept, or dated after it, was
// added outside the server. It is a best effort: such events are never
// vouched for, and one given a small free id and an early time passes.
func (s *Server) legacyProblem(ctx context.Context, tenant string, st auditState) (string, error) {
	var firstID, firstTime sql.NullInt64
	if err := s.st.DB.QueryRowContext(ctx, `SELECT id, time FROM audit_events WHERE tenant_id=? AND seq>0 ORDER BY seq LIMIT 1`, tenant).Scan(&firstID, &firstTime); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if !firstID.Valid {
		return "", nil
	}
	// Events written outside the chain by versions before signing (some
	// writes were not chained yet) are below the watermark.
	var watermark int64
	if err := s.st.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(max_row), 0) FROM audit_legacy_watermark`).Scan(&watermark); err != nil {
		return "", err
	}
	var n int64
	if err := s.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND seq=0 AND id>? AND (id>? OR time>?)`,
		tenant, watermark, firstID.Int64, firstTime.Int64).Scan(&n); err != nil {
		return "", err
	}
	if n > 0 {
		return fmt.Sprintf("%d events outside the chain were added after it began", n), nil
	}
	return "", nil
}

// pruneAudit removes each tenant's audit events older than its cutoff.
// Only a verified prefix of a chain goes: the events up to the last one
// before the first that is still to be kept, as the check read them, so
// that event times changed in the database cannot get recent history
// removed and the removal signed. A chain that does not verify is not
// pruned. Where the remaining chain starts is signed (the anchor), and the
// removal is recorded in the chain itself. Events from before the chain
// (seq 0) go by their time.
func (s *Server) pruneAudit(ctx context.Context, cut auditCutoffs) (int64, error) {
	// Sign first: a chain never signed is adopted before any of it goes.
	if _, err := s.SignAuditHeads(ctx); err != nil {
		s.log.Warn("audit chain: signing before retention", "err", err)
	}
	var total int64
	var errs []error
	// Every tenant with audit events, one index lookup each.
	for after := ""; ; {
		var tenant sql.NullString
		if err := s.st.DB.QueryRowContext(ctx, `SELECT MIN(tenant_id) FROM audit_events WHERE tenant_id > ?`, after).Scan(&tenant); err != nil {
			return total, err
		}
		if !tenant.Valid {
			break
		}
		after = tenant.String
		cutoff := cut.of(after)
		if cutoff <= 0 {
			continue
		}
		n, err := s.pruneAuditTenant(ctx, after, cutoff)
		total += n
		if err != nil {
			if ctx.Err() != nil {
				return total, err
			}
			// One tenant's trouble does not stop the others.
			s.log.Warn("audit chain: retention", "tenant", after, "err", err)
			errs = append(errs, err)
		}
	}
	return total, errors.Join(errs...)
}

func (s *Server) pruneAuditTenant(ctx context.Context, tenant string, cutoff int64) (int64, error) {
	res, err := s.st.DB.ExecContext(ctx, `DELETE FROM audit_events WHERE tenant_id=? AND seq=0 AND time<?`, tenant, cutoff)
	if err != nil {
		return 0, err
	}
	removed, _ := res.RowsAffected()
	var due int
	if err := s.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events e WHERE e.tenant_id=? AND e.seq>0 AND e.time<?
		AND e.seq>COALESCE((SELECT h.pruned_seq FROM audit_chain_heads h WHERE h.tenant_id=e.tenant_id),0) LIMIT 1`, tenant, cutoff).Scan(&due); err != nil || due == 0 {
		return removed, err
	}
	rep, err := s.verifyAuditChain(ctx, tenant, nil, cutoff)
	if err != nil {
		return removed, err
	}
	switch {
	case !rep.Intact:
		s.log.Error("audit chain: not removing expired events from a log that does not verify", "tenant", tenant, "problems", rep.Problems)
		return removed, nil
	case rep.state.signed == nil || rep.state.unsignedAnchorSeq > 0:
		return removed, nil // not signed yet; the signer adopts it first
	}
	cur := anchorSeq(rep.Anchor)
	for cur < rep.expiredThrough {
		last := min(cur+pruneBatch, rep.expiredThrough)
		hash, ok := rep.expiredHashes[last]
		if !ok {
			return removed, fmt.Errorf("audit chain: no verified hash at #%d of %s", last, tenant)
		}
		var n int64
		err = s.st.TxContext(ctx, func(tx *sql.Tx) error {
			n = 0
			if err := store.Lock(tx, "audit:"+tenant); err != nil {
				return err
			}
			var anchor int64
			if err := tx.QueryRow(`SELECT pruned_seq FROM audit_chain_heads WHERE tenant_id=?`, tenant).Scan(&anchor); err != nil {
				return err
			}
			var stored string
			if err := tx.QueryRow(`SELECT hash FROM audit_events WHERE tenant_id=? AND seq=?`, tenant, last).Scan(&stored); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if anchor != cur || stored != hash {
				return fmt.Errorf("audit chain: %s changed while it was being pruned", tenant)
			}
			res, err := tx.Exec(`DELETE FROM audit_events WHERE tenant_id=? AND seq>? AND seq<=?`, tenant, cur, last)
			if err != nil {
				return err
			}
			n, _ = res.RowsAffected()
			now := s.now().Unix()
			a := s.auditSigner.Anchor(tenant, last, hash, cutoff, now)
			if _, err := tx.Exec(`UPDATE audit_chain_heads SET pruned_seq=?,pruned_hash=?,anchor_cutoff=?,anchor_time=?,anchor_key_id=?,anchor_signature=?
				WHERE tenant_id=?`, a.Seq, a.Hash, a.Cutoff, a.Time, a.KeyID, a.Signature, tenant); err != nil {
				return err
			}
			// Checkpoints below the anchor can no longer be compared with
			// events; the newest of them is kept, as evidence of when the
			// removed events were signed.
			if _, err := tx.Exec(`DELETE FROM audit_checkpoints WHERE tenant_id=? AND seq<? AND id<>(SELECT id FROM audit_checkpoints
				WHERE tenant_id=? AND seq<? ORDER BY seq DESC, id DESC LIMIT 1)`, tenant, last, tenant, last); err != nil {
				return err
			}
			return appendAuditTx(tx, auditRecord{tenant: tenant, at: now, user: "server", action: "audit.pruned",
				target: "through=" + strconv.FormatInt(last, 10)})
		})
		removed += n
		if err != nil {
			return removed, err
		}
		cur = last
	}
	return removed, nil
}

// auditVerifyCache bounds the cost of checks, which read a whole chain: a
// few run at once, at most one per tenant (a waiting request gives up when
// its client does), and POST, which brings checkpoints an administrator
// kept, runs at most once every few seconds per tenant. It also notes the
// tenants the signer refused, which it leaves alone for a while.
type auditVerifyCache struct {
	once    sync.Once
	sem     chan struct{}
	mu      sync.Mutex
	post    map[string]time.Time
	plain   map[string]auditBucket // GET and the export
	running map[string]chan struct{}
	refused map[string]time.Time
}

// auditVerifySlots is how many checks run at once.
const auditVerifySlots = 4

// auditBucket rations an organization's plain checks (GET and the export):
// a burst of auditPlainBurst, then one every auditPlainEvery.
type auditBucket struct {
	tokens float64
	at     time.Time
}

const (
	auditPlainBurst = 30
	auditPlainEvery = 6 * time.Second
)

// takePlain spends one of tenant's plain checks, or reports that none is
// left.
func (c *auditVerifyCache) takePlain(tenant string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	b, ok := c.plain[tenant]
	if !ok {
		if len(c.plain) > 10000 {
			clear(c.plain)
		}
		b = auditBucket{tokens: auditPlainBurst, at: now}
	}
	b.tokens = min(auditPlainBurst, b.tokens+now.Sub(b.at).Seconds()/auditPlainEvery.Seconds())
	b.at = now
	if b.tokens < 1 {
		c.plain[tenant] = b
		return false
	}
	b.tokens--
	c.plain[tenant] = b
	return true
}

func (c *auditVerifyCache) init() {
	c.once.Do(func() {
		c.sem = make(chan struct{}, auditVerifySlots)
		c.post = map[string]time.Time{}
		c.plain = map[string]auditBucket{}
		c.running = map[string]chan struct{}{}
		c.refused = map[string]time.Time{}
	})
}

func (c *auditVerifyCache) refuse(tenant string) {
	c.init()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.refused) < 10000 {
		c.refused[tenant] = time.Now()
	}
}

func (c *auditVerifyCache) refusedTenants() []string {
	c.init()
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for t, at := range c.refused {
		if time.Since(at) < auditRefusedFor {
			out = append(out, t)
		} else {
			delete(c.refused, t)
		}
	}
	return out
}

func (c *auditVerifyCache) tenantSlot(tenant string) chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.running[tenant]
	if m == nil {
		if len(c.running) > 10000 {
			// Idle slots only; a held one stays with its holder.
			for t, ch := range c.running {
				if len(ch) == 0 {
					delete(c.running, t)
				}
			}
		}
		m = make(chan struct{}, 1)
		c.running[tenant] = m
	}
	return m
}

// acquire waits for a slot, giving up when ctx ends.
func acquire(ctx context.Context, slot chan struct{}) error {
	select {
	case slot <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

var errAuditBusy = errf(http.StatusTooManyRequests, codeTooManyAttempts, "The audit log was checked a moment ago. Try again in a few seconds.")

// checkOrgAudit checks tenant's chain for an administrator, with extra
// checkpoints they kept.
func (s *Server) checkOrgAudit(ctx context.Context, tenant string, extra []auditchain.Checkpoint) (auditIntegrity, error) {
	c := &s.auditVerify
	c.init()
	if extra == nil && s.cfg.AuditCheckRate >= 0 && !c.takePlain(tenant) {
		return auditIntegrity{}, errAuditBusy
	}
	if extra != nil {
		if wait := s.cfg.AuditCheckRate; wait >= 0 {
			if wait == 0 {
				wait = 10 * time.Second
			}
			c.mu.Lock()
			if time.Since(c.post[tenant]) < wait {
				c.mu.Unlock()
				return auditIntegrity{}, errAuditBusy
			}
			if len(c.post) > 10000 {
				clear(c.post)
			}
			c.post[tenant] = time.Now()
			c.mu.Unlock()
		}
	}
	// The tenant's own slot first, so that one tenant's waiting requests
	// never hold the shared slots.
	mine := c.tenantSlot(tenant)
	if err := acquire(ctx, mine); err != nil {
		return auditIntegrity{}, err
	}
	defer func() { <-mine }()
	if err := acquire(ctx, c.sem); err != nil {
		return auditIntegrity{}, err
	}
	defer func() { <-c.sem }()
	// The server's own view first, then with the kept checkpoints: a
	// failure of the first is an alarm for the operator; one that only an
	// administrator's checkpoints cause is theirs to act on, and could be
	// made up.
	rep, err := s.verifyAuditChain(ctx, tenant, nil, 0)
	if err != nil {
		return rep, err
	}
	if !rep.Intact {
		s.log.Error("audit chain: verification failed", "tenant", tenant, "problems", rep.Problems)
	}
	if len(extra) == 0 {
		return rep, nil
	}
	rep, err = s.verifyAuditChain(ctx, tenant, extra, 0)
	if err == nil && !rep.Intact {
		s.log.Warn("audit chain: does not match checkpoints an administrator kept", "tenant", tenant, "problems", rep.Problems)
	}
	return rep, err
}

func (s *Server) auditIntegrityJSON(rep auditIntegrity) J {
	b, _ := json.Marshal(rep)
	out := J{}
	json.Unmarshal(b, &out)
	out["PublicKey"], out["KeyID"] = s.AuditPublicKey(), s.auditSigner.ID
	return J{"Integrity": out}
}

// maxSavedCheckpoints bounds the checkpoints one check may bring.
const maxSavedCheckpoints = 1000

// orgAuditIntegrity serves GET /account/organization/events/integrity.
func (s *Server) orgAuditIntegrity(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.activity_log.read")
	if err != nil {
		return nil, err
	}
	rep, err := s.checkOrgAudit(c.Context(), org.id, nil)
	if err != nil {
		return nil, err
	}
	return s.auditIntegrityJSON(rep), nil
}

// checkOrgAuditIntegrity serves POST /account/organization/events/integrity:
// the chain checked against signed heads the caller kept, which it must
// still pass through.
func (s *Server) checkOrgAuditIntegrity(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.activity_log.read")
	if err != nil {
		return nil, err
	}
	var req struct{ Checkpoints []auditchain.Checkpoint }
	if err := c.body400(&req); err != nil {
		return nil, err
	}
	if len(req.Checkpoints) > maxSavedCheckpoints {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, fmt.Sprintf("At most %d checkpoints can be checked at once", maxSavedCheckpoints))
	}
	for i := range req.Checkpoints {
		cp := &req.Checkpoints[i]
		if cp.Tenant == "" {
			cp.Tenant = org.id
		}
		if len(cp.Hash) > 128 || len(cp.Signature) > 256 || len(cp.KeyID) > 64 || len(cp.Tenant) > 128 {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid checkpoint")
		}
	}
	if req.Checkpoints == nil {
		req.Checkpoints = []auditchain.Checkpoint{}
	}
	rep, err := s.checkOrgAudit(c.Context(), org.id, req.Checkpoints)
	if err != nil {
		return nil, err
	}
	return s.auditIntegrityJSON(rep), nil
}

// exportOrgEventsJSON writes the chained events in the time range as JSON
// lines, every field the hash covers included, then a line with the head:
// the signed head, the anchor and the kept checkpoints, and the key that
// signs them, so an auditor can check the chain without the server
// (`vaultdrive audit verify -file`).
func (s *Server) exportOrgEventsJSON(c *ctx, orgID string) {
	q := c.r.URL.Query()
	integrity, err := s.checkOrgAudit(c.Context(), orgID, nil)
	if err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	st := integrity.state
	where, args := ` WHERE tenant_id=? AND seq>0 AND seq<=?`, []any{orgID, st.headSeq}
	narrowed := false
	if t, ok := orgEventTime(q.Get("StartTime")); ok {
		where, args, narrowed = where+` AND time>=?`, append(args, t), true
	}
	if t, ok := orgEventTime(q.Get("EndTime")); ok {
		where, args, narrowed = where+` AND time<=?`, append(args, t), true
	}
	cps, err := auditCheckpoints(c.Context(), s.st.DB, orgID, st.headSeq)
	if err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	if cps == nil {
		cps = []auditchain.Checkpoint{}
	}
	rows, err := s.st.DB.QueryContext(c.Context(), `SELECT seq,tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id,prev_hash,hash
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
		e, err := scanAuditEvent(rows)
		if err != nil {
			s.log.Error("audit export", "err", err)
			return
		}
		enc.Encode(J{"Seq": e.Seq, "Tenant": e.Tenant, "Time": e.Time, "ActorUser": e.ActorUser, "ActorSession": e.ActorSession,
			"Action": e.Action, "EventName": orgEventName(e.Action), "Target": e.Target, "IP": e.IP, "RequestID": e.RequestID,
			"PrevHash": e.PrevHash, "Hash": e.Hash})
	}
	if err := rows.Err(); err != nil {
		s.log.Error("audit export", "err", err)
		return // no head line: the download reads as cut short
	}
	enc.Encode(J{"Head": J{"Algorithm": auditHashVersion, "Tenant": orgID, "Seq": integrity.LastSeq, "Hash": integrity.HeadHash,
		"Intact": integrity.Intact, "CheckedAt": integrity.CheckedAt, "Problem": integrity.Problem, "Narrowed": narrowed,
		"Signed": integrity.SignedHead, "Anchor": integrity.Anchor, "Checkpoints": cps,
		"PublicKey": s.AuditPublicKey(), "KeyID": s.auditSigner.ID}})
}

// AuditKeys are the public keys this server's verification trusts.
func (s *Server) AuditKeys() auditchain.Keys { return s.auditKeys }

// AuditWitness is this server's record of the heads it signed.
func (s *Server) AuditWitness() *AuditWitness { return s.auditWitness }

// AuditReport is the result of checking one tenant's audit chain.
type AuditReport = auditIntegrity

// VerifyAudit checks tenant's audit chain in st with keys, this server's
// witness (nil for none) and checkpoints kept elsewhere, for `vaultdrive
// audit verify`. adopted is when that server closed adoption
// (ReadAuditAdopted). It only reads.
func VerifyAudit(ctx context.Context, st *store.Store, keys auditchain.Keys, witness *AuditWitness, adopted int64, tenant string, extra []auditchain.Checkpoint) (AuditReport, error) {
	s := &Server{st: st, auditKeys: keys, auditWitness: witness}
	s.auditAdoptedAt.Store(adopted)
	return s.verifyAuditChain(store.System(ctx, "audit verify"), tenant, extra, 0)
}

// AuditTenants lists every tenant that has audit events or a chain.
func AuditTenants(ctx context.Context, st *store.Store) ([]string, error) {
	rows, err := st.DB.QueryContext(store.System(ctx, "audit verify"),
		`SELECT tenant_id FROM audit_chain_heads UNION SELECT DISTINCT tenant_id FROM audit_events ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
