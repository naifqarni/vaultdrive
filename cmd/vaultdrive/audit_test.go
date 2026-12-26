package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/auditchain"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// appendEvent adds an event to tenant's chain as the server writes it.
func appendEvent(t *testing.T, st *store.Store, tenant string, at int64) {
	t.Helper()
	var seq int64
	prev := auditchain.Genesis
	st.DB.QueryRow(`SELECT seq, hash FROM audit_chain_heads WHERE tenant_id=?`, tenant).Scan(&seq, &prev)
	e := auditchain.Event{Seq: seq + 1, Tenant: tenant, Time: at, ActorUser: "u", ActorSession: "s", Action: "member.create", PrevHash: prev}
	e.Hash = auditchain.EventHash(e)
	for _, q := range []string{
		`INSERT INTO audit_events(tenant_id,time,actor_user,actor_session,action,seq,prev_hash,hash) VALUES(?,?,?,?,?,?,?,?)`,
	} {
		if _, err := st.DB.Exec(q, tenant, e.Time, e.ActorUser, e.ActorSession, e.Action, e.Seq, e.PrevHash, e.Hash); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB.Exec(`INSERT INTO audit_chain_heads(tenant_id,seq,hash) VALUES(?,?,?) ON CONFLICT(tenant_id) DO UPDATE SET seq=excluded.seq, hash=excluded.hash`, tenant, e.Seq, e.Hash); err != nil {
		t.Fatal(err)
	}
}

// exportFile writes tenant's log as the JSON-lines download has it.
func exportFile(t *testing.T, st *store.Store, srv *server.Server, path, tenant string, edit func([]map[string]any)) {
	t.Helper()
	ctx := context.Background()
	rep, err := server.VerifyAudit(ctx, st, srv.AuditKeys(), nil, 0, tenant, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := st.DB.Query(`SELECT seq,tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id,prev_hash,hash FROM audit_events WHERE tenant_id=? AND seq>0 ORDER BY seq`, tenant)
	if err != nil {
		t.Fatal(err)
	}
	var lines []map[string]any
	for rows.Next() {
		var e auditchain.Event
		rows.Scan(&e.Seq, &e.Tenant, &e.Time, &e.ActorUser, &e.ActorSession, &e.Action, &e.Target, &e.IP, &e.RequestID, &e.PrevHash, &e.Hash)
		b, _ := json.Marshal(e)
		var m map[string]any
		json.Unmarshal(b, &m)
		m["EventName"] = "Member created"
		lines = append(lines, m)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	var cps []auditchain.Checkpoint
	crow, _ := st.DB.Query(`SELECT seq,hash,time,key_id,signature FROM audit_checkpoints WHERE tenant_id=?`, tenant)
	for crow.Next() {
		c := auditchain.Checkpoint{Tenant: tenant}
		crow.Scan(&c.Seq, &c.Hash, &c.Time, &c.KeyID, &c.Signature)
		cps = append(cps, c)
	}
	if err := crow.Err(); err != nil {
		t.Fatal(err)
	}
	crow.Close()
	lines = append(lines, map[string]any{"Head": map[string]any{"Algorithm": auditchain.Version, "Tenant": tenant, "Seq": rep.LastSeq, "Hash": rep.HeadHash,
		"Intact": rep.Intact, "Signed": rep.SignedHead, "Anchor": rep.Anchor, "Checkpoints": cps, "PublicKey": srv.AuditPublicKey()}})
	if edit != nil {
		edit(lines)
	}
	var buf bytes.Buffer
	for _, l := range lines {
		if l == nil {
			continue // removed
		}
		b, _ := json.Marshal(l)
		buf.Write(append(b, '\n'))
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAuditVerifyCommand(t *testing.T) {
	data := t.TempDir()
	st, err := openStore(data, testDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := server.New(server.Config{DataDir: data}, st)
	if err != nil {
		t.Fatal(err)
	}
	for i, tenant := range []string{"org-a", "org-a", "org-b", "org-a"} {
		appendEvent(t, st, tenant, int64(1000+i))
	}
	ctx := context.Background()
	if _, err := srv.SignAuditHeads(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.CheckpointAudit(ctx, 0); err != nil {
		t.Fatal(err)
	}
	verify := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := auditVerify(append([]string{"-data", data}, args...), &out)
		return out.String(), err
	}
	if out, err := verify(); err != nil || !strings.Contains(out, "org-a: ok, 3 events, signed through #3") || !strings.Contains(out, "2 logs checked, 0 failed") {
		t.Fatalf("clean: %v\n%s", err, out)
	}

	// The organization's log as an administrator downloads it, checked
	// offline with the published key and a signed head kept earlier.
	pub := srv.AuditPublicKey()
	dir := t.TempDir()
	export := filepath.Join(dir, "a.jsonl")
	exportFile(t, st, srv, export, "org-a", nil)
	rep, _ := server.VerifyAudit(ctx, st, srv.AuditKeys(), nil, 0, "org-a", nil)
	write := func(name string, v any) string {
		p := filepath.Join(dir, name)
		b, _ := json.Marshal(v)
		os.WriteFile(p, b, 0o600)
		return p
	}
	kept := write("kept.json", rep.SignedHead)
	if out, err := verify("-file", export, "-pubkey", pub, "-checkpoint", kept); err != nil || !strings.Contains(out, "org-a: ok, 3 events, signed through #3") {
		t.Fatalf("offline: %v\n%s", err, out)
	}
	if _, err := verify("-file", export); err == nil || !strings.Contains(err.Error(), "-pubkey") {
		t.Fatalf("offline without a key: %v", err)
	}
	other := base64.StdEncoding.EncodeToString(make([]byte, 32))
	if out, err := verify("-file", export, "-pubkey", other); !errors.Is(err, errAuditFailed) || !strings.Contains(out, "does not trust") {
		t.Fatalf("offline, wrong key: %v\n%s", err, out)
	}
	offline := func(name string, edit func([]map[string]any)) (string, error) {
		p := filepath.Join(dir, name)
		exportFile(t, st, srv, p, "org-a", edit)
		return verify("-file", p, "-pubkey", pub)
	}
	for _, tc := range []struct {
		name, want string
		edit       func([]map[string]any)
	}{
		{"edited", "#1 was changed", func(l []map[string]any) { l[0]["Action"] = "member.delete" }},
		{"removed", "#2 to #2 are missing", func(l []map[string]any) { l[1] = nil }},
		{"cut off", "covers event #3", func(l []map[string]any) {
			l[2] = nil
			h := l[3]["Head"].(map[string]any)
			h["Seq"], h["Hash"] = 2, l[1]["Hash"]
		}},
	} {
		if out, err := offline(tc.name+".jsonl", tc.edit); !errors.Is(err, errAuditFailed) || !strings.Contains(out, tc.want) {
			t.Fatalf("offline, %s: %v\n%s", tc.name, err, out)
		}
	}
	// A download cut short, of another version, or of another organization
	// is refused rather than checked.
	for _, tc := range []struct {
		name, want string
		edit       func([]map[string]any)
	}{
		{"no head", "cut short", func(l []map[string]any) { l[len(l)-1] = map[string]any{"Seq": 9} }},
		{"not an event", "neither an event", func(l []map[string]any) { l[0] = map[string]any{"Hello": 1} }},
		{"version", "algorithm", func(l []map[string]any) { l[len(l)-1]["Head"].(map[string]any)["Algorithm"] = "v0" }},
	} {
		if _, err := offline(tc.name+".jsonl", tc.edit); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
	// A download narrowed to a time range checks the events in it only.
	if out, err := offline("narrow.jsonl", func(l []map[string]any) {
		l[0] = nil
		l[len(l)-1]["Head"].(map[string]any)["Narrowed"] = true
	}); err != nil || !strings.Contains(out, "events #2 to #3 only") || !strings.Contains(out, "org-a: ok, 2 events") {
		t.Fatalf("narrowed: %v\n%s", err, out)
	}
	if out, err := offline("narrow-unsigned.jsonl", func(l []map[string]any) {
		l[0], l[2] = nil, nil
		h := l[len(l)-1]["Head"].(map[string]any)
		h["Narrowed"], h["Checkpoints"] = true, []any{}
	}); !errors.Is(err, errAuditFailed) || !strings.Contains(out, "nothing shows these events") {
		t.Fatalf("narrowed, nothing signed in range: %v\n%s", err, out)
	}
	p := filepath.Join(dir, "narrow-kept.jsonl")
	exportFile(t, st, srv, p, "org-a", func(l []map[string]any) {
		l[2] = nil
		l[len(l)-1]["Head"].(map[string]any)["Narrowed"] = true
	})
	if out, _ := verify("-file", p, "-pubkey", pub, "-checkpoint", kept); !strings.Contains(out, "outside the range") {
		t.Fatalf("kept head outside the range: %s", out)
	}
	if out, err := offline("narrow-bad.jsonl", func(l []map[string]any) {
		l[0] = nil
		l[1]["Action"] = "member.delete"
		l[len(l)-1]["Head"].(map[string]any)["Narrowed"] = true
	}); !errors.Is(err, errAuditFailed) || !strings.Contains(out, "#2 was changed") {
		t.Fatalf("narrowed, tampered: %v\n%s", err, out)
	}
	if out, err := offline("narrow-empty.jsonl", func(l []map[string]any) {
		l[0], l[1], l[2] = nil, nil, nil
		l[len(l)-1]["Head"].(map[string]any)["Narrowed"] = true
	}); err != nil || !strings.Contains(out, "no events") {
		t.Fatalf("narrowed, empty: %v\n%s", err, out)
	}
	if out, err := offline("unsigned.jsonl", func(l []map[string]any) { delete(l[len(l)-1]["Head"].(map[string]any), "Signed") }); !errors.Is(err, errAuditFailed) || !strings.Contains(out, "no signed head") {
		t.Fatalf("unsigned download: %v\n%s", err, out)
	}
	// The database check with the published key, without the key file.
	if out, err := verify("-pubkey", pub, "-audit-signing-key", filepath.Join(dir, "missing.key")); err != nil || !strings.Contains(out, "2 logs checked, 0 failed") {
		t.Fatalf("with -pubkey: %v\n%s", err, out)
	}
	os.WriteFile(filepath.Join(dir, "after.jsonl"), append(mustRead(t, export), []byte(`{"Seq":4}`+"\n")...), 0o600)
	if _, err := verify("-file", filepath.Join(dir, "after.jsonl"), "-pubkey", pub); err == nil || !strings.Contains(err.Error(), "after the head") {
		t.Fatalf("a line after the head: %v", err)
	}
	os.WriteFile(filepath.Join(dir, "bad.jsonl"), []byte("{not json\n"), 0o600)
	if _, err := verify("-file", filepath.Join(dir, "bad.jsonl"), "-pubkey", pub); err == nil {
		t.Fatal("bad JSON")
	}
	if _, err := verify("-org", "org-b", "-file", export, "-pubkey", pub); err == nil || !strings.Contains(err.Error(), "not of -org") {
		t.Fatalf("another organization's file: %v", err)
	}
	if _, err := verify("-file", filepath.Join(dir, "missing.jsonl"), "-pubkey", pub); err == nil {
		t.Fatal("missing file")
	}

	// A deleted row in the database fails the check, for that
	// organization only, with the kept signed head too.
	st.DB.Exec(`DELETE FROM audit_events WHERE tenant_id='org-a' AND seq=2`)
	out, err := verify("-checkpoint", kept)
	if !errors.Is(err, errAuditFailed) || !strings.Contains(out, "org-a: FAILED") || !strings.Contains(out, "#2 to #2 are missing") || !strings.Contains(out, "org-b: ok") {
		t.Fatalf("deleted row: %v\n%s", err, out)
	}
	if out, err := verify("-org", "org-b"); err != nil || strings.Contains(out, "org-a") {
		t.Fatalf("one organization: %v\n%s", err, out)
	}
	if _, err := verify("-org", "org-b", "-checkpoint", kept); err == nil || !strings.Contains(err.Error(), "not of -org") {
		t.Fatalf("another organization's checkpoint: %v", err)
	}
	// A file that is not a signed head (the whole integrity answer) is
	// refused rather than passing as checked.
	whole := write("whole.json", map[string]any{"Intact": true, "SignedHead": rep.SignedHead})
	if _, err := verify("-checkpoint", whole); err == nil || !strings.Contains(err.Error(), "not a signed head") {
		t.Fatalf("whole answer as a checkpoint: %v", err)
	}
	if _, err := verify("-checkpoint", write("empty.json", map[string]any{})); err == nil || !strings.Contains(err.Error(), "not a complete signed head") {
		t.Fatalf("empty checkpoint: %v", err)
	}
	if _, err := verify("-checkpoint", filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing checkpoint file")
	}
	if _, err := verify("-audit-signing-key", filepath.Join(dir, "missing.key")); err == nil {
		t.Fatal("missing key file")
	}
	var keyOut bytes.Buffer
	if err := auditPubkey([]string{"-data", data}, &keyOut); err != nil || !strings.HasPrefix(keyOut.String(), pub+" ") {
		t.Fatalf("pubkey: %v %q", err, keyOut.String())
	}
	if err := auditPubkey([]string{"-data", t.TempDir()}, &keyOut); err == nil {
		t.Fatal("pubkey without a key file")
	}
	// Without the key the command does not make one up.
	empty := t.TempDir()
	if err := auditVerify([]string{"-data", empty}, &bytes.Buffer{}); err == nil {
		t.Fatal("verified without a key")
	}
	if _, err := os.Stat(filepath.Join(empty, "audit-signing.key")); err == nil {
		t.Fatal("a key was made")
	}

	// An organization whose whole log is gone fails: the witness, and a
	// kept signed head, name it.
	st.DB.Exec(`DELETE FROM audit_events WHERE tenant_id='org-a'`)
	st.DB.Exec(`DELETE FROM audit_chain_heads WHERE tenant_id='org-a'`)
	st.DB.Exec(`DELETE FROM audit_checkpoints WHERE tenant_id='org-a'`)
	if out, err := verify(); !errors.Is(err, errAuditFailed) || !strings.Contains(out, "org-a: FAILED") {
		t.Fatalf("whole log deleted, witness: %v\n%s", err, out)
	}
	os.Remove(filepath.Join(data, "audit-witness.log"))
	if out, err := verify(); err != nil || strings.Contains(out, "org-a") || !strings.Contains(out, "note: no witness") {
		t.Fatalf("whole log deleted, no witness: %v\n%s", err, out)
	}
	if out, err := verify("-checkpoint", kept); !errors.Is(err, errAuditFailed) || !strings.Contains(out, "org-a: FAILED") {
		t.Fatalf("whole log deleted, kept signed head: %v\n%s", err, out)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// After an older backup is restored onto the same data directory, the
// witness remembers a newer signed head: `audit verify` fails and prints the
// setting that accepts the rollback, and a server started with it signs the
// log again.
func TestAuditVerifyAfterRestorePrintsAcceptRollback(t *testing.T) {
	data := t.TempDir()
	st, err := openStore(data, testDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := server.New(server.Config{DataDir: data}, st)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	appendEvent(t, st, "org-r", 1000)
	if _, err := srv.SignAuditHeads(ctx); err != nil {
		t.Fatal(err)
	}
	// The backup: the chain's head row as it is now.
	var head struct {
		seq, signedSeq, signedTime int64
		hash, signedHash, keyID    string
		sig                        []byte
	}
	if err := st.DB.QueryRow(`SELECT seq,hash,signed_seq,signed_hash,signed_time,key_id,signature FROM audit_chain_heads WHERE tenant_id='org-r'`).
		Scan(&head.seq, &head.hash, &head.signedSeq, &head.signedHash, &head.signedTime, &head.keyID, &head.sig); err != nil {
		t.Fatal(err)
	}
	appendEvent(t, st, "org-r", 1001)
	if n, err := srv.SignAuditHeads(ctx); n != 1 || err != nil {
		t.Fatalf("signed %d: %v", n, err)
	}
	// The restore takes the database back to the backup.
	if _, err := st.DB.Exec(`DELETE FROM audit_events WHERE tenant_id='org-r' AND seq>?`, head.seq); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`UPDATE audit_chain_heads SET seq=?,hash=?,signed_seq=?,signed_hash=?,signed_time=?,key_id=?,signature=? WHERE tenant_id='org-r'`,
		head.seq, head.hash, head.signedSeq, head.signedHash, head.signedTime, head.keyID, head.sig); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = auditVerify([]string{"-data", data}, &out)
	if !errors.Is(err, errAuditFailed) || !strings.Contains(out.String(), "rolled back") {
		t.Fatalf("after the restore: %v\n%s", err, out.String())
	}
	_, after, _ := strings.Cut(out.String(), "VAULTDRIVE_AUDIT_ACCEPT_ROLLBACK=")
	setting, _, _ := strings.Cut(after, "\n")
	if !strings.HasPrefix(setting, "org-r:2:") || len(setting) != len("org-r:2:")+12 {
		t.Fatalf("no setting to accept the rollback:\n%s", out.String())
	}
	restarted, err := server.New(server.Config{DataDir: data, AuditAcceptRollback: setting}, st)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.SignAuditHeads(ctx); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := auditVerify([]string{"-data", data}, &out); err != nil || strings.Contains(out.String(), "ACCEPT_ROLLBACK") {
		t.Fatalf("after accepting: %v\n%s", err, out.String())
	}

	// A log changed in place is not offered as a rollback.
	if _, err := st.DB.Exec(`UPDATE audit_events SET action='member.delete' WHERE tenant_id='org-r' AND seq=1`); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := auditVerify([]string{"-data", data}, &out); !errors.Is(err, errAuditFailed) || strings.Contains(out.String(), "ACCEPT_ROLLBACK") {
		t.Fatalf("edited: %v\n%s", err, out.String())
	}

	// A restore that also changed an event below the stored signed head is
	// not offered as a rollback either: accepting would not clear it.
	if _, err := st.DB.Exec(`UPDATE audit_chain_heads SET seq=?,hash=?,signed_seq=?,signed_hash=?,signed_time=?,key_id=?,signature=? WHERE tenant_id='org-r'`,
		head.seq, head.hash, head.signedSeq, head.signedHash, head.signedTime, head.keyID, head.sig); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`DELETE FROM audit_events WHERE tenant_id='org-r' AND seq>?`, head.seq); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`UPDATE audit_events SET action='member.delete' WHERE tenant_id='org-r' AND seq=1`); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := auditVerify([]string{"-data", data}, &out); !errors.Is(err, errAuditFailed) || !strings.Contains(out.String(), "rolled back") ||
		strings.Contains(out.String(), "ACCEPT_ROLLBACK=") || !strings.Contains(out.String(), "not offered") {
		t.Fatalf("restored and edited: %v\n%s", err, out.String())
	}
}
