package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// The operator's commands that weaken or remove an account are recorded:
// in the account's organization's audit log, where its administrators see
// them, and in the operator log.
func TestOperatorCommandsAreAudited(t *testing.T) {
	cs, st := usersWithStore(t, "alice", "bob")
	cs[0].bootstrap()
	cs[1].bootstrap()
	var aliceID, tenant string
	if err := st.SystemQ("test").QueryRow(`SELECT id, tenant_id FROM users WHERE name='alice'`).Scan(&aliceID, &tenant); err != nil {
		t.Fatal(err)
	}
	if err := server.DisableTwoFactor(st, "alice"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action='operator.user_2fa_disable' AND target=?`,
		tenant, "user="+aliceID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit events for the 2FA removal: %d %v", n, err)
	}
	if err := server.DeleteUser(st, "bob"); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"operator.user_2fa_disable", "operator.user_delete"} {
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM operator_audit WHERE action=? AND operator_name COLLATE "C" ILIKE 'cli%'`, action).Scan(&n); err != nil || n != 1 {
			t.Fatalf("operator log entries for %s: %d %v", action, n, err)
		}
	}
	if ok, err := server.VerifyOperatorLog(t.Context(), st); err != nil || !ok.Intact {
		t.Fatalf("operator log: %+v %v", ok, err)
	}
}
