package server_test

import (
	"net/http"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

func tenantOf(t *testing.T, st *store.Store, userID string) (user string, volumes []string) {
	t.Helper()
	if err := st.SystemQ("test").QueryRow(`SELECT tenant_id FROM users WHERE id=?`, userID).Scan(&user); err != nil {
		t.Fatal(err)
	}
	rows, err := st.SystemQ("test").Query(`SELECT tenant_id FROM volumes WHERE user_id=?`, userID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		volumes = append(volumes, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return user, volumes
}

// The tenant column follows organization membership whichever way it
// changes, and moves the user's volumes with it.
func TestTenantFollowsMembership(t *testing.T) {
	c, st, _ := newServerWith(t, server.Config{})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	c.bootstrap()
	uid := c.ok("GET", "/core/v4/users", nil)["User"].(J)["ID"].(string)
	want := func(tenant string) {
		t.Helper()
		user, vols := tenantOf(t, st, uid)
		if user != tenant || len(vols) == 0 {
			t.Fatalf("user tenant %q, volumes %v; want %q", user, vols, tenant)
		}
		for _, v := range vols {
			if v != tenant {
				t.Fatalf("volume tenant %q, want %q", v, tenant)
			}
		}
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.SystemQ("test").Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	// The server gives every account an organization of its own the first
	// time it needs one; until then the account is its own tenant.
	var own string
	if err := st.SystemQ("test").QueryRow(`SELECT org_id FROM org_members WHERE user_id=?`, uid).Scan(&own); err == nil {
		want(own)
		exec(`DELETE FROM org_members WHERE user_id=?`, uid)
	}
	want(uid)
	exec(`INSERT INTO organizations(id,created) VALUES('org1',1),('org2',1)`)
	exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m1','org1',NULL,1,1,1)`)
	want(uid) // a pending invitation does not move anyone
	exec(`UPDATE org_members SET user_id=? WHERE id='m1'`, uid)
	want("org1") // accepted
	exec(`UPDATE org_members SET org_id='org2' WHERE id='m1'`)
	want("org2")
	exec(`DELETE FROM org_members WHERE id='m1'`)
	want(uid) // left
	exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m2','org1',?,2,1,1)`, uid)
	want("org1") // created a member directly
	c.ok("GET", "/core/v4/users", nil)
}

func TestTenantRateLimit(t *testing.T) {
	c, st, _ := newServerWith(t, server.Config{TenantRateLimit: 60, SessionRateLimit: -1})
	for _, name := range []string{"alice", "bob", "carol"} {
		if _, err := account.Create(st, account.Params{Name: name, Email: name + "@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	login := func(name string) *client {
		s := c.as("", "")
		if status, res := s.login(name, "correct horse"); status != 200 {
			t.Fatalf("login: %v", res)
		}
		return s
	}
	alice, bob, carol := login("alice"), login("bob"), login("carol")
	// alice and bob are one organization; carol is on her own.
	if _, err := st.SystemQ("test").Exec(`INSERT INTO organizations(id,created) VALUES('org1',1)`); err != nil {
		t.Fatal(err)
	}
	for i, s := range []*client{alice, bob} {
		id := s.ok("GET", "/core/v4/users", nil)["User"].(J)["ID"].(string)
		if _, err := st.SystemQ("test").Exec(`DELETE FROM org_members WHERE user_id=?`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES(?,'org1',?,1,1,1)`, []string{"m1", "m2"}[i], id); err != nil {
			t.Fatal(err)
		}
	}
	limited := 0
	for i := range 40 {
		s := []*client{alice, bob}[i%2]
		status, _ := s.call("GET", "/core/v4/users", nil)
		if status == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited == 0 || limited > 15 {
		t.Fatalf("%d of 40 organization requests limited, want about 10", limited)
	}
	carol.ok("GET", "/core/v4/users", nil) // other tenants are not affected
}

// Every audited pattern is a registered route, so a renamed route cannot
// silently drop out of the audit log.
func TestAuditActionsAreRoutes(t *testing.T) {
	_, _, srv := newServerWith(t, server.Config{})
	routes := map[string]bool{}
	for _, r := range srv.Routes() {
		routes[r] = true
	}
	for _, p := range server.AuditedRoutes() {
		if !routes[p] {
			t.Errorf("audited route %q is not registered", p)
		}
	}
}

func TestAuditLog(t *testing.T) {
	c, st, _ := aliceSession(t)
	c.ok("DELETE", "/core/v4/auth", nil)

	var uid string
	if err := st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='alice'`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	rows, err := st.SystemQ("test").Query(`SELECT tenant_id, actor_user, actor_session, action, request_id FROM audit_events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var actions []string
	for rows.Next() {
		var tenant, user, session, action, reqID string
		if err := rows.Scan(&tenant, &user, &session, &action, &reqID); err != nil {
			t.Fatal(err)
		}
		if tenant != uid || user != uid || session == "" || reqID == "" {
			t.Errorf("%s: tenant %q user %q session %q request %q", action, tenant, user, session, reqID)
		}
		actions = append(actions, action)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(actions) != 2 || actions[0] != "auth.login" || actions[1] != "auth.logout" {
		t.Fatalf("audit actions %v, want [auth.login auth.logout]", actions)
	}
}
