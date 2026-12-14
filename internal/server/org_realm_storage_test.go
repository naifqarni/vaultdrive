package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/keycloak"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// Each subgroup of the realm's storage group that is named after a storage
// tier puts its members on that tier; the realm chooses among Drive's
// tiers and cannot make one up.
func TestRealmStorageTiers(t *testing.T) {
	kc := newFakeKeycloak(t)
	c, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20, PublicURL: "https://drive.vault.test", Keycloak: kc.client()})
	created := admin.ok("POST", "/api/organizations", J{"Name": "Acme", "AdminEmail": "dana@acme.test", "Invite": false})
	orgID := created["ID"].(string)
	path := "/api/organizations/" + orgID + "/realm"
	admin.ok("PUT", "/api/organizations/"+orgID+"/limits", J{"MaxSpace": 40 * mib, "MaxMembers": 10})

	theirs := &fakeRealm{rep: J{"realm": "Customer-Realm"}, clients: map[string]J{"mgmt": {"id": "mgmt", "clientId": "realm-management"}},
		secrets: map[string]string{}, users: map[string]*fakeKCUser{}, groups: map[string][]string{
			"drive-storage":             nil,
			"drive-storage~Standard":    {"kc-bob", "kc-carol"},
			"drive-storage~power users": {"kc-bob", "kc-erin"},
			"drive-storage~Gold":        {"kc-carol"}, // no such tier
		}}
	for _, u := range []struct{ id, email string }{{"kc-bob", "bob@gmail.test"}, {"kc-carol", "carol@gmail.test"},
		{"kc-dave", "dave@gmail.test"}, {"kc-erin", "erin@gmail.test"}} {
		theirs.users[u.id] = &fakeKCUser{User: keycloak.User{ID: u.id, Username: u.email, Email: u.email, Enabled: true, EmailVerified: true}}
		theirs.order = append(theirs.order, u.id)
	}
	kc.mu.Lock()
	kc.realms["Customer-Realm"] = theirs
	kc.mu.Unlock()
	admin.ok("POST", path+"/attach", J{"Realm": "Customer-Realm", "RealmDomains": "gmail.test"})
	admin.want(400, "PUT", path, J{"StorageGroup": "a/b"})
	if info := admin.ok("PUT", path, J{"StorageGroup": "drive-storage"})["Realm"].(J); info["StorageGroup"] != "drive-storage" {
		t.Fatalf("status: %v", info)
	}
	for _, q := range []string{
		`INSERT INTO storage_tiers(org_id,name_key,name,max_space,is_default,created,modified) VALUES(?,'standard','Standard',2097152,0,1,1)`,
		`INSERT INTO storage_tiers(org_id,name_key,name,max_space,is_default,created,modified) VALUES(?,'power users','Power users',8388608,0,1,1)`,
	} {
		if _, err := st.DB.Exec(q, orgID); err != nil {
			t.Fatal(err)
		}
	}
	addSSOMember(t, c, st, orgID, "bob@gmail.test", "kc-bob")
	addSSOMember(t, c, st, orgID, "carol@gmail.test", "kc-carol")
	addSSOMember(t, c, st, orgID, "dave@gmail.test", "kc-dave")
	// Erin is in the realm but not in the organization.
	space := func(email string) int64 {
		t.Helper()
		var n int64
		if err := st.DB.QueryRow(`SELECT max_space FROM users WHERE name=?`, email).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	check := func(when string, want map[string]int64) {
		t.Helper()
		for email, n := range want {
			if got := space(email); got != n {
				t.Fatalf("%s: %s has %d, want %d", when, email, got, n)
			}
		}
	}

	// The tiers apply; a subgroup that names no tier is reported, not
	// guessed. Bob is in two: he gets the larger.
	if res := admin.want(502, "POST", path+"/sync", nil); res == nil {
		t.Fatal("no error for the unknown tier")
	}
	check("first sync", map[string]int64{"bob@gmail.test": 8 * mib, "carol@gmail.test": 2 * mib, "dave@gmail.test": mib})
	kc.mu.Lock()
	delete(theirs.groups, "drive-storage~Gold")
	kc.mu.Unlock()
	if got := admin.ok("POST", path+"/sync", nil); got["StorageChanged"] != float64(0) {
		t.Fatalf("a quiet sync changed storage: %v", got)
	}

	// Leaving a subgroup moves the member to the tier they still have.
	kc.mu.Lock()
	theirs.groups["drive-storage~power users"] = []string{"kc-erin"}
	kc.mu.Unlock()
	if got := admin.ok("POST", path+"/sync", nil); got["StorageChanged"] != float64(1) {
		t.Fatalf("after bob left: %v", got)
	}
	check("after bob left", map[string]int64{"bob@gmail.test": 2 * mib})

	// One empty answer changes nothing; two in a row release the members,
	// whose storage stays as it is.
	kc.mu.Lock()
	theirs.groups["drive-storage~Standard"] = nil
	theirs.groups["drive-storage~power users"] = nil
	kc.mu.Unlock()
	admin.want(502, "POST", path+"/sync", nil)
	var onTier int
	st.DB.QueryRow(`SELECT COUNT(*) FROM org_members WHERE org_id=? AND realm_storage_tier<>''`, orgID).Scan(&onTier)
	if onTier != 2 {
		t.Fatalf("one empty answer released %d", 2-onTier)
	}
	admin.ok("POST", path+"/sync", nil)
	st.DB.QueryRow(`SELECT COUNT(*) FROM org_members WHERE org_id=? AND (realm_storage_tier<>'' OR storage_tier<>'')`, orgID).Scan(&onTier)
	if onTier != 0 {
		t.Fatalf("%d members still on a tier", onTier)
	}
	check("released", map[string]int64{"bob@gmail.test": 2 * mib, "carol@gmail.test": 2 * mib})

	// More than the organization has is refused whole, and reported.
	if _, err := st.DB.Exec(`UPDATE storage_tiers SET max_space=? WHERE org_id=? AND name_key='power users'`, 30*mib, orgID); err != nil {
		t.Fatal(err)
	}
	kc.mu.Lock()
	theirs.groups["drive-storage~power users"] = []string{"kc-bob", "kc-carol"}
	kc.mu.Unlock()
	admin.want(502, "POST", path+"/sync", nil)
	check("too large", map[string]int64{"bob@gmail.test": 2 * mib, "carol@gmail.test": 2 * mib})

	// A storage group the realm does not have changes nothing.
	admin.ok("PUT", path, J{"StorageGroup": "gone"})
	admin.want(502, "POST", path+"/sync", nil)
	// No storage group: nothing to do.
	admin.ok("PUT", path, J{"StorageGroup": ""})
	admin.ok("POST", path+"/sync", nil)

	var audited int
	st.DB.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action IN ('storage.tier_applied','storage.tier_released') AND actor_user='sso'`, orgID).Scan(&audited)
	if audited != 5 {
		t.Errorf("%d audit rows from the realm, want 5", audited)
	}
}
