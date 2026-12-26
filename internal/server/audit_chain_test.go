package server_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// recomputeAuditHash is the algorithm of docs/admin.md, written again here
// so the documented recipe and the server cannot drift apart.
func recomputeAuditHash(ev J) string {
	h := sha256.New()
	num := func(k string) string { return strconv.FormatInt(int64(ev[k].(float64)), 10) }
	for _, f := range []string{"vaultdrive-audit-v1", ev["PrevHash"].(string), num("Seq"), ev["Tenant"].(string), num("Time"),
		ev["ActorUser"].(string), ev["ActorSession"].(string), ev["Action"].(string), ev["Target"].(string), ev["IP"].(string), ev["RequestID"].(string)} {
		h.Write([]byte(strconv.Itoa(len(f)) + ":" + f))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func integrity(t *testing.T, c *client) J {
	t.Helper()
	return c.ok("GET", "/account/organization/events/integrity", nil)["Integrity"].(J)
}

// An organization's audit log is a hash chain: its administrators check it
// and download it with the hashes, and any change to a stored event, a
// removed event or a removed newest event is found.
func TestAuditLogIntegrity(t *testing.T) {
	alice, bob, carol, mallory, st, orgID := newOrgWithMembers(t)
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2})
	alice.ok("DELETE", "/core/v4/organizations/require2fa", nil)
	alice.ok("PUT", "/core/v4/members/m-carol/quota", J{"MaxSpace": 1 << 19})
	mallory.ok("GET", "/core/v4/organizations", nil)

	carol.refused("GET", "/account/organization/events/integrity", nil, 403, 2011)
	alice.as("", "").refused("GET", "/account/organization/events/integrity", nil, 401, 401)

	got := integrity(t, alice)
	if got["Intact"] != true || got["Events"].(float64) < 4 || got["FirstSeq"].(float64) != 1 ||
		got["LastSeq"] != got["Events"] || len(got["HeadHash"].(string)) != 64 || got["Problem"] != nil {
		t.Fatalf("integrity: %v", got)
	}
	if other := integrity(t, mallory); other["HeadHash"] == got["HeadHash"] {
		t.Fatalf("two organizations share a chain: %v", other)
	}
	if b := integrity(t, bob); b["HeadHash"] != got["HeadHash"] {
		t.Fatalf("another admin of the same organization: %v", b)
	}

	// The JSON download carries every hashed field; the chain recomputes
	// without the server, and its last line is the head.
	status, header, file := alice.callRaw("GET", "/account/organization/events/export/organization?Format=jsonl", nil, nil)
	if status != 200 || header.Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("export: %d %v", status, header)
	}
	lines := strings.Split(strings.TrimSpace(string(file)), "\n")
	prev, seq := "", 0.0
	for _, line := range lines[:len(lines)-1] {
		var ev J
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatal(err)
		}
		if ev["Tenant"] != orgID || ev["PrevHash"] != prev || ev["Seq"].(float64) != seq+1 || recomputeAuditHash(ev) != ev["Hash"] {
			t.Fatalf("exported event does not check: %v", ev)
		}
		prev, seq = ev["Hash"].(string), ev["Seq"].(float64)
	}
	var head struct{ Head J }
	json.Unmarshal([]byte(lines[len(lines)-1]), &head)
	if head.Head["Hash"] != prev || head.Head["Intact"] != true || head.Head["Algorithm"] != "vaultdrive-audit-v1" {
		t.Fatalf("head line %v, last hash %s", head.Head, prev)
	}
	// The download is itself in the log, and the log still checks.
	if ev := alice.ok("GET", "/account/organization/events/organization?EventTypes[]=organization.audit_export", nil)["Items"].([]any); len(ev) != 1 {
		t.Fatalf("export not recorded: %v", ev)
	}
	if got := integrity(t, alice); got["Intact"] != true {
		t.Fatalf("after the export: %v", got)
	}

	tamper := func(sql string, args ...any) {
		t.Helper()
		if _, err := st.SystemQ("test").Exec(sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	// A changed event.
	var action string
	st.SystemQ("test").QueryRow(`SELECT action FROM audit_events WHERE tenant_id=? AND seq=2`, orgID).Scan(&action)
	tamper(`UPDATE audit_events SET action='auth.logout' WHERE tenant_id=? AND seq=2`, orgID)
	if got := integrity(t, alice); got["Intact"] != false || got["ProblemSeq"].(float64) != 2 || !strings.Contains(got["Problem"].(string), "changed") {
		t.Fatalf("changed event: %v", got)
	}
	tamper(`UPDATE audit_events SET action=? WHERE tenant_id=? AND seq=2`, action, orgID)
	if got := integrity(t, alice); got["Intact"] != true {
		t.Fatalf("restored: %v", got)
	}
	// A rebuilt hash still does not link to the next event.
	tamper(`UPDATE audit_events SET hash='00' WHERE tenant_id=? AND seq=2`, orgID)
	if got := integrity(t, alice); got["Intact"] != false || got["ProblemSeq"].(float64) != 2 {
		t.Fatalf("changed hash: %v", got)
	}
	// A removed event in the middle.
	tamper(`DELETE FROM audit_events WHERE tenant_id=? AND seq=2`, orgID)
	if got := integrity(t, alice); got["Intact"] != false || got["ProblemSeq"].(float64) != 2 || !strings.Contains(got["Problem"].(string), "missing") {
		t.Fatalf("removed event: %v", got)
	}
	// Mallory's chain is untouched.
	if got := integrity(t, mallory); got["Intact"] != true {
		t.Fatalf("another organization's log: %v", got)
	}
}

func TestAuditChainNewestRemovedAndRetention(t *testing.T) {
	// Events carry the server's clock, which the test moves on.
	var clock atomic.Int64
	clock.Store(time.Now().Unix())
	c, st, srv := newServerWith(t, server.Config{Now: func() time.Time { return time.Unix(clock.Load(), 0) }, AuditRetention: 24 * time.Hour,
		// The clock moves days ahead; organizations' default session
		// limits (org_sessions.go) are not what this test is about.
		OrgSessionMaxAge: -1, OrgSessionIdleTimeout: -1, OrgAdminMaxAge: -1, OrgAdminIdleTimeout: -1})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	c.ok("GET", "/core/v4/organizations", nil)
	var orgID string
	st.SystemQ("test").QueryRow(`SELECT tenant_id FROM users WHERE name='alice'`).Scan(&orgID)
	// An event from before the chain (stored before it, dated before it)
	// is counted apart.
	st.SystemQ("test").Exec(`INSERT INTO audit_events(id,tenant_id,time,action) VALUES(-1,?,?,'auth.login')`, orgID, clock.Load()-60)
	for range 5 {
		c.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 1})
	}
	before := integrity(t, c)
	if before["Intact"] != true || before["LegacyEvents"].(float64) != 1 {
		t.Fatalf("before: %v", before)
	}
	// One added outside the chain later is not.
	st.SystemQ("test").Exec(`INSERT INTO audit_events(tenant_id,time,action) VALUES(?,?,'auth.login')`, orgID, clock.Load()-3600)
	if got := integrity(t, c); got["Intact"] != false || !strings.Contains(got["Problem"].(string), "outside the chain") {
		t.Fatalf("added legacy event: %v", got)
	}
	st.SystemQ("test").Exec(`DELETE FROM audit_events WHERE tenant_id=? AND seq=0 AND time=?`, orgID, clock.Load()-3600)
	// Two days on, every event so far is older than the retention.
	srv.SignAuditHeads(context.Background())
	clock.Add(2 * 24 * 3600)
	for range 2 {
		c.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 1})
	}
	srv.SignAuditHeads(context.Background())
	if n, _, err := srv.PruneLogs(context.Background()); err != nil || n < 6 {
		t.Fatalf("pruned %d: %v", n, err)
	}
	oldLast := int64(before["LastSeq"].(float64))
	after := integrity(t, c)
	if after["Intact"] != true || int64(after["FirstSeq"].(float64)) != oldLast+1 || after["LegacyEvents"].(float64) != 0 {
		t.Fatalf("after retention: %v", after)
	}
	// The newest event goes.
	var last int64
	st.SystemQ("test").QueryRow(`SELECT MAX(seq) FROM audit_events WHERE tenant_id=?`, orgID).Scan(&last)
	st.SystemQ("test").Exec(`DELETE FROM audit_events WHERE tenant_id=? AND seq=?`, orgID, last)
	if got := integrity(t, c); got["Intact"] != false || !strings.Contains(got["Problem"].(string), "newest") {
		t.Fatalf("newest removed: %v", got)
	}
	// Removing the oldest kept event is not retention, and anchoring past
	// the hole without the signing key does not hide it.
	first := oldLast + 1
	st.SystemQ("test").Exec(`DELETE FROM audit_events WHERE tenant_id=? AND seq=?`, orgID, first)
	if got := integrity(t, c); got["Intact"] != false || int64(got["ProblemSeq"].(float64)) != first {
		t.Fatalf("oldest removed: %v", got)
	}
	st.SystemQ("test").Exec(`UPDATE audit_chain_heads SET pruned_seq=?, pruned_hash=(SELECT prev_hash FROM audit_events WHERE tenant_id=? AND seq=?) WHERE tenant_id=?`, first, orgID, first+1, orgID)
	if got := integrity(t, c); got["Intact"] != false || !strings.Contains(got["Problem"].(string), "removed by retention") {
		t.Fatalf("re-anchored without the key: %v", got)
	}
}
