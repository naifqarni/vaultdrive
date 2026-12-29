package store

import (
	"context"
	"errors"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/auditchain"
)

func TestAuditChain(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if _, err := GetAuditHead(ctx, q, "t1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no chain: %v", err)
	}
	if _, ok, err := NextAuditTenant(ctx, q, ""); err != nil || ok {
		t.Fatalf("no tenants: %v %v", ok, err)
	}
	for i := int64(1); i <= 4; i++ {
		seq, prev, err := OpenAuditChain(ctx, q, "t1")
		if err != nil || seq != i-1 {
			t.Fatalf("open %d: %d %v", i, seq, err)
		}
		e := auditchain.Event{Seq: i, Tenant: "t1", Time: 100 * i, ActorUser: "u", Action: "a", PrevHash: prev, Hash: "h" + string(rune('0'+i))}
		if err := AddAuditEvent(ctx, q, e); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO audit_events(tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id,seq,prev_hash,hash)
		VALUES('t2',50,'u','','old','','','',0,'',''), ('t1',50,'u','','old','','','',0,'','')`); err != nil {
		t.Fatal(err)
	}
	h, err := GetAuditHead(ctx, q, "t1")
	if err != nil || h.Seq != 4 || h.Hash != "h4" || h.Signed.Seq != 0 || h.Anchor.Seq != 0 {
		t.Fatalf("head: %+v %v", h, err)
	}
	var seen []int64
	since, until := int64(200), int64(300)
	if err := EachAuditEvent(ctx, q, AuditEventRange{Tenant: "t1", Through: 4, Since: &since, Until: &until}, func(e auditchain.Event) error {
		seen = append(seen, e.Seq)
		return nil
	}); err != nil || len(seen) != 2 || seen[0] != 2 || seen[1] != 3 {
		t.Fatalf("by time: %v %v", seen, err)
	}
	seen = nil
	if err := EachAuditEvent(ctx, q, AuditEventRange{Tenant: "t1", After: 2, ToEnd: true}, func(e auditchain.Event) error {
		seen = append(seen, e.Seq)
		if e.PrevHash != "h"+string(rune('0'+e.Seq-1)) {
			t.Errorf("event %d prev %q", e.Seq, e.PrevHash)
		}
		return nil
	}); err != nil || len(seen) != 2 || seen[1] != 4 {
		t.Fatalf("after 2: %v %v", seen, err)
	}
	if err := EachAuditEvent(ctx, q, AuditEventRange{Tenant: "t1"}, func(auditchain.Event) error {
		t.Error("an empty range picked an event")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop")
	if err := EachAuditEvent(ctx, q, AuditEventRange{Tenant: "t1", ToEnd: true}, func(auditchain.Event) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("stop: %v", err)
	}
	if hh, err := AuditEventHash(ctx, q, "t1", 3); err != nil || hh != "h3" {
		t.Fatalf("hash: %q %v", hh, err)
	}
	if hh, err := AuditEventHash(ctx, q, "t1", 9); err != nil || hh != "" {
		t.Fatalf("missing hash: %q %v", hh, err)
	}
	if n, _ := AuditLegacyCount(ctx, q, "t1"); n != 1 {
		t.Fatalf("legacy: %d", n)
	}
	if n, _ := AuditMaxSeq(ctx, q, "t1"); n != 4 {
		t.Fatalf("max: %d", n)
	}
	id, at, ok, err := FirstChainedAuditEvent(ctx, q, "t1")
	if err != nil || !ok || at != 100 {
		t.Fatalf("first: %d %d %v %v", id, at, ok, err)
	}
	if _, _, ok, _ := FirstChainedAuditEvent(ctx, q, "t2"); ok {
		t.Fatal("t2 has no chain")
	}
	if n, err := LateLegacyAuditEvents(ctx, q, "t1", 0, id, at); err != nil || n != 1 {
		t.Fatalf("late legacy: %d %v", n, err)
	}
	if w, err := AuditLegacyWatermark(ctx, q); err != nil || w != 0 {
		t.Fatalf("watermark: %d %v", w, err)
	}
	if ts, err := AuditTenants(ctx, q); err != nil || len(ts) != 2 || ts[0] != "t1" || ts[1] != "t2" {
		t.Fatalf("tenants: %v %v", ts, err)
	}
	if next, ok, _ := NextAuditTenant(ctx, q, "t1"); !ok || next != "t2" {
		t.Fatalf("next: %q %v", next, ok)
	}
	if due, err := AuditEventsDue(ctx, q, "t1", 250); err != nil || !due {
		t.Fatalf("due: %v %v", due, err)
	}
	if n, err := DeleteLegacyAuditBefore(ctx, q, "t1", 60); err != nil || n != 1 {
		t.Fatalf("legacy delete: %d %v", n, err)
	}
	for _, s := range []int64{1, 2, 3} {
		if _, err := q.ExecContext(ctx, `INSERT INTO audit_checkpoints(tenant_id,seq,hash,time,key_id,signature) VALUES('t1',?,'x',0,'k','s')`, s); err != nil {
			t.Fatal(err)
		}
	}
	n, err := PruneAuditEvents(ctx, q, "t1", 0, auditchain.Anchor{Seq: 3, Hash: "h3", Cutoff: 350, Time: 1, KeyID: "k", Signature: "sig"})
	if err != nil || n != 3 {
		t.Fatalf("prune: %d %v", n, err)
	}
	if p, err := AuditPrunedSeq(ctx, q, "t1"); err != nil || p != 3 {
		t.Fatalf("pruned seq: %d %v", p, err)
	}
	if _, err := AuditPrunedSeq(ctx, q, "t2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no head: %v", err)
	}
	if h, _ := GetAuditHead(ctx, q, "t1"); h.Anchor.Seq != 3 || h.Anchor.Signature != "sig" || h.Anchor.Cutoff != 350 {
		t.Fatalf("anchor: %+v", h.Anchor)
	}
	cps, err := AuditCheckpoints(ctx, q, "t1", 1<<62)
	if err != nil || len(cps) != 2 || cps[0].Seq != 2 || cps[1].Seq != 3 || cps[0].Tenant != "t1" {
		t.Fatalf("checkpoints kept: %+v %v", cps, err)
	}
	if cps, _ := AuditCheckpoints(ctx, q, "t1", 2); len(cps) != 1 {
		t.Fatalf("through 2: %+v", cps)
	}
	if due, _ := AuditEventsDue(ctx, q, "t1", 350); due {
		t.Fatal("pruned events still due")
	}
}
