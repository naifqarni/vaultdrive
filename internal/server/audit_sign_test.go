package server_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/auditchain"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// auditOrg is an organization with an administrator (alice), a member
// (carol) and a few audited actions, on a server whose audit signing key is
// at keyPath, with every chain signed.
type auditOrg struct {
	alice, carol *client
	st           *store.Store
	srv          *server.Server
	org, keyPath string
	clock        atomic.Int64 // Unix seconds; 0 for the real time
}

func newAuditOrg(t *testing.T, cfg server.Config) *auditOrg {
	t.Helper()
	o := &auditOrg{}
	keyPath := filepath.Join(t.TempDir(), "audit.key")
	// Retention tests move the clock days ahead; organizations' default
	// session limits (org_sessions.go) are not what these tests are about.
	if cfg.OrgSessionMaxAge == 0 && cfg.OrgSessionIdleTimeout == 0 {
		cfg.OrgSessionMaxAge, cfg.OrgSessionIdleTimeout = -1, -1
		cfg.OrgAdminMaxAge, cfg.OrgAdminIdleTimeout = -1, -1
	}
	if cfg.AuditSigningKey == "" {
		writeAuditKey(t, keyPath)
		cfg.AuditSigningKey = keyPath
	}
	if cfg.AuditCheckRate == 0 {
		cfg.AuditCheckRate = -1
	}
	cfg.Now = o.now
	alice, st, srv := newServerWith(t, cfg)
	o.alice, o.st, o.srv, o.keyPath = alice, st, srv, cfg.AuditSigningKey
	for _, name := range []string{"alice", "carol"} {
		if _, err := account.Create(st, account.Params{Name: name, Email: name + "@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	if status, res := alice.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	alice.ok("GET", "/core/v4/organizations", nil)
	if err := o.q().QueryRow(`SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='alice')`).Scan(&o.org); err != nil {
		t.Fatal(err)
	}
	o.exec(t, `INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m-carol',?,(SELECT id FROM users WHERE name='carol'),1,1,1)`, o.org)
	o.carol = alice.as("", "")
	if status, res := o.carol.login("carol", "correct horse"); status != 200 {
		t.Fatalf("login carol: %v", res)
	}
	alice.ok("PUT", "/core/v4/members/m-carol/quota", J{"MaxSpace": 1 << 19})
	alice.ok("PUT", "/core/v4/members/m-carol/quota", J{"MaxSpace": 1 << 18})
	o.sign(t)
	return o
}

func (o *auditOrg) now() time.Time {
	if s := o.clock.Load(); s != 0 {
		return time.Unix(s, 0)
	}
	return time.Now()
}

func (o *auditOrg) q() store.Q { return o.st.SystemQ("test") }

func (o *auditOrg) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := o.q().Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

// sign runs the signer once and returns how many chains it signed.
func (o *auditOrg) sign(t *testing.T) int {
	t.Helper()
	n, err := o.srv.SignAuditHeads(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// add appends an event to the organization's chain, as the server does.
func (o *auditOrg) add(t *testing.T) {
	t.Helper()
	if err := o.srv.AppendAuditAt(o.org, o.now().Unix(), "member.create"); err != nil {
		t.Fatal(err)
	}
}

func writeAuditKey(t *testing.T, path string) ed25519.PrivateKey {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(priv)
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return priv
}

func readKey(t *testing.T, path string) ed25519.PrivateKey {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := pem.Decode(b)
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return k.(ed25519.PrivateKey)
}

// check has the server check the chain against the given checkpoints.
func (o *auditOrg) check(saved ...auditchain.Checkpoint) J {
	if saved == nil {
		saved = []auditchain.Checkpoint{}
	}
	return o.alice.ok("POST", "/account/organization/events/integrity", J{"Checkpoints": saved})["Integrity"].(J)
}

// head signs and returns the signed head, as an administrator keeps it.
func (o *auditOrg) head(t *testing.T) auditchain.Checkpoint {
	t.Helper()
	o.sign(t)
	b, _ := json.Marshal(o.alice.ok("GET", "/account/organization/events/integrity", nil)["Integrity"].(J)["SignedHead"])
	var c auditchain.Checkpoint
	if err := json.Unmarshal(b, &c); err != nil || c.Seq == 0 {
		t.Fatalf("head: %s %v", b, err)
	}
	return c
}

// event inserts a chained event the way a database writer without the key
// could, hash and all.
func (o *auditOrg) event(t *testing.T, seq int64, prev, action string, at int64) auditchain.Event {
	t.Helper()
	e := auditchain.Event{Seq: seq, Tenant: o.org, Time: at, Action: action, PrevHash: prev}
	e.Hash = auditchain.EventHash(e)
	o.exec(t, `INSERT INTO audit_events(tenant_id,time,action,seq,prev_hash,hash) VALUES(?,?,?,?,?,?)`, o.org, e.Time, e.Action, e.Seq, e.PrevHash, e.Hash)
	return e
}

func (o *auditOrg) hashAt(t *testing.T, seq int64) string {
	t.Helper()
	var h string
	o.q().QueryRow(`SELECT hash FROM audit_events WHERE tenant_id=? AND seq=?`, o.org, seq).Scan(&h)
	return h
}

func problems(res J) string {
	var out []string
	for _, p := range res["Problems"].([]any) {
		out = append(out, p.(string))
	}
	return strings.Join(out, "; ")
}

func mustFail(t *testing.T, res J, want string) {
	t.Helper()
	if res["Intact"] != false || !strings.Contains(problems(res), want) {
		t.Fatalf("want a failed check naming %q, got %v", want, res)
	}
}

func mustPass(t *testing.T, res J) {
	t.Helper()
	if res["Intact"] != true || len(res["Problems"].([]any)) != 0 {
		t.Fatalf("want a clean check, got %v", res)
	}
}

func itoa(n int64) string { return fmt.Sprint(n) }

// The organization's audit log is a signed hash chain that its
// administrators can check, and download to check without the server: only
// they, and only their own.
func TestAuditIntegritySigned(t *testing.T) {
	o := newAuditOrg(t, server.Config{})
	o.alice.as("", "").refused("POST", "/account/organization/events/integrity", J{}, 401, 401)
	o.carol.refused("POST", "/account/organization/events/integrity", J{}, 403, 2011)
	o.alice.refused("POST", "/account/organization/events/integrity", "not json", 400, 2001)

	res := o.check()
	mustPass(t, res)
	last := int64(res["LastSeq"].(float64))
	if last < 3 || res["Unsigned"].(float64) != 0 || int64(res["AttestedThrough"].(float64)) != last {
		t.Fatalf("integrity: %v", res)
	}
	// The head is signed by the key the server publishes, which is the one
	// in the key file.
	head := o.head(t)
	pub, _ := base64.StdEncoding.DecodeString(res["PublicKey"].(string))
	keys, err := auditchain.ParseKeys(res["PublicKey"].(string))
	if err != nil || keys.VerifyCheckpoint(head) != nil || head.Tenant != o.org || head.Seq != last || res["KeyID"] != auditchain.KeyID(pub) {
		t.Fatalf("head %v does not verify with %v: %v", head, res["PublicKey"], err)
	}
	if _, mine, _, err := server.LoadAuditKeys("", o.keyPath, "", false); err != nil || mine[head.KeyID] == nil {
		t.Fatalf("the key file's key: %v %v", mine, err)
	}
	// An event not signed yet shows as such until the signer runs.
	o.alice.ok("PUT", "/core/v4/members/m-carol/quota", J{"MaxSpace": 1 << 17})
	if res := o.check(); res["Unsigned"].(float64) != 1 || res["Intact"] != true {
		t.Fatalf("unsigned: %v", res)
	}
	if _, err := o.srv.CheckpointAudit(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	head = o.head(t)

	// The JSON download carries the signed head, the checkpoints and the
	// key: the chain checks out offline.
	status, _, file := o.alice.callRaw("GET", "/account/organization/events/export/organization?Format=jsonl", nil, nil)
	if status != 200 {
		t.Fatalf("export: %d", status)
	}
	lines := strings.Split(strings.TrimSpace(string(file)), "\n")
	var tail struct {
		Head struct {
			Tenant, PublicKey string
			Seq               int64
			Signed            auditchain.Checkpoint
			Checkpoints       []auditchain.Checkpoint
		}
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &tail); err != nil {
		t.Fatal(err)
	}
	h := tail.Head
	if h.Tenant != o.org || h.Signed.Seq != head.Seq || len(h.Checkpoints) == 0 || h.PublicKey != res["PublicKey"] {
		t.Fatalf("head line: %s", lines[len(lines)-1])
	}
	v := &auditchain.Verifier{Tenant: o.org, Keys: keys}
	v.Start(nil, append(h.Checkpoints, h.Signed))
	for _, line := range lines[:len(lines)-1] {
		var e auditchain.Event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		v.Add(e)
	}
	v.Finish(h.Seq, "")
	if !v.OK() && (len(v.Problems) != 1 || !strings.Contains(v.Problems[0], "newest")) || v.Attested() != head.Seq {
		t.Fatalf("offline check: %v", v.Problems)
	}

	// A checkpoint of another organization proves nothing about this one.
	if _, err := account.Create(o.st, account.Params{Name: "mallory", Email: "mallory@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	mallory := o.alice.as("", "")
	if status, res := mallory.login("mallory", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	mallory.ok("GET", "/core/v4/organizations", nil)
	o.sign(t)
	theirs := mallory.ok("POST", "/account/organization/events/integrity", J{"Checkpoints": []auditchain.Checkpoint{head}})["Integrity"].(J)
	mustFail(t, theirs, "another organization")
	if strings.Contains(fmt.Sprint(theirs["SignedHead"]), o.org) {
		t.Fatalf("another organization's head: %v", theirs)
	}
}

// Whoever can write to the database but does not hold the key cannot
// change, remove, reorder or add to signed history without the check
// showing it.
func TestAuditIntegrityDetectsTampering(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		tamper     func(t *testing.T, o *auditOrg, head auditchain.Checkpoint)
	}{
		{"edited event", "was changed", func(t *testing.T, o *auditOrg, _ auditchain.Checkpoint) {
			o.exec(t, `UPDATE audit_events SET action='member.enable' WHERE tenant_id=? AND seq=2`, o.org)
		}},
		{"edited actor", "was changed", func(t *testing.T, o *auditOrg, _ auditchain.Checkpoint) {
			o.exec(t, `UPDATE audit_events SET actor_user='someone-else', client_ip='10.9.9.9' WHERE tenant_id=? AND seq=1`, o.org)
		}},
		{"edited time", "was changed", func(t *testing.T, o *auditOrg, _ auditchain.Checkpoint) {
			o.exec(t, `UPDATE audit_events SET time=time-86400 WHERE tenant_id=? AND seq=1`, o.org)
		}},
		{"deleted event", "missing", func(t *testing.T, o *auditOrg, _ auditchain.Checkpoint) {
			o.exec(t, `DELETE FROM audit_events WHERE tenant_id=? AND seq=2`, o.org)
		}},
		{"deleted newest event", "removed from the end", func(t *testing.T, o *auditOrg, h auditchain.Checkpoint) {
			o.exec(t, `DELETE FROM audit_events WHERE tenant_id=? AND seq=?`, o.org, h.Seq)
		}},
		{"deleted newest event and moved the head back", "covers event", func(t *testing.T, o *auditOrg, h auditchain.Checkpoint) {
			o.exec(t, `DELETE FROM audit_events WHERE tenant_id=? AND seq=?`, o.org, h.Seq)
			o.exec(t, `UPDATE audit_chain_heads SET seq=seq-1, hash=? WHERE tenant_id=?`, o.hashAt(t, h.Seq-1), o.org)
		}},
		{"swapped events", "was changed", func(t *testing.T, o *auditOrg, _ auditchain.Checkpoint) {
			o.exec(t, `UPDATE audit_events SET seq=-seq WHERE tenant_id=? AND seq IN (1,2)`, o.org)
			o.exec(t, `UPDATE audit_events SET seq=CASE seq WHEN -1 THEN 2 ELSE 1 END WHERE tenant_id=? AND seq<0`, o.org)
		}},
		{"event made to look older than the chain", "missing", func(t *testing.T, o *auditOrg, _ auditchain.Checkpoint) {
			o.exec(t, `UPDATE audit_events SET seq=0, prev_hash='', hash='' WHERE tenant_id=? AND seq=2`, o.org)
		}},
		{"inserted event", "out of order", func(t *testing.T, o *auditOrg, _ auditchain.Checkpoint) {
			var prev string
			o.q().QueryRow(`SELECT prev_hash FROM audit_events WHERE tenant_id=? AND seq=2`, o.org).Scan(&prev)
			o.event(t, 2, prev, "member.delete", 1)
		}},
		{"history rewritten without the key", "differs from a checkpoint", func(t *testing.T, o *auditOrg, _ auditchain.Checkpoint) {
			// Change the first event and recompute every hash after it,
			// and the head: everything links, but the signed head does not
			// match.
			o.exec(t, `UPDATE audit_events SET target='id=forged' WHERE tenant_id=? AND seq=1`, o.org)
			rechain(t, o, nil)
		}},
		{"history rewritten and the signed head removed", "rolled back", func(t *testing.T, o *auditOrg, _ auditchain.Checkpoint) {
			o.exec(t, `UPDATE audit_events SET target='id=forged' WHERE tenant_id=? AND seq=1`, o.org)
			o.exec(t, `DELETE FROM audit_checkpoints WHERE tenant_id=?`, o.org)
			o.exec(t, `UPDATE audit_chain_heads SET signed_seq=0, signed_hash='', signed_time=0, key_id='', signature='' WHERE tenant_id=?`, o.org)
			rechain(t, o, nil)
		}},
		{"head signed by another key", "does not trust", func(t *testing.T, o *auditOrg, _ auditchain.Checkpoint) {
			_, other, _ := ed25519.GenerateKey(rand.Reader)
			o.exec(t, `UPDATE audit_events SET target='id=forged' WHERE tenant_id=? AND seq=1`, o.org)
			o.exec(t, `DELETE FROM audit_checkpoints WHERE tenant_id=?`, o.org)
			rechain(t, o, auditchain.NewSigner(other))
		}},
		{"head written ahead", "removed from the end", func(t *testing.T, o *auditOrg, _ auditchain.Checkpoint) {
			o.exec(t, `UPDATE audit_chain_heads SET seq=seq+1 WHERE tenant_id=?`, o.org)
		}},
		{"event beyond the head", "stored beyond", func(t *testing.T, o *auditOrg, h auditchain.Checkpoint) {
			o.event(t, h.Seq+1, h.Hash, "member.delete", 1)
		}},
		{"forged retention anchor", "removed by retention", func(t *testing.T, o *auditOrg, _ auditchain.Checkpoint) {
			hash := o.hashAt(t, 2)
			o.exec(t, `DELETE FROM audit_events WHERE tenant_id=? AND seq<=2`, o.org)
			o.exec(t, `UPDATE audit_chain_heads SET pruned_seq=2, pruned_hash=?, anchor_key_id=key_id, anchor_signature=signature WHERE tenant_id=?`, hash, o.org)
		}},
		{"unsigned retention anchor", "removed by retention", func(t *testing.T, o *auditOrg, _ auditchain.Checkpoint) {
			hash := o.hashAt(t, 2)
			o.exec(t, `DELETE FROM audit_events WHERE tenant_id=? AND seq<=2`, o.org)
			o.exec(t, `UPDATE audit_chain_heads SET pruned_seq=2, pruned_hash=? WHERE tenant_id=?`, hash, o.org)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := newAuditOrg(t, server.Config{})
			head := o.head(t)
			if _, err := o.srv.CheckpointAudit(context.Background(), 0); err != nil {
				t.Fatal(err)
			}
			mustPass(t, o.check(head))
			tc.tamper(t, o, head)
			// The server's own check finds it, and so does a check against
			// the head the administrator kept.
			mustFail(t, o.check(), tc.want)
			mustFail(t, o.check(head), "")
		})
	}
}

// rechain recomputes every hash of the organization's chain from the
// stored fields, and the head, signed with signer when one is given.
func rechain(t *testing.T, o *auditOrg, signer *auditchain.Signer) {
	t.Helper()
	rows, err := o.q().Query(`SELECT seq,tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id FROM audit_events WHERE tenant_id=? AND seq>0 ORDER BY seq`, o.org)
	if err != nil {
		t.Fatal(err)
	}
	var evs []auditchain.Event
	for rows.Next() {
		var e auditchain.Event
		rows.Scan(&e.Seq, &e.Tenant, &e.Time, &e.ActorUser, &e.ActorSession, &e.Action, &e.Target, &e.IP, &e.RequestID)
		evs = append(evs, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	prev := auditchain.Genesis
	for _, e := range evs {
		e.PrevHash = prev
		e.Hash = auditchain.EventHash(e)
		o.exec(t, `UPDATE audit_events SET prev_hash=?, hash=? WHERE tenant_id=? AND seq=?`, e.PrevHash, e.Hash, o.org, e.Seq)
		prev = e.Hash
	}
	o.exec(t, `UPDATE audit_chain_heads SET hash=? WHERE tenant_id=?`, prev, o.org)
	if signer != nil {
		c := signer.Checkpoint(o.org, evs[len(evs)-1].Seq, prev, time.Now().Unix())
		o.exec(t, `UPDATE audit_chain_heads SET signed_seq=?, signed_hash=?, signed_time=?, key_id=?, signature=? WHERE tenant_id=?`, c.Seq, c.Hash, c.Time, c.KeyID, c.Signature, o.org)
	}
}

// The operator holds the key and can rewrite and re-sign the whole chain;
// the running server's own record catches it, and after a restart without
// that record, the checkpoint an administrator kept still does.
func TestAuditIntegrityKeptCheckpointCatchesTheOperator(t *testing.T) {
	o := newAuditOrg(t, server.Config{})
	kept := o.head(t)
	o.exec(t, `UPDATE audit_events SET target='id=forged' WHERE tenant_id=? AND seq=1`, o.org)
	o.exec(t, `DELETE FROM audit_checkpoints WHERE tenant_id=?`, o.org)
	rechain(t, o, auditchain.NewSigner(readKey(t, o.keyPath)))
	mustFail(t, o.check(), "this server's own record")

	fresh, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), AuditSigningKey: o.keyPath}), o.st)
	if err != nil {
		t.Fatal(err)
	}
	if ok, problems, err := fresh.CheckAudit(o.org); err != nil || !ok {
		t.Fatalf("rewritten and re-signed: %v %v", problems, err)
	}
	if ok, problems, err := fresh.CheckAudit(o.org, kept); err != nil || ok || !strings.Contains(strings.Join(problems, ";"), "disagree") {
		t.Fatalf("against the kept checkpoint: %v %v", problems, err)
	}

	// Too many checkpoints at once, or a malformed one, is refused.
	many := make([]auditchain.Checkpoint, 1001)
	o.alice.refused("POST", "/account/organization/events/integrity", J{"Checkpoints": many}, 422, 2001)
	o.alice.refused("POST", "/account/organization/events/integrity", J{"Checkpoints": []J{{"Hash": strings.Repeat("a", 200)}}}, 422, 2001)
}

// Heads are signed as chains grow, checkpoints are kept at the interval,
// and a forged head is not kept as one.
func TestAuditIntegritySignAndCheckpoints(t *testing.T) {
	o := newAuditOrg(t, server.Config{})
	ctx := context.Background()
	if n := o.sign(t); n != 0 {
		t.Fatalf("signed again: %d", n)
	}
	if n, err := o.srv.CheckpointAudit(ctx, time.Hour); err != nil || n == 0 {
		t.Fatalf("first checkpoints: %d %v", n, err)
	}
	o.add(t)
	if n := o.sign(t); n != 1 {
		t.Fatalf("signed %d", n)
	}
	if n, _ := o.srv.CheckpointAudit(ctx, time.Hour); n != 0 {
		t.Fatalf("a checkpoint before the interval: %d", n)
	}
	if n, _ := o.srv.CheckpointAudit(ctx, 0); n == 0 {
		t.Fatal("no checkpoint after the interval")
	}
	if n, _ := o.srv.CheckpointAudit(ctx, 0); n != 0 {
		t.Fatalf("a checkpoint without new events: %d", n)
	}
	o.add(t)
	o.sign(t)
	o.exec(t, `UPDATE audit_chain_heads SET signed_hash='forged' WHERE tenant_id=?`, o.org)
	if n, _ := o.srv.CheckpointAudit(ctx, 0); n != 0 {
		t.Fatal("a forged head was kept as a checkpoint")
	}
}

// Retention removes only whole prefixes of a chain and signs where the rest
// starts; the removal is itself in the chain.
func TestAuditIntegrityRetention(t *testing.T) {
	o := newAuditOrg(t, server.Config{AuditRetention: 24 * time.Hour})
	ctx := context.Background()
	var old int64
	o.q().QueryRow(`SELECT seq FROM audit_chain_heads WHERE tenant_id=?`, o.org).Scan(&old)
	o.srv.CheckpointAudit(ctx, 0)
	// Two days on, two new events are still to be kept.
	now := time.Now().Add(48 * time.Hour)
	o.clock.Store(now.Unix())
	o.add(t)
	o.add(t)
	o.sign(t)
	if _, _, err := o.srv.PruneLogs(ctx); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, o.st, `SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND seq<=?`, o.org, old); n != 0 {
		t.Fatalf("%d old events left", n)
	}
	o.sign(t)
	res := o.check()
	mustPass(t, res)
	anchor := res["Anchor"].(J)
	if int64(anchor["Seq"].(float64)) != old || int64(anchor["Cutoff"].(float64)) != now.Add(-24*time.Hour).Unix() || int64(res["FirstSeq"].(float64)) != old+1 {
		t.Fatalf("anchor: %v", res)
	}
	var target string
	o.q().QueryRow(`SELECT target FROM audit_events WHERE tenant_id=? AND action='audit.pruned'`, o.org).Scan(&target)
	if target != "through="+itoa(old) {
		t.Fatalf("the removal is not in the chain: %q", target)
	}
	list := o.alice.ok("GET", "/account/organization/events/organization?EventTypes[]=audit.pruned", nil)["Items"].([]any)
	if len(list) != 1 || list[0].(J)["EventTypeName"] != "Old events removed by retention" {
		t.Fatalf("listed: %v", list)
	}
	// One checkpoint below the cut is kept, as evidence of when.
	if n := countRows(t, o.st, `SELECT COUNT(*) FROM audit_checkpoints WHERE tenant_id=? AND seq<=?`, o.org, old); n != 1 {
		t.Fatalf("%d old checkpoints", n)
	}
	if n, _, _ := o.srv.PruneLogs(ctx); n != 0 {
		t.Fatalf("pruned again: %d", n)
	}
	// Moving the anchor without the key shows.
	o.exec(t, `UPDATE audit_chain_heads SET anchor_cutoff=anchor_cutoff+86400 WHERE tenant_id=?`, o.org)
	mustFail(t, o.check(), "removed by retention")

	// Keeping events forever prunes nothing.
	_, st2, srv2 := newServerWith(t, server.Config{AuditRetention: -1})
	srv2.AppendAuditAt("t", 1, "x")
	if n, _, err := srv2.PruneLogs(ctx); n != 0 || err != nil {
		t.Fatalf("pruned with retention off: %d %v", n, err)
	}
	_ = st2
}

// Changing event times so that retention removes recent history does not
// work: the pruner checks the chain first.
func TestAuditIntegrityBackdatedRetention(t *testing.T) {
	o := newAuditOrg(t, server.Config{AuditRetention: 24 * time.Hour})
	kept := o.head(t)
	o.exec(t, `UPDATE audit_events SET time=1 WHERE tenant_id=?`, o.org)
	o.srv.PruneLogs(context.Background())
	if n := countRows(t, o.st, `SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND seq<=?`, o.org, kept.Seq); int64(n) != kept.Seq {
		t.Fatalf("%d of %d events left after backdating", n, kept.Seq)
	}
	mustFail(t, o.check(kept), "was changed")
}

// Changing event times after the pruner verified the chain (here by a
// trigger that fires on its first delete) gets nothing more removed: what
// is expired, and the hashes the anchor signs, come from the verified read.
func TestAuditIntegrityRetentionUsesVerifiedTimes(t *testing.T) {
	o := newAuditOrg(t, server.Config{AuditRetention: 24 * time.Hour})
	ctx := context.Background()
	if !strings.HasPrefix(o.dataDirOrEmpty(), "/") {
		t.Skip("SQLite trigger syntax")
	}
	var old int64
	o.q().QueryRow(`SELECT seq FROM audit_chain_heads WHERE tenant_id=?`, o.org).Scan(&old)
	o.clock.Store(time.Now().Add(48 * time.Hour).Unix())
	o.add(t)
	o.add(t)
	kept := o.head(t)
	o.exec(t, `CREATE TRIGGER backdate AFTER DELETE ON audit_events BEGIN UPDATE audit_events SET time=1 WHERE tenant_id=OLD.tenant_id AND seq>0; END`)
	o.srv.PruneLogs(ctx)
	o.exec(t, `DROP TRIGGER backdate`)
	recent := `SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND seq>? AND seq<=?`
	if n := countRows(t, o.st, recent, o.org, old, kept.Seq); n != 2 {
		t.Fatalf("%d of the 2 recent events left", n)
	}
	o.srv.PruneLogs(ctx)
	if n := countRows(t, o.st, recent, o.org, old, kept.Seq); n != 2 {
		t.Fatalf("second run: %d of the 2 recent events left", n)
	}
	mustFail(t, o.check(kept), "was changed")
}

func (o *auditOrg) dataDirOrEmpty() string {
	var file string
	o.q().QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&file)
	return file
}

func (o *auditOrg) dataDir(t *testing.T) string {
	t.Helper()
	file := o.dataDirOrEmpty()
	if file == "" {
		t.Skip("needs the SQLite data directory")
	}
	return filepath.Dir(file)
}

// The signing key is made on first start, kept private, read back on the
// next, and a bad key file stops the server rather than signing with a new
// key.
func TestAuditSigningKeyFile(t *testing.T) {
	dir := t.TempDir()
	if _, _, _, err := server.LoadAuditKeys(dir, "", "", false); err == nil {
		t.Fatal("a key made up without create")
	}
	s1, _, created, err := server.LoadAuditKeys(dir, "", "", true)
	if err != nil || !created {
		t.Fatal(err, created)
	}
	fi, err := os.Stat(filepath.Join(dir, "audit-signing.key"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", fi, err)
	}
	s2, _, created, err := server.LoadAuditKeys(dir, "", "", true)
	if err != nil || s2.ID != s1.ID || created {
		t.Fatalf("key read back: %v %v", s2, err)
	}
	if _, _, _, err := server.LoadAuditKeys(dir, filepath.Join(dir, "missing.key"), "", true); err == nil {
		t.Fatal("a named key file that is missing is not made up")
	}
	bad := filepath.Join(dir, "bad.key")
	os.WriteFile(bad, []byte("not a key"), 0o600)
	if _, _, _, err := server.LoadAuditKeys(dir, bad, "", true); err == nil {
		t.Fatal("bad key file accepted")
	}
	if _, _, _, err := server.LoadAuditKeys(dir, "", "not base64!", true); err == nil {
		t.Fatal("bad trusted key accepted")
	}
	if _, _, _, err := server.LoadAuditKeys("", "", "", true); err == nil {
		t.Fatal("a key file in the working directory")
	}
	other := base64.StdEncoding.EncodeToString(make([]byte, ed25519.PublicKeySize))
	if _, keys, _, err := server.LoadAuditKeys(dir, "", other, true); err != nil || len(keys) != 2 {
		t.Fatalf("trusted keys: %v %v", keys, err)
	}
}

// A server that would have to make a new key while the database holds
// chains signed with another refuses to start, unless told to.
func TestAuditNewKeyOverSignedChains(t *testing.T) {
	dir := t.TempDir()
	st := openTestStore(t, dir)
	srv, err := server.New(testConfig(t, server.Config{DataDir: dir}), st)
	if err != nil {
		t.Fatal(err)
	}
	srv.AppendAuditAt("t", 1, "x")
	if n, err := srv.SignAuditHeads(context.Background()); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	os.Remove(filepath.Join(dir, "audit-signing.key"))
	if _, err := server.New(testConfig(t, server.Config{DataDir: dir}), st); err == nil || !strings.Contains(err.Error(), "VAULTDRIVE_AUDIT_ACCEPT_NEW_KEY") {
		t.Fatalf("started with a new key: %v", err)
	}
	srv2, err := server.New(testConfig(t, server.Config{DataDir: dir, AuditAcceptNewKey: true}), st)
	if err != nil {
		t.Fatal(err)
	}
	// The old chain no longer verifies with the new key alone, and the new
	// key does not sign on top of it.
	if ok, problems, err := srv2.CheckAudit("t"); err != nil || ok || !strings.Contains(strings.Join(problems, ";"), "does not trust") {
		t.Fatalf("old chain, new key: %v %v", problems, err)
	}
	srv2.AppendAuditAt("t", 2, "x")
	if n, _ := srv2.SignAuditHeads(context.Background()); n != 0 {
		t.Fatal("signed on top of a head it cannot verify")
	}
}

// Rolling the signed head back to an older one, and dropping the events
// after it, is caught by the server's own record of what it signed; the
// signer will not extend the rolled-back chain.
func TestAuditIntegrityRollback(t *testing.T) {
	o := newAuditOrg(t, server.Config{})
	old := o.head(t)
	o.add(t)
	o.sign(t)
	o.add(t)
	o.sign(t)
	o.exec(t, `DELETE FROM audit_events WHERE tenant_id=? AND seq>?`, o.org, old.Seq)
	o.exec(t, `UPDATE audit_chain_heads SET seq=?, hash=?, signed_seq=?, signed_hash=?, signed_time=?, key_id=?, signature=? WHERE tenant_id=?`,
		old.Seq, old.Hash, old.Seq, old.Hash, old.Time, old.KeyID, old.Signature, o.org)
	mustFail(t, o.check(old), "rolled back")
	o.add(t)
	if n := o.sign(t); n != 0 {
		t.Fatal("signed on top of a rolled-back chain")
	}
	if res := o.check(); res["Unsigned"].(float64) != 1 {
		t.Fatalf("unsigned: %v", res)
	}
	w, err := server.OpenAuditWitness(filepath.Join(o.dataDir(t), "audit-witness.log"), false)
	if err != nil {
		t.Fatal(err)
	}
	if seq, _, ok := w.Head(o.org); !ok || seq != old.Seq+2 {
		t.Fatalf("witness: %d %v", seq, ok)
	}
}

// Checks against kept checkpoints are rate-limited per organization.
func TestAuditIntegrityCheckRate(t *testing.T) {
	o := newAuditOrg(t, server.Config{AuditCheckRate: time.Hour})
	o.check()
	o.alice.refused("POST", "/account/organization/events/integrity", J{"Checkpoints": []J{}}, 429, 2028)
	// The plain check is not.
	o.alice.ok("GET", "/account/organization/events/integrity", nil)
}

// Checks running while events are written and signed never see a clean
// chain as broken.
func TestAuditIntegrityConcurrentChecks(t *testing.T) {
	o := newAuditOrg(t, server.Config{})
	ctx := context.Background()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 100 {
			o.srv.AppendAuditAt(o.org, time.Now().Unix(), "x")
			o.srv.SignAuditHeads(ctx)
		}
	}()
	for {
		if ok, problems, err := o.srv.CheckAudit(o.org); err != nil || !ok {
			t.Fatalf("check during signing: %v %v", problems, err)
		}
		select {
		case <-done:
			return
		default:
		}
	}
}

// Servers sharing a database each keep their own witness: a chain rolled
// back to a head one of them signed, and extended by another, no longer
// passes through what the first signed.
func TestAuditIntegrityTwoServers(t *testing.T) {
	o := newAuditOrg(t, server.Config{})
	ctx := context.Background()
	b, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), AuditSigningKey: o.keyPath}), o.st)
	if err != nil {
		t.Fatal(err)
	}
	o.add(t)
	b.SignAuditHeads(ctx) // B signs one more
	var bSeq int64
	o.q().QueryRow(`SELECT seq FROM audit_chain_heads WHERE tenant_id=?`, o.org).Scan(&bSeq)
	o.add(t)
	b.SignAuditHeads(ctx)
	// Roll back to B's first head with the key, and let A (whose witness
	// is behind) extend it.
	c := auditchain.NewSigner(readKey(t, o.keyPath)).Checkpoint(o.org, bSeq, o.hashAt(t, bSeq), time.Now().Unix())
	o.exec(t, `DELETE FROM audit_events WHERE tenant_id=? AND seq>?`, o.org, bSeq)
	o.exec(t, `UPDATE audit_chain_heads SET seq=?,hash=?,signed_seq=?,signed_hash=?,signed_time=?,key_id=?,signature=? WHERE tenant_id=?`,
		c.Seq, c.Hash, c.Seq, c.Hash, c.Time, c.KeyID, c.Signature, o.org)
	o.srv.AppendAuditAt(o.org, time.Now().Unix(), "member.delete") // not the event B signed
	if n := o.sign(t); n != 1 {
		t.Fatalf("A signed %d", n)
	}
	// B refuses to extend the fork, and its check shows it.
	o.add(t)
	if n, _ := b.SignAuditHeads(ctx); n != 0 {
		t.Fatal("B extended a chain that no longer passes through what it signed")
	}
	if ok, problems, err := b.CheckAudit(o.org); err != nil || ok || !strings.Contains(strings.Join(problems, ";"), "rewritten") {
		t.Fatalf("B's check: %v %v", problems, err)
	}
	// A server with another key cannot join the database.
	other := filepath.Join(t.TempDir(), "other.key")
	writeAuditKey(t, other)
	if _, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), AuditSigningKey: other}), o.st); err == nil || !strings.Contains(err.Error(), "not the key") {
		t.Fatalf("another key: %v", err)
	}
}

// After a legitimate rollback (a restored backup), the operator accepts it
// for one organization; the acceptance is in that organization's log.
func TestAuditIntegrityAcceptRollback(t *testing.T) {
	o := newAuditOrg(t, server.Config{})
	dir := o.dataDir(t)
	old := o.head(t)
	o.add(t)
	o.sign(t)
	// "Restore" the database as it was at old.
	o.exec(t, `DELETE FROM audit_events WHERE tenant_id=? AND seq>?`, o.org, old.Seq)
	o.exec(t, `UPDATE audit_chain_heads SET seq=?, hash=?, signed_seq=?, signed_hash=?, signed_time=?, key_id=?, signature=? WHERE tenant_id=?`,
		old.Seq, old.Hash, old.Seq, old.Hash, old.Time, old.KeyID, old.Signature, o.org)
	setting := seenSigned(t, o.srv, o.org)
	restarted, err := server.New(testConfig(t, server.Config{DataDir: dir, AuditSigningKey: o.keyPath, AuditAcceptRollback: " , " + setting + ",nobody:0:000000000000"}), o.st)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := restarted.SignAuditHeads(context.Background()); n != 1 || err != nil {
		t.Fatalf("signed %d: %v", n, err)
	}
	if ok, problems, err := restarted.CheckAudit(o.org); err != nil || !ok {
		t.Fatalf("after accepting: %v %v", problems, err)
	}
	var target string
	o.q().QueryRow(`SELECT target FROM audit_events WHERE tenant_id=? AND action='audit.rollback_accepted'`, o.org).Scan(&target)
	if target != fmt.Sprintf("signed=%d,stored=%d", old.Seq+1, old.Seq) {
		t.Fatalf("recorded: %q", target)
	}
	// Starting again with the same setting accepts nothing more, a setting
	// naming another end accepts nothing, and one without the seq stops
	// the server.
	for _, setting := range []string{setting, o.org + ":" + itoa(old.Seq+7) + ":000000000000"} {
		if _, err := server.New(testConfig(t, server.Config{DataDir: dir, AuditSigningKey: o.keyPath, AuditAcceptRollback: setting}), o.st); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := server.New(testConfig(t, server.Config{DataDir: dir, AuditSigningKey: o.keyPath, AuditAcceptRollback: o.org + ":" + itoa(old.Seq) + ":abc"}), o.st); err == nil {
		t.Fatal("a setting without the signed seq")
	}
	if n := countRows(t, o.st, `SELECT COUNT(*) FROM audit_events WHERE action='audit.rollback_accepted'`); n != 1 {
		t.Fatalf("%d acceptances", n)
	}
}

// Accepting a rollback after which the chain was started again by another
// server, or after which the organization has no chain at all.
func TestAuditIntegrityAcceptRollbackCases(t *testing.T) {
	o := newAuditOrg(t, server.Config{})
	ctx := context.Background()
	dir := o.dataDir(t)
	o.srv.AppendAuditAt("lost", 1, "x")
	o.sign(t)
	o.exec(t, `DELETE FROM audit_events WHERE tenant_id='lost'`)
	o.exec(t, `DELETE FROM audit_chain_heads WHERE tenant_id='lost'`)
	w, _, _ := o.srv.AuditWitness().Head(o.org)
	setting := seenSigned(t, o.srv, o.org) + "," + seenSigned(t, o.srv, "lost")
	o.exec(t, `DELETE FROM audit_events WHERE tenant_id=?`, o.org)
	o.exec(t, `DELETE FROM audit_chain_heads WHERE tenant_id=?`, o.org)
	other, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), AuditSigningKey: o.keyPath}), o.st)
	if err != nil {
		t.Fatal(err)
	}
	for range w + 2 {
		o.add(t)
	}
	other.SignAuditHeads(ctx)
	restarted, err := server.New(testConfig(t, server.Config{DataDir: dir, AuditSigningKey: o.keyPath, AuditAcceptRollback: setting}), o.st)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := restarted.SignAuditHeads(ctx); n != 2 {
		t.Fatalf("signed %d", n)
	}
	for _, tenant := range []string{o.org, "lost"} {
		if ok, problems, err := restarted.CheckAudit(tenant); err != nil || !ok {
			t.Fatalf("%s: %v %v", tenant, problems, err)
		}
	}
}

// A chain the signer refuses is left alone for a while, other chains are
// still signed, old events from before the chain go with retention, and a
// torn witness line does not count.
func TestAuditIntegrityRefusedChain(t *testing.T) {
	o := newAuditOrg(t, server.Config{AuditRetention: 24 * time.Hour})
	ctx := context.Background()
	o.exec(t, `UPDATE audit_chain_heads SET signature='AAAA' WHERE tenant_id=?`, o.org)
	o.exec(t, `INSERT INTO audit_events(tenant_id,time,action) VALUES(?,1,'old')`, o.org)
	o.add(t)
	if n := o.sign(t); n != 0 {
		t.Fatal("signed onto a forged head")
	}
	o.srv.AppendAuditAt("elsewhere", time.Now().Unix(), "x")
	if n := o.sign(t); n != 1 {
		t.Fatalf("other tenant: signed %d", n)
	}
	if _, _, err := o.srv.PruneLogs(ctx); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, o.st, `SELECT COUNT(*) FROM audit_events WHERE action='old'`); n != 0 {
		t.Fatalf("old legacy events: %d", n)
	}

	path := filepath.Join(t.TempDir(), "w.log")
	os.WriteFile(path, []byte("t 3 "+strings.Repeat("a", 64)+"\nt 9 ab\nu -1 "+strings.Repeat("b", 64)+"\nt x "+strings.Repeat("c", 64)+"\n"), 0o600)
	w, err := server.OpenAuditWitness(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if seq, _, _ := w.Head("t"); seq != 3 || len(w.Tenants()) != 1 {
		t.Fatalf("witness: %d %v", seq, w.Tenants())
	}
	if r, err := server.OpenAuditWitness(path, false); err != nil || len(r.Tenants()) != 1 {
		t.Fatalf("compacted: %v %v", r.Tenants(), err)
	}
}

// A chain written before signing existed, with events removed by the
// retention of that time, is adopted: verified and signed whole, anchor
// included. Its old events then go with retention without the check ever
// calling that history cut off.
func TestAuditIntegrityUpgrade(t *testing.T) {
	o := newAuditOrg(t, server.Config{AuditRetention: 24 * time.Hour})
	ctx := context.Background()
	base := time.Now()
	for i := range 4 {
		o.srv.AppendAuditAt("up", base.Add(-30*24*time.Hour).Unix()+int64(i), "legacy")
	}
	// The retention of before removed the first event, unsigned.
	var h1 string
	o.q().QueryRow(`SELECT hash FROM audit_events WHERE tenant_id='up' AND seq=1`).Scan(&h1)
	o.exec(t, `DELETE FROM audit_events WHERE tenant_id='up' AND seq=1`)
	o.exec(t, `UPDATE audit_chain_heads SET pruned_seq=1, pruned_hash=? WHERE tenant_id='up'`, h1)
	o.exec(t, `UPDATE audit_chain_heads SET signed_seq=0, signed_hash='', signed_time=0, key_id='', signature='' WHERE tenant_id='up'`)
	// This server went through every chain already: an unsigned start
	// that turns up now was not left by an upgrade.
	if ok, _, _ := o.srv.CheckAudit("up"); ok {
		t.Fatal("an unsigned start after the adoption passed")
	}
	if n := o.sign(t); n != 0 {
		t.Fatalf("adopted %d after the adoption", n)
	}
	// A server told to adopt (as for a database restored from before the
	// upgrade) adopts it.
	srv, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), AuditSigningKey: o.keyPath, Now: o.now, AuditRetention: 24 * time.Hour, AuditAdopt: true}), o.st)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := srv.SignAuditHeads(ctx); n != 1 || err != nil {
		t.Fatalf("adopted %d: %v", n, err)
	}
	o.srv = srv
	o.srv.CheckpointAudit(ctx, 0)
	for _, days := range []int{0, 2, 40} {
		o.clock.Store(base.Add(time.Duration(days) * 24 * time.Hour).Unix())
		if _, _, err := o.srv.PruneLogs(ctx); err != nil {
			t.Fatal(err)
		}
		o.sign(t)
		if ok, problems, err := o.srv.CheckAudit("up"); err != nil || !ok {
			t.Fatalf("day %d: %v %v", days, problems, err)
		}
	}
	if n := countRows(t, o.st, `SELECT COUNT(*) FROM audit_events WHERE tenant_id='up' AND action='legacy'`); n != 0 {
		t.Fatalf("%d legacy events left", n)
	}
}

// Erasing a signed log and leaving an unsigned start in its place, as if
// retention from before signing had removed it, is caught: by the server
// that saw it signed, by another server sharing the database (which saw the
// signed head too and will not adopt it), and by a signed head kept
// elsewhere, even on a server with no record at all.
func TestAuditIntegrityUnsignedStartAfterSigning(t *testing.T) {
	o := newAuditOrg(t, server.Config{})
	ctx := context.Background()
	b, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), AuditSigningKey: o.keyPath}), o.st)
	if err != nil {
		t.Fatal(err)
	}
	kept := o.head(t)
	o.srv.CheckpointAudit(ctx, 0)
	b.SignAuditHeads(ctx) // B sees the signed head
	o.exec(t, `DELETE FROM audit_events WHERE tenant_id=?`, o.org)
	o.exec(t, `DELETE FROM audit_checkpoints WHERE tenant_id=?`, o.org)
	o.exec(t, `UPDATE audit_chain_heads SET pruned_seq=?, pruned_hash=?, anchor_cutoff=0, anchor_time=0, anchor_key_id='', anchor_signature='',
		signed_seq=0, signed_hash='', signed_time=0, key_id='', signature='' WHERE tenant_id=?`, kept.Seq, kept.Hash, o.org)
	mustFail(t, o.check(), "cut off")
	if n, _ := b.SignAuditHeads(ctx); n != 0 {
		t.Fatal("B adopted an erased log")
	}
	if ok, problems, _ := b.CheckAudit(o.org); ok || !strings.Contains(strings.Join(problems, ";"), "cut off") {
		t.Fatalf("B's check: %v", problems)
	}
	fresh, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), AuditSigningKey: o.keyPath}), o.st)
	if err != nil {
		t.Fatal(err)
	}
	if ok, problems, _ := fresh.CheckAudit(o.org, kept); ok || !strings.Contains(strings.Join(problems, ";"), "cut off") {
		t.Fatalf("against the kept head: %v", problems)
	}
}

// An older signed head copied back over the chain, with the events after
// it rewritten, is refused by every server that saw the newer one signed.
func TestAuditIntegrityOlderSignedHeadReplayed(t *testing.T) {
	o := newAuditOrg(t, server.Config{})
	ctx := context.Background()
	b, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), AuditSigningKey: o.keyPath}), o.st)
	if err != nil {
		t.Fatal(err)
	}
	old := o.head(t)
	o.add(t)
	o.sign(t)
	b.SignAuditHeads(ctx) // B sees the newer head, which A signed
	o.exec(t, `DELETE FROM audit_events WHERE tenant_id=? AND seq>?`, o.org, old.Seq)
	o.exec(t, `UPDATE audit_chain_heads SET seq=?, hash=?, signed_seq=?, signed_hash=?, signed_time=?, key_id=?, signature=? WHERE tenant_id=?`,
		old.Seq, old.Hash, old.Seq, old.Hash, old.Time, old.KeyID, old.Signature, o.org)
	if err := o.srv.AppendAuditAt(o.org, 1, "member.delete"); err != nil {
		t.Fatal(err)
	}
	if n, _ := b.SignAuditHeads(ctx); n != 0 {
		t.Fatal("B signed over a replayed head")
	}
	if ok, problems, _ := b.CheckAudit(o.org); ok || !strings.Contains(strings.Join(problems, ";"), "rolled back") {
		t.Fatalf("B's check: %v", problems)
	}
}

// A checkpoint kept beyond where the stored log now ends shows the cut,
// even on a server with no record of its own.
func TestAuditIntegrityCheckpointBeyondHead(t *testing.T) {
	o := newAuditOrg(t, server.Config{})
	old := o.head(t)
	o.add(t)
	o.sign(t)
	o.srv.CheckpointAudit(context.Background(), 0)
	o.exec(t, `DELETE FROM audit_events WHERE tenant_id=? AND seq>?`, o.org, old.Seq)
	o.exec(t, `UPDATE audit_chain_heads SET seq=?, hash=?, signed_seq=?, signed_hash=?, signed_time=?, key_id=?, signature=? WHERE tenant_id=?`,
		old.Seq, old.Hash, old.Seq, old.Hash, old.Time, old.KeyID, old.Signature, o.org)
	fresh, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), AuditSigningKey: o.keyPath}), o.st)
	if err != nil {
		t.Fatal(err)
	}
	if ok, problems, _ := fresh.CheckAudit(o.org); ok || !strings.Contains(strings.Join(problems, ";"), "a checkpoint covers event") {
		t.Fatalf("checkpoint beyond the head: %v", problems)
	}
}

// A rollback acceptance left in place does not accept a later rollback to
// the same point: the server has signed further since.
func TestAuditIntegrityAcceptRollbackLeftInPlace(t *testing.T) {
	o := newAuditOrg(t, server.Config{})
	dir := o.dataDir(t)
	old := o.head(t)
	restore := func() {
		o.exec(t, `DELETE FROM audit_events WHERE tenant_id=? AND seq>?`, o.org, old.Seq)
		o.exec(t, `UPDATE audit_chain_heads SET seq=?, hash=?, signed_seq=?, signed_hash=?, signed_time=?, key_id=?, signature=? WHERE tenant_id=?`,
			old.Seq, old.Hash, old.Seq, old.Hash, old.Time, old.KeyID, old.Signature, o.org)
	}
	o.add(t)
	o.sign(t)
	restore()
	setting := seenSigned(t, o.srv, o.org)
	start := func() *server.Server {
		srv, err := server.New(testConfig(t, server.Config{DataDir: dir, AuditSigningKey: o.keyPath, AuditAcceptRollback: setting}), o.st)
		if err != nil {
			t.Fatal(err)
		}
		return srv
	}
	srv := start()
	srv.SignAuditHeads(context.Background())
	for range 3 {
		srv.AppendAuditAt(o.org, time.Now().Unix(), "member.create")
		srv.SignAuditHeads(context.Background())
	}
	restore()
	srv = start()
	if ok, problems, _ := srv.CheckAudit(o.org); ok || !strings.Contains(strings.Join(problems, ";"), "rolled back") {
		t.Fatalf("second rollback: %v", problems)
	}
	if n := countRows(t, o.st, `SELECT COUNT(*) FROM audit_events WHERE action='audit.rollback_accepted'`); n != 0 {
		t.Fatalf("%d acceptances after the second restore", n)
	}
}

// Plain checks (GET and the export) are rationed per organization.
func TestAuditIntegrityPlainCheckRation(t *testing.T) {
	o := newAuditOrg(t, server.Config{AuditCheckRate: time.Hour})
	for range 30 {
		o.alice.ok("GET", "/account/organization/events/integrity", nil)
	}
	o.alice.refused("GET", "/account/organization/events/integrity", nil, 429, 2028)
	if status, _, _ := o.alice.callRaw("GET", "/account/organization/events/export/organization?Format=jsonl", nil, nil); status != 429 {
		t.Fatalf("export: %d", status)
	}
}

// seenSigned is the rollback acceptance for the head srv saw signed.
func seenSigned(t *testing.T, srv *server.Server, tenant string) string {
	t.Helper()
	seq, hash, ok := srv.AuditWitness().Head(tenant)
	if !ok {
		t.Fatalf("no witnessed head of %s", tenant)
	}
	return fmt.Sprintf("%s:%d:%s", tenant, seq, hash[:12])
}

// A fork from an older signed head, signed by a server that never saw the
// newer one, does not become the truth for a server that did: it checks
// the chain from what it saw before noting the newer head.
func TestAuditIntegrityForkSignedElsewhere(t *testing.T) {
	o := newAuditOrg(t, server.Config{})
	ctx := context.Background()
	old := o.head(t)
	o.add(t)
	o.add(t)
	o.sign(t) // A saw old+2
	o.exec(t, `DELETE FROM audit_events WHERE tenant_id=? AND seq>?`, o.org, old.Seq)
	o.exec(t, `UPDATE audit_chain_heads SET seq=?, hash=?, signed_seq=?, signed_hash=?, signed_time=?, key_id=?, signature=? WHERE tenant_id=?`,
		old.Seq, old.Hash, old.Seq, old.Hash, old.Time, old.KeyID, old.Signature, o.org)
	for range 4 {
		o.srv.AppendAuditAt(o.org, 1, "member.delete")
	}
	c, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), AuditSigningKey: o.keyPath}), o.st)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := c.SignAuditHeads(ctx); n != 1 {
		t.Fatalf("C signed %d", n)
	}
	o.sign(t)
	if seq, _, _ := o.srv.AuditWitness().Head(o.org); seq != old.Seq+2 {
		t.Fatalf("A's record moved to #%d", seq)
	}
	mustFail(t, o.check(), "")
	o.add(t)
	if n := o.sign(t); n != 0 {
		t.Fatal("A signed the fork")
	}
}

// A chain whose signed start was erased and replaced by an unsigned one is
// not adopted by a server starting when other chains are signed, and an
// adoption signed long after the upgrade is reported as a cut.
func TestAuditIntegrityLateAdoption(t *testing.T) {
	o := newAuditOrg(t, server.Config{})
	ctx := context.Background()
	h := o.head(t)
	erase := func() {
		prev := o.hashAt(t, h.Seq-1)
		o.exec(t, `DELETE FROM audit_events WHERE tenant_id=? AND seq<?`, o.org, h.Seq)
		o.exec(t, `DELETE FROM audit_checkpoints`)
		o.exec(t, `UPDATE audit_chain_heads SET pruned_seq=?, pruned_hash=?, anchor_cutoff=0, anchor_time=0, anchor_key_id='', anchor_signature='',
			signed_seq=0, signed_hash='', signed_time=0, key_id='', signature='' WHERE tenant_id=?`, h.Seq-1, prev, o.org)
	}
	o.clock.Store(time.Now().Add(2 * time.Hour).Unix())
	erase()
	c, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), AuditSigningKey: o.keyPath, Now: o.now}), o.st)
	if err != nil {
		t.Fatal(err)
	}
	c.SignAuditHeads(ctx)
	if ok, problems, _ := c.CheckAudit(o.org); ok {
		t.Fatalf("C adopted an erased start: %v", problems)
	}
	// With every signature gone, a new server adopts; the server that
	// adopted at the upgrade, two hours before, reports it.
	o.exec(t, `UPDATE audit_chain_heads SET signed_seq=0, signed_hash='', signed_time=0, key_id='', signature=''`)
	d, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), AuditSigningKey: o.keyPath, Now: o.now}), o.st)
	if err != nil {
		t.Fatal(err)
	}
	d.SignAuditHeads(ctx)
	if ok, _, _ := d.CheckAudit(o.org); !ok {
		_, p, _ := d.CheckAudit(o.org)
		t.Fatalf("D did not adopt: %v", p)
	}
	if ok, problems, _ := o.srv.CheckAudit(o.org); ok || !strings.Contains(strings.Join(problems, ";"), "cut off") {
		t.Fatalf("A's check: %v", problems)
	}
	o.add(t)
	if n := o.sign(t); n != 0 {
		t.Fatal("A signed over a late adoption")
	}
}

// History erased and replaced by a backdated chain that a new server adopts
// and retention then trims past what an older server saw signed: the older
// server reports the cut and does not sign on top.
func TestAuditIntegrityRetentionPastWitness(t *testing.T) {
	o := newAuditOrg(t, server.Config{AuditRetention: 24 * time.Hour})
	ctx := context.Background()
	h := o.head(t) // A saw h signed now
	o.exec(t, `DELETE FROM audit_events WHERE tenant_id=?`, o.org)
	o.exec(t, `DELETE FROM audit_checkpoints WHERE tenant_id=?`, o.org)
	o.exec(t, `DELETE FROM audit_chain_heads WHERE tenant_id=?`, o.org)
	old := time.Now().Add(-2 * 365 * 24 * time.Hour).Unix()
	for range h.Seq + 3 {
		o.srv.AppendAuditAt(o.org, old, "member.create")
	}
	c, err := server.New(testConfig(t, server.Config{DataDir: t.TempDir(), AuditSigningKey: o.keyPath, AuditRetention: 24 * time.Hour}), o.st)
	if err != nil {
		t.Fatal(err)
	}
	c.SignAuditHeads(ctx)
	o.srv.AppendAuditAt(o.org, time.Now().Unix(), "member.create")
	c.SignAuditHeads(ctx)
	if _, _, err := c.PruneLogs(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, problems, _ := o.srv.CheckAudit(o.org); ok || !strings.Contains(strings.Join(problems, ";"), "cut off") {
		t.Fatalf("A's check: %v", problems)
	}
	o.add(t)
	if n := o.sign(t); n != 0 {
		t.Fatal("A signed over the cut")
	}
	// The operator, having looked, accepts the loss on A; A signs again.
	accepted, err := server.New(testConfig(t, server.Config{DataDir: o.dataDir(t), AuditSigningKey: o.keyPath, AuditRetention: 24 * time.Hour,
		AuditAcceptRollback: seenSigned(t, o.srv, o.org)}), o.st)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := accepted.SignAuditHeads(ctx); n != 1 {
		t.Fatalf("signed %d after accepting the cut", n)
	}
	if ok, problems, _ := accepted.CheckAudit(o.org); !ok {
		t.Fatalf("after accepting the cut: %v", problems)
	}
}

// A tenant ID that is not a plain token, written into the database, is
// never signed nor written into the witness, where it could forge lines.
func TestAuditIntegrityTenantIDInjection(t *testing.T) {
	o := newAuditOrg(t, server.Config{})
	for _, evil := range []string{o.org + " 999999 " + strings.Repeat("a", 64) + "\nx", o.org + "\u00a0", o.org + "\u3000"} {
		for range 50 {
			if err := o.srv.AppendAuditAt(evil, 1, "member.create"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n := o.sign(t); n != 0 {
		t.Fatalf("signed %d", n)
	}
	w, err := server.OpenAuditWitness(filepath.Join(o.dataDir(t), "audit-witness.log"), false)
	if err != nil {
		t.Fatal(err)
	}
	if seq, _, _ := w.Head(o.org); seq >= 50 {
		t.Fatalf("a forged witness line: #%d", seq)
	}
	for _, tenant := range w.Tenants() {
		if strings.ContainsAny(tenant, " \n") {
			t.Fatalf("witness tenant %q", tenant)
		}
	}
}
