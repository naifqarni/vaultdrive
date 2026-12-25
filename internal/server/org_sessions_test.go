package server_test

import (
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// An administrator sets session rules for the organization: they never go
// past the server's limits, apply to members on their next request or
// refresh, and leave accounts outside the organization alone.
func TestOrganizationSessionRules(t *testing.T) {
	alice, _, carol, mallory, st, orgID := newOrgWithMembers(t)

	// Defaults: nothing set, the organization default and the server's
	// limits shown.
	got := alice.ok("GET", "/core/v4/organizations/session-policy", nil)["SessionPolicy"].(J)
	if got["MaxSessionHours"] != 0.0 || got["IdleTimeoutMinutes"] != 0.0 || got["ServerMaxSessionHours"] != 180.0*24 ||
		got["ServerIdleTimeoutMinutes"] != 90.0*24*60 ||
		got["DefaultMaxSessionHours"] != 24.0 || got["DefaultIdleTimeoutMinutes"] != 60.0 ||
		got["EffectiveMaxSessionHours"] != 24.0 || got["EffectiveIdleTimeoutMinutes"] != 60.0 {
		t.Fatalf("default policy: %v", got)
	}
	// Only administrators, and only sensible values.
	carol.refused("GET", "/core/v4/organizations/session-policy", nil, 403, 2011)
	carol.refused("PUT", "/core/v4/organizations/session-policy", J{"MaxSessionHours": 8}, 403, 2011)
	alice.refused("PUT", "/core/v4/organizations/session-policy", J{}, 422, 2001)
	alice.refused("PUT", "/core/v4/organizations/session-policy", J{"MaxSessionHours": 999999}, 422, 2001)
	alice.refused("PUT", "/core/v4/organizations/session-policy", J{"IdleTimeoutMinutes": 1}, 422, 2001)
	got = alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxSessionHours": 8, "IdleTimeoutMinutes": 30})["SessionPolicy"].(J)
	if got["MaxSessionHours"] != 8.0 || got["IdleTimeoutMinutes"] != 30.0 || got["EffectiveMaxSessionHours"] != 8.0 || got["EffectiveIdleTimeoutMinutes"] != 30.0 {
		t.Fatalf("saved policy: %v", got)
	}
	// Changing one leaves the other.
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"IdleTimeoutMinutes": 60})
	got = alice.ok("GET", "/core/v4/organizations/session-policy", nil)["SessionPolicy"].(J)
	if got["MaxSessionHours"] != 8.0 || got["IdleTimeoutMinutes"] != 60.0 {
		t.Fatalf("policy after a partial change: %v", got)
	}

	// A fresh session works.
	carol.ok("GET", "/core/v4/users", nil)

	// Idle for longer than the timeout: the next request ends it.
	age := func(c *client, created, seen, rotated int64) {
		t.Helper()
		if _, err := st.DB.Exec(`UPDATE sessions SET created=created-?, last_seen=last_seen-?, rotated_at=rotated_at-? WHERE uid=?`, created, seen, rotated, c.uid); err != nil {
			t.Fatal(err)
		}
	}
	age(carol, 2*3600, 2*3600, 2*3600)
	carol.refused("GET", "/core/v4/users", nil, 401, 401)
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM sessions WHERE uid=?`, carol.uid).Scan(&n)
	if n != 0 {
		t.Fatal("an idle session was not ended")
	}

	// Used recently but signed in longer ago than the lifetime: ended too.
	carol2 := alice.as("", "")
	if status, res := carol2.login("carol", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	age(carol2, 9*3600, 0, 0)
	carol2.refused("GET", "/core/v4/users", nil, 401, 401)

	// A refresh cannot keep a session past the organization's lifetime.
	carol3 := alice.as("", "")
	status, login := carol3.login("carol", "correct horse")
	if status != 200 {
		t.Fatalf("login: %v", login)
	}
	age(carol3, 9*3600, 0, 0)
	carol3.refused("POST", "/auth/refresh", J{"UID": carol3.uid, "RefreshToken": login["RefreshToken"]}, 422, 10013)

	// The ends are in the organization's audit log.
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action='auth.session_policy_end'`, orgID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("session ends audited: %d, want 2", n)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action='organization.session_policy'`, orgID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("policy changes audited: %d, want 2", n)
	}

	// Accounts outside the organization keep the server's limits.
	age(mallory, 9*3600, 2*3600, 2*3600)
	mallory.ok("GET", "/core/v4/users", nil)

	// Longer than the default, up to the server's limits: an old session
	// lives again.
	got = alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxSessionHours": 180 * 24, "IdleTimeoutMinutes": 90 * 24 * 60})["SessionPolicy"].(J)
	if got["EffectiveMaxSessionHours"] != 180.0*24 || got["EffectiveIdleTimeoutMinutes"] != 90.0*24*60 {
		t.Fatalf("policy at the server's limits: %v", got)
	}
	carol4 := alice.as("", "")
	if status, res := carol4.login("carol", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	age(carol4, 9*3600, 2*3600, 2*3600)
	carol4.ok("GET", "/core/v4/users", nil)
}

// An administrator lists a member's sessions and signs one of them out.
func TestAdminMemberSessions(t *testing.T) {
	alice, bob, carol, mallory, st, orgID := newOrgWithMembers(t)
	phone := alice.as("", "")
	if status, res := phone.login("carol", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}

	list := func(c *client, member string) []any {
		t.Helper()
		return c.ok("GET", "/core/v4/members/"+member+"/sessions", nil)["Sessions"].([]any)
	}
	sessions := list(alice, "m-carol")
	if len(sessions) != 2 {
		t.Fatalf("carol's sessions: %v", sessions)
	}
	for _, s := range sessions {
		s := s.(J)
		if s["MemberID"] != "m-carol" || s["Revocable"] != 1.0 || s["CreateTime"] == 0.0 || s["LastUsedTime"] == nil {
			t.Fatalf("session: %v", s)
		}
	}
	// The legacy path the web client uses answers the same.
	if got := alice.ok("GET", "/members/m-carol/sessions", nil)["Sessions"].([]any); len(got) != 2 {
		t.Fatalf("legacy path: %v", got)
	}
	// An administrator's own session is listed but not revocable from here.
	var aliceMember string
	st.DB.QueryRow(`SELECT id FROM org_members WHERE org_id=? AND user_id=(SELECT id FROM users WHERE name='alice')`, orgID).Scan(&aliceMember)
	for _, s := range list(alice, aliceMember) {
		if s := s.(J); s["UID"] == alice.uid && (s["Revocable"] != 0.0 || s["Current"] != true) {
			t.Fatalf("own session: %v", s)
		}
	}
	alice.refused("DELETE", "/core/v4/members/"+aliceMember+"/sessions/"+alice.uid, nil, 422, 2501)

	// Members and other organizations' admins see nothing.
	carol.refused("GET", "/core/v4/members/m-carol/sessions", nil, 403, 2011)
	carol.refused("DELETE", "/core/v4/members/m-bob/sessions/"+bob.uid, nil, 403, 2011)
	mallory.refused("GET", "/core/v4/members/m-carol/sessions", nil, 422, 2501)
	mallory.refused("DELETE", "/core/v4/members/m-carol/sessions/"+phone.uid, nil, 422, 2501)
	// A session of another member cannot be ended through this member.
	alice.refused("DELETE", "/core/v4/members/m-carol/sessions/"+bob.uid, nil, 422, 2501)
	bob.ok("GET", "/core/v4/users", nil)

	// Signing out one session leaves the others.
	alice.ok("DELETE", "/core/v4/members/m-carol/sessions/"+phone.uid, nil)
	phone.refused("GET", "/core/v4/users", nil, 401, 401)
	carol.ok("GET", "/core/v4/users", nil)
	if got := list(alice, "m-carol"); len(got) != 1 || got[0].(J)["UID"] != carol.uid {
		t.Fatalf("after revoking: %v", got)
	}
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action='member.revoke_session'`, orgID).Scan(&n)
	if n != 1 {
		t.Fatalf("revoke audited: %d, want 1", n)
	}

	// The legacy path the web client uses signs a session out the same way.
	tablet := alice.as("", "")
	if status, res := tablet.login("carol", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	alice.ok("DELETE", "/members/m-carol/sessions/"+tablet.uid, nil)
	tablet.refused("GET", "/core/v4/users", nil, 401, 401)
	carol.ok("GET", "/core/v4/users", nil)
}

// Until an administrator chooses, an organization's members get the default
// lifetime and idle timeout (24 hours and 1 hour, NIST SP 800-63B-4 AAL2),
// so that someone disabled at the organization's own identity provider is
// signed out within a day even without SCIM or back-channel logout.
// Accounts outside an organization keep the server's limits.
func TestOrganizationSessionDefault(t *testing.T) {
	alice, _, carol, mallory, st, _ := newOrgWithMembers(t)
	age := func(c *client, created, seen int64) {
		t.Helper()
		now := time.Now().Unix()
		if _, err := st.DB.Exec(`UPDATE sessions SET created=?, last_seen=?, rotated_at=0 WHERE uid=?`, now-created, now-seen, c.uid); err != nil {
			t.Fatal(err)
		}
	}
	signIn := func() (*client, J) {
		t.Helper()
		c := alice.as("", "")
		status, res := c.login("carol", "correct horse")
		if status != 200 {
			t.Fatalf("login: %v", res)
		}
		return c, res
	}

	// In use within the hour and signed in less than a day ago: fine.
	age(carol, 23*3600, 50*60)
	carol.ok("GET", "/core/v4/users", nil)

	// More than an hour without a request.
	idle, _ := signIn()
	age(idle, 2*3600, 61*60)
	idle.refused("GET", "/core/v4/users", nil, 401, 401)

	// Busy, but signed in more than a day ago, by request and by refresh.
	old, _ := signIn()
	age(old, 25*3600, 0)
	old.refused("GET", "/core/v4/users", nil, 401, 401)
	old2, login := signIn()
	age(old2, 25*3600, 0)
	old2.refused("POST", "/auth/refresh", J{"UID": old2.uid, "RefreshToken": login["RefreshToken"]}, 422, 10013)

	// A choice of 0 is the default too.
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxSessionHours": 0, "IdleTimeoutMinutes": 0})
	zero, _ := signIn()
	age(zero, 25*3600, 0)
	zero.refused("GET", "/core/v4/users", nil, 401, 401)

	// Outside an organization, the server's limits.
	age(mallory, 30*24*3600, 2*24*3600)
	mallory.ok("GET", "/core/v4/users", nil)
}

// The operator moves the default (Config.OrgSessionMaxAge and
// OrgSessionIdleTimeout); a negative value leaves the server's limits, and
// the default never goes past them.
func TestOrganizationSessionDefaultConfigured(t *testing.T) {
	for _, tc := range []struct {
		name          string
		cfg           server.Config
		hours, minute float64
	}{
		{"longer", server.Config{OrgSessionMaxAge: 7 * 24 * time.Hour, OrgSessionIdleTimeout: 8 * time.Hour}, 7 * 24, 8 * 60},
		{"off", server.Config{OrgSessionMaxAge: -1, OrgSessionIdleTimeout: -1}, 180 * 24, 90 * 24 * 60},
		{"capped", server.Config{SessionMaxAge: 12 * time.Hour, OrgSessionIdleTimeout: 200 * 24 * time.Hour}, 12, 90 * 24 * 60},
	} {
		t.Run(tc.name, func(t *testing.T) {
			alice, st, _ := newServerWith(t, tc.cfg)
			if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
				t.Fatal(err)
			}
			if status, res := alice.login("alice", "correct horse"); status != 200 {
				t.Fatalf("login: %v", res)
			}
			alice.ok("GET", "/core/v4/organizations", nil)
			got := alice.ok("GET", "/core/v4/organizations/session-policy", nil)["SessionPolicy"].(J)
			if got["DefaultMaxSessionHours"] != tc.hours || got["DefaultIdleTimeoutMinutes"] != tc.minute ||
				got["EffectiveMaxSessionHours"] != tc.hours || got["EffectiveIdleTimeoutMinutes"] != tc.minute {
				t.Fatalf("policy: %v", got)
			}
		})
	}
}
